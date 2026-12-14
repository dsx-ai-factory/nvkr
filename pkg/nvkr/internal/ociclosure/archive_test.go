// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ociclosure

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

type archiveReadFunc func([]byte) (int, error)

func (f archiveReadFunc) Read(p []byte) (int, error) { return f(p) }

func TestRuntimeArchiveReadErrorsPreserveCause(t *testing.T) {
	for _, stage := range []string{"header", "member", "padding", "layer"} {
		for _, cause := range []error{context.Canceled, io.ErrUnexpectedEOF} {
			t.Run(stage+"/"+cause.Error(), func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				failure := archiveReadFunc(func([]byte) (int, error) {
					if cause == context.Canceled {
						cancel()
					}
					return 0, cause
				})
				var err error
				if stage != "layer" {
					var prefix bytes.Buffer
					switch stage {
					case "member":
						writer := tar.NewWriter(&prefix)
						if err := writer.WriteHeader(&tar.Header{Name: "index.json", Mode: 0600, Size: 5}); err != nil {
							t.Fatal(err)
						}
					case "padding":
						// Two zero blocks finish the tar stream before the failed read.
						prefix.Write(make([]byte, 1024))
					}
					input := io.MultiReader(&prefix, failure)
					var result RuntimeArchive
					result, err = InspectRuntimeArchive(ctx, input, "linux/amd64")
					if result != (RuntimeArchive{}) {
						t.Fatal("failed archive returned an identity")
					}
				} else {
					// Hash some bytes before cancellation or the underlying read fails.
					payload := io.MultiReader(strings.NewReader("layer"), failure)
					err = verifyRuntimeLayerIdentity(ctx, payload, digestBytes([]byte("layer")))
				}
				var coded *e.Error
				want := e.CodeVerifyFailed
				if cause == context.Canceled {
					want = e.CodeTimeout
				}
				if !errors.As(err, &coded) || coded.Code != want || !errors.Is(err, cause) {
					t.Fatalf("read failure lost its code or cause: %v", err)
				}
			})
		}
	}
}

func TestRuntimeArchiveCanceledContext(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		t.Run(fmt.Sprintf("deadline=%t", deadline), func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			if deadline {
				ctx, cancel = context.WithDeadline(t.Context(), time.Unix(0, 0))
				defer cancel()
			}
			result, err := InspectRuntimeArchive(ctx, strings.NewReader("unused"), "linux/amd64")
			var coded *e.Error
			if result != (RuntimeArchive{}) || !errors.As(err, &coded) || coded.Code != e.CodeTimeout || !errors.Is(err, ctx.Err()) {
				t.Fatalf("canceled inspection returned %v, %v", result, err)
			}
		})
	}
}

type runtimeZeroReader struct{}

func (runtimeZeroReader) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestRuntimeLayerExpandedBudget(t *testing.T) {
	for _, size := range []int64{256 << 20, (256 << 20) + 1} {
		t.Run(strconv.FormatInt(size, 10), func(t *testing.T) {
			// Match the full stream's digest so only the size bound can refuse it.
			hash := sha256.New()
			if _, err := io.Copy(hash, io.LimitReader(runtimeZeroReader{}, size)); err != nil {
				t.Fatal(err)
			}
			err := verifyRuntimeLayerIdentity(t.Context(), io.LimitReader(runtimeZeroReader{}, size), fmt.Sprintf("sha256:%x", hash.Sum(nil)))
			if size == 256<<20 {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeVerifyFailed {
				t.Fatalf("oversized layer was not refused: %v", err)
			}
			if !strings.Contains(err.Error(), "runtime layer expanded size is at least 268435457 bytes, exceeds 268435456-byte limit") {
				t.Fatalf("layer refusal omitted observed size or limit: %v", err)
			}
		})
	}
}

func TestRuntimeLayerIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		valid      bool
	}{
		{"matching", digestBytes([]byte("layer")), true},
		{"substituted", digestBytes([]byte("other layer")), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyRuntimeLayerIdentity(t.Context(), strings.NewReader("layer"), tc.want)
			if tc.valid {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeVerifyFailed {
				t.Fatalf("substituted layer was not refused: %v", err)
			}
			if !strings.Contains(err.Error(), "differs from its uncompressed identity") || strings.Contains(err.Error(), "limit") {
				t.Fatalf("digest mismatch reported as a size refusal: %v", err)
			}
		})
	}
}

// The standard writer does not emit sparse archives. Build each PAX header as
// an ordinary entry, then change its type and checksum to the PAX wire format.
func sparseRuntimeMember(t *testing.T, name string, size int64) []byte {
	t.Helper()
	var records strings.Builder
	for _, pair := range [][2]string{{"GNU.sparse.size", strconv.FormatInt(size, 10)}, {"GNU.sparse.numblocks", "1"}, {"GNU.sparse.map", "0,0"}} {
		body := pair[0] + "=" + pair[1] + "\n"
		length := len(body) + 2
		for len(strconv.Itoa(length))+1+len(body) != length {
			length = len(strconv.Itoa(length)) + 1 + len(body)
		}
		fmt.Fprintf(&records, "%d %s", length, body)
	}
	var output bytes.Buffer
	w := tar.NewWriter(&output)
	if err := w.WriteHeader(&tar.Header{Name: "PaxHeaders/runtime", Typeflag: tar.TypeReg, Mode: 0600, Size: int64(records.Len())}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte(records.String())); err != nil {
		t.Fatal(err)
	}
	if err := w.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0600}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	raw := output.Bytes()
	raw[156] = tar.TypeXHeader
	copy(raw[148:156], []byte("        "))
	var sum int
	for _, value := range raw[:512] {
		sum += int(value)
	}
	copy(raw[148:156], []byte(fmt.Sprintf("%06o\x00 ", sum)))
	return raw[:len(raw)-1024]
}

func TestRuntimeArchiveDecodedBudget(t *testing.T) {
	first := sparseRuntimeMember(t, "blobs/sha256/"+strings.Repeat("a", 64), 33<<20)
	second := sparseRuntimeMember(t, "blobs/sha256/"+strings.Repeat("b", 64), 33<<20)
	raw := append(append(first, second...), make([]byte, 1024)...)
	reader := tar.NewReader(bytes.NewReader(raw))
	for range 2 {
		header, err := reader.Next()
		if err != nil || header.Size != 33<<20 || header.Typeflag != tar.TypeReg {
			t.Fatalf("invalid sparse fixture: %+v, %v", header, err)
		}
	}
	_, err := InspectRuntimeArchive(t.Context(), bytes.NewReader(raw), "linux/amd64")
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != e.CodeVerifyFailed || !strings.Contains(err.Error(), "decoded member total 69206016 bytes exceeds 67108864-byte limit") {
		t.Fatalf("sparse archive bypassed cumulative budget: %v", err)
	}
}

func TestRuntimeArchiveMemberRefusals(t *testing.T) {
	for _, tc := range []struct {
		name, member, want string
		size               int64
		repeat             bool
	}{
		{"oversized", "index.json", `member "index.json" decoded size 67108865 bytes exceeds 67108864-byte limit`, MaxRuntimeArchiveBytes + 1, false},
		{"unsafe", "../index.json", "unexpected runtime archive member", 0, false},
		{"unclean", "blobs/../index.json", "unsafe runtime archive member", 0, false},
		{"repeated", "index.json", "repeated runtime archive member", 0, true},
		{"member count", "index.json", "runtime archive member count 1025 exceeds 1024-member limit", 0, false},
		{"trailing bytes", "index.json", "nonzero trailing runtime archive data", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := sparseRuntimeMember(t, tc.member, tc.size)
			if tc.repeat {
				raw = append(raw, raw...)
			}
			switch tc.name {
			case "member count":
				for i := range 1024 {
					raw = append(raw, sparseRuntimeMember(t, fmt.Sprintf("blobs/sha256/%064x", i), 0)...)
				}
			case "trailing bytes":
				raw = append(raw, make([]byte, 1024)...)
				raw = append(raw, []byte("hidden")...)
			}
			result, err := InspectRuntimeArchive(t.Context(), bytes.NewReader(raw), "linux/amd64")
			var coded *e.Error
			if result != (RuntimeArchive{}) || !errors.As(err, &coded) || coded.Code != e.CodeVerifyFailed || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("member refusal: result=%+v error=%v, want %q", result, err, tc.want)
			}
		})
	}
}

func TestRuntimeArchiveEncodedSizeRefusals(t *testing.T) {
	for _, stage := range []string{"header", "member", "padding"} {
		t.Run(stage, func(t *testing.T) {
			var prefix bytes.Buffer
			if stage != "padding" {
				size := MaxRuntimeArchiveBytes
				if stage == "header" {
					size -= 512 // The next header crosses the encoded bound.
				}
				writer := tar.NewWriter(&prefix)
				if err := writer.WriteHeader(&tar.Header{Name: "index.json", Mode: 0600, Size: size}); err != nil {
					t.Fatal(err)
				}
			}
			// Keep supplying bytes to prove inspection stops at the first excess byte.
			input := &io.LimitedReader{R: io.MultiReader(&prefix, runtimeZeroReader{}), N: MaxRuntimeArchiveBytes + 4096}
			result, err := InspectRuntimeArchive(t.Context(), input, "linux/amd64")
			var coded *e.Error
			if result != (RuntimeArchive{}) || !errors.As(err, &coded) || coded.Code != e.CodeVerifyFailed ||
				!strings.Contains(err.Error(), "encoded size is at least 67108865 bytes, exceeds 67108864-byte limit") {
				t.Fatalf("encoded size refusal: result=%+v error=%v", result, err)
			}
			if input.N != 4095 {
				t.Fatalf("read beyond first excess byte: %d bytes left", input.N)
			}
		})
	}
}

func TestRuntimeArchiveBoundedMemberDiagnostics(t *testing.T) {
	for _, scenario := range []string{"unsafe", "oversized"} {
		t.Run(scenario, func(t *testing.T) {
			name := "blobs/" + strings.Repeat("x\n", 4096)
			size := MaxRuntimeArchiveBytes + 1
			want := "decoded size 67108865 bytes exceeds 67108864-byte limit"
			if scenario == "unsafe" {
				name += "/../index.json"
				size = 0
				want = "unsafe runtime archive member"
			}
			var raw bytes.Buffer
			writer := tar.NewWriter(&raw)
			if err := writer.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: size, Format: tar.FormatPAX}); err != nil {
				t.Fatal(err)
			}
			result, err := InspectRuntimeArchive(t.Context(), &raw, "linux/amd64")
			var coded *e.Error
			if result != (RuntimeArchive{}) || !errors.As(err, &coded) || coded.Code != e.CodeVerifyFailed {
				t.Fatalf("member diagnostic: result=%v error=%v", result, err)
			}
			message := err.Error()
			if !strings.Contains(message, want) || !strings.Contains(message, strconv.Quote(name[:256])+" (truncated)") ||
				strings.Contains(message, "\n") || len(message) > 1200 {
				t.Fatalf("member diagnostic is unbounded, unescaped or missing size: %q", message)
			}
		})
	}
}
