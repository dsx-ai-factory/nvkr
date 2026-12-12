// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"context"
	"io"
	"slices"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

type publicationExecutable struct {
	bundle   BinaryBundle
	layer    *heldfile.File
	prefix   string
	selected []string
	children map[string]publicationExecutable
}

// retainPublicationExecutables uses only the owner's private checked layout
// during admission. Later access streams the original held layer and never
// reopens either that temporary layout or a caller-controlled source path.
func retainPublicationExecutables(ctx context.Context, layout string, inspection Inspection, files []*heldfile.File) (map[string]publicationExecutable, error) {
	held := make(map[string]*heldfile.File, len(files))
	for _, file := range files {
		held[file.Digest()] = file
	}
	result := make(map[string]publicationExecutable)
	for _, object := range inspection.Root.Objects {
		if object.Output == nil || object.Output.Format != "executable" {
			continue
		}
		if object.Output.ExecutableIndex != nil {
			if err := validateExecutableIndexObject(object); err != nil {
				return nil, err
			}
			aggregate := publicationExecutable{children: map[string]publicationExecutable{}}
			for _, child := range object.Output.ExecutableIndex.Description.Children {
				file := held[child.ManifestDigest]
				if file == nil || file.Size() != child.Size {
					return nil, e.New(e.CodeVerifyFailed, "executable child has no held manifest")
				}
				raw, err := file.ReadAllContext(ctx, 8<<20)
				if err != nil {
					return nil, classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "reading retained executable manifest"))
				}
				var manifest ociManifest
				if err := canonical.UnmarshalExact(raw, &manifest); err != nil {
					return nil, e.Wrap(e.CodeVerifyFailed, err, "decoding retained executable manifest")
				}
				if len(manifest.Layers) != 1 {
					return nil, e.New(e.CodeVerifyFailed, "retained executable child lacks one layer")
				}
				layer := held[manifest.Layers[0].Digest]
				if layer == nil || layer.Size() != manifest.Layers[0].Size {
					return nil, e.New(e.CodeVerifyFailed, "executable child has no held layer")
				}
				record := child.Record
				record.Entries = slices.Clone(record.Entries)
				aggregate.children[child.Platform] = publicationExecutable{bundle: record, layer: layer, selected: slices.Clone(child.Executables)}
			}
			result[object.Name] = aggregate
			continue
		}
		manifest := held[object.DescriptorDigest]
		if manifest == nil || manifest.Size() != object.Size {
			return nil, e.New(e.CodeVerifyFailed, "executable output %q has no held manifest", object.Name)
		}
		raw, err := manifest.ReadAllContext(ctx, 8<<20)
		if err != nil {
			return nil, classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "reading held executable manifest"))
		}
		config, bundle, err := readBinaryBundleConfig(ctx, layout, raw)
		if err != nil {
			return nil, err
		}
		layer := held[config.Layers[0].Digest]
		if layer == nil || layer.Size() != config.Layers[0].Size {
			return nil, e.New(e.CodeVerifyFailed, "executable output %q has no held layer", object.Name)
		}
		// inspectOutputs already checked the complete archive, config identity,
		// platform and selected membership against these exact retained bytes.
		result[object.Name] = publicationExecutable{bundle: bundle, layer: layer, prefix: "files/"}
	}
	return result, nil
}

// ExecutableBundle returns defensive metadata for one exact named executable
// output. It establishes checked payload membership, not execution, signature
// or qualification authority. InstallPath remains a deployment suggestion.
func (publication *Publication) ExecutableBundle(outputName string) (BinaryBundle, error) {
	return publication.retainedState().executableBundle(outputName)
}

func (publication *publicationState) executableBundle(outputName string) (BinaryBundle, error) {
	return publication.executablePlatformBundle(outputName, "")
}

// ExecutablePlatformBundle selects an explicitly named native child from an
// already checked complete index. It never infers the host's platform.
func (publication *Publication) ExecutablePlatformBundle(outputName, platform string) (BinaryBundle, error) {
	return publication.retainedState().executablePlatformBundle(outputName, platform)
}

func (publication *publicationState) executablePlatformBundle(outputName, platform string) (BinaryBundle, error) {
	if publication == nil {
		return BinaryBundle{}, e.New(e.CodeGateUnmet, "publication is not open")
	}
	publication.mu.RLock()
	defer publication.mu.RUnlock()
	if publication.closed {
		return BinaryBundle{}, e.New(e.CodeGateUnmet, "publication is closed")
	}
	executable, err := publication.executableForPlatform(outputName, platform)
	if err != nil {
		return BinaryBundle{}, err
	}
	bundle := executable.bundle
	bundle.Entries = slices.Clone(bundle.Entries)
	bundle.Boot = bundle.Boot.clone()
	return bundle, nil
}

// WriteExecutableMember streams one exact executable member from the retained
// publication archive. It checks the complete declared archive, not merely the
// selected member, through the same walker as extraction. Close waits for active
// streams. The caller owns destination and must bound any blocking Write; no
// goroutine is detached to interrupt it. Errors can leave partial bytes, which
// must be discarded rather than executed or treated as successful evidence.
func (publication *Publication) WriteExecutableMember(ctx context.Context, outputName, memberName string, destination io.Writer) (int64, error) {
	return publication.retainedState().writeExecutableMember(ctx, outputName, memberName, destination)
}

func (publication *publicationState) writeExecutableMember(ctx context.Context, outputName, memberName string, destination io.Writer) (int64, error) {
	return publication.writeExecutablePlatformMember(ctx, outputName, "", memberName, destination)
}

// WriteExecutablePlatformMember checks the complete retained native archive
// while streaming one selected executable. Close joins the bounded caller write.
func (publication *Publication) WriteExecutablePlatformMember(ctx context.Context, outputName, platform, memberName string, destination io.Writer) (int64, error) {
	return publication.retainedState().writeExecutablePlatformMember(ctx, outputName, platform, memberName, destination)
}

func (publication *publicationState) writeExecutablePlatformMember(ctx context.Context, outputName, platform, memberName string, destination io.Writer) (int64, error) {
	if err := deliveryContext(ctx); err != nil {
		return 0, err
	}
	if publication == nil {
		return 0, e.New(e.CodeGateUnmet, "publication is not open")
	}
	if destination == nil {
		return 0, e.New(e.CodeUsage, "executable member destination is required")
	}
	publication.mu.RLock()
	defer publication.mu.RUnlock()
	if publication.closed {
		return 0, e.New(e.CodeGateUnmet, "publication is closed")
	}
	executable, err := publication.executableForPlatform(outputName, platform)
	if err != nil {
		return 0, err
	}
	index := slices.IndexFunc(executable.bundle.Entries, func(entry BinaryEntry) bool { return entry.Name == memberName })
	if index < 0 {
		return 0, e.New(e.CodeVerifyFailed, "executable output %q has no member named %q", outputName, memberName)
	}
	if executable.bundle.Entries[index].Mode&0o111 == 0 {
		return 0, e.New(e.CodeEngineCapability, "member %q has no executable permission", memberName)
	}
	if len(executable.selected) > 0 && !slices.Contains(executable.selected, memberName) {
		return 0, e.New(e.CodeEngineCapability, "member %q is not a selected executable of platform output %q", memberName, outputName)
	}
	var written int64
	err = walkBinaryLayer(ctx, executable.layer, executable.bundle, executable.prefix, func(entry BinaryEntry, payload io.Reader) error {
		if entry.Name != memberName {
			_, err := io.Copy(io.Discard, payload)
			return err
		}
		var err error
		written, err = io.Copy(destination, payload)
		return err
	})
	return written, err
}

// Caller holds the publication lifetime lock through all use of returned files.
func (publication *publicationState) executableForPlatform(outputName, platform string) (publicationExecutable, error) {
	executable, exists := publication.executables[outputName]
	if !exists {
		return publicationExecutable{}, e.New(e.CodeVerifyFailed, "publication has no executable output named %q", outputName)
	}
	if len(executable.children) == 0 {
		if platform != "" {
			return publicationExecutable{}, e.New(e.CodeEngineCapability, "native platform selection requires an executable index")
		}
		return executable, nil
	}
	if platform == "" {
		return publicationExecutable{}, e.New(e.CodeEngineCapability, "executable index member access requires an explicit platform")
	}
	child, exists := executable.children[platform]
	if !exists {
		return publicationExecutable{}, e.New(e.CodeVerifyFailed, "executable index has no platform %q", platform)
	}
	return child, nil
}
