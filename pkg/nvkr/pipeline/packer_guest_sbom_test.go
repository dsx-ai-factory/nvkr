// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testutil"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

type guestReportRuntime struct {
	packerContainerRuntime
	data  []byte
	args  []string
	err   error
	write func(io.Writer) error
}

func (r *guestReportRuntime) Run(_ context.Context, _ io.Reader, out, _ io.Writer, args ...string) error {
	r.args = slices.Clone(args)
	if r.write != nil {
		return r.write(out)
	}
	_, err := out.Write(r.data)
	return errors.Join(err, r.err)
}

func TestPackerGuestReportTransport(t *testing.T) {
	const report = `{"bomFormat":"CycloneDX","specVersion":"1.5","components":[]}`
	for _, tc := range []struct {
		name, member string
		kind         byte
		extra, empty bool
		size         int64
		want         e.Code
		diagnostic   string
		copyFailure  bool
		trailer      []byte
	}{
		{name: "exact report", member: "guest.cdx.json", kind: tar.TypeReg},
		{name: "zero padding", member: "guest.cdx.json", kind: tar.TypeReg, trailer: make([]byte, 8192)},
		{name: "hidden trailer", member: "guest.cdx.json", kind: tar.TypeReg, trailer: []byte("hidden"), want: e.CodeVerifyFailed, diagnostic: "nonzero bytes after tar end"},
		{name: "hidden trailer after padding", member: "guest.cdx.json", kind: tar.TypeReg, trailer: append(make([]byte, 8192), 'x'), want: e.CodeVerifyFailed, diagnostic: "nonzero bytes after tar end"},
		{name: "wrong report", member: "other.json", kind: tar.TypeReg, want: e.CodeVerifyFailed, diagnostic: "entry name differs"},
		{name: "directory traversal", member: "../guest.cdx.json", kind: tar.TypeReg, want: e.CodeVerifyFailed, diagnostic: "entry name differs"},
		{name: "symlink", member: "guest.cdx.json", kind: tar.TypeSymlink, want: e.CodeVerifyFailed, diagnostic: "entry type"},
		{name: "extra member", member: "guest.cdx.json", kind: tar.TypeReg, extra: true, want: e.CodeVerifyFailed, diagnostic: "report count exceeds one"},
		{name: "empty", member: "guest.cdx.json", kind: tar.TypeReg, empty: true, want: e.CodeVerifyFailed, diagnostic: "report is empty"},
		{name: "oversize", member: "guest.cdx.json", kind: tar.TypeReg, size: maxGuestSBOMBytes + 1, want: e.CodeVerifyFailed, diagnostic: "report exceeds byte cap"},
		{name: "truncated report", member: "guest.cdx.json", kind: tar.TypeReg, size: 100, want: e.CodeVerifyFailed, diagnostic: "tar report read failed"},
		{name: "bounded header", member: strings.Repeat("x\n", 1024), kind: tar.TypeReg, want: e.CodeVerifyFailed, diagnostic: "nameTruncated=true"},
		{name: "copy failure", member: "guest.cdx.json", kind: tar.TypeReg, copyFailure: true, want: e.CodeVerifyFailed, diagnostic: "copy failed"},
		{name: "oversize copy failure", member: "guest.cdx.json", kind: tar.TypeReg, size: maxGuestSBOMBytes + 1, copyFailure: true, want: e.CodeVerifyFailed, diagnostic: "report exceeds byte cap"},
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
			runtime := &guestReportRuntime{data: append(archive.Bytes(), tc.trailer...)}
			if tc.copyFailure {
				runtime.err = errors.New("synthetic copy failure")
			}
			held, err := collectPackerGuestSBOM(t.Context(), runtime, "original-attempt", "/nvkr/output/fde/guest.cdx.json", t.TempDir())
			if tc.want != "" {
				if packerErrorCode(err) != tc.want {
					t.Fatalf("got %v, want %s", err, tc.want)
				}
				if held != nil {
					t.Fatal("invalid report retained")
				}
				if !strings.Contains(err.Error(), tc.diagnostic) || !strings.Contains(err.Error(), "cap=33554432") || len(err.Error()) > 1200 || strings.Contains(err.Error(), "\n") {
					t.Fatalf("missing or unbounded diagnostic: %v", err)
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

func TestPackerGuestReportTarReadDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name, data, diagnostic string
	}{
		{"missing", "", "report count is zero"},
		{"malformed header", "not a tar header", "tar header read failed"},
		{"malformed trailing header", "trailing", "tar trailing header read failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := []byte(tc.data)
			if tc.name == "malformed trailing header" {
				var archive bytes.Buffer
				tw := tar.NewWriter(&archive)
				if err := tw.WriteHeader(&tar.Header{Name: "guest.cdx.json", Typeflag: tar.TypeReg, Size: 1, Mode: 0600}); err != nil {
					t.Fatal(err)
				}
				if _, err := tw.Write([]byte("x")); err != nil {
					t.Fatal(err)
				}
				if err := tw.Flush(); err != nil {
					t.Fatal(err)
				}
				data = append(archive.Bytes(), data...)
			}
			held, err := collectPackerGuestSBOM(t.Context(), &guestReportRuntime{data: data}, "attempt", "/output/guest.cdx.json", t.TempDir())
			if held != nil || packerErrorCode(err) != e.CodeVerifyFailed || !strings.Contains(err.Error(), tc.diagnostic) || !strings.Contains(err.Error(), "header=unavailable cap=33554432") {
				t.Fatalf("wrong diagnostic: %v", err)
			}
		})
	}
}

func TestPackerGuestReportByteBoundary(t *testing.T) {
	for _, tc := range []struct {
		name string
		size int64
	}{
		{name: "above former cap", size: (16 << 20) + 1},
		{name: "exact 32 MiB cap", size: 32 << 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testutil.RequireExtended(t)
			runtime := &guestReportRuntime{write: func(out io.Writer) error {
				tw := tar.NewWriter(out)
				if err := tw.WriteHeader(&tar.Header{Name: "guest.cdx.json", Typeflag: tar.TypeReg, Size: tc.size, Mode: 0600}); err != nil {
					return err
				}
				block := bytes.Repeat([]byte("x"), 32<<10)
				for remaining := tc.size; remaining > 0; {
					n, err := tw.Write(block[:min(int64(len(block)), remaining)])
					if err != nil {
						return err
					}
					remaining -= int64(n)
				}
				return tw.Close()
			}}
			held, err := collectPackerGuestSBOM(t.Context(), runtime, "attempt", "/output/guest.cdx.json", t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer held.Close()
			disk, err := os.CreateTemp(t.TempDir(), "disk-")
			if err != nil {
				t.Fatal(err)
			}
			artifact := &PackerArtifact{file: disk, guestSBOM: held, guestScanner: "sha256:" + strings.Repeat("a", 64)}
			defer artifact.Close()
			raw, _, err := artifact.GuestSBOMContext(t.Context())
			if err != nil || int64(len(raw)) != tc.size || bytes.Count(raw, []byte("x")) != len(raw) {
				t.Fatalf("report changed or truncated: length=%d, want=%d, error=%v", len(raw), tc.size, err)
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
