// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	nvkrerrors "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const (
	digestA = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	digestB = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

const fixtureHeader = `apiVersion: aicr.run/v1
kind: Snapshot
metadata:
  timestamp: "2026-12-01T10:00:00Z"
measurements:
  - type: K8s
    subtypes:
      - subtype: server
        data:
          version: v1.33.0
`

// imagesSubtype wraps rows under a workload-images subtype with the coverage.
func imagesSubtype(coverage, rows string) string {
	return fixtureHeader + `      - subtype: workload-images
        data:
          coverage: ` + coverage + `
        items:
` + rows
}

const rowObserved = `          - context:
              namespace: kube-system
              pod: b-pod
              pod-uid: uid-b
              container-type: regular
              container: main
              node: node-1
              node-uid: nuid-1
              node-os: linux
              node-architecture: arm64
            data:
              requested-image: registry.example/team/app:v1
              runtime-image-id: docker-pullable://registry.example/team/app@` + digestA + `
              runtime-digest: ` + digestA + `
              status: observed
`

const rowObservedNoDigest = `          - context:
              namespace: apps
              pod: a-pod
              pod-uid: uid-a
              container-type: init
              container: setup
              node: node-1
            data:
              requested-image: registry.example/team/init:latest
              runtime-image-id: sha256-unparseable-vendor-id
              status: observed
`

const rowMissing = `          - context:
              namespace: apps
              pod: a-pod
              pod-uid: uid-a
              container-type: regular
              container: sidecar
            data:
              requested-image: registry.example/team/side@` + digestB + `
              status: status-missing
`

const rowAmbiguous = `          - context:
              namespace: apps
              pod: a-pod
              pod-uid: uid-a
              container-type: ephemeral
              container: debug
              node: node-1
            data:
              requested-image: busybox
              status: status-ambiguous
`

func write(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func wantCode(t *testing.T, err error, code nvkrerrors.Code) {
	t.Helper()
	var coded *nvkrerrors.Error
	if !errors.As(err, &coded) || coded.Code != code {
		t.Fatalf("error = %v, want code %s", err, code)
	}
}

func TestLoadSnapshotFileCurrentFormat(t *testing.T) {
	body := imagesSubtype("complete", rowObserved+rowMissing+rowObservedNoDigest+rowAmbiguous)
	snap, err := LoadSnapshotFile(context.Background(), write(t, "snap.yaml", body))
	if err != nil {
		t.Fatal(err)
	}
	wantGaps := []Gap{{Code: GapRuntimeDigestAbsent, Detail: runtimeDigestAbsentDetail}, {Code: GapRuntimeIdentityAbsent, Detail: runtimeIdentityAbsentDetail}}
	if snap.Assertion != Assertion || snap.Coverage != CoverageComplete || !slices.Equal(snap.Gaps, wantGaps) {
		t.Fatalf("header = %+v", snap)
	}
	if snap.Source.Length != int64(len(body)) || !strings.HasPrefix(snap.Source.SHA256, "sha256:") {
		t.Fatalf("source = %+v", snap.Source)
	}
	if snap.CapturedAt == nil || snap.CapturedAt.Year() != 2026 {
		t.Fatalf("capturedAt = %v", snap.CapturedAt)
	}
	type key struct {
		pod, container string
		ct             ContainerType
		status         RowStatus
		id, digest     string
	}
	var got []key
	for _, c := range snap.Containers {
		got = append(got, key{c.Pod, c.Container, c.ContainerType, c.Status, c.RuntimeImageID, c.Digest})
	}
	// Sort order: namespace, pod, pod UID, container type, container.
	want := []key{
		{"a-pod", "debug", ContainerEphemeral, RowStatusAmbiguous, "", ""},
		{"a-pod", "setup", ContainerInit, RowObserved, "sha256-unparseable-vendor-id", ""},
		{"a-pod", "sidecar", ContainerRegular, RowStatusMissing, "", ""},
		{"b-pod", "main", ContainerRegular, RowObserved, "docker-pullable://registry.example/team/app@" + digestA, digestA},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d rows: %+v", len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("row %d = %+v, want %+v", i, got[i], want[i])
		}
	}
	last := snap.Containers[3]
	if last.Node != (Node{Name: "node-1", UID: "nuid-1", OS: "linux", Architecture: "arm64"}) ||
		last.RequestedImage != "registry.example/team/app:v1" || last.Namespace != "kube-system" || last.PodUID != "uid-b" {
		t.Errorf("last row = %+v", last)
	}
	// A requested digest must never become the runtime digest.
	if side := snap.Containers[2]; side.Digest != "" || side.RuntimeImageID != "" {
		t.Errorf("missing-status row leaked identity: %+v", side)
	}
}

// TestLoadSnapshotFileAICRCollectorOutput loads a snapshot written by AICR's
// own collector (see testdata/README.md for the commit and how it was made).
func TestLoadSnapshotFileAICRCollectorOutput(t *testing.T) {
	const (
		manifest = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
		config   = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	)
	snap, err := LoadSnapshotFile(context.Background(), filepath.Join("testdata", "aicr-collector-snapshot.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	wantGaps := []Gap{{Code: GapRuntimeDigestAbsent, Detail: runtimeDigestAbsentDetail}, {Code: GapRuntimeIdentityAbsent, Detail: runtimeIdentityAbsentDetail}}
	if snap.Coverage != CoverageComplete || !slices.Equal(snap.Gaps, wantGaps) || snap.APIVersion != "aicr.run/v1" || snap.Kind != "Snapshot" {
		t.Fatalf("snapshot = %+v", snap)
	}
	if snap.CapturedAt == nil || !snap.CapturedAt.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("capturedAt = %v", snap.CapturedAt)
	}
	type key struct {
		pod, container string
		ct             ContainerType
		status         RowStatus
		id, digest     string
	}
	var got []key
	for _, c := range snap.Containers {
		if c.Namespace != "apps" || c.Node != (Node{Name: "node-1", UID: "node-uid-1", OS: "linux", Architecture: "amd64"}) {
			t.Errorf("row context = %+v", c)
		}
		got = append(got, key{c.Pod, c.Container, c.ContainerType, c.Status, c.RuntimeImageID, c.Digest})
	}
	want := []key{
		{"pending-0", "app", ContainerRegular, RowStatusMissing, "", ""},
		{"web-0", "debug", ContainerEphemeral, RowObserved, "docker://" + config, ""},
		{"web-0", "setup", ContainerInit, RowObserved, "docker-pullable://registry.example/team/setup@" + manifest, manifest},
		{"web-0", "app", ContainerRegular, RowObserved, "registry.example/team/app@" + manifest, manifest},
		{"web-0", "local", ContainerRegular, RowObserved, config, ""},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rows = %+v\nwant   %+v", got, want)
	}
	if snap.Source.Length == 0 || !strings.HasPrefix(snap.Source.SHA256, "sha256:") {
		t.Errorf("source = %+v", snap.Source)
	}
}

func TestLoadSnapshotFileProjectionVersion(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"with workload images", imagesSubtype("complete", rowObserved)},
		{"without workload images", fixtureHeader},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap, err := LoadSnapshotFile(context.Background(), write(t, "s.yaml", tt.body))
			if err != nil {
				t.Fatal(err)
			}
			if snap.Projection != ProjectionVersion || ProjectionVersion != "workload-images/v1" {
				t.Fatalf("projection = %q", snap.Projection)
			}
		})
	}
}

func TestLoadSnapshotFileDeterministic(t *testing.T) {
	forward := strings.Replace(imagesSubtype("partial", rowObserved+rowMissing+rowAmbiguous), "2026-12-01T10:00:00Z", "bad", 1)
	reverse := strings.Replace(imagesSubtype("partial", rowAmbiguous+rowMissing+rowObserved), "2026-12-01T10:00:00Z", "bad", 1)
	a, err := LoadSnapshotFile(context.Background(), write(t, "a.yaml", forward))
	if err != nil {
		t.Fatal(err)
	}
	b, err := LoadSnapshotFile(context.Background(), write(t, "b.yaml", reverse))
	if err != nil {
		t.Fatal(err)
	}
	for i := range a.Containers {
		if a.Containers[i] != b.Containers[i] {
			t.Fatalf("row %d differs by input order: %+v vs %+v", i, a.Containers[i], b.Containers[i])
		}
	}
	wantGaps := []Gap{
		{Code: GapCoveragePartial, Detail: "collector reported partial pod coverage"},
		{Code: GapRuntimeIdentityAbsent, Detail: "container runtime identity was not observed"},
		{Code: GapTimestampUnparseable, Detail: "metadata timestamp is not RFC 3339"},
	}
	if !slices.Equal(a.Gaps, wantGaps) || !slices.Equal(b.Gaps, wantGaps) {
		t.Fatalf("gaps = %+v / %+v, want %+v", a.Gaps, b.Gaps, wantGaps)
	}
}

func TestLoadSnapshotFileJSON(t *testing.T) {
	body := `{"apiVersion":"aicr.run/v1","kind":"Snapshot","measurements":[{"type":"K8s","subtypes":[` +
		`{"subtype":"workload-images","data":{"coverage":"partial"},"items":[{"context":{"namespace":"n","pod":"p",` +
		`"container-type":"regular","container":"c"},"data":{"requested-image":"x","status":"image-id-missing"}}]}]}]}`
	snap, err := LoadSnapshotFile(context.Background(), write(t, "snap", body))
	if err != nil {
		t.Fatal(err)
	}
	if snap.CapturedAt != nil {
		t.Errorf("capturedAt invented: %v", snap.CapturedAt)
	}
	if len(snap.Containers) != 1 || snap.Containers[0].Status != RowImageIDMissing {
		t.Fatalf("containers = %+v", snap.Containers)
	}
}

func TestLoadSnapshotFileCoverageGaps(t *testing.T) {
	tests := []struct {
		coverage string
		gap      string
	}{
		{"partial", GapCoveragePartial},
		{"limited", GapCoverageLimited},
		{"unavailable", GapCoverageUnavailable},
	}
	for _, tt := range tests {
		t.Run(tt.coverage, func(t *testing.T) {
			snap, err := LoadSnapshotFile(context.Background(), write(t, "s.yaml", imagesSubtype(tt.coverage, rowObserved)))
			if err != nil {
				t.Fatal(err)
			}
			if snap.Coverage != Coverage(tt.coverage) || len(snap.Gaps) != 1 || snap.Gaps[0].Code != tt.gap {
				t.Fatalf("coverage=%s gaps=%+v", snap.Coverage, snap.Gaps)
			}
		})
	}
}

func TestLoadSnapshotFileOlderFormat(t *testing.T) {
	body := fixtureHeader + `      - subtype: image
        data:
          gpu-operator: v25.3.0
`
	snap, err := LoadSnapshotFile(context.Background(), write(t, "old.yaml", body))
	if err != nil {
		t.Fatal(err)
	}
	if snap.Coverage != CoverageUnavailable || len(snap.Containers) != 0 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if len(snap.Gaps) != 2 || snap.Gaps[0].Code != GapRuntimeIdentityAbsent || snap.Gaps[1].Code != GapWorkloadImagesAbsent {
		t.Fatalf("gaps = %+v", snap.Gaps)
	}
}

func TestLoadSnapshotFileDigestOnlyFromRegistryImageID(t *testing.T) {
	row := func(imageID, extra string) string {
		return imagesSubtype("complete", `          - context:
              namespace: n
              pod: p
              container-type: regular
              container: c
            data:
              requested-image: x
              runtime-image-id: `+imageID+"\n"+extra+`              status: observed
`)
	}
	tests := []struct {
		name string
		body string
		want string
	}{
		{"pullable without runtime digest", row("docker-pullable://registry.example/team/app@"+digestA, ""), digestA},
		{"bare digest without runtime digest", row(digestB, ""), ""},
		{"docker bare digest without runtime digest", row("docker://"+digestB, ""), ""},
		{"bare digest with matching runtime digest", row(digestB, "              runtime-digest: "+digestB+"\n"), ""},
		{"no digest and no runtime digest", row("sha256-unparseable-vendor-id", ""), ""},
		{"matching runtime digest", row("docker-pullable://registry.example/team/app@"+digestA, "              runtime-digest: "+digestA+"\n"), digestA},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			snap, err := LoadSnapshotFile(context.Background(), write(t, "snap.yaml", tc.body))
			if err != nil {
				t.Fatal(err)
			}
			if len(snap.Containers) != 1 || snap.Containers[0].Digest != tc.want {
				t.Fatalf("containers = %+v, want digest %q", snap.Containers, tc.want)
			}
		})
	}
}

func TestLoadSnapshotFileRejectsContent(t *testing.T) {
	badRow := func(data string) string {
		return imagesSubtype("complete", `          - context:
              namespace: n
              pod: p
              container-type: regular
              container: c
            data:
`+data)
	}
	tests := []struct {
		name string
		body string
		code nvkrerrors.Code
	}{
		{"not yaml mapping", "{{{not a snapshot", nvkrerrors.CodeUnsupported},
		{"wrong kind", "apiVersion: aicr.run/v1\nkind: AICRConfig\nmeasurements: []\n", nvkrerrors.CodeUnsupported},
		{"unsupported apiVersion", strings.Replace(fixtureHeader, "aicr.run/v1", "aicr.run/v0", 1), nvkrerrors.CodeUnsupported},
		{"unknown coverage", imagesSubtype("everything", rowObserved), nvkrerrors.CodeUnsupported},
		{"unknown status", badRow("              requested-image: x\n              status: great\n"), nvkrerrors.CodeUnsupported},
		{"observed without image id", badRow("              requested-image: x\n              status: observed\n"), nvkrerrors.CodeUnsupported},
		{"missing status with image id", badRow("              requested-image: x\n              runtime-image-id: y\n              status: status-missing\n"), nvkrerrors.CodeUnsupported},
		{"invalid runtime digest", badRow("              requested-image: x\n              runtime-image-id: y\n              runtime-digest: nope\n              status: observed\n"), nvkrerrors.CodeUnsupported},
		{"digest differs from image id", badRow("              requested-image: x\n              runtime-image-id: docker-pullable://r.example/a@" + digestA + "\n              runtime-digest: " + digestB + "\n              status: observed\n"), nvkrerrors.CodeUnsupported},
		{"digest with unyielding image id", badRow("              requested-image: x\n              runtime-image-id: sha256-unparseable-vendor-id\n              runtime-digest: " + digestA + "\n              status: observed\n"), nvkrerrors.CodeUnsupported},
		{"digest with unknown scheme", badRow("              requested-image: x\n              runtime-image-id: oci://r.example/a@" + digestA + "\n              runtime-digest: " + digestA + "\n              status: observed\n"), nvkrerrors.CodeUnsupported},
		{"field over cap", badRow("              requested-image: " + strings.Repeat("a", maxFieldBytes+1) + "\n              status: status-missing\n"), nvkrerrors.CodeUnsupported},
		{"missing requested image", badRow("              status: status-missing\n"), nvkrerrors.CodeUnsupported},
		{"bad container type", strings.Replace(imagesSubtype("complete", rowObserved), "container-type: regular", "container-type: sidecar", 1), nvkrerrors.CodeUnsupported},
		{"nested requested image", badRow("              requested-image:\n                nested: map\n              status: status-missing\n"), nvkrerrors.CodeUnsupported},
		{"numeric requested image", badRow("              requested-image: 5\n              status: status-missing\n"), nvkrerrors.CodeUnsupported},
		{"list status", badRow("              requested-image: x\n              status: [observed]\n"), nvkrerrors.CodeUnsupported},
		{"nested coverage", strings.Replace(imagesSubtype("complete", rowObserved), "coverage: complete", "coverage: {a: b}", 1), nvkrerrors.CodeUnsupported},
		{"nested context value", strings.Replace(imagesSubtype("complete", rowObserved), "namespace: kube-system", "namespace: {a: b}", 1), nvkrerrors.CodeUnsupported},
		{"duplicate row", imagesSubtype("complete", rowObserved+rowObserved), nvkrerrors.CodeUnsupported},
		{"two workload-images", imagesSubtype("complete", rowObserved) + strings.TrimPrefix(imagesSubtype("complete", rowMissing), fixtureHeader), nvkrerrors.CodeUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap, err := LoadSnapshotFile(context.Background(), write(t, "s.yaml", tt.body))
			if snap != nil {
				t.Errorf("partial result returned: %+v", snap)
			}
			wantCode(t, err, tt.code)
		})
	}
}

func TestLoadSnapshotFileErrorsDoNotExposeContent(t *testing.T) {
	const marker = "token123SECRET"
	markedRow := strings.ReplaceAll(rowObserved, "kube-system", marker)
	tests := []struct {
		name, body, secret string
	}{
		{"kind", strings.Replace(fixtureHeader, "kind: Snapshot", "kind: "+marker, 1), marker},
		{"apiVersion", strings.Replace(fixtureHeader, "aicr.run/v1", marker, 1), marker},
		{"coverage", imagesSubtype(marker, rowObserved), marker},
		{"container type", imagesSubtype("complete", strings.Replace(rowObserved, "container-type: regular", "container-type: "+marker, 1)), marker},
		{"status", imagesSubtype("complete", strings.Replace(rowObserved, "status: observed", "status: "+marker, 1)), marker},
		{"duplicate namespace", imagesSubtype("complete", markedRow+markedRow), marker},
		{"duplicate pod", imagesSubtype("complete", strings.Repeat(strings.Replace(rowObserved, "pod: b-pod", "pod: "+marker, 1), 2)), marker},
		{"duplicate container", imagesSubtype("complete", strings.Repeat(strings.Replace(rowObserved, "container: main", "container: "+marker, 1), 2)), marker},
		{"malformed document", "kind: [" + marker, marker},
		{"malformed subtype", strings.Replace(imagesSubtype("complete", rowObserved), "coverage: complete", "coverage: ["+marker+"]", 1), marker},
		{"invalid digest", imagesSubtype("complete", strings.Replace(rowObserved, "runtime-digest: "+digestA, "runtime-digest: "+marker, 1)), marker},
		{"image ID without digest", imagesSubtype("complete", strings.Replace(rowObserved, "docker-pullable://registry.example/team/app@"+digestA, marker, 1)), marker},
		{"mismatched digest", imagesSubtype("complete", strings.Replace(rowObserved, "runtime-digest: "+digestA, "runtime-digest: "+digestB, 1)), digestB},
		{"mismatched image digest", imagesSubtype("complete", strings.Replace(rowObserved, "runtime-digest: "+digestA, "runtime-digest: "+digestB, 1)), digestA},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := LoadSnapshotFile(context.Background(), write(t, "snapshot.yaml", tt.body))
			wantCode(t, err, nvkrerrors.CodeUnsupported)
			if strings.Contains(err.Error(), tt.secret) {
				t.Errorf("error exposed snapshot content: %s", err)
			}
		})
	}
}

func TestLoadSnapshotFileRejectsNonStringJSON(t *testing.T) {
	doc := func(requested string) string {
		return `{"apiVersion":"aicr.run/v1","kind":"Snapshot","measurements":[{"type":"K8s","subtypes":[` +
			`{"subtype":"workload-images","data":{"coverage":"complete"},"items":[{"context":{"namespace":"n","pod":"p",` +
			`"container-type":"regular","container":"c"},"data":{"requested-image":` + requested + `,"status":"status-missing"}}]}]}]}`
	}
	tests := []struct {
		name string
		body string
		ok   bool
	}{
		{"string", doc(`"x"`), true},
		{"nested map", doc(`{"nested":"map"}`), false},
		{"number", doc(`5`), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap, err := LoadSnapshotFile(context.Background(), write(t, "s.json", tt.body))
			if tt.ok {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if snap != nil {
				t.Errorf("partial result returned: %+v", snap)
			}
			wantCode(t, err, nvkrerrors.CodeUnsupported)
		})
	}
}

func TestUnrelatedSubtypesStayOpaque(t *testing.T) {
	body := imagesSubtype("complete", rowObserved) + `      - subtype: policy
        data:
          nested:
            any: [1, 2, {x: y}]
          coverage: 7
        items:
          - context: {namespace: {a: b}}
            data: {requested-image: 5}
  - type: GPU
    subtypes:
      - subtype: workload-images
        data:
          coverage: [not, a, string]
`
	snap, err := LoadSnapshotFile(context.Background(), write(t, "s.yaml", body))
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Containers) != 1 {
		t.Fatalf("containers = %+v", snap.Containers)
	}
}

func TestLoadSnapshotFileAdmission(t *testing.T) {
	dir := t.TempDir()
	valid := write(t, "valid.yaml", imagesSubtype("complete", rowObserved))
	oversize := write(t, "big.yaml", strings.Repeat("a", MaxSnapshotBytes+1))
	atLimit := write(t, "limit.yaml", "# "+strings.Repeat("a", MaxSnapshotBytes-2))
	link := filepath.Join(dir, "link.yaml")
	if err := os.Symlink(valid, link); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(dir, "fifo.yaml")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	empty := write(t, "empty.yaml", " \n")

	tests := []struct {
		name string
		path string
		code nvkrerrors.Code
	}{
		{"empty path", "", nvkrerrors.CodeUsage},
		{"nul path", "a\x00b", nvkrerrors.CodeUsage},
		{"https url", "https://example.invalid/snap.yaml", nvkrerrors.CodeUsage},
		{"configmap uri", "cm://ns/name", nvkrerrors.CodeUsage},
		{"missing", filepath.Join(dir, "nope.yaml"), nvkrerrors.CodeUsage},
		{"directory", dir, nvkrerrors.CodeUsage},
		{"symlink", link, nvkrerrors.CodeUsage},
		{"fifo", fifo, nvkrerrors.CodeUsage},
		{"oversize", oversize, nvkrerrors.CodeUsage},
		{"empty file", empty, nvkrerrors.CodeUsage},
		{"at limit but not a snapshot", atLimit, nvkrerrors.CodeUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap, err := LoadSnapshotFile(context.Background(), tt.path)
			if snap != nil {
				t.Errorf("result returned: %+v", snap)
			}
			wantCode(t, err, tt.code)
		})
	}
}

func TestLoadSnapshotFileContext(t *testing.T) {
	path := write(t, "s.yaml", imagesSubtype("complete", rowObserved))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := LoadSnapshotFile(ctx, path)
	wantCode(t, err, nvkrerrors.CodeTimeout)

	//nolint:staticcheck // SA1012: the nil context is the case under test.
	_, err = LoadSnapshotFile(nil, path)
	wantCode(t, err, nvkrerrors.CodeUsage)
}

func TestProjectionRetainsNothingElse(t *testing.T) {
	body := imagesSubtype("complete", rowObserved) + `      - subtype: policy
        data:
          cluster-policy-env: SECRET_TOKEN_VALUE_123
`
	snap, err := LoadSnapshotFile(context.Background(), write(t, "s.yaml", body))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(spew(snap), "SECRET_TOKEN_VALUE_123") {
		t.Fatal("projection retained non-allowlisted snapshot data")
	}
}

func spew(s *Snapshot) string {
	var b strings.Builder
	b.WriteString(s.Assertion + s.APIVersion + s.Kind + string(s.Coverage) + s.Source.SHA256)
	for _, c := range s.Containers {
		b.WriteString(c.Namespace + c.Pod + c.PodUID + c.Container + c.RequestedImage + c.RuntimeImageID + c.Digest +
			c.Node.Name + c.Node.UID + c.Node.OS + c.Node.Architecture)
	}
	for _, g := range s.Gaps {
		b.WriteString(g.Code + g.Detail)
	}
	return b.String()
}

func TestObservedImageDigest(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"bare digest", digestA, digestA},
		{"containerd", "containerd://" + digestA, digestA},
		{"cri-o name@digest", "cri-o://r.example/a@" + digestA, digestA},
		{"docker-pullable", "docker-pullable://r.example/a@" + digestA, digestA},
		{"docker", "docker://" + digestA, digestA},
		{"plain name@digest", "r.example/a@" + digestA, digestA},
		{"unknown scheme", "oci://" + digestA, ""},
		{"tag only", "r.example/a:v1", ""},
		{"vendor id", "sha256-unparseable-vendor-id", ""},
		{"empty", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := observedImageDigest(tt.in); got != tt.want {
				t.Errorf("observedImageDigest(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestLoadSnapshotFileFIFODoesNotHang(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "fifo.yaml")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := LoadSnapshotFile(context.Background(), fifo)
		done <- err
	}()
	select {
	case err := <-done:
		wantCode(t, err, nvkrerrors.CodeUsage)
	case <-time.After(5 * time.Second):
		t.Fatal("LoadSnapshotFile blocked on a FIFO")
	}
}

func TestLoadSnapshotFileTimestamp(t *testing.T) {
	tests := []struct {
		name    string
		ts      string
		wantNil bool
		gap     bool
	}{
		{"valid", "2026-12-01T10:00:00Z", false, false},
		{"unparseable", "yesterday", true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := strings.Replace(imagesSubtype("complete", rowObserved), "2026-12-01T10:00:00Z", tt.ts, 1)
			snap, err := LoadSnapshotFile(context.Background(), write(t, "s.yaml", body))
			if err != nil {
				t.Fatal(err)
			}
			if (snap.CapturedAt == nil) != tt.wantNil {
				t.Errorf("CapturedAt = %v", snap.CapturedAt)
			}
			has := false
			for _, g := range snap.Gaps {
				has = has || g.Code == GapTimestampUnparseable
			}
			if has != tt.gap {
				t.Errorf("gaps = %+v, want timestamp gap %v", snap.Gaps, tt.gap)
			}
		})
	}
	// Absent workload-images keeps gaps sorted with the timestamp gap.
	body := strings.Replace(fixtureHeader, "2026-12-01T10:00:00Z", "bad", 1)
	snap, err := LoadSnapshotFile(context.Background(), write(t, "s.yaml", body))
	if err != nil {
		t.Fatal(err)
	}
	var codes []string
	for _, g := range snap.Gaps {
		codes = append(codes, g.Code)
	}
	want := []string{GapRuntimeIdentityAbsent, GapTimestampUnparseable, GapWorkloadImagesAbsent}
	if !slices.Equal(codes, want) {
		t.Errorf("gap codes = %v, want %v", codes, want)
	}
}

func TestLoadSnapshotFileRejectsTrailingContent(t *testing.T) {
	jsonDoc := `{"apiVersion":"aicr.run/v1","kind":"Snapshot","measurements":[{"type":"K8s","subtypes":[` +
		`{"subtype":"workload-images","data":{"coverage":"partial"},"items":[{"context":{"namespace":"n","pod":"p",` +
		`"container-type":"regular","container":"c"},"data":{"requested-image":"x","status":"image-id-missing"}}]}]}]}`
	yamlDoc := imagesSubtype("complete", rowObserved)
	tests := []struct {
		name string
		body string
	}{
		{"json stray closing bracket", jsonDoc + "]"},
		{"json stray closing brace", jsonDoc + "}"},
		{"json second document", jsonDoc + "\n" + jsonDoc},
		{"yaml second document", yamlDoc + "---\nsecond: doc\n"},
		{"yaml second snapshot document", yamlDoc + "---\n" + yamlDoc},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			snap, err := LoadSnapshotFile(context.Background(), write(t, "s", tt.body))
			if snap != nil {
				t.Errorf("partial result returned: %+v", snap)
			}
			wantCode(t, err, nvkrerrors.CodeUnsupported)
		})
	}
	// Trailing whitespace and a lone document separator-free file stay valid.
	for _, body := range []string{jsonDoc + "\n\n", yamlDoc + "\n"} {
		if _, err := LoadSnapshotFile(context.Background(), write(t, "ok", body)); err != nil {
			t.Errorf("valid document rejected: %v", err)
		}
	}
}
