// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package delivery

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

func (writer layoutWriter) addBundleLayer(ctx context.Context, captures []capturedBinary, epoch int64) (Descriptor, error) {
	tmp, err := os.CreateTemp(writer.root, ".nvkr-bundle-layer-*.tmp")
	if err != nil {
		return Descriptor{}, e.Wrap(e.CodeInternal, err, "creating binary bundle layer")
	}
	tmpPath := tmp.Name()
	defer func() { _ = os.Remove(tmpPath) }()
	hash := sha256.New()
	gzipWriter, err := newBinaryLayerCompressor(io.MultiWriter(tmp, hash))
	if err != nil {
		_ = tmp.Close()
		return Descriptor{}, err
	}
	tarWriter := tar.NewWriter(gzipWriter)
	for _, capture := range captures {
		if err := deliveryContext(ctx); err != nil {
			_ = tarWriter.Close()
			_ = gzipWriter.Close()
			_ = tmp.Close()
			return Descriptor{}, err
		}
		header := binaryLayerHeader(capture, "files/", epoch)
		if err := tarWriter.WriteHeader(header); err != nil {
			_ = gzipWriter.Close()
			_ = tmp.Close()
			return Descriptor{}, err
		}
		if _, err := capture.file.WriteToContext(ctx, tarWriter); err != nil {
			_ = tarWriter.Close()
			_ = gzipWriter.Close()
			_ = tmp.Close()
			return Descriptor{}, classifyContext(ctx, err)
		}
		if err := capture.file.AssertUnchangedContext(ctx); err != nil {
			_ = tarWriter.Close()
			_ = gzipWriter.Close()
			_ = tmp.Close()
			return Descriptor{}, err
		}
	}
	if err := tarWriter.Close(); err != nil {
		_ = gzipWriter.Close()
		_ = tmp.Close()
		return Descriptor{}, err
	}
	if err := gzipWriter.Close(); err != nil {
		_ = tmp.Close()
		return Descriptor{}, err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return Descriptor{}, err
	}
	info, err := tmp.Stat()
	if err != nil {
		_ = tmp.Close()
		return Descriptor{}, err
	}
	if err := tmp.Close(); err != nil {
		return Descriptor{}, err
	}
	digest := "sha256:" + hex.EncodeToString(hash.Sum(nil))
	destination := filepath.Join(writer.root, "blobs", "sha256", strings.TrimPrefix(digest, "sha256:"))
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return Descriptor{}, err
	}
	if err := os.Rename(tmpPath, destination); err != nil {
		return Descriptor{}, err
	}
	return Descriptor{MediaType: MediaBinaryBundleLayer, Digest: digest, Size: info.Size()}, nil
}

func extractBundleLayer(ctx context.Context, held *heldfile.File, out string, bundle BinaryBundle) error {
	return extractBundleLayerWith(ctx, held, bundle, func(entry BinaryEntry) (*os.File, error) {
		return os.OpenFile(filepath.Join(out, entry.Name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, fs.FileMode(entry.Mode))
	})
}

// The caller owns a private destination and its atomic commit. A held-directory
// creator shares the archive walker without reopening caller-replaceable paths.
func extractBundleLayerWith(ctx context.Context, held *heldfile.File, bundle BinaryBundle, create func(BinaryEntry) (*os.File, error)) error {
	return extractBinaryLayerWith(ctx, held, bundle, "files/", create)
}

func extractBinaryLayerWith(ctx context.Context, held *heldfile.File, bundle BinaryBundle, prefix string, create func(BinaryEntry) (*os.File, error)) error {
	return walkBinaryLayer(ctx, held, bundle, prefix, func(entry BinaryEntry, payload io.Reader) error {
		file, err := create(entry)
		if err != nil {
			return e.Wrap(e.CodeInternal, err, "creating extracted binary %q", entry.Name)
		}
		_, copyErr := io.Copy(file, payload)
		if copyErr == nil {
			copyErr = file.Chmod(fs.FileMode(entry.Mode))
		}
		if copyErr == nil {
			copyErr = file.Sync()
		}
		if err := errors.Join(copyErr, file.Close()); err != nil {
			return e.Wrap(e.CodeVerifyFailed, err, "extracting binary %q", entry.Name)
		}
		return nil
	})
}

// walkBundleLayer owns the complete archive grammar for extraction and held
// member streaming. A visitor must consume its bounded member synchronously;
// neither the reader nor a partial write establishes a successful check.
func walkBundleLayer(ctx context.Context, held *heldfile.File, bundle BinaryBundle, visit func(BinaryEntry, io.Reader) error) error {
	return walkBinaryLayer(ctx, held, bundle, "files/", visit)
}

// Prefix is selected only by the format owner: legacy bundles use files/ and
// executable image layers use the root. Both share the exact-file grammar.
func walkBinaryLayer(ctx context.Context, held *heldfile.File, bundle BinaryBundle, prefix string, visit func(BinaryEntry, io.Reader) error) error {
	if err := deliveryContext(ctx); err != nil {
		return err
	}
	if held == nil || visit == nil {
		return e.New(e.CodeGateUnmet, "binary-bundle traversal requires held bytes and a visitor")
	}
	if len(bundle.Entries) > maxDeliveryObjects {
		return e.New(e.CodeEngineCapability, "binary-bundle entry count exceeds its bound")
	}
	expandedBound, err := binaryLayerExpandedBound(bundle.Entries)
	if err != nil {
		return err
	}
	want := make(map[string]BinaryEntry, len(bundle.Entries))
	for _, entry := range bundle.Entries {
		if !canonicalToken(entry.Name) || strings.ContainsAny(entry.Name, "/\\") || entry.Name == "." || entry.Name == ".." ||
			entry.Size < 0 || entry.Mode == 0 || entry.Mode > 0o777 || !isDigest(entry.SHA256) {
			return e.New(e.CodeVerifyFailed, "binary-bundle entry is not an exact regular-file binding")
		}
		name := prefix + entry.Name
		if _, exists := want[name]; exists {
			return e.New(e.CodeVerifyFailed, "binary-bundle config repeats member %q", entry.Name)
		}
		want[name] = entry
	}
	compressed := bufio.NewReader(contextReader{ctx: ctx, reader: io.NewSectionReader(held, 0, held.Size())})
	gzipReader, err := gzip.NewReader(compressed)
	if err != nil {
		return classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "opening binary-bundle gzip layer"))
	}
	defer func() { _ = gzipReader.Close() }()
	gzipReader.Multistream(false)
	expanded := &io.LimitedReader{R: contextReader{ctx: ctx, reader: gzipReader}, N: expandedBound + 1}
	tarReader := tar.NewReader(expanded)
	seen := map[string]bool{}
	for {
		if err := deliveryContext(ctx); err != nil {
			return err
		}
		header, err := tarReader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "reading binary-bundle tar layer"))
		}
		entry, ok := want[header.Name]
		if !ok || seen[header.Name] || header.Typeflag != tar.TypeReg || header.Size != entry.Size || header.Mode != int64(entry.Mode) || (prefix == "" && !plainImageHeader(header)) {
			return e.New(e.CodeVerifyFailed, "binary-bundle tar contains an undeclared or mismatched entry %q", header.Name)
		}
		seen[header.Name] = true
		hash := sha256.New()
		member := &io.LimitedReader{R: contextReader{ctx: ctx, reader: tarReader}, N: entry.Size}
		if err := visit(entry, io.TeeReader(member, hash)); err != nil {
			return classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "reading binary-bundle member %q", entry.Name))
		}
		got := "sha256:" + hex.EncodeToString(hash.Sum(nil))
		if member.N != 0 || got != entry.SHA256 {
			return e.New(e.CodeVerifyFailed, "binary-bundle member %q does not match its config", entry.Name)
		}
	}
	if len(seen) != len(want) {
		missing := make([]string, 0)
		for name := range want {
			if !seen[name] {
				missing = append(missing, name)
			}
		}
		sort.Strings(missing)
		return e.New(e.CodeReleaseIncomplete, "binary-bundle layer omits entries: %s", strings.Join(missing, ", "))
	}
	// tar stops at its terminator. Drain permitted zero padding to authenticate
	// the gzip checksum, while rejecting hidden entries and concatenated members.
	var padding, zeros [32 << 10]byte
	for {
		n, err := expanded.Read(padding[:])
		if expanded.N == 0 || !bytes.Equal(padding[:n], zeros[:n]) {
			return e.New(e.CodeVerifyFailed, "binary-bundle archive exceeds its bound or contains trailing data")
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return classifyContext(ctx, e.Wrap(e.CodeVerifyFailed, err, "checking binary-bundle gzip trailer"))
		}
	}
	if _, err := compressed.Peek(1); !errors.Is(err, io.EOF) {
		return classifyContext(ctx, e.New(e.CodeVerifyFailed, "binary-bundle layer contains trailing compressed data"))
	}
	return deliveryContext(ctx)
}

// The file-byte limit excludes tar framing. Both the member walk and the
// executable DiffID pass admit the same bounded metadata allowance.
func binaryLayerExpandedBound(entries []BinaryEntry) (int64, error) {
	const metadataAllowance int64 = 8 << 20
	var payloadBytes int64
	for _, entry := range entries {
		if entry.Size < 0 {
			return 0, e.New(e.CodeVerifyFailed, "binary-bundle member %q has a negative size", entry.Name)
		}
		if entry.Size > maxDeliveryFileBytes {
			return 0, e.New(e.CodeEngineCapability, "binary-bundle member %q exceeds its byte bound", entry.Name)
		}
		if payloadBytes > maxDeliveryFileBytes-entry.Size {
			return 0, e.New(e.CodeVerifyFailed, "binary-bundle archive exceeds its expanded byte bound")
		}
		payloadBytes += entry.Size
	}
	return payloadBytes + metadataAllowance, nil
}

// Both binary formats use the same compression and regular-file metadata.
// The format owner supplies the member prefix and output sink.
func newBinaryLayerCompressor(out io.Writer) (*gzip.Writer, error) {
	writer, err := gzip.NewWriterLevel(out, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	writer.ModTime = time.Time{}
	writer.OS = 255
	return writer, nil
}

func binaryLayerHeader(capture capturedBinary, prefix string, epoch int64) *tar.Header {
	return &tar.Header{Name: prefix + capture.input.Name, Mode: int64(capture.input.Mode),
		Size: capture.file.Size(), ModTime: time.Unix(epoch, 0).UTC(),
		Typeflag: tar.TypeReg, Format: tar.FormatPAX}
}

// Executable images admit only root ownership and path, large-size or large-time extensions
// emitted by their encoder. Legacy bundles retain their existing grammar.
func plainImageHeader(header *tar.Header) bool {
	if header.Format == tar.FormatGNU {
		return false
	}
	for key := range header.PAXRecords {
		if key != "path" && !(key == "size" && header.Size > 8589934591 && header.PAXRecords[key] == strconv.FormatInt(header.Size, 10)) &&
			!(key == "mtime" && header.ModTime.Unix() > 8589934591 && header.ModTime.Unix() <= 253402300799 && header.ModTime.Nanosecond() == 0) {
			return false
		}
	}
	return header.Uid == 0 && header.Gid == 0 && header.Uname == "" && header.Gname == ""
}
