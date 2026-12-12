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
// that holds the pin (see builderPinFieldPaths).
type builderPinException struct {
	reason string
	uses   []string
}

// builderPinExceptions are keyed by exact reference. A digest without a tag
// names no version, so every untagged pin that is not a selected digest must
// be listed here.
var builderPinExceptions = map[string]builderPinException{
	"golang@sha256:957861185dbf29d93668ace41e011d091c6e779953d47f0316ef2cc58e28fe2b": {
		reason: "Go 1.27.3 local AMD64 KVM utility Environment and built-in local Environment",
		uses: []string{
			builtinLocalEnvironmentUse,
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
// and reported instead of matching a valid prefix or nothing at all.
const builderPinReference = `(?:(?:index\.)?docker\.io/)?((?:library/)?golang|moby/buildkit)(?::([0-9A-Za-z_][0-9A-Za-z_.-]{0,127}))?@sha256:([^\s"'` + "`" + `,;)\]}>\\]*)`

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
// seen exactly once, so an exception cannot be dropped from its use or copied
// into a second component at the same place.
func checkBuilderPinExceptionUses(exceptions map[string]builderPinException, seen map[string]map[string]int) []error {
	var errs []error
	for _, reference := range slices.Sorted(maps.Keys(exceptions)) {
		exception := exceptions[reference]
		for _, use := range exception.uses {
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
	exceptions := map[string]builderPinException{reference: {reason: "test", uses: []string{use}}}
	for _, tc := range []struct {
		seen    int
		wantErr bool
	}{{0, true}, {1, false}, {2, true}} {
		errs := checkBuilderPinExceptionUses(exceptions, map[string]map[string]int{reference: {use: tc.seen}})
		if gotErr := len(errs) > 0; gotErr != tc.wantErr {
			t.Errorf("one declared use seen %d times: errors %v, want error %v", tc.seen, errs, tc.wantErr)
		}
	}
}

func TestBuilderPinFieldPaths(t *testing.T) {
	registry := strings.Join([]string{
		"sources:",                     // 1
		"  a:",                         // 2
		"    toolchainImagesByArch:",   // 3
		"      amd64: golang@sha256:1", // 4
		"  b:",                         // 5
		"    toolchainImagesByArch:",   // 6
		"      amd64: golang@sha256:1", // 7
		"    buildCommand:",            // 8
		"    - |",                      // 9
		"      FROM golang@sha256:1",   // 10
	}, "\n")
	lock := "{\n  \"routes\": [\n    {\"goImage\": \"golang@sha256:1\"},\n    {\"goImage\": \"golang@sha256:1\"}\n  ]\n}\n"
	for _, tc := range []struct {
		name, content string
		line          int
		want          string
	}{
		{"registry.yaml", registry, 4, "sources.a.toolchainImagesByArch.amd64"},
		{"registry.yaml", registry, 7, "sources.b.toolchainImagesByArch.amd64"},
		{"registry.yaml", registry, 10, "sources.b.buildCommand[0]"},
		{"lock.json", lock, 3, "routes[0].goImage"},
		{"lock.json", lock, 4, "routes[1].goImage"},
	} {
		paths := builderPinFieldPaths(tc.name, []byte(tc.content))
		if tc.line >= len(paths) || paths[tc.line] != tc.want {
			t.Errorf("%s line %d: field paths %q, want %q", tc.name, tc.line, paths, tc.want)
		}
	}
	if paths := builderPinFieldPaths("build.sh.tmpl", []byte("sdk=golang@sha256:1\n")); paths != nil {
		t.Errorf("a shell template has field paths %q, want none", paths)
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
			rel = filepath.ToSlash(rel)
			paths := builderPinFieldPaths(rel, content)
			for i, text := range strings.Split(string(content), "\n") {
				line := i + 1
				use := rel
				if paths != nil {
					use += "#" + paths[line]
				}
				for _, match := range builderPinPattern.FindAllStringSubmatch(text, -1) {
					pins = append(pins, newBuilderImagePin(rel, use, line, match))
				}
			}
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

// builderPinFieldPaths maps each line of a YAML or JSON file to the field path
// of the last value that starts on or before it, such as
// sources.nvsentinel.toolchainImagesByArch.amd64 or routes[0].goImage. A pin
// inside a block scalar belongs to that scalar. It returns nil for other files
// and for files that do not parse, whose pins are identified by file alone.
func builderPinFieldPaths(name string, content []byte) []string {
	switch filepath.Ext(name) {
	case ".yaml", ".yml", ".json":
	default:
		return nil
	}
	paths := make([]string, bytes.Count(content, []byte("\n"))+2)
	decoder := yaml.NewDecoder(bytes.NewReader(content))
	for document := 0; ; document++ {
		var node yaml.Node
		err := decoder.Decode(&node)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil
		}
		prefix := ""
		if document > 0 {
			prefix = fmt.Sprintf("document%d", document)
		}
		recordBuilderPinFieldPaths(&node, prefix, paths)
	}
	for line := 1; line < len(paths); line++ {
		if paths[line] == "" {
			paths[line] = paths[line-1]
		}
	}
	return paths
}

func recordBuilderPinFieldPaths(node *yaml.Node, path string, paths []string) {
	switch node.Kind {
	case yaml.DocumentNode:
		for _, child := range node.Content {
			recordBuilderPinFieldPaths(child, path, paths)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(node.Content); i += 2 {
			field := node.Content[i].Value
			if path != "" {
				field = path + "." + field
			}
			recordBuilderPinFieldPaths(node.Content[i+1], field, paths)
		}
	case yaml.SequenceNode:
		for i, child := range node.Content {
			recordBuilderPinFieldPaths(child, fmt.Sprintf("%s[%d]", path, i), paths)
		}
	case yaml.ScalarNode:
		if node.Line > 0 && node.Line < len(paths) {
			paths[node.Line] = path
		}
	}
}
