// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"context"
	"os"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/google/go-containerregistry/pkg/name"
	"golang.org/x/sys/unix"
)

func pullExecutableIndexOutput(ctx context.Context, reference, out string, object PublishedObject, options RegistryOptions) ([]PulledFile, error) {
	if err := validateExecutableIndexObject(object); err != nil {
		return nil, err
	}
	parse := []name.Option{name.StrictValidation}
	if options.PlainHTTP {
		parse = append(parse, name.Insecure)
	}
	ref, err := name.NewDigest(reference, parse...)
	if err != nil {
		return nil, e.Wrap(e.CodeVerifyFailed, err, "parsing executable index reference")
	}
	index, err := fetchRegistryIndexForObject(ctx, ref, object, registryOptions(ctx, options))
	if err != nil {
		return nil, err
	}
	defer func() { _ = index.Close() }()
	description := object.Output.ExecutableIndex.Description
	if err := writeExecutableIndexFiles(ctx, index, description, out); err != nil {
		return nil, err
	}
	var files []PulledFile
	for _, child := range description.Children {
		for _, entry := range child.Record.Entries {
			files = append(files, PulledFile{Path: strings.ReplaceAll(child.Platform, "/", "-") + "/" + entry.Name, SHA256: entry.SHA256, Size: entry.Size})
		}
	}
	return files, nil
}

// The operation gate retains every platform through verification and the atomic
// no-replace directory commit. No selection can discard an unverified sibling.
func writeExecutableIndexFiles(ctx context.Context, index *ImageIndex, description ExecutableIndexDescription, out string) error {
	if err := deliveryContext(ctx); err != nil {
		return err
	}
	if index == nil || index.imageIndexState == nil || index.operation == nil {
		return e.New(e.CodeVerifyFailed, "executable extraction requires held index bytes")
	}
	select {
	case <-ctx.Done():
		return e.Wrap(e.CodeTimeout, ctx.Err(), "executable extraction canceled")
	case index.operation <- struct{}{}:
	}
	defer func() { <-index.operation }()
	index.mu.Lock()
	err := index.usable()
	closure := index.closure
	index.mu.Unlock()
	if err != nil {
		return err
	}
	if err := verifyExecutableIndex(ctx, closure, description); err != nil {
		return err
	}
	return publishPullDirectory(ctx, out, func(stage *os.File) error {
		for _, child := range description.Children {
			var manifest ociManifest
			if err := decodeExecutableBlob(ctx, closure, Descriptor{MediaType: MediaOCIManifest, Digest: child.ManifestDigest, Size: child.Size}, &manifest); err != nil {
				return err
			}
			held, _, err := closure.open(ctx, manifest.Layers[0], maxDeliveryFileBytes)
			if err != nil {
				return err
			}
			directory, err := createImageIndexDirectory(stage, strings.ReplaceAll(child.Platform, "/", "-"))
			if err != nil {
				return e.Wrap(e.CodeImmutableViolation, err, "creating executable platform directory")
			}
			err = extractBinaryLayerWith(ctx, held, child.Record, "", func(entry BinaryEntry) (*os.File, error) {
				fd, err := unix.Openat(int(directory.Fd()), entry.Name, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW|unix.O_CLOEXEC, entry.Mode)
				if err != nil {
					return nil, err
				}
				return os.NewFile(uintptr(fd), entry.Name), nil
			})
			if err == nil {
				err = directory.Sync()
			}
			closeErr := directory.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return e.Wrap(e.CodeImmutableViolation, closeErr, "closing executable platform directory")
			}
			if err := held.AssertUnchangedContext(ctx); err != nil {
				return classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "rechecking executable layer"))
			}
		}
		return nil
	})
}
