// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"bufio"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// selectedBuilderImages are the maintained Go and BuildKit builder images.
// Bump them together with .go-version: every pin of these images under
// builderPinRoots must use the selected digest for its tag.
var selectedBuilderImages = map[string]string{
	"golang:1.27.5":                  "sha256:6db9523eb7ed8157357b9730693b4f860d7b087b22b3beda68c31f222a90f3c4",
	"golang:1.27.5-bookworm":         "sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f",
	"moby/buildkit:v0.35.1-rootless": "sha256:7d02292556e66feea6d2d89b7ec143503b57e4f59a4efc6b7ece8547e4d3e5be",
}

// builderPinExceptions are the documented pins that intentionally differ from
// the selection, keyed by exact reference or by "path reference" when only one
// file may use it. A digest without a tag names no version, so every untagged
// pin that is not a selected digest must be listed here.
var builderPinExceptions = map[string]string{
	"golang@sha256:08bcb99a38f85a265f9a93d1d3323e2440eec333380f3ea26ee0dec9264bb41c":                                            "earlier Go 1.27.4 build kept by the nightly Go substitutions",
	"golang@sha256:957861185dbf29d93668ace41e011d091c6e779953d47f0316ef2cc58e28fe2b":                                            "Go 1.27.3 local AMD64 KVM utility Environment",
	"golang@sha256:eef6a67266eeed3c86dd47fd01b32faa8bf0229eb83eb3d4d466e80391bd3820":                                            "NVSentinel upstream Go, amd64",
	"golang@sha256:6c83d163c89d1dbe66f8fc466870d66fe6325d15bb5ad1730cdc0b482fab1eec":                                            "NVSentinel upstream Go, arm64",
	"golang@sha256:f96cc555eb8db430159a3aa6797cd5bae561945b7b0fe7d0e284c63a3b291609":                                            "NICO upstream Go 1.26.4",
	"golang:1.27.4@sha256:205c7636d74e0ffbe3d007162df7d74f859f5a8c8322dfb9f907977686c126cf":                                     "proposed GitLab harness pins its own index of the Go tag",
	"inputs/catalogs/tools/registry.yaml golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5": "nvkr-site-identity builds a pinned revision that requires exactly Go 1.27.4",
}

// Authored inputs, toolchain sources and operator scripts. Generated plans and
// workflows follow from these and are checked by workflow drift instead.
var builderPinRoots = []string{"inputs", "scripts", "toolchains"}

// Docker Hub Go and BuildKit references, tagged or not. The leading boundary
// keeps other registries' images, such as quay.io/projectquay/golang, out.
var builderPinPattern = regexp.MustCompile(`(?:^|[^A-Za-z0-9._/-]|//)(?:docker\.io/)?(?:library/)?(golang|moby/buildkit)(?::([0-9A-Za-z][0-9A-Za-z._-]*))?@(sha256:[0-9a-f]{64})`)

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

	pins := builderImagePins(t)
	if len(pins) == 0 {
		t.Fatal("found no builder image pins")
	}
	selected := map[string]bool{}
	excepted := map[string]bool{}
	for _, pin := range pins {
		if key, ok := builderPinException(pin); ok {
			excepted[key] = true
			continue
		}
		digest, ok := selectedBuilderImages[pin.image]
		if !ok && !strings.Contains(pin.image, ":") {
			// An untagged pin of a selected digest is the selected image.
			for image, selectedDigest := range selectedBuilderImages {
				if strings.HasPrefix(image, pin.image+":") && selectedDigest == pin.digest {
					digest, ok = selectedDigest, true
					pin.image = image
				}
			}
		}
		switch {
		case !ok:
			t.Errorf("%s:%d pins %s, which is not a selected builder image", pin.file, pin.line, pin.reference)
		case pin.digest != digest:
			t.Errorf("%s:%d pins %s, want the selected digest %s", pin.file, pin.line, pin.reference, digest)
		default:
			selected[pin.image] = true
		}
	}
	for _, image := range slices.Sorted(maps.Keys(selectedBuilderImages)) {
		if !selected[image] {
			t.Errorf("selected builder image %s is not pinned anywhere; remove it from the selection", image)
		}
	}
	for _, reference := range slices.Sorted(maps.Keys(builderPinExceptions)) {
		if !excepted[reference] {
			t.Errorf("builder pin exception %s matches no pin; remove it", reference)
		}
	}
}

func TestBuilderImagePinPattern(t *testing.T) {
	digest := "sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		text, image string
	}{
		{"image: golang:1.27.4@" + digest, "golang:1.27.4"},
		{`"docker.io/library/golang:1.27.4-bookworm@` + digest + `"`, "golang:1.27.4-bookworm"},
		{"toolchainImage: moby/buildkit:v0.35.1-rootless@" + digest, "moby/buildkit:v0.35.1-rootless"},
		{"docker.io/moby/buildkit:v0.35.1-rootless@" + digest, "moby/buildkit:v0.35.1-rootless"},
		// The pin that came back before the re-bump had no tag.
		{"toolchainImage: moby/buildkit@" + digest, "moby/buildkit"},
		{`"utilityContainer": "golang@` + digest + `"`, "golang"},
		{"context:golang:1.26.4=docker-image://docker.io/library/golang@" + digest, "golang"},
		{"BUILDER_IMAGE=quay.io/projectquay/golang@" + digest, ""},
		{"golang:1.26.9", ""},
	} {
		match := builderPinPattern.FindStringSubmatch(tc.text)
		if tc.image == "" {
			if match != nil {
				t.Errorf("%q matched %q, want no match", tc.text, match[0])
			}
			continue
		}
		if match == nil || builderImageName(match) != tc.image || match[3] != digest {
			t.Errorf("%q = %q, want %s@%s", tc.text, match, tc.image, digest)
		}
	}
}

func builderPinException(pin builderImagePin) (string, bool) {
	for _, key := range []string{pin.file + " " + pin.reference, pin.reference} {
		if _, ok := builderPinExceptions[key]; ok {
			return key, true
		}
	}
	return "", false
}

type builderImagePin struct {
	file, image, digest, reference string
	line                           int
}

func builderImageName(match []string) string {
	if match[2] == "" {
		return match[1]
	}
	return match[1] + ":" + match[2]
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
					image := builderImageName(match)
					pins = append(pins, builderImagePin{
						file:      filepath.ToSlash(rel),
						image:     image,
						digest:    match[3],
						reference: image + "@" + match[3],
						line:      line,
					})
				}
			}
			return scanner.Err()
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return pins
}
