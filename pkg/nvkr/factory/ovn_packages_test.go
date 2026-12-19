// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"archive/tar"
	"bufio"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
)

// The reviewed fixture fixes package semantics. The image build uses network
// APT inputs, so bind the index to this invocation's bytes, not golden hashes.
type ovnPackage struct {
	name, version, arch, section, priority, digest string
}

func ovnFixture(arch string) []ovnPackage {
	return []ovnPackage{
		{"nvke-cni-ovn-charts-2.4.2", "1+git.8af51273d52d", arch, "admin", "optional", ""},
		{"nvke-cni-ovn-images-2.4.2", "1+git.8af51273d52d", arch, "admin", "optional", ""},
	}
}

func (p ovnPackage) filename() string {
	return p.name + "_" + p.version + "_" + p.arch + ".deb"
}

func requireOVNFixtureRevision(t *testing.T, arch, commit string) {
	t.Helper()
	for _, p := range ovnFixture(arch) {
		if len(commit) < 12 || p.version != "1+git."+commit[:12] {
			t.Fatalf("review OVN fixture: %s version %s does not match pin %s", p.name, p.version, commit)
		}
	}
}

// Check the recorded pin offline. The extended test also checks the compiled selection.
func TestOVNRepositoryFixturePin(t *testing.T) {
	lock, err := catalog.LoadLockContext(t.Context(), "../../../inputs/catalogs/node-images")
	if err != nil {
		t.Fatal(err)
	}
	pin := lock.Pins["nvke-cni-ovn-source"]
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			requireOVNFixtureRevision(t, arch, pin.Commit)
			for _, p := range ovnFixture(arch) {
				if !strings.HasSuffix(p.name, "-"+catalog.NormalizeVersion(pin.Tag)) {
					t.Fatalf("review OVN fixture: %s does not match stream %s", p.name, pin.Tag)
				}
			}
		})
	}
}

func extractOVN(src io.Reader, dir string, want []ovnPackage) error {
	tr := tar.NewReader(src)
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if h.Typeflag == tar.TypeDir && h.Name == "./" {
			continue
		}
		i := slices.IndexFunc(want, func(p ovnPackage) bool { return p.filename() == strings.TrimPrefix(h.Name, "./") })
		if i < 0 || want[i].digest != "" || h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > 1<<30 {
			return fmt.Errorf("unexpected, duplicate or invalid OVN member %q", h.Name)
		}
		out, err := os.OpenFile(filepath.Join(dir, want[i].filename()), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		sum := sha256.New()
		_, err = io.CopyN(io.MultiWriter(out, sum), tr, h.Size)
		if err := errors.Join(err, out.Close()); err != nil {
			return err
		}
		want[i].digest = fmt.Sprintf("%x", sum.Sum(nil))
	}
	for _, p := range want {
		if p.digest == "" {
			return fmt.Errorf("missing OVN member %s", p.filename())
		}
	}
	return nil
}

func ovnMembers(t *testing.T, archive, dir, arch, observed string) []ovnPackage {
	t.Helper()
	in, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	sum := sha256.New()
	stream := io.TeeReader(in, sum)
	want := ovnFixture(arch)
	if err := extractOVN(stream, dir, want); err != nil {
		t.Fatal(err)
	}
	// Include trailing tar padding in the archive digest.
	if _, err := io.Copy(io.Discard, stream); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("sha256:%x", sum.Sum(nil)) != observed {
		t.Fatal("OVN archive changed after producer observation")
	}
	t.Logf("produce archive=%s", observed)
	for _, p := range want {
		t.Logf("produce member=%s sha256=%s", p.filename(), p.digest)
	}
	return want
}

func compareOVNIndex(raw []byte, want []ovnPackage) error {
	var got []ovnPackage
	for _, stanza := range bytes.Split(bytes.TrimSpace(raw), []byte("\n\n")) {
		h, err := textproto.NewReader(bufio.NewReader(strings.NewReader(string(stanza) + "\n\n"))).ReadMIMEHeader()
		if err != nil {
			return err
		}
		for _, key := range []string{"Package", "Version", "Architecture", "Section", "Priority", "SHA256"} {
			if len(h.Values(key)) != 1 || h.Get(key) == "" {
				return fmt.Errorf("missing or repeated %s in Packages", key)
			}
		}
		got = append(got, ovnPackage{h.Get("Package"), h.Get("Version"), h.Get("Architecture"),
			h.Get("Section"), h.Get("Priority"), h.Get("SHA256")})
	}
	slices.SortFunc(got, func(a, b ovnPackage) int { return strings.Compare(a.name, b.name) })
	if !slices.Equal(got, want) {
		return fmt.Errorf("Packages mismatch: got %v, want %v", got, want)
	}
	return nil
}

func TestOVNRepositoryMembers(t *testing.T) {
	pair := ovnFixture("amd64")
	regular := func(name string) tar.Header {
		return tar.Header{Name: name, Typeflag: tar.TypeReg, Size: int64(len(name))}
	}
	charts, images := regular(pair[0].filename()), regular(pair[1].filename())
	nonregular, empty := charts, charts
	nonregular.Typeflag = tar.TypeCont // Non-regular entry with data, independent of the size check.
	empty.Size = 0
	for _, tc := range []struct {
		name    string
		members []tar.Header
		valid   bool
	}{
		{"pair", []tar.Header{charts, images}, true},
		{"missing", []tar.Header{charts}, false},
		{"duplicate", []tar.Header{charts, images, charts}, false},
		{"extra", []tar.Header{charts, images, regular("extra.deb")}, false},
		{"nested", []tar.Header{regular("../" + charts.Name), images}, false},
		{"non-regular", []tar.Header{nonregular, images}, false},
		{"empty", []tar.Header{empty, images}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			w := tar.NewWriter(&buf)
			for _, h := range tc.members {
				body := h.Name[:h.Size]
				h.Name = "./" + h.Name
				if err := w.WriteHeader(&h); err != nil {
					t.Fatal(err)
				}
				if _, err := io.WriteString(w, body); err != nil {
					t.Fatal(err)
				}
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			want := ovnFixture("amd64")
			err := extractOVN(&buf, t.TempDir(), want)
			if errors.Is(err, os.ErrExist) {
				t.Fatalf("duplicate member reached the filesystem: %v", err)
			}
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%t, got %v", tc.valid, err)
			}
			if tc.valid {
				for _, p := range want {
					if p.digest != fmt.Sprintf("%x", sha256.Sum256([]byte(p.filename()))) {
						t.Fatalf("wrong digest for %s", p.filename())
					}
				}
			}
		})
	}
}

func TestOVNRepositoryIndex(t *testing.T) {
	want := ovnFixture("arm64")
	want[0].digest, want[1].digest = strings.Repeat("a", 64), strings.Repeat("b", 64)
	stanza := func(p ovnPackage) string {
		return fmt.Sprintf("Package: %s\nArchitecture: %s\nVersion: %s\nPriority: optional\nSection: admin\nSHA256: %s\n\n",
			p.name, p.arch, p.version, p.digest)
	}
	charts, images := stanza(want[0]), stanza(want[1])
	for _, tc := range []struct {
		name, index string
		valid       bool
	}{
		{"reordered", images + charts, true},
		{"missing", charts, false},
		{"duplicate", charts + charts, false},
		{"extra", charts + images + charts, false},
		{"wrong digest", strings.Replace(charts, want[0].digest, want[1].digest, 1) + images, false},
		{"wrong architecture", strings.Replace(charts, "arm64", "amd64", 1) + images, false},
		{"wrong version", strings.Replace(charts, want[0].version, "2", 1) + images, false},
		{"no section", strings.Replace(charts, "Section: admin\n", "", 1) + images, false},
		{"ambiguous", "Section: admin\n" + charts + images, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := compareOVNIndex([]byte(tc.index), want); (err == nil) != tc.valid {
				t.Fatalf("valid=%t, got %v", tc.valid, err)
			}
		})
	}
}

// Only the header declares the oversized body, so the size bound alone refuses it.
func TestOVNRepositoryOversizedMember(t *testing.T) {
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	name := ovnFixture("amd64")[0].filename()
	if err := w.WriteHeader(&tar.Header{Name: "./" + name, Typeflag: tar.TypeReg, Size: 1<<30 + 1}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	err := extractOVN(&buf, dir, ovnFixture("amd64"))
	if err == nil || !strings.Contains(err.Error(), "invalid OVN member") {
		t.Fatalf("expected the invalid-member refusal, got %v", err)
	}
	if entries, readErr := os.ReadDir(dir); readErr != nil || len(entries) != 0 {
		t.Fatalf("oversized member created output: %v %v", entries, readErr)
	}
}
