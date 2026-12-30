// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package buildgraph_test

import (
	"archive/tar"
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/buildgraph"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

const imdsAgent = "dsx-imds-node-attestor-agent"

func TestNVKEIMDSSharedProducer(t *testing.T) {
	standalone, err := catalog.LoadContext(t.Context(), catalog.Dir("../../../inputs/catalogs/nvidia-workload-identity"))
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := catalog.LoadContext(t.Context(), catalog.Dir("../../../inputs/catalogs/node-images"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(nodes.Components[imdsAgent], standalone.Components[imdsAgent]) {
		t.Fatal("disk material differs from the independently pinned WLI producer")
	}
	if got := nodes.Components["nvke-spire-agent"].Materials; !reflect.DeepEqual(got, map[string]string{"imds-agent": imdsAgent}) {
		t.Fatalf("package material = %v", got)
	}
	if nodes.Components["nvke-image-inputs"].Materials["spire-agent"] != "nvke-spire-agent" {
		t.Fatal("image inputs lost their package edge")
	}
	for _, source := range nodes.Sources {
		if strings.Contains(strings.Join(source.VendorCommand, "\n"), "/nvkr/inputs/materials/imds-agent") {
			t.Fatal("vendor preparation consumes a runtime material")
		}
	}
}

// Execute the catalog's actual package adapter against controlled source/package
// fixtures. This proves input forwarding and embedded-byte verification, not an
// NVKE package build, guest boot or SPIRE attestation.
func TestNVKEIMDSPackageAdapter(t *testing.T) {
	sha256sum, err := exec.LookPath("sha256sum")
	if err != nil {
		t.Skip("package adapter requires sha256sum")
	}
	cat, err := catalog.LoadContext(t.Context(), catalog.Dir("../../../inputs/catalogs/node-images"))
	if err != nil {
		t.Fatal(err)
	}
	command, _, found := strings.Cut(cat.Components["nvke-spire-agent"].BuildCommand[2], "\ntar --sort=name")
	if !found {
		t.Fatal("package adapter lost its final deterministic archive step")
	}
	for _, arch := range []string{"amd64", "arm64"} {
		for _, variant := range []string{"included", "omitted", "substituted", "non-executable", "missing input", "symlink input", "wrong bundle path", "wrong package path", "wrong Package", "wrong Architecture", "wrong Version"} {
			t.Run(arch+"/"+variant, func(t *testing.T) {
				root := t.TempDir()
				write := func(name string, data []byte, mode os.FileMode) {
					t.Helper()
					name = filepath.Join(root, name)
					if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(name, data, mode); err != nil {
						t.Fatal(err)
					}
				}
				materialBytes := []byte("controlled IMDS executable for " + arch)
				if variant == "symlink input" {
					write("inputs/materials/target", materialBytes, 0400)
					if err := os.Symlink("target", filepath.Join(root, "inputs/materials/imds-agent")); err != nil {
						t.Fatal(err)
					}
				} else if variant != "missing input" {
					write("inputs/materials/imds-agent", materialBytes, 0400)
				}
				write("make/tool-versions.mk", nil, 0600)
				write("os-image/files/fixture", nil, 0600)
				write("os-image/packages/spire-agent/Makefile", []byte(`.PHONY: bundle
bundle:
	@test "$(ARCH)" = "$(IMDS_AGENT_ARCH)"
	@test "$(IMDS_AGENT_SHA256)" = "$(EXPECTED_IMDS_SHA256)"
	@test -f "$(IMDS_AGENT_FILE)"
	@mkdir -p "dist/$(SPIRE_VERSION)+tpm$(TPM_PLUGIN_VERSION)/$(ARCH)"
	@printf 'bundle-ready-%s' "$(ARCH)" > "dist/$(SPIRE_VERSION)+tpm$(TPM_PLUGIN_VERSION)/$(ARCH)/bundle-ready"
`), 0600)
				write("os-image/packages/spire-agent/packaging/build-deb.sh", []byte(`#!/bin/sh
set -eu
test "$DEB_REVISION" = 5
test "$1" = "$IMDS_AGENT_ARCH"
test "$IMDS_AGENT_SHA256" = "$EXPECTED_IMDS_SHA256"
test "$(cat "$2/bundle-ready")" = "bundle-ready-$IMDS_AGENT_ARCH"
cp "$2/bundle-ready" "$3/spire-agent.deb"
`), 0700)
				var archive bytes.Buffer
				writer := tar.NewWriter(&archive)
				if variant != "omitted" {
					payload := materialBytes
					if variant == "substituted" {
						payload = []byte("different package executable")
					}
					mode := int64(0755)
					if variant == "non-executable" {
						mode = 0644
					}
					if err := writer.WriteHeader(&tar.Header{Name: "./usr/local/lib/spire-agent/" + imdsAgent, Mode: mode, Size: int64(len(payload))}); err != nil {
						t.Fatal(err)
					}
					if _, err := writer.Write(payload); err != nil {
						t.Fatal(err)
					}
				}
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				write("package.tar", archive.Bytes(), 0600)
				write("tools/sha256sum", []byte("#!/bin/sh\ntouch hash-entered\nexec \"$REAL_SHA256SUM\" \"$@\"\n"), 0700)
				write("tools/dpkg-deb", []byte(`#!/bin/sh
set -eu
test "$2" = "$EXPECTED_PACKAGE"
test "$(cat "$2")" = "bundle-ready-$IMDS_AGENT_ARCH"
if test "$1" = --field; then
  if test "$VARIANT" = "wrong $3"; then
    printf '%s\n' incorrect
    exit 0
  fi
  case "$3" in
    Package) echo spire-agent ;;
    Architecture) echo "$IMDS_AGENT_ARCH" ;;
    Version) echo 1.14.1+tpm1.9.0-5 ;;
    *) exit 1 ;;
  esac
  exit 0
fi
test "$1" = --fsys-tarfile
cat "$PACKAGE_TAR"
`), 0700)
				adapter := command
				if variant == "wrong bundle path" {
					adapter = strings.ReplaceAll(adapter, "/src/nvkr-output/work/os-image/packages/spire-agent/dist/", "/src/os-image/packages/spire-agent/dist/")
				}
				if variant == "wrong package path" {
					adapter = strings.ReplaceAll(adapter, `"${packages[0]}"`, `"/src/wrong.deb"`)
				}
				script := strings.NewReplacer("/src", root, "/nvkr/inputs", filepath.Join(root, "inputs"), "{{.Arch}}", arch).Replace(adapter)
				cmd := exec.CommandContext(t.Context(), "bash", "-ec", script)
				cmd.Dir = root
				cmd.Env = append(os.Environ(), "PATH="+filepath.Join(root, "tools")+string(os.PathListSeparator)+os.Getenv("PATH"), "PACKAGE_TAR="+filepath.Join(root, "package.tar"), "EXPECTED_PACKAGE="+filepath.Join(root, "nvkr-output/spire-agent/spire-agent.deb"), "EXPECTED_IMDS_SHA256="+strings.TrimPrefix(pipeline.FileDigest(materialBytes), "sha256:"))
				cmd.Env = append(cmd.Env, "REAL_SHA256SUM="+sha256sum, "VARIANT="+variant)
				output, err := cmd.CombinedOutput()
				if (err == nil) != (variant == "included") {
					t.Fatalf("package adapter: %v\n%s", err, output)
				}
				if variant == "missing input" || variant == "symlink input" {
					if _, err := os.Stat(filepath.Join(root, "hash-entered")); !os.IsNotExist(err) {
						t.Fatal("invalid input passed the pre-hash file guards")
					}
				}
			})
		}
	}
}

// Exercise the real maintained selections for both architectures, plain/FDE and
// Ubuntu releases. Graph contracts do not establish package or attestation runs.
func TestNVKEIMDSDiskClosure(t *testing.T) {
	base, err := catalog.LoadContext(t.Context(), catalog.Dir("../../../inputs/catalogs/node-images"))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"disks.yaml", "disks-ubuntu24.yaml"} {
		doc, err := definition.LoadDefinition(t.Context(), filepath.Join("../../../inputs/definitions/nvke", file))
		if err != nil {
			t.Fatal(err)
		}
		for _, output := range doc.Outputs {
			t.Run(output.Name, func(t *testing.T) {
				var overlays []catalog.Overlay
				for _, relative := range output.Catalog.Overlays {
					overlay, err := catalog.LoadOverlayContext(t.Context(), filepath.Join("../../../inputs/definitions/nvke", relative))
					if err != nil {
						t.Fatal(err)
					}
					overlays = append(overlays, overlay)
				}
				stack, err := catalog.ApplyStack(base, overlays...)
				if err != nil {
					t.Fatal(err)
				}
				selection := buildgraph.Selection{Components: output.Components, Platform: output.Platform, OutputFormat: output.Format}
				resolved, err := buildgraph.Resolve(stack.Catalog, selection)
				if err != nil {
					t.Fatal(err)
				}
				root, err := buildgraph.DiskRootName(resolved.Components)
				if err != nil {
					t.Fatal(err)
				}
				graph, err := buildgraph.CompileWithRuntimeTools(resolved, map[string]execution.HostPlatform{root: execution.HostPlatform(output.Platform)}, fixtureRuntimeProducers(resolved))
				if err != nil {
					t.Fatal(err)
				}
				var agent, pkg ir.Node
				count := 0
				for _, node := range graph.Nodes {
					if node.Kind == ir.KindBuild && node.Component == imdsAgent {
						agent = node
						count++
					}
					if node.Kind == ir.KindBuild && node.Component == "nvke-spire-agent" {
						pkg = node
					}
				}
				arch := strings.TrimPrefix(output.Platform, "linux/")
				if count != 1 || agent.Toolchain != base.Components[imdsAgent].ToolchainImages[arch] {
					t.Fatalf("expected one native WLI producer, count=%d toolchain=%s", count, agent.Toolchain)
				}
				if len(pkg.Materials) != 1 || pkg.Materials[0] != (ir.MaterialBinding{Binding: "imds-agent", Component: imdsAgent, Producer: agent.ID}) || !slices.Contains(pkg.Needs, agent.ID) {
					t.Fatalf("package lost its exact material edge: %+v", pkg.Materials)
				}
				selection.Components = slices.DeleteFunc(slices.Clone(selection.Components), func(name string) bool { return name == imdsAgent })
				if got, err := buildgraph.Resolve(stack.Catalog, selection); got != nil || wliCode(err) != e.CodeInvalidCatalog {
					t.Fatalf("omitted material closure = %v, %v", got, err)
				}
				component := stack.Catalog.Components[imdsAgent]
				opposite := "linux/amd64"
				if output.Platform == opposite {
					opposite = "linux/arm64"
				}
				component.Platforms = []string{opposite}
				stack.Catalog.Components[imdsAgent] = component
				selection.Components = output.Components
				if got, err := buildgraph.Resolve(stack.Catalog, selection); got != nil || wliCode(err) != e.CodeEngineCapability || !strings.Contains(err.Error(), imdsAgent) || !strings.Contains(err.Error(), "does not support target") {
					t.Fatalf("wrong-platform material = %v, %v", got, err)
				}
			})
		}
	}
}
