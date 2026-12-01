// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

type guestReportRuntime struct {
	packerContainerRuntime
	data []byte
	args []string
}

func (r *guestReportRuntime) Run(_ context.Context, _ io.Reader, out, _ io.Writer, args ...string) error {
	r.args = slices.Clone(args)
	_, err := out.Write(r.data)
	return err
}

func TestPackerGuestReportTransport(t *testing.T) {
	const report = `{"bomFormat":"CycloneDX","specVersion":"1.5","components":[]}`
	for _, tc := range []struct {
		name, member string
		kind         byte
		extra, empty bool
		size         int64
		want         e.Code
	}{
		{name: "exact report", member: "guest.cdx.json", kind: tar.TypeReg},
		{name: "wrong report", member: "other.json", kind: tar.TypeReg, want: e.CodeVerifyFailed},
		{name: "directory traversal", member: "../guest.cdx.json", kind: tar.TypeReg, want: e.CodeVerifyFailed},
		{name: "symlink", member: "guest.cdx.json", kind: tar.TypeSymlink, want: e.CodeVerifyFailed},
		{name: "extra member", member: "guest.cdx.json", kind: tar.TypeReg, extra: true, want: e.CodeVerifyFailed},
		{name: "empty", member: "guest.cdx.json", kind: tar.TypeReg, empty: true, want: e.CodeVerifyFailed},
		{name: "oversize", member: "guest.cdx.json", kind: tar.TypeReg, size: maxGuestSBOMBytes + 1, want: e.CodeVerifyFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var archive bytes.Buffer
			tw := tar.NewWriter(&archive)
			size := int64(len(report))
			if tc.empty || tc.kind != tar.TypeReg {
				size = 0
			}
			if tc.size != 0 {
				size = tc.size
			}
			if err := tw.WriteHeader(&tar.Header{Name: tc.member, Typeflag: tc.kind, Size: size, Mode: 0600, Linkname: "target"}); err != nil {
				t.Fatal(err)
			}
			if tc.kind == tar.TypeReg && size == int64(len(report)) {
				if _, err := tw.Write([]byte(report)); err != nil {
					t.Fatal(err)
				}
			}
			if tc.extra {
				if err := tw.WriteHeader(&tar.Header{Name: "extra", Typeflag: tar.TypeReg, Size: 0, Mode: 0600}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.size == 0 {
				if err := tw.Close(); err != nil {
					t.Fatal(err)
				}
			}
			runtime := &guestReportRuntime{data: archive.Bytes()}
			held, err := collectPackerGuestSBOM(t.Context(), runtime, "original-attempt", "/nvkr/output/fde/guest.cdx.json", t.TempDir())
			if tc.want != "" {
				if packerErrorCode(err) != tc.want {
					t.Fatalf("got %v, want %s", err, tc.want)
				}
				if held != nil {
					t.Fatal("invalid report retained")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			raw, err := held.ReadAllContext(t.Context(), maxGuestSBOMBytes)
			if err != nil || string(raw) != report {
				t.Fatalf("report changed: %s, %v", raw, err)
			}
			if !slices.Equal(runtime.args, []string{"cp", "original-attempt:/nvkr/output/fde/guest.cdx.json", "-"}) {
				t.Fatalf("wrong attempt: %q", runtime.args)
			}
		})
	}
}

func TestPackerGuestReportOwnerRevocation(t *testing.T) {
	disk, err := os.CreateTemp(t.TempDir(), "disk-")
	if err != nil {
		t.Fatal(err)
	}
	report, err := heldfile.FromReaderContext(t.Context(), strings.NewReader("guest report"), heldfile.Options{Label: "guest-test-report", MaxBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	artifact := &PackerArtifact{file: disk, guestSBOM: report, guestScanner: "sha256:" + strings.Repeat("a", 64)}
	raw, scanner, err := artifact.GuestSBOMContext(t.Context())
	if err != nil || string(raw) != "guest report" || scanner != artifact.guestScanner {
		t.Fatalf("held report: %s %s %v", raw, scanner, err)
	}
	if err := artifact.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := artifact.GuestSBOMContext(t.Context()); packerErrorCode(err) != e.CodeGateUnmet {
		t.Fatalf("closed report survived: %v", err)
	}
}
