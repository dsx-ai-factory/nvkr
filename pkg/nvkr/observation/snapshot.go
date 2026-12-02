// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"aicr.run/pkg/defaults"
	"aicr.run/pkg/header"
	"aicr.run/pkg/measurement"
	"github.com/distribution/reference"
	"github.com/opencontainers/go-digest"
	"gopkg.in/yaml.v3"

	nvkrerrors "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// MaxSnapshotBytes bounds an imported snapshot file. It equals AICR's own
// limit for spec-like inputs, so a file accepted here is never rejected by the
// parser for size.
const MaxSnapshotBytes = 1 << 20

// MaxContainers bounds the projected container rows.
const MaxContainers = 1024

// maxFieldBytes bounds each retained string so a hostile snapshot cannot
// inflate the projection. It equals AICR's own byte budget for the whole
// workload-images measurement (defaults.K8sWorkloadImageMaxBytes), so no value
// the collector can emit is rejected here for size.
const maxFieldBytes = defaults.K8sWorkloadImageMaxBytes

// Assertion states who vouches for imported facts. Imported snapshots are
// always reporter-asserted.
const Assertion = "reporter-asserted"

// Coverage is the collector's own statement about workload image coverage.
type Coverage string

// Coverage values emitted by the AICR workload-images subtype, plus
// CoverageUnavailable which this package also assigns when the subtype is
// absent from an older snapshot.
const (
	CoverageComplete    Coverage = "complete"
	CoveragePartial     Coverage = "partial"
	CoverageLimited     Coverage = "limited"
	CoverageUnavailable Coverage = "unavailable"
)

// RowStatus is the per-container runtime identity state.
type RowStatus string

// Row statuses. Only RowObserved carries a runtime image ID.
const (
	RowObserved        RowStatus = "observed"
	RowStatusMissing   RowStatus = "status-missing"
	RowStatusAmbiguous RowStatus = "status-ambiguous"
	RowImageIDMissing  RowStatus = "image-id-missing"
)

// ContainerType is the Kubernetes container category.
type ContainerType string

// Container categories.
const (
	ContainerRegular   ContainerType = "regular"
	ContainerInit      ContainerType = "init"
	ContainerEphemeral ContainerType = "ephemeral"
)

// Gap codes recorded on a Snapshot. A gap is a measurement that is missing,
// not an absence of workloads.
const (
	GapWorkloadImagesAbsent  = "workload-images-absent"
	GapCoveragePartial       = "coverage-partial"
	GapCoverageLimited       = "coverage-limited"
	GapCoverageUnavailable   = "coverage-unavailable"
	GapRuntimeIdentityAbsent = "runtime-identity-unavailable"
	GapTimestampUnparseable  = "timestamp-unparseable"
)

// Gap states one visible collection gap.
type Gap struct {
	Code   string
	Detail string
}

// Node is the node context a row carries when the collector recorded it.
type Node struct {
	Name         string
	UID          string
	OS           string
	Architecture string
}

// ContainerImage is one container's requested and observed image identity.
// RuntimeImageID is the raw kubelet-reported value; Digest is always derived
// from it (never from a separate runtime-digest field, the requested reference
// or a tag) and is empty when the ID carries none.
type ContainerImage struct {
	Namespace      string
	Pod            string
	PodUID         string
	ContainerType  ContainerType
	Container      string
	Node           Node
	RequestedImage string
	RuntimeImageID string
	Digest         string
	Status         RowStatus
}

// Source describes the imported bytes. Digest is exact-blob integrity only.
type Source struct {
	Length int64
	// SHA256 is "sha256:<hex>" over the exact bytes AICR parsed.
	SHA256 string
}

// Snapshot is the NVKR-owned projection of an imported AICR snapshot. It holds
// no raw payload, environment, ConfigMap or Secret data.
type Snapshot struct {
	Assertion  string
	Source     Source
	APIVersion string
	Kind       string
	// CapturedAt is the reporter's own timestamp; nil when the file has none
	// or when it is present but not RFC 3339 (recorded as a
	// timestamp-unparseable gap).
	CapturedAt *time.Time
	Coverage   Coverage
	Containers []ContainerImage
	Gaps       []Gap
}

// LoadSnapshotFile imports a once-captured local AICR snapshot. It admits the
// path and size before any parsing, captures the bytes once, decodes exactly
// those bytes into AICR's measurement and header types, and mirrors the kind,
// apiVersion and usable-measurement checks of AICR's snapshotter loader. It
// does not call AICR's LoadSnapshot. It returns only the projection.
func LoadSnapshotFile(ctx context.Context, path string) (*Snapshot, error) {
	if ctx == nil {
		return nil, nvkrerrors.New(nvkrerrors.CodeUsage, "observation: context is required")
	}
	if err := ctx.Err(); err != nil {
		return nil, nvkrerrors.Wrap(nvkrerrors.CodeTimeout, err, "observation: snapshot import")
	}
	data, err := readBounded(ctx, path)
	if err != nil {
		return nil, err
	}
	loaded, err := parseCaptured(ctx, data)
	if err != nil {
		return nil, err
	}
	snap, err := project(loaded)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	snap.Source = Source{Length: int64(len(data)), SHA256: "sha256:" + hex.EncodeToString(sum[:])}
	return snap, nil
}

// readBounded admits a local regular, non-symlink file no larger than
// MaxSnapshotBytes and returns its bytes. URLs and ConfigMap URIs are refused.
func readBounded(ctx context.Context, path string) ([]byte, error) {
	switch {
	case path == "":
		return nil, nvkrerrors.New(nvkrerrors.CodeUsage, "observation: snapshot path is required")
	case strings.ContainsRune(path, 0):
		return nil, nvkrerrors.New(nvkrerrors.CodeUsage, "observation: snapshot path contains a NUL byte")
	case strings.Contains(path, "://"):
		return nil, nvkrerrors.New(nvkrerrors.CodeUsage,
			"observation: snapshot input must be a local file, not a URL or ConfigMap URI")
	}
	clean := filepath.Clean(path)
	linfo, err := os.Lstat(clean)
	if err != nil {
		return nil, nvkrerrors.Wrap(nvkrerrors.CodeUsage, err, "observation: snapshot file is not readable")
	}
	if !linfo.Mode().IsRegular() {
		return nil, nvkrerrors.New(nvkrerrors.CodeUsage,
			"observation: snapshot input must be a regular file (not a symlink, directory or device)")
	}
	if linfo.Size() > MaxSnapshotBytes {
		return nil, nvkrerrors.New(nvkrerrors.CodeUsage,
			"observation: snapshot file is %d bytes, over the %d byte limit", linfo.Size(), MaxSnapshotBytes)
	}
	// O_NONBLOCK keeps a FIFO swapped in after the Lstat from blocking the
	// open; O_NOFOLLOW refuses a symlink swapped in after it.
	f, err := os.OpenFile(clean, syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0) //nolint:gosec // G304: the path was admitted above and is the operator's own input.
	if err != nil {
		return nil, nvkrerrors.Wrap(nvkrerrors.CodeUsage, err, "observation: open snapshot file")
	}
	defer func() { _ = f.Close() }()
	finfo, err := f.Stat()
	if err != nil {
		return nil, nvkrerrors.Wrap(nvkrerrors.CodeUsage, err, "observation: stat snapshot file")
	}
	if !finfo.Mode().IsRegular() || !os.SameFile(linfo, finfo) {
		return nil, nvkrerrors.New(nvkrerrors.CodeUsage, "observation: snapshot file changed while being admitted")
	}
	data, err := io.ReadAll(io.LimitReader(f, MaxSnapshotBytes+1))
	if err != nil {
		return nil, nvkrerrors.Wrap(nvkrerrors.CodeUsage, err, "observation: read snapshot file")
	}
	if len(data) > MaxSnapshotBytes {
		return nil, nvkrerrors.New(nvkrerrors.CodeUsage,
			"observation: snapshot file is over the %d byte limit", MaxSnapshotBytes)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nvkrerrors.New(nvkrerrors.CodeUsage, "observation: snapshot file is empty")
	}
	if err := ctx.Err(); err != nil {
		return nil, nvkrerrors.Wrap(nvkrerrors.CodeTimeout, err, "observation: snapshot import")
	}
	return data, nil
}

// capturedSnapshot is the minimal decode target for AICR's snapshot document.
// It reuses AICR's header and measurement types, whose decoders enforce the
// scalar-only reading discipline, and deliberately has no field for the
// advisory fingerprint or any other top-level data.
type capturedSnapshot struct {
	header.Header `json:",inline" yaml:",inline"`
	Measurements  []*measurement.Measurement `json:"measurements" yaml:"measurements"`
}

// parseCaptured decodes the already-read bytes (the very bytes that were
// digested) and applies the same fail-closed document checks as AICR's
// snapshot loader: kind, apiVersion and at least one usable measurement.
func parseCaptured(ctx context.Context, data []byte) (*capturedSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, nvkrerrors.Wrap(nvkrerrors.CodeTimeout, err, "observation: snapshot import")
	}
	var snap capturedSnapshot
	var err error
	var dec interface{ Decode(any) error }
	if trimmed := bytes.TrimLeft(data, " \t\r\n"); len(trimmed) > 0 && trimmed[0] == '{' {
		dec = json.NewDecoder(bytes.NewReader(data))
	} else {
		dec = yaml.NewDecoder(bytes.NewReader(data))
	}
	if err = dec.Decode(&snap); err == nil {
		// A second Decode must hit EOF: stray tokens (for example a closing
		// bracket) or a second YAML document are trailing content.
		var extra any
		switch nextErr := dec.Decode(&extra); {
		case errors.Is(nextErr, io.EOF):
		case nextErr == nil:
			err = errors.New("trailing document content")
		default:
			err = fmt.Errorf("trailing content: %w", nextErr)
		}
	}
	if err != nil {
		return nil, nvkrerrors.Wrap(nvkrerrors.CodeUnsupported, err, "observation: snapshot is malformed")
	}
	if snap.Kind != "" && snap.Kind != header.KindSnapshot {
		return nil, nvkrerrors.New(nvkrerrors.CodeUnsupported,
			"observation: document kind %q is not a %q", snap.Kind, header.KindSnapshot)
	}
	if !header.IsSupportedAPIVersion(snap.APIVersion) {
		return nil, nvkrerrors.New(nvkrerrors.CodeUnsupported,
			"observation: snapshot apiVersion %q is not supported; expected %q", snap.APIVersion, header.GroupVersionV1)
	}
	usable := 0
	for _, m := range snap.Measurements {
		if m != nil && m.Type != "" {
			usable++
		}
	}
	if usable == 0 {
		return nil, nvkrerrors.New(nvkrerrors.CodeUnsupported, "observation: snapshot contains no usable measurements")
	}
	return &snap, nil
}

// project keeps only the allow-listed workload image facts.
func project(loaded *capturedSnapshot) (*Snapshot, error) {
	out := &Snapshot{
		Assertion:  Assertion,
		APIVersion: loaded.APIVersion,
		Kind:       string(loaded.Kind),
	}
	if ts, ok := loaded.Metadata["timestamp"]; ok {
		if t, err := time.Parse(time.RFC3339, ts); err == nil {
			t = t.UTC()
			out.CapturedAt = &t
		} else {
			out.Gaps = append(out.Gaps, Gap{Code: GapTimestampUnparseable, Detail: "metadata timestamp is not RFC 3339"})
		}
	}

	var found []measurement.Subtype
	for _, m := range loaded.Measurements {
		if m == nil || m.Type != measurement.TypeK8s {
			continue
		}
		for _, st := range m.Subtypes {
			if st.Name == measurement.SubtypeK8sWorkloadImages {
				found = append(found, st)
			}
		}
	}
	switch len(found) {
	case 0:
		out.Coverage = CoverageUnavailable
		out.Gaps = append(out.Gaps,
			Gap{Code: GapRuntimeIdentityAbsent, Detail: "per-container runtime image identity was not captured"},
			Gap{Code: GapWorkloadImagesAbsent, Detail: "snapshot has no workload-images measurement"},
		)
		slices.SortFunc(out.Gaps, func(a, b Gap) int { return strings.Compare(a.Code, b.Code) })
		return out, nil
	case 1:
	default:
		return nil, nvkrerrors.New(nvkrerrors.CodeUnsupported,
			"observation: snapshot carries %d workload-images measurements; expected at most one", len(found))
	}

	st := found[0]
	coverage, err := stringReading(st.Data, "coverage")
	if err != nil {
		return nil, err
	}
	switch Coverage(coverage) {
	case CoverageComplete:
	case CoveragePartial:
		out.Gaps = append(out.Gaps, Gap{Code: GapCoveragePartial, Detail: "collector reported partial pod coverage"})
	case CoverageLimited:
		out.Gaps = append(out.Gaps, Gap{Code: GapCoverageLimited, Detail: "collector row or byte limit truncated the rows"})
	case CoverageUnavailable:
		out.Gaps = append(out.Gaps, Gap{Code: GapCoverageUnavailable, Detail: "collector could not read workload images"})
	default:
		return nil, nvkrerrors.New(nvkrerrors.CodeUnsupported,
			"observation: unrecognized workload-images coverage %q", coverage)
	}
	out.Coverage = Coverage(coverage)

	if len(st.Items) > MaxContainers {
		return nil, nvkrerrors.New(nvkrerrors.CodeUnsupported,
			"observation: %d workload image rows exceed the %d row limit", len(st.Items), MaxContainers)
	}
	seen := make(map[[5]string]bool, len(st.Items))
	for i, item := range st.Items {
		row, err := projectRow(item)
		if err != nil {
			return nil, nvkrerrors.Wrap(nvkrerrors.CodeUnsupported, err, "observation: workload image row %d", i)
		}
		key := [5]string{row.Namespace, row.Pod, row.PodUID, string(row.ContainerType), row.Container}
		if seen[key] {
			return nil, nvkrerrors.New(nvkrerrors.CodeUnsupported,
				"observation: duplicate workload image row for %s/%s container %q", row.Namespace, row.Pod, row.Container)
		}
		seen[key] = true
		out.Containers = append(out.Containers, row)
	}
	slices.SortFunc(out.Containers, func(a, b ContainerImage) int {
		for _, c := range []int{
			strings.Compare(a.Namespace, b.Namespace),
			strings.Compare(a.Pod, b.Pod),
			strings.Compare(a.PodUID, b.PodUID),
			strings.Compare(string(a.ContainerType), string(b.ContainerType)),
			strings.Compare(a.Container, b.Container),
		} {
			if c != 0 {
				return c
			}
		}
		return 0
	})
	slices.SortFunc(out.Gaps, func(a, b Gap) int { return strings.Compare(a.Code, b.Code) })
	return out, nil
}

func projectRow(item measurement.ItemEntry) (ContainerImage, error) {
	ctx := item.Context
	row := ContainerImage{
		Namespace: ctx["namespace"],
		Pod:       ctx["pod"],
		PodUID:    ctx["pod-uid"],
		Container: ctx["container"],
		Node: Node{
			Name:         ctx["node"],
			UID:          ctx["node-uid"],
			OS:           ctx["node-os"],
			Architecture: ctx["node-architecture"],
		},
	}
	for _, v := range []string{
		row.Namespace, row.Pod, row.PodUID, row.Container,
		row.Node.Name, row.Node.UID, row.Node.OS, row.Node.Architecture,
	} {
		if len(v) > maxFieldBytes {
			return row, nvkrerrors.New(nvkrerrors.CodeUnsupported, "context value exceeds %d bytes", maxFieldBytes)
		}
	}
	if row.Namespace == "" || row.Pod == "" || row.Container == "" {
		return row, nvkrerrors.New(nvkrerrors.CodeUnsupported, "row lacks namespace, pod or container name")
	}
	switch ct := ContainerType(ctx["container-type"]); ct {
	case ContainerRegular, ContainerInit, ContainerEphemeral:
		row.ContainerType = ct
	default:
		return row, nvkrerrors.New(nvkrerrors.CodeUnsupported, "unrecognized container type %q", ctx["container-type"])
	}

	var err error
	if row.RequestedImage, err = stringReading(item.Data, "requested-image"); err != nil {
		return row, err
	}
	if row.RequestedImage == "" {
		return row, nvkrerrors.New(nvkrerrors.CodeUnsupported, "row lacks a requested image")
	}
	status, err := stringReading(item.Data, "status")
	if err != nil {
		return row, err
	}
	switch s := RowStatus(status); s {
	case RowObserved, RowStatusMissing, RowStatusAmbiguous, RowImageIDMissing:
		row.Status = s
	default:
		return row, nvkrerrors.New(nvkrerrors.CodeUnsupported, "unrecognized row status %q", status)
	}

	imageID, err := optionalString(item.Data, "runtime-image-id")
	if err != nil {
		return row, err
	}
	raw, err := optionalString(item.Data, "runtime-digest")
	if err != nil {
		return row, err
	}
	if row.Status != RowObserved {
		if imageID != "" || raw != "" {
			return row, nvkrerrors.New(nvkrerrors.CodeUnsupported, "status %q must not carry a runtime identity", status)
		}
		return row, nil
	}
	if imageID == "" {
		return row, nvkrerrors.New(nvkrerrors.CodeUnsupported, "observed row lacks a runtime image ID")
	}
	row.RuntimeImageID = imageID
	derived := observedImageDigest(imageID)
	if raw != "" {
		d, perr := digest.Parse(raw)
		if perr != nil {
			return row, nvkrerrors.Wrap(nvkrerrors.CodeUnsupported, perr, "runtime digest is not a valid OCI digest")
		}
		if derived == "" {
			return row, nvkrerrors.New(nvkrerrors.CodeUnsupported,
				"runtime digest is present but runtime image ID %q yields none", imageID)
		}
		if d.String() != derived {
			return row, nvkrerrors.New(nvkrerrors.CodeUnsupported,
				"runtime digest %s differs from the digest %s derived from runtime image ID", d.String(), derived)
		}
	}
	row.Digest = derived
	return row, nil
}

// observedImageDigest mirrors the unexported function of the same name in
// AICR's pkg/collector/k8s/workload_image.go: strip a known runtime scheme,
// then accept a bare digest or the digest after "@" in name@digest.
func observedImageDigest(raw string) string {
	value := raw
	if scheme, rest, ok := strings.Cut(raw, "://"); ok {
		switch scheme {
		case "containerd", "cri-o", "docker", "docker-pullable":
			value = rest
		default:
			return ""
		}
	}
	if parsed, err := digest.Parse(value); err == nil {
		return parsed.String()
	}
	parsed, err := reference.Parse(value)
	if err != nil {
		return ""
	}
	if digested, ok := parsed.(reference.Digested); ok {
		return digested.Digest().String()
	}
	return ""
}

func stringReading(data map[string]measurement.Reading, key string) (string, error) {
	r, ok := data[key]
	if !ok || r == nil {
		return "", nvkrerrors.New(nvkrerrors.CodeUnsupported, "observation: workload-images field %q is missing", key)
	}
	return readingString(r, key)
}

func optionalString(data map[string]measurement.Reading, key string) (string, error) {
	r, ok := data[key]
	if !ok || r == nil {
		return "", nil
	}
	return readingString(r, key)
}

func readingString(r measurement.Reading, key string) (string, error) {
	s, ok := r.Any().(string)
	if !ok {
		return "", nvkrerrors.New(nvkrerrors.CodeUnsupported, "observation: workload-images field %q is not a string", key)
	}
	if len(s) > maxFieldBytes {
		return "", nvkrerrors.New(nvkrerrors.CodeUnsupported,
			"observation: workload-images field %q exceeds %d bytes", key, maxFieldBytes)
	}
	return s, nil
}
