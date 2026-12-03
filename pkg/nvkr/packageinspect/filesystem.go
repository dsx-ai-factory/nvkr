// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packageinspect

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

// ArchiveFile describes an observed regular file or link. Paths are relative to the
// package archive and never resolved on the host. Link targets remain uninterpreted.
type ArchiveFile struct {
	Path   string `json:"path"`
	Kind   string `json:"kind"`
	Digest string `json:"digest,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Target string `json:"target,omitempty"`
}

// Inspection is issued after an exact held package has been exported
// by the held package reader and scanned offline. It describes package contents,
// without claiming installation or the origin of those contents.
type Inspection struct {
	subject           string
	size              int64
	scanner, exported string
	components        []Component
	files             []ArchiveFile
	// Only dpkg-deb observations of original held package bytes populate this
	// map. Aggregate scanner metadata cannot authenticate a capture entry.
	packageMetadataByDigest map[string]packageKey
}

func (inspection *Inspection) Binding() (subject string, size int64, scanner, exported string) {
	if inspection == nil {
		return "", 0, "", ""
	}
	return inspection.subject, inspection.size, inspection.scanner, inspection.exported
}

func (inspection *Inspection) Components() []Component {
	if inspection == nil {
		return nil
	}
	result := slices.Clone(inspection.components)
	for index := range result {
		result[index] = cloneComponent(result[index])
	}
	return result
}

func (inspection *Inspection) Files() []ArchiveFile {
	if inspection == nil {
		return nil
	}
	return slices.Clone(inspection.files)
}

// runBoundedExport uses the standard library pipe and CopyN to enforce the
// expansion limit before a pinned child can fill memory-backed scratch. It owns
// and joins the copy goroutine and stops the child on overflow or cancellation.
func runBoundedExport(ctx context.Context, tool *heldfile.File, args []string, options heldfile.RunOptions, output io.Writer, maxBytes int64, inputs ...heldfile.Descriptor) error {
	if ctx == nil || tool == nil || output == nil || maxBytes <= 0 || maxBytes > 16<<30 {
		return e.New(e.CodeEngineCapability, "export requires an admitted byte bound")
	}
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	reader, writer := io.Pipe()
	finished := make(chan error, 1)
	go func() {
		count, err := io.CopyN(output, reader, maxBytes+1)
		if count > maxBytes {
			err = e.New(e.CodeEngineCapability, "filesystem export exceeds its admitted byte budget")
		}
		if err == io.EOF && count > 0 {
			err = nil
		}
		if err != nil {
			cancel()
		}
		_ = reader.CloseWithError(err)
		finished <- err
	}()
	options.Stdout = writer
	runErr := heldfile.RunContext(ctx, tool, args, options, inputs...)
	_ = writer.CloseWithError(runErr)
	copyErr := <-finished
	if parent.Err() != nil {
		return e.Wrap(e.CodeTimeout, parent.Err(), "filesystem export canceled")
	}
	if copyErr != nil {
		var coded *e.Error
		if errors.As(copyErr, &coded) {
			return copyErr
		}
	}
	if err := errors.Join(runErr, copyErr); err != nil {
		return e.Wrap(e.CodeVerifyFailed, err, "exporting bounded read-only filesystem")
	}
	return nil
}

func filesystemArchiveDigest(ctx context.Context, file *os.File) (string, error) {
	info, err := file.Stat()
	if err != nil {
		return "", e.Wrap(e.CodeVerifyFailed, err, "observing filesystem archive")
	}
	hash := sha256.New()
	if _, err := io.Copy(hash, filesystemContextReader{ctx: ctx, ReadCloser: io.NopCloser(io.NewSectionReader(file, 0, info.Size()))}); err != nil {
		if ctx.Err() != nil {
			return "", e.Wrap(e.CodeTimeout, ctx.Err(), "hashing filesystem archive canceled")
		}
		return "", e.Wrap(e.CodeVerifyFailed, err, "hashing filesystem archive")
	}
	return "sha256:" + hex.EncodeToString(hash.Sum(nil)), nil
}

func filesystemFiles(ctx context.Context, file *os.File, maxBytes int64) ([]ArchiveFile, error) {
	files, err := filesystemFileInventory(ctx, file, maxBytes)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, e.New(e.CodeProvenanceMissing, "filesystem inspection returned no files")
	}
	return files, nil
}

// The same bounded tar decoder serves disk roots and Debian data exports. Only
// the package reader may pair an empty data filesystem with observed metadata;
// filesystemFiles retains the nonempty requirement for all other subjects.
func filesystemFileInventory(ctx context.Context, file *os.File, maxBytes int64) ([]ArchiveFile, error) {
	if ctx == nil || file == nil || maxBytes <= 0 {
		return nil, e.New(e.CodeEngineCapability, "filesystem inventory requires context, archive and byte budget")
	}
	info, err := file.Stat()
	if err != nil || info.Size() <= 0 || info.Size() > maxBytes {
		return nil, e.New(e.CodeVerifyFailed, "filesystem export is absent or oversized")
	}
	reader := tar.NewReader(filesystemContextReader{ctx: ctx, ReadCloser: io.NopCloser(io.NewSectionReader(file, 0, info.Size()))})
	seen := make(map[string]bool)
	var result []ArchiveFile
	remaining := maxBytes
	for {
		if err := ctx.Err(); err != nil {
			return nil, e.Wrap(e.CodeTimeout, err, "filesystem inventory canceled")
		}
		header, err := reader.Next()
		if ctx.Err() != nil {
			return nil, e.Wrap(e.CodeTimeout, ctx.Err(), "filesystem inventory canceled")
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, e.Wrap(e.CodeVerifyFailed, err, "reading exported filesystem")
		}
		// The tar decoder can synthesize sparse-file holes without reading
		// physical archive bytes. Charge logical sizes before hashing or skipping
		// a member, independently of the exported archive's physical byte cap.
		if header.Size < 0 || header.Size > remaining {
			return nil, e.New(e.CodeEngineCapability, "filesystem inventory exceeds its logical byte budget")
		}
		remaining -= header.Size
		if len(seen) >= 200000 {
			return nil, e.New(e.CodeEngineCapability, "filesystem inventory exceeds its file budget")
		}
		filename := strings.TrimPrefix(header.Name, "./")
		if header.Typeflag == tar.TypeDir {
			continue
		}
		if filename == "" || filename == "." || !fs.ValidPath(filename) || path.Clean(filename) != filename || strings.ContainsAny(filename, "\x00\r\n") || seen[filename] {
			return nil, e.New(e.CodeVerifyFailed, "filesystem export contains unsafe or duplicate paths")
		}
		seen[filename] = true
		entry := ArchiveFile{Path: filename}
		switch header.Typeflag {
		case tar.TypeReg:
			hash := sha256.New()
			count, err := io.Copy(hash, filesystemContextReader{ctx: ctx, ReadCloser: io.NopCloser(reader)})
			if ctx.Err() != nil {
				return nil, e.Wrap(e.CodeTimeout, ctx.Err(), "filesystem inventory canceled")
			}
			if err != nil || count != header.Size {
				return nil, e.New(e.CodeVerifyFailed, "filesystem regular member is truncated")
			}
			entry.Kind = "regular"
			entry.Size = count
			entry.Digest = "sha256:" + hex.EncodeToString(hash.Sum(nil))
		case tar.TypeSymlink:
			entry.Kind = "symlink"
			entry.Target = header.Linkname
		case tar.TypeLink:
			entry.Kind = "hardlink"
			entry.Target = header.Linkname
		case tar.TypeChar:
			entry.Kind = "character-device"
		case tar.TypeBlock:
			entry.Kind = "block-device"
		case tar.TypeFifo:
			entry.Kind = "fifo"
		default:
			return nil, e.New(e.CodeEngineCapability, "filesystem export contains unsupported special files")
		}
		result = append(result, entry)
	}
	slices.SortFunc(result, func(a, b ArchiveFile) int { return strings.Compare(a.Path, b.Path) })
	return result, nil
}

type filesystemContextReader struct {
	ctx context.Context
	io.ReadCloser
}

// Syft owns Debian version and architecture parsing. Its native report retains
// fields which the CycloneDX encoding deliberately omits. Retain native location
// coordinates through capability admission, then project semantic package identity;
// locations describe scanner input, not installed origin or a container owner.
func filesystemDependenciesFromJSON(raw []byte, scannerDigest string) (DependencyInventory, error) {
	if err := canonical.ValidateJSONDocument(raw); err != nil {
		return DependencyInventory{}, e.Wrap(e.CodeEnvelopeDecode, err, "validating filesystem package report")
	}
	var report struct {
		Artifacts []struct {
			Name      string `json:"name"`
			Version   string `json:"version"`
			Type      string `json:"type"`
			PURL      string `json:"purl"`
			Locations []struct {
				Path       string `json:"path"`
				AccessPath string `json:"accessPath"`
				FullPath   string `json:"fullPath"`
				LayerID    string `json:"layerID"`
			} `json:"locations"`
			Metadata struct {
				Architecture string `json:"architecture"`
			} `json:"metadata"`
		} `json:"artifacts"`
		Schema struct {
			Version string `json:"version"`
		} `json:"schema"`
	}
	if err := json.Unmarshal(raw, &report); err != nil {
		return DependencyInventory{}, e.Wrap(e.CodeEnvelopeDecode, err, "decoding filesystem package report")
	}
	// Syft v1.51.1 and v1.57.1 retain the same package identity projection.
	// v1.57.1 adds fullPath for archive coordinates, admitted below. Retain the
	// older schema for committed images; other schemas need an explicit review.
	if (report.Schema.Version != "16.1.10" && report.Schema.Version != "16.1.13") || len(report.Artifacts) > MaxPackageMembers {
		return DependencyInventory{}, e.New(e.CodeProvenanceMissing, "filesystem scanner returned no bounded package inventory")
	}
	result := DependencyInventory{Method: "syft-cyclonedx/v1", ScannerDigest: scannerDigest}
	for _, artifact := range report.Artifacts {
		component := Component{Type: "library", Name: artifact.Name, Version: artifact.Version, PURL: artifact.PURL,
			Properties: []Property{{Name: PackageFormatProperty, Value: artifact.Type}}}
		if artifact.Type == "deb" {
			// Syft's dpkg-db-cataloger deliberately searches **/lib/dpkg.
			// A nested database has no independently held filesystem/image owner
			// here. This shared decoder serves filesystem and container scans;
			// refuse nested DBs in either rather than guessing their child owner.
			for _, location := range artifact.Locations {
				for _, coordinate := range []string{location.Path, location.AccessPath, location.FullPath} {
					// Clean within each archive, never across its boundary. A child
					// database cannot become a root database through "!/../".
					segments := strings.Split(coordinate, "!/")
					for _, segment := range segments {
						clean := path.Clean("/" + segment)
						for _, database := range []string{"dpkg/status", "dpkg/status.d/", "opkg/status", "opkg/info/"} {
							marker := "/lib/" + database
							fragment := strings.HasSuffix(marker, "/")
							if !strings.HasSuffix(clean, marker) && !(fragment && strings.Contains(clean, marker)) {
								continue
							}
							rooted := false
							for _, prefix := range []string{"/var", "/usr", ""} {
								rooted = rooted || len(segments) == 1 && (clean == prefix+marker || fragment && strings.HasPrefix(clean, prefix+marker))
							}
							if !rooted {
								return DependencyInventory{}, e.New(e.CodeEngineCapability, "filesystem scanner found an unsupported nested package database at %q; separate held root/container inspection is required", coordinate)
							}
						}
					}
				}
			}
			if artifact.Metadata.Architecture == "" || artifact.Version == "" {
				return DependencyInventory{}, e.New(e.CodeProvenanceMissing, "Debian filesystem package lacks exact version or architecture")
			}
			component.Properties = append(component.Properties, Property{Name: PackageArchitectureProperty, Value: artifact.Metadata.Architecture})
			slices.SortFunc(component.Properties, func(a, b Property) int { return strings.Compare(a.Name, b.Name) })
		}
		if err := ValidateComponent("filesystem dependency", component); err != nil {
			return DependencyInventory{}, err
		}
		result.Components = append(result.Components, component)
	}
	return result, nil
}

func (reader filesystemContextReader) Read(raw []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}
	return reader.ReadCloser.Read(raw)
}
