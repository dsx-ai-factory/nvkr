// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"bufio"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

// selectedBuilderImages are the maintained Go and BuildKit builder images.
// Bump them together with .go-version: every pin of these images under
// builderPinRoots must use the selected digest for its tag.
var selectedBuilderImages = map[string]string{
	"golang:1.27.5":                  "sha256:6db9523eb7ed8157357b9730693b4f860d7b087b22b3beda68c31f222a90f3c4",
	"golang:1.27.5-bookworm":         "sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f",
	"moby/buildkit:v0.35.1-rootless": "sha256:7d02292556e66feea6d2d89b7ec143503b57e4f59a4efc6b7ece8547e4d3e5be",
}

// builderPinException is a documented pin that intentionally differs from the
// selection. It is accepted only in the listed files, each with an exact
// number of pins, so copying it into another file or another component of the
// same file fails.
type builderPinException struct {
	reason string
	uses   map[string]int
}

// builderPinExceptions are keyed by exact reference. A digest without a tag
// names no version, so every untagged pin that is not a selected digest must
// be listed here.
var builderPinExceptions = map[string]builderPinException{
	"golang@sha256:957861185dbf29d93668ace41e011d091c6e779953d47f0316ef2cc58e28fe2b": {
		reason: "Go 1.27.3 local AMD64 KVM utility Environment and built-in local Environment",
		uses: map[string]int{
			"inputs/environments/local-amd64-kvm.json": 1,
			builtinLocalEnvironmentFile:                1,
		},
	},
	"golang@sha256:eef6a67266eeed3c86dd47fd01b32faa8bf0229eb83eb3d4d466e80391bd3820": {
		reason: "NVSentinel upstream Go 1.27.0, amd64",
		uses: map[string]int{
			"inputs/catalogs/nvsentinel/registry.yaml":                  2,
			"inputs/catalogs/nvsentinel/scripts/build-go-image.sh.tmpl": 1,
			"inputs/environments/nvsentinel/image-amd64.yaml":           1,
			"toolchains/nvsentinel-debian/toolchain.lock.json":          2,
		},
	},
	"golang@sha256:6c83d163c89d1dbe66f8fc466870d66fe6325d15bb5ad1730cdc0b482fab1eec": {
		reason: "NVSentinel upstream Go 1.27.0, arm64",
		uses: map[string]int{
			"inputs/catalogs/nvsentinel/registry.yaml":                  2,
			"inputs/catalogs/nvsentinel/scripts/build-go-image.sh.tmpl": 1,
			"inputs/environments/nvsentinel/image-arm64.yaml":           1,
			"toolchains/nvsentinel-debian/README.md":                    1,
			"toolchains/nvsentinel-debian/toolchain.lock.json":          2,
		},
	},
	"golang@sha256:f96cc555eb8db430159a3aa6797cd5bae561945b7b0fe7d0e284c63a3b291609": {
		reason: "NICO upstream Go 1.26.4",
		uses:   map[string]int{"inputs/catalogs/nico/registry.yaml": 1},
	},
	"golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5": {
		reason: "nvkr-site-identity builds a pinned revision that requires exactly Go 1.27.4",
		uses:   map[string]int{"inputs/catalogs/tools/registry.yaml": 1},
	},
	"golang@sha256:0d1d3a794be25f809dd2cb3160d8c73276c4056a9f8242a138e908ddeee7b6b6": {
		reason: "Go 1.26.6 in examples that keep their recorded inputs",
		uses: map[string]int{
			"docs/examples/nvke-controller-bindings/registry.yaml":  1,
			"docs/examples/nvke-deploy/environment-local.yaml":      1,
			"docs/examples/nvke-module-tags/environment-local.yaml": 1,
		},
	},
	"golang@sha256:69a7b9788769bec032d238959b61854e9ae87f57be9029ec04e9885fabf99195": {
		reason: "Go 1.27.1 in examples that keep their recorded inputs",
		uses: map[string]int{
			"docs/examples/nvke-controller-bindings/environment-local.yaml": 1,
			"docs/examples/nvke-pin-set/environment-local.yaml":             1,
		},
	},
	"golang@sha256:6c2a5538f964f1c82f97ad14988bf05de100d922d159d0e398b54c7b0ca0c6c9": {
		reason: "Go 1.26.8 in the retained NVKE tutorial inputs",
		uses: map[string]int{
			"docs/examples/nvke-tutorial/environment-local-amd64.yaml": 1,
			"docs/examples/nvke-tutorial/environment-local-arm64.yaml": 1,
		},
	},
}

// Authored inputs, toolchain sources, operator scripts and the examples
// operators copy. Generated plans and workflows follow from these and are
// checked by workflow drift instead.
var builderPinRoots = []string{"docs/examples", "inputs", "scripts", "toolchains"}

// The built-in local Environment assembles its utility image in Go, so the
// scan cannot see it; its pin is checked through the factory instead.
const builtinLocalEnvironmentFile = "pkg/nvkr/factory/local_default.go"

// Docker Hub Go and BuildKit references, tagged or not. The leading boundary
// keeps other registries' images, such as quay.io/projectquay/golang, out. The
// library/ shorthand belongs to the official Go image only. The digest takes
// every following alphanumeric so that a malformed digest is reported instead
// of matching its first 64 characters.
var builderPinPattern = regexp.MustCompile(`(?:^|[^A-Za-z0-9._/-]|//)(?:(?:index\.)?docker\.io/)?((?:library/)?golang|moby/buildkit)(?::([0-9A-Za-z_][0-9A-Za-z_.-]{0,127}))?@sha256:([0-9A-Za-z]+)`)

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// A new component copied from an older branch or example must not bring back
// a builder image the repository has already moved off.
func TestBuilderImagePinsMatchSelection(t *testing.T) {
	goVersion, err := os.ReadFile("../../.go-version")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSpace(string(goVersion))
	for image := range selectedBuilderImages {
		tag, isGo := strings.CutPrefix(image, "golang:")
		if !isGo {
			continue
		}
		if version, _, _ := strings.Cut(tag, "-"); version != want {
			t.Errorf("selected builder image %s does not match .go-version %s", image, want)
		}
	}

	pins := append(builderImagePins(t), builtinLocalEnvironmentPin(t))
	selected := map[string]bool{}
	uses := map[string]map[string]int{}
	for _, pin := range pins {
		excepted, image, err := checkBuilderPin(pin)
		switch {
		case err != nil:
			t.Error(err)
		case excepted:
			if uses[pin.reference] == nil {
				uses[pin.reference] = map[string]int{}
			}
			uses[pin.reference][pin.file]++
		default:
			selected[image] = true
		}
	}
	for _, image := range slices.Sorted(maps.Keys(selectedBuilderImages)) {
		if !selected[image] {
			t.Errorf("selected builder image %s is not pinned anywhere; remove it from the selection", image)
		}
	}
	for _, reference := range slices.Sorted(maps.Keys(builderPinExceptions)) {
		declared := builderPinExceptions[reference].uses
		for _, file := range slices.Sorted(maps.Keys(declared)) {
			if got := uses[reference][file]; got != declared[file] {
				t.Errorf("%s pins %s %d times, want the %d declared for %q", file, reference, got, declared[file], builderPinExceptions[reference].reason)
			}
		}
	}
}

// checkBuilderPin reports whether pin is a declared exception for its file or
// else which selected image it pins, and returns an error when it drifts from
// the selection.
func checkBuilderPin(pin builderImagePin) (excepted bool, image string, err error) {
	if !sha256Hex.MatchString(strings.TrimPrefix(pin.digest, "sha256:")) {
		return false, "", fmt.Errorf("%s:%d pins %s, which is not a sha256 digest", pin.file, pin.line, pin.reference)
	}
	if exception, ok := builderPinExceptions[pin.reference]; ok {
		if _, ok := exception.uses[pin.file]; ok {
			return true, "", nil
		}
		return false, "", fmt.Errorf("%s:%d pins %s, which is excepted only in %s", pin.file, pin.line, pin.reference, strings.Join(slices.Sorted(maps.Keys(exception.uses)), ", "))
	}
	image = pin.image
	digest, ok := selectedBuilderImages[image]
	if !ok && !strings.Contains(image, ":") {
		// An untagged pin of a selected digest is that selected image.
		for candidate, selectedDigest := range selectedBuilderImages {
			if strings.HasPrefix(candidate, image+":") && selectedDigest == pin.digest {
				image, digest, ok = candidate, selectedDigest, true
			}
		}
	}
	switch {
	case !ok:
		return false, "", fmt.Errorf("%s:%d pins %s, which is not a selected builder image", pin.file, pin.line, pin.reference)
	case pin.digest != digest:
		return false, "", fmt.Errorf("%s:%d pins %s, want the selected digest %s", pin.file, pin.line, pin.reference, digest)
	}
	return false, image, nil
}

func TestCheckBuilderPin(t *testing.T) {
	selectedGo := selectedBuilderImages["golang:1.27.5"]
	other := "sha256:" + strings.Repeat("b", 64)
	kvm := "golang@sha256:957861185dbf29d93668ace41e011d091c6e779953d47f0316ef2cc58e28fe2b"
	for _, tc := range []struct {
		name, file, reference, wantErr, image string
		excepted                              bool
	}{
		{name: "selected", file: "inputs/x.yaml", reference: "golang:1.27.5@" + selectedGo, image: "golang:1.27.5"},
		{name: "untagged selected digest", file: "inputs/x.yaml", reference: "golang@" + selectedGo, image: "golang:1.27.5"},
		{name: "selected tag with another digest", file: "inputs/x.yaml", reference: "golang:1.27.5@" + other, wantErr: "want the selected digest"},
		{name: "older tag with the selected digest", file: "inputs/x.yaml", reference: "golang:1.27.4@" + selectedGo, wantErr: "not a selected builder image"},
		{name: "stale untagged buildkit", file: "inputs/x.yaml", reference: "moby/buildkit@" + other, wantErr: "not a selected builder image"},
		{name: "unselected tag", file: "inputs/x.yaml", reference: "golang:_local@" + selectedGo, wantErr: "not a selected builder image"},
		{name: "exception in its file", file: "inputs/environments/local-amd64-kvm.json", reference: kvm, excepted: true},
		{name: "exception copied elsewhere", file: "scripts/demo-release-consumer.sh", reference: kvm, wantErr: "excepted only in"},
		{name: "malformed digest", file: "inputs/x.yaml", reference: "golang:1.27.5@" + selectedGo + "a", wantErr: "not a sha256 digest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			match := builderPinPattern.FindStringSubmatch(tc.reference)
			if match == nil {
				t.Fatalf("%q does not match the pin pattern", tc.reference)
			}
			pin := newBuilderImagePin(tc.file, 1, match)
			excepted, image, err := checkBuilderPin(pin)
			if tc.wantErr == "" {
				if err != nil || excepted != tc.excepted || image != tc.image {
					t.Fatalf("checkBuilderPin(%s in %s) = %v, %q, %v; want %v, %q, nil", tc.reference, tc.file, excepted, image, err, tc.excepted, tc.image)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("checkBuilderPin(%s in %s) error = %v, want %q", tc.reference, tc.file, err, tc.wantErr)
			}
		})
	}
}

func TestBuilderImagePinPattern(t *testing.T) {
	hex := strings.Repeat("a", 64)
	digest := "sha256:" + hex
	for _, tc := range []struct {
		text, image, digest string
	}{
		{"image: golang:1.27.4@" + digest, "golang:1.27.4", digest},
		{`"docker.io/library/golang:1.27.4-bookworm@` + digest + `"`, "golang:1.27.4-bookworm", digest},
		{"index.docker.io/library/golang:1.26.6@" + digest, "golang:1.26.6", digest},
		{"toolchainImage: moby/buildkit:v0.35.1-rootless@" + digest, "moby/buildkit:v0.35.1-rootless", digest},
		{"docker.io/moby/buildkit:v0.35.1-rootless@" + digest, "moby/buildkit:v0.35.1-rootless", digest},
		{"index.docker.io/moby/buildkit:v0.35.1-rootless@" + digest, "moby/buildkit:v0.35.1-rootless", digest},
		// The pin that came back before the re-bump had no tag.
		{"toolchainImage: moby/buildkit@" + digest, "moby/buildkit", digest},
		{`"utilityContainer": "golang@` + digest + `"`, "golang", digest},
		{"context:golang:1.26.4=docker-image://docker.io/library/golang@" + digest, "golang", digest},
		{"golang:_local@" + digest, "golang:_local", digest},
		// The whole digest is captured so that checkBuilderPin rejects it.
		{"golang:1.27.4@" + digest + "a", "golang:1.27.4", digest + "a"},
		{"docker.io/library/moby/buildkit:v0.35.1-rootless@" + digest, "", ""},
		{"BUILDER_IMAGE=quay.io/projectquay/golang@" + digest, "", ""},
		{"golang:1.26.9", "", ""},
	} {
		match := builderPinPattern.FindStringSubmatch(tc.text)
		if tc.image == "" {
			if match != nil {
				t.Errorf("%q matched %q, want no match", tc.text, match[0])
			}
			continue
		}
		if match == nil {
			t.Errorf("%q did not match, want %s@%s", tc.text, tc.image, tc.digest)
			continue
		}
		if pin := newBuilderImagePin("x", 1, match); pin.image != tc.image || pin.digest != tc.digest {
			t.Errorf("%q = %s@%s, want %s@%s", tc.text, pin.image, pin.digest, tc.image, tc.digest)
		}
	}
}

type builderImagePin struct {
	file, image, digest, reference string
	line                           int
}

func newBuilderImagePin(file string, line int, match []string) builderImagePin {
	image := strings.TrimPrefix(match[1], "library/")
	if match[2] != "" {
		image += ":" + match[2]
	}
	digest := "sha256:" + match[3]
	return builderImagePin{file: file, image: image, digest: digest, reference: image + "@" + digest, line: line}
}

func builtinLocalEnvironmentPin(t *testing.T) builderImagePin {
	t.Helper()
	environment, err := factory.DefaultLocalEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	match := builderPinPattern.FindStringSubmatch(environment.UtilityContainer)
	if match == nil || match[0] != environment.UtilityContainer {
		t.Fatalf("built-in local utility image %q is not a Docker Hub Go or BuildKit pin", environment.UtilityContainer)
	}
	return newBuilderImagePin(builtinLocalEnvironmentFile, 1, match)
}

func builderImagePins(t *testing.T) []builderImagePin {
	t.Helper()
	var pins []builderImagePin
	for _, root := range builderPinRoots {
		err := filepath.WalkDir(filepath.Join("../..", root), func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if entry.Name() == "testdata" {
					return filepath.SkipDir
				}
				return nil
			}
			if !entry.Type().IsRegular() || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, err := os.Open(path)
			if err != nil {
				return err
			}
			defer file.Close()
			rel, err := filepath.Rel("../..", path)
			if err != nil {
				return err
			}
			scanner := bufio.NewScanner(file)
			scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
			for line := 1; scanner.Scan(); line++ {
				for _, match := range builderPinPattern.FindAllStringSubmatch(scanner.Text(), -1) {
					pins = append(pins, newBuilderImagePin(filepath.ToSlash(rel), line, match))
				}
			}
			return scanner.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(pins) == 0 {
		t.Fatal("found no builder image pins")
	}
	return pins
}
