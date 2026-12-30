// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cicontract

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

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
// selection. It is accepted only at the listed uses, each exactly once, so
// copying it into another file or moving it to another component or field of
// the same file fails. A use is a file and, for YAML and JSON, the field path
// that holds the pin (see structuredBuilderPins).
type builderPinException struct {
	reason string
	uses   []string
}

// builderPinExceptions are keyed by exact reference. A digest without a tag
// names no version, so every untagged pin that is not a selected digest must
// be listed here.
var builderPinExceptions = map[string]builderPinException{
	"golang@sha256:957861185dbf29d93668ace41e011d091c6e779953d47f0316ef2cc58e28fe2b": {
		reason: "Go 1.27.3 multi-platform utility index kept by the local AMD64 KVM Environment, the built-in local Environment and the NICO simulator's arm64 vendor toolchain",
		uses: []string{
			builtinLocalEnvironmentUse,
			"inputs/catalogs/tools/registry.yaml#sources.nvke-nicosim-nicosim.toolchainImagesByArch.arm64",
			"inputs/environments/local-amd64-kvm.json#utilityContainer",
		},
	},
	"golang@sha256:eef6a67266eeed3c86dd47fd01b32faa8bf0229eb83eb3d4d466e80391bd3820": {
		reason: "NVSentinel upstream Go 1.27.0, amd64",
		uses: []string{
			"inputs/catalogs/nvsentinel/registry.yaml#sources.nvsentinel-binaries.toolchainImagesByArch.amd64",
			"inputs/catalogs/nvsentinel/registry.yaml#sources.nvsentinel-content.toolchainImagesByArch.amd64",
			"inputs/catalogs/nvsentinel/scripts/build-go-image.sh.tmpl",
			"inputs/environments/nvsentinel/image-amd64.yaml#utilityContainer",
			"toolchains/nvsentinel-debian/toolchain.lock.json#routes[0].goImage",
			"toolchains/nvsentinel-debian/toolchain.lock.json#routes[2].goImage",
		},
	},
	"golang@sha256:6c83d163c89d1dbe66f8fc466870d66fe6325d15bb5ad1730cdc0b482fab1eec": {
		reason: "NVSentinel upstream Go 1.27.0, arm64",
		uses: []string{
			"inputs/catalogs/nvsentinel/registry.yaml#sources.nvsentinel-binaries.toolchainImagesByArch.arm64",
			"inputs/catalogs/nvsentinel/registry.yaml#sources.nvsentinel-content.toolchainImagesByArch.arm64",
			"inputs/catalogs/nvsentinel/scripts/build-go-image.sh.tmpl",
			"inputs/environments/nvsentinel/image-arm64.yaml#utilityContainer",
			"toolchains/nvsentinel-debian/README.md",
			"toolchains/nvsentinel-debian/toolchain.lock.json#routes[1].goImage",
			"toolchains/nvsentinel-debian/toolchain.lock.json#routes[3].goImage",
		},
	},
	"golang@sha256:f96cc555eb8db430159a3aa6797cd5bae561945b7b0fe7d0e284c63a3b291609": {
		reason: "NICO upstream Go 1.26.4",
		uses: []string{
			"inputs/catalogs/nico/registry.yaml#components.nico-flow-image.buildCommand[2]",
		},
	},
	"golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5": {
		reason: "nvkr-site-identity builds a pinned revision that requires exactly Go 1.27.4",
		uses: []string{
			"inputs/catalogs/tools/registry.yaml#sources.nvkr-site-identity.toolchainImage",
		},
	},
	"golang@sha256:0d1d3a794be25f809dd2cb3160d8c73276c4056a9f8242a138e908ddeee7b6b6": {
		reason: "Go 1.26.6 in examples that keep their recorded inputs",
		uses: []string{
			"docs/examples/nvke-controller-bindings/registry.yaml#sources.nvke-controller.toolchainImage",
			"docs/examples/nvke-deploy/environment-local.yaml#utilityContainer",
			"docs/examples/nvke-module-tags/environment-local.yaml#utilityContainer",
		},
	},
	"golang@sha256:69a7b9788769bec032d238959b61854e9ae87f57be9029ec04e9885fabf99195": {
		reason: "Go 1.27.1 in examples that keep their recorded inputs",
		uses: []string{
			"docs/examples/nvke-controller-bindings/environment-local.yaml#utilityContainer",
			"docs/examples/nvke-pin-set/environment-local.yaml#utilityContainer",
		},
	},
	"golang@sha256:6c2a5538f964f1c82f97ad14988bf05de100d922d159d0e398b54c7b0ca0c6c9": {
		reason: "Go 1.26.8 in the retained NVKE tutorial inputs",
		uses: []string{
			"docs/examples/nvke-tutorial/environment-local-amd64.yaml#utilityContainer",
			"docs/examples/nvke-tutorial/environment-local-arm64.yaml#utilityContainer",
		},
	},
}

// Authored inputs, toolchain sources, operator scripts and the examples
// operators copy. Generated plans and workflows follow from these and are
// checked by workflow drift instead.
var builderPinRoots = []string{"docs/examples", "inputs", "scripts", "toolchains"}

// The built-in local Environment assembles its utility image in Go, so the
// scan cannot see it; its pin is checked through the factory instead.
const (
	builtinLocalEnvironmentFile = "pkg/nvkr/factory/local_default.go"
	builtinLocalEnvironmentUse  = builtinLocalEnvironmentFile + "#UtilityContainer"
)

// builderPinReference is a Docker Hub Go or BuildKit reference, tagged or not.
// The library/ shorthand belongs to the official Go image only. The digest
// runs to the next delimiter, so a malformed or empty digest is captured whole
// and reported instead of matching a valid prefix or nothing at all. Shell
// control operators end it too, as they end the word in an unquoted command.
const builderPinReference = `(?:(?:index\.)?docker\.io/)?((?:library/)?golang|moby/buildkit)(?::([0-9A-Za-z_][0-9A-Za-z_.-]{0,127}))?@sha256:([^\s"'` + "`" + `,;&|)\]}>\\]*)`

// builderPinPattern finds references in text. The leading boundary keeps other
// registries' images, such as quay.io/projectquay/golang, out.
var builderPinPattern = regexp.MustCompile(`(?:^|[^A-Za-z0-9._/-]|//)` + builderPinReference)

// builderPinExact matches a value that is exactly one reference.
var builderPinExact = regexp.MustCompile(`^` + builderPinReference + `$`)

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
	seen := map[string]map[string]int{}
	for _, pin := range pins {
		excepted, image, err := checkBuilderPin(pin)
		switch {
		case err != nil:
			t.Error(err)
		case excepted:
			if seen[pin.reference] == nil {
				seen[pin.reference] = map[string]int{}
			}
			seen[pin.reference][pin.use]++
		default:
			selected[image] = true
		}
	}
	for _, image := range slices.Sorted(maps.Keys(selectedBuilderImages)) {
		if !selected[image] {
			t.Errorf("selected builder image %s is not pinned anywhere; remove it from the selection", image)
		}
	}
	for _, err := range checkBuilderPinExceptionUses(builderPinExceptions, seen) {
		t.Error(err)
	}
}

// checkBuilderPin reports whether pin is a declared exception for its use or
// else which selected image it pins, and returns an error when it drifts from
// the selection.
func checkBuilderPin(pin builderImagePin) (excepted bool, image string, err error) {
	if !sha256Hex.MatchString(strings.TrimPrefix(pin.digest, "sha256:")) {
		return false, "", fmt.Errorf("%s:%d pins %s, which is not a sha256 digest", pin.file, pin.line, pin.reference)
	}
	if exception, ok := builderPinExceptions[pin.reference]; ok {
		if slices.Contains(exception.uses, pin.use) {
			return true, "", nil
		}
		return false, "", fmt.Errorf("%s:%d pins %s at %s, which is excepted only at %s", pin.file, pin.line, pin.reference, pin.use, strings.Join(exception.uses, ", "))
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

// checkBuilderPinExceptionUses requires every declared exception use to be
// declared once and seen exactly once, so an exception cannot be dropped from
// its use or copied into a second component at the same place.
func checkBuilderPinExceptionUses(exceptions map[string]builderPinException, seen map[string]map[string]int) []error {
	var errs []error
	for _, reference := range slices.Sorted(maps.Keys(exceptions)) {
		exception := exceptions[reference]
		declared := map[string]bool{}
		for _, use := range exception.uses {
			if declared[use] {
				errs = append(errs, fmt.Errorf("%s is declared more than once for %s", use, reference))
				continue
			}
			declared[use] = true
			if got := seen[reference][use]; got != 1 {
				errs = append(errs, fmt.Errorf("%s pins %s %d times, want once for %q", use, reference, got, exception.reason))
			}
		}
	}
	return errs
}

func TestCheckBuilderPin(t *testing.T) {
	selectedGo := selectedBuilderImages["golang:1.27.5"]
	other := "sha256:" + strings.Repeat("b", 64)
	kvm := "golang@sha256:957861185dbf29d93668ace41e011d091c6e779953d47f0316ef2cc58e28fe2b"
	kvmFile := "inputs/environments/local-amd64-kvm.json"
	for _, tc := range []struct {
		name, file, use, reference, wantErr, image string
		excepted                                   bool
	}{
		{name: "selected", file: "inputs/x.yaml", reference: "golang:1.27.5@" + selectedGo, image: "golang:1.27.5"},
		{name: "untagged selected digest", file: "inputs/x.yaml", reference: "golang@" + selectedGo, image: "golang:1.27.5"},
		{name: "selected tag with another digest", file: "inputs/x.yaml", reference: "golang:1.27.5@" + other, wantErr: "want the selected digest"},
		{name: "older tag with the selected digest", file: "inputs/x.yaml", reference: "golang:1.27.4@" + selectedGo, wantErr: "not a selected builder image"},
		{name: "stale untagged buildkit", file: "inputs/x.yaml", reference: "moby/buildkit@" + other, wantErr: "not a selected builder image"},
		{name: "unselected tag", file: "inputs/x.yaml", reference: "golang:_local@" + selectedGo, wantErr: "not a selected builder image"},
		{name: "exception at its use", file: kvmFile, use: kvmFile + "#utilityContainer", reference: kvm, excepted: true},
		{name: "exception in another field of its file", file: kvmFile, use: kvmFile + "#metadata.name", reference: kvm, wantErr: "excepted only at"},
		{name: "exception copied elsewhere", file: "scripts/demo-release-consumer.sh", reference: kvm, wantErr: "excepted only at"},
		{name: "malformed digest", file: "inputs/x.yaml", reference: "golang:1.27.5@" + selectedGo + "a", wantErr: "not a sha256 digest"},
		{name: "digest with a non-alphanumeric suffix", file: "inputs/x.yaml", reference: "golang:1.27.5@" + selectedGo + "_x", wantErr: "not a sha256 digest"},
		{name: "empty digest", file: "inputs/x.yaml", reference: "golang:1.27.5@sha256:", wantErr: "not a sha256 digest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			match := builderPinPattern.FindStringSubmatch(tc.reference)
			if match == nil {
				t.Fatalf("%q does not match the pin pattern", tc.reference)
			}
			use := tc.use
			if use == "" {
				use = tc.file
			}
			pin := newBuilderImagePin(tc.file, use, 1, match)
			excepted, image, err := checkBuilderPin(pin)
			if tc.wantErr == "" {
				if err != nil || excepted != tc.excepted || image != tc.image {
					t.Fatalf("checkBuilderPin(%s at %s) = %v, %q, %v; want %v, %q, nil", tc.reference, use, excepted, image, err, tc.excepted, tc.image)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("checkBuilderPin(%s at %s) error = %v, want %q", tc.reference, use, err, tc.wantErr)
			}
		})
	}
}

func TestCheckBuilderPinExceptionUses(t *testing.T) {
	reference := "golang@sha256:" + strings.Repeat("c", 64)
	use := "inputs/catalogs/x/registry.yaml#sources.x.toolchainImage"
	for _, tc := range []struct {
		declared, seen int
		wantErr        bool
	}{{1, 0, true}, {1, 1, false}, {1, 2, true}, {2, 1, true}} {
		exceptions := map[string]builderPinException{reference: {reason: "test", uses: slices.Repeat([]string{use}, tc.declared)}}
		errs := checkBuilderPinExceptionUses(exceptions, map[string]map[string]int{reference: {use: tc.seen}})
		if gotErr := len(errs) > 0; gotErr != tc.wantErr {
			t.Errorf("use declared %d times and seen %d times: errors %v, want error %v", tc.declared, tc.seen, errs, tc.wantErr)
		}
	}
}

func TestStructuredBuilderPins(t *testing.T) {
	registry := strings.Join([]string{
		"sources:",                     // 1
		"  a:",                         // 2
		"    toolchainImagesByArch:",   // 3
		"      amd64: golang@sha256:1", // 4
		"  b:",                         // 5
		"    toolchainImagesByArch:",   // 6
		"      amd64: golang@sha256:2", // 7
		"    buildCommand:",            // 8
		"    - |",                      // 9
		"      FROM golang@sha256:3",   // 10
		"",
	}, "\n")
	lock := "{\n  \"routes\": [\n    {\"goImage\": \"golang@sha256:1\"},\n    {\"goImage\": \"golang@sha256:2\"}\n  ]\n}\n"
	for _, tc := range []struct {
		name, file, content string
		want                []string // use@digest:line
	}{
		{"fields and a block scalar", "r.yaml", registry, []string{
			"r.yaml#sources.a.toolchainImagesByArch.amd64@1:4",
			"r.yaml#sources.b.toolchainImagesByArch.amd64@2:7",
			"r.yaml#sources.b.buildCommand[0]@3:10",
		}},
		{"json array", "l.json", lock, []string{"l.json#routes[0].goImage@1:3", "l.json#routes[1].goImage@2:4"}},
		// A comment is not the field's value, so it cannot stand in for a use.
		{"comment beside a field", "e.yaml", "utilityContainer: golang@sha256:1 # was golang@sha256:2\n", []string{"e.yaml#utilityContainer@1:1"}},
		{"comment below a field", "e.yaml", "toolchainImage: golang@sha256:1\n# was golang@sha256:2\nname: x\n", []string{"e.yaml#toolchainImage@1:1"}},
		// Two fields on one line keep their own paths.
		{"flow mapping", "r.yaml", "{a: golang@sha256:1, b: golang@sha256:2}\n", []string{"r.yaml#a@1:1", "r.yaml#b@2:1"}},
		// An alias reuses the anchored pin, so it is a use of its own.
		{"alias", "r.yaml", "a: &img golang@sha256:1\nb: *img\n", []string{"r.yaml#a@1:1", "r.yaml#b@1:2"}},
		{"merge key", "r.yaml", "base: &base {toolchainImage: golang@sha256:1}\nc:\n  <<: *base\n", []string{"r.yaml#base.toolchainImage@1:1", "r.yaml#c.<<.toolchainImage@1:3"}},
		// The alias guard stops a recursive anchor, and a pin reached through nested aliases reports the outermost alias line.
		{"recursive alias", "r.yaml", "a: &a [*a, golang@sha256:1]\n", []string{"r.yaml#a[0][1]@1:1", "r.yaml#a[1]@1:1"}},
		{"nested alias", "r.yaml", "a: &x golang@sha256:1\nb: &y [*x]\nc: *y\n", []string{"r.yaml#a@1:1", "r.yaml#b[0]@1:2", "r.yaml#c[0]@1:3"}},
		{"second document", "r.yaml", "a: x\n---\nb: golang@sha256:1\n", []string{"r.yaml#document1.b@1:3"}},
		// A pin in a key belongs to the mapping that has the key.
		{"mapping key", "r.yaml", "builders:\n  golang@sha256:1: go\n", []string{"r.yaml#builders@1:2"}},
		{"explicit mapping key", "r.yaml", "? golang@sha256:1\n: go\n", []string{"r.yaml#@1:1"}},
		// A value that is one word is one image, so nothing can follow its digest. In a command, an operator ends it.
		{"suffix after one image", "e.yaml", "a: golang@sha256:1|oops\nb: golang@sha256:2&oops\nc: golang@sha256:3,oops\n", []string{
			"e.yaml#a@1|oops:1", "e.yaml#b@2&oops:2", "e.yaml#c@3,oops:3",
		}},
		{"suffix after one image in a block scalar", "e.yaml", "a: |\n  golang@sha256:1|oops\n", []string{"e.yaml#a@1|oops:2"}},
		{"operator in a command", "r.yaml", "a: docker pull golang@sha256:1&& echo ok\n", []string{"r.yaml#a@1:1"}},
		// The line is the pin's own, not that of the text before it.
		{"block scalar after its first line", "r.yaml", "k: |\n  first\n  golang@sha256:1\n\n  golang@sha256:2\n", []string{"r.yaml#k@1:3", "r.yaml#k@2:5"}},
		{"escaped newline", "l.json", "{\n  \"run\": \"first\\ngolang@sha256:1\"\n}\n", []string{"l.json#run@1:2"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pins, ok := structuredBuilderPins(tc.file, []byte(tc.content))
			if !ok {
				t.Fatal("not parsed")
			}
			var got []string
			for _, pin := range pins {
				got = append(got, fmt.Sprintf("%s@%s:%d", pin.use, strings.TrimPrefix(pin.digest, "sha256:"), pin.line))
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("pins %q, want %q", got, tc.want)
			}
		})
	}
	for _, tc := range []struct{ file, content string }{
		{"build.sh.tmpl", "sdk=golang@sha256:1\n"},
		{"broken.yaml", "a: [golang@sha256:1\n"},
	} {
		if pins, ok := structuredBuilderPins(tc.file, []byte(tc.content)); ok {
			t.Errorf("%s parsed with pins %v, want it scanned as text", tc.file, pins)
		}
	}
}

func TestFileBuilderPins(t *testing.T) {
	for _, tc := range []struct{ name, file, content, use string }{
		{"json escape", "inputs/x.json", `{"image": "golang\u0040sha256:1"}`, "inputs/x.json#image"},
		{"yaml escape", "inputs/x.yaml", `image: "golang\x40sha256:1"`, "inputs/x.yaml#image"},
		{"other file", "scripts/x.sh", "docker pull golang@sha256:1", "scripts/x.sh"},
		{"file that does not parse", "inputs/x.yaml", "image: [golang@sha256:1", "inputs/x.yaml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pins := fileBuilderPins(tc.file, []byte(tc.content))
			if len(pins) != 1 || pins[0].reference != "golang@sha256:1" || pins[0].use != tc.use {
				t.Errorf("pins %+v, want golang@sha256:1 at %s", pins, tc.use)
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
		{`"utilityContainer": "golang@` + digest + `",`, "golang", digest},
		{"context:golang:1.26.4=docker-image://docker.io/library/golang@" + digest, "golang", digest},
		{"--build-arg GO_IMAGE=docker.io/library/golang@" + digest + ` \`, "golang", digest},
		{"golang:_local@" + digest, "golang:_local", digest},
		// The whole digest token is captured so that checkBuilderPin rejects it.
		{"golang:1.27.4@" + digest + "a", "golang:1.27.4", digest + "a"},
		{"golang:1.27.4@" + digest + "_x", "golang:1.27.4", digest + "_x"},
		// A shell control operator ends the word without a space.
		{"docker pull golang:1.27.5@" + digest + "&& echo ok", "golang:1.27.5", digest},
		{"docker pull golang:1.27.5@" + digest + "|| exit 1", "golang:1.27.5", digest},
		{"utilityContainer: golang@sha256:", "golang", "sha256:"},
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
		if pin := newBuilderImagePin("x", "x", 1, match); pin.image != tc.image || pin.digest != tc.digest {
			t.Errorf("%q = %s@%s, want %s@%s", tc.text, pin.image, pin.digest, tc.image, tc.digest)
		}
	}
}

func TestBuiltinUtilityPin(t *testing.T) {
	reference := "golang@sha256:" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		value   string
		wantErr bool
	}{
		{reference, false},
		{" " + reference, true},
		{reference + " ", true},
		{"quay.io/projectquay/" + reference, true},
	} {
		pin, err := builtinUtilityPin(tc.value)
		if gotErr := err != nil; gotErr != tc.wantErr {
			t.Errorf("builtinUtilityPin(%q) error = %v, want error %v", tc.value, err, tc.wantErr)
			continue
		}
		if err == nil && (pin.reference != reference || pin.use != builtinLocalEnvironmentUse) {
			t.Errorf("builtinUtilityPin(%q) = %s at %s, want %s at %s", tc.value, pin.reference, pin.use, reference, builtinLocalEnvironmentUse)
		}
	}
}

type builderImagePin struct {
	file, use, image, digest, reference string
	line                                int
}

func newBuilderImagePin(file, use string, line int, match []string) builderImagePin {
	image := strings.TrimPrefix(match[1], "library/")
	if match[2] != "" {
		image += ":" + match[2]
	}
	digest := "sha256:" + match[3]
	return builderImagePin{file: file, use: use, image: image, digest: digest, reference: image + "@" + digest, line: line}
}

func builtinLocalEnvironmentPin(t *testing.T) builderImagePin {
	t.Helper()
	environment, err := factory.DefaultLocalEnvironment()
	if err != nil {
		t.Fatal(err)
	}
	pin, err := builtinUtilityPin(environment.UtilityContainer)
	if err != nil {
		t.Fatal(err)
	}
	return pin
}

// builtinUtilityPin requires the built-in utility image to be exactly one
// Docker Hub Go or BuildKit reference, with nothing before or after it.
func builtinUtilityPin(value string) (builderImagePin, error) {
	match := builderPinExact.FindStringSubmatch(value)
	if match == nil {
		return builderImagePin{}, fmt.Errorf("built-in local utility image %q is not exactly a Docker Hub Go or BuildKit pin", value)
	}
	return newBuilderImagePin(builtinLocalEnvironmentFile, builtinLocalEnvironmentUse, 1, match), nil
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
			content, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel("../..", path)
			if err != nil {
				return err
			}
			pins = append(pins, fileBuilderPins(filepath.ToSlash(rel), content)...)
			return nil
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

// fileBuilderPins finds the pins in one file. A structured file is decoded
// before anything is matched, because an escape such as \u0040 can hide a
// reference from a search of the raw text.
func fileBuilderPins(file string, content []byte) []builderImagePin {
	if pins, ok := structuredBuilderPins(file, content); ok {
		return pins
	}
	var pins []builderImagePin
	for i, text := range strings.Split(string(content), "\n") {
		for _, match := range builderPinPattern.FindAllStringSubmatch(text, -1) {
			pins = append(pins, newBuilderImagePin(file, file, i+1, match))
		}
	}
	return pins
}

// structuredBuilderPins finds the pins in the keys and values of a YAML or JSON
// file and identifies each by the field path that holds it, such as
// sources.nvsentinel.toolchainImagesByArch.amd64 or routes[0].goImage. A pin in
// a key is held by the mapping that has the key. Only decoded scalars are
// scanned, so a comment never counts as a field's pin and two fields on one
// line keep their own paths. An alias is a use of the anchored value at the
// alias's own path. It reports false for other files and for files that do not
// parse, whose pins are identified by file alone.
func structuredBuilderPins(file string, content []byte) ([]builderImagePin, bool) {
	switch filepath.Ext(file) {
	case ".yaml", ".yml", ".json":
	default:
		return nil, false
	}
	var pins []builderImagePin
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	for document := 0; ; document++ {
		var node yaml.Node
		err := decoder.Decode(&node)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, false
		}
		prefix := ""
		if document > 0 {
			prefix = fmt.Sprintf("document%d", document)
		}
		collectBuilderPins(file, &node, prefix, 0, nil, &pins)
	}
	return pins, true
}

// collectBuilderPins walks node at path. at is the line of the alias being
// followed, or 0, and aliases are the anchors followed so far, which stop a
// recursive alias.
func collectBuilderPins(file string, node *yaml.Node, path string, at int, aliases []*yaml.Node, pins *[]builderImagePin) {
	switch node.Kind {
	case yaml.DocumentNode:
		for _, child := range node.Content {
			collectBuilderPins(file, child, path, at, aliases, pins)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			collectBuilderPins(file, node.Content[i], path, at, aliases, pins)
			field := node.Content[i].Value
			if path != "" {
				field = path + "." + field
			}
			collectBuilderPins(file, node.Content[i+1], field, at, aliases, pins)
		}
	case yaml.SequenceNode:
		for i, child := range node.Content {
			collectBuilderPins(file, child, fmt.Sprintf("%s[%d]", path, i), at, aliases, pins)
		}
	case yaml.AliasNode:
		if node.Alias == nil || slices.Contains(aliases, node.Alias) {
			return
		}
		if at == 0 {
			at = node.Line
		}
		collectBuilderPins(file, node.Alias, path, at, append(aliases, node.Alias), pins)
	case yaml.ScalarNode:
		oneWord := len(strings.Fields(node.Value)) == 1
		for _, index := range builderPinPattern.FindAllStringSubmatchIndex(node.Value, -1) {
			match := make([]string, len(index)/2)
			for group := range match {
				if index[2*group] >= 0 {
					match[group] = node.Value[index[2*group]:index[2*group+1]]
				}
			}
			if oneWord {
				// A single word is one image, so its digest runs to the end.
				match[3] = strings.TrimSpace(node.Value[index[6]:])
			}
			line := at
			if line == 0 {
				line = node.Line
				if node.Style&(yaml.LiteralStyle|yaml.FoldedStyle) != 0 {
					// A block scalar's text starts on the line after its indicator.
					line += 1 + strings.Count(node.Value[:index[2]], "\n")
				}
			}
			*pins = append(*pins, newBuilderImagePin(file, file+"#"+path, line, match))
		}
	}
}
