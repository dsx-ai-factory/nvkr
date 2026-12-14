// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The IMDS integration advances only the shared OS and SPIRE source roles.
// Other releases and explicitly frozen overlay selections remain independent.
const (
	nvkeIMDSCommit = "643e5eb773a5d9834564089461403e1c16f37b64"
	nvkeIMDSTree   = "d6a2a3af5ac4cced018a17663bfeb0b02601413e"
	nvkeIMDSEpoch  = int64(1796146786)
)

// The provisioned-provider chart and seed PostgreSQL 0.1.2 both postdate v0.24.1.
const nvkeProvisionedChartSource = "nvke-provisioned-provider"

// The maintained NVKE release, and the earlier release that frozen local-KVM
// and TCG overlay copies retain until their own reviewed change.
const (
	nvkeReleaseTag    = "v0.24.1"
	nvkeReleaseCommit = "9261977adfa370f69f818b064e8071af3af3016e"
	nvkeReleaseTree   = "d823c40b0a0f1d60d5d572fdccac2a2b7932ef18"
	nvkeReleaseEpoch  = int64(1796408111)

	nvkeFrozenTag    = "v0.23.0"
	nvkeFrozenCommit = "2cfd00081b468d85a4894ec17e9deac13c9d8169"
	nvkeFrozenTree   = "a377abf5f0d584db9c86cc9981b2fdaa8bb4ac53"
	nvkeFrozenEpoch  = int64(1793236039)
)

func TestNVKEReleasePinsStayAligned(t *testing.T) {
	// Only management builds NKTP, from its independent 0.3.0 source. NVKE
	// installs NKTP 0.2.0 from NGC, which its pin set acquires for the release
	// and the demos.
	buildsNKTP := map[string]int{"nvke": 1}
	for _, directory := range []string{
		"nvke", "node-images", "tools", "runtime-dependencies",
	} {
		t.Run(directory, func(t *testing.T) {
			root := filepath.Join("../../../inputs/catalogs", directory)
			bound, err := BindContext(t.Context(), Dir(root))
			if err != nil {
				t.Fatal(err)
			}
			registry, err := readRegistry(bound)
			if err != nil {
				t.Fatal(err)
			}
			lock, err := LoadLockContext(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			if directory == "nvke" {
				const provider = "cluster-api-provider-provisioned-chart"
				const seed = "seed-postgresql-chart"
				const runtime = "provisioned-provider-chart-runtime"
				source := registry.Sources[nvkeProvisionedChartSource]
				pin := lock.Pins[nvkeProvisionedChartSource]
				if strings.TrimSuffix(source.Repo, ".git") != "https://github.com/dsx-ai-factory/nvke" ||
					source.Constraint != "" || source.TagPrefix != "" || !fullSHA.MatchString(pin.Commit) || pin.Tag != pin.Commit {
					t.Fatalf("%s must use an NVKE commit pin: source=%+v pin=%+v", nvkeProvisionedChartSource, source, pin)
				}
				var consumers []string
				for name, component := range registry.Components {
					if component.Source == nvkeProvisionedChartSource {
						consumers = append(consumers, name)
					}
				}
				slices.Sort(consumers)
				if want := []string{provider, runtime, seed}; !slices.Equal(consumers, want) {
					t.Fatalf("%s consumers: got %v, want %v", nvkeProvisionedChartSource, consumers, want)
				}
				for _, chart := range []string{provider, seed} {
					if got := registry.Components[chart].ToolchainTool; got != runtime {
						t.Fatalf("%s toolchainTool: got %q, want %q", chart, got, runtime)
					}
				}
				if recipe := registry.Components[seed].SourceRecipe; recipe == nil || recipe.CommitVersion != "0.1.2" {
					t.Fatalf("%s must package chart version 0.1.2", seed)
				}
			}
			nktpSources := 0
			for name, source := range registry.Sources {
				pin := lock.Pins[name]
				switch strings.TrimSuffix(source.Repo, ".git") {
				case "https://github.com/dsx-ai-factory/nvke":
					if directory == "nvke" && name == nvkeProvisionedChartSource {
						break // The chart-only commit pin is checked above.
					}
					tag, commit := nvkeReleaseTag, nvkeReleaseCommit
					tree, epoch := nvkeReleaseTree, nvkeReleaseEpoch
					// Remove this exact source-name exception once an NVKE rc includes
					// https://github.com/dsx-ai-factory/nvke/pull/2419.
					if directory == "node-images" && slices.Contains([]string{"nvke-os", "nvke-spire-agent-source"}, name) {
						tag, commit, tree, epoch = nvkeIMDSCommit, nvkeIMDSCommit, nvkeIMDSTree, nvkeIMDSEpoch
					}
					// The release composer ignores this extra binding. Its source
					// predates the package, so sysconfig has an independent exact pin.
					// Remove the exception once the release source includes the package;
					// track its introduction at https://github.com/dsx-ai-factory/nvkr/pull/812.
					if directory == "node-images" && name == "nvke-node-sysconfig-source" {
						tag, commit = "311ece44506be3e38da87596a956dd5f239986eb", "311ece44506be3e38da87596a956dd5f239986eb"
						tree, epoch = "7477a543a464a5c5e5e1970340a5e23056ffbbe8", 1796866983
					}
					if source.Constraint != nvkeReleaseTag || source.TagPrefix != "" || pin.Tag != tag || pin.Commit != commit || pin.TreeHash != tree || pin.SourceDateEpoch != epoch {
						t.Fatalf("%s must select the complete reviewed NVKE identity %s: constraint=%q tagPrefix=%q pin=%+v", name, tag, source.Constraint, source.TagPrefix, pin)
					}
				case "https://github.com/dsx-ai-factory/nvke-telemetry-pipeline":
					nktpSources++
					if name != "management-nktp" {
						t.Fatalf("%s builds NKTP from source; only management may, and NVKE installs NKTP from NGC", name)
					}
					if directory != "nvke" || source.Constraint != "0.3.0" || source.TagPrefix != "nktp/v" || pin.Tag != "nktp/v0.3.0" || pin.Commit != "d5b5e59594735cc510eeaed1c4030d32ac96271a" || pin.TreeHash != "db8d9552d9cf8852a24d7b321d6f970848a6430c" || pin.SourceDateEpoch != 1795038721 {
						t.Fatalf("management NKTP must retain its independent 0.3.0 identity: %+v", pin)
					}
				default:
					continue
				}
				for component, producer := range registry.Components {
					if producer.Source == name && producer.Prebuilt != nil && producer.Prebuilt.Image != "" && lock.Artifacts[component].Tag != pin.Tag {
						t.Fatalf("%s artifact selection must follow source %s at %s", component, name, pin.Tag)
					}
				}
			}
			want := buildsNKTP[directory]
			if nktpSources != want {
				t.Fatalf("%s selects %d NKTP sources, want %d", directory, nktpSources, want)
			}
		})
	}
}

func TestSeedPostgreSQLPackaging(t *testing.T) {
	const root = "../../../inputs/catalogs/nvke"
	bound, err := BindContext(t.Context(), Dir(root))
	if err != nil {
		t.Fatal(err)
	}
	registry, err := readRegistry(bound)
	if err != nil {
		t.Fatal(err)
	}
	lock, err := LoadLockContext(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	images, err := LoadLockContext(t.Context(), "../../../inputs/catalogs/runtime-dependencies")
	if err != nil {
		t.Fatal(err)
	}
	parent := images.Artifacts["seed-postgresql-image"].ImageParentDigest
	pin := lock.Pins[nvkeProvisionedChartSource]
	// Match the argument count as well as the text: no expected operand contains spaces.
	// Native management checks inspect the actual archive from the pinned tree.
	const helm = `#!/bin/sh
case "$#:$*" in
  "3:show chart controller/deploy/charts/postgresql") printf '%s\n' "$METADATA" ;;
  "5:show values controller/deploy/charts/postgresql --jsonpath {.image.digest}") printf '%s\n' "$DIGEST" ;;
  "4:package controller/deploy/charts/postgresql --destination charts") printf '%s\n' "$*" > packaged ;;
  *) printf 'unexpected helm arguments: %s\n' "$*" >&2; exit 2 ;;
esac
`
	const metadata = "name: postgresql\nversion: 0.1.2"
	const invalidChart = "expected dependency-free postgresql"
	for _, tc := range []struct{ name, version, metadata, entry, digest, refusal string }{
		{"pinned", "0.1.2", metadata, "", parent, ""},
		{"wrong stream", "0.1.3", metadata, "", parent, invalidChart + " 0.1.3"},
		{"wrong name", "0.1.2", "name: postgres\nversion: 0.1.2", "", parent, invalidChart},
		{"dependency", "0.1.2", metadata + "\ndependencies:\n- name: other", "", parent, invalidChart},
		{"dependency lock", "0.1.2", metadata, "Chart.lock", parent, invalidChart},
		{"vendored charts", "0.1.2", metadata, "charts", parent, invalidChart},
		{"changed image", "0.1.2", metadata, "", "sha256:" + strings.Repeat("f", 64), "image differs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recipe := *registry.Components["seed-postgresql-chart"].SourceRecipe
			recipe.CommitVersion = tc.version
			c := Component{FromSource: true, Tag: pin.Tag, Commit: pin.Commit, SourceRecipe: &recipe}
			argv, path, err := c.renderedSourceRecipe()
			if err != nil || path != "charts/postgresql-"+tc.version+".tgz" {
				t.Fatalf("rendered artifact %q, error %v", path, err)
			}
			dir := t.TempDir()
			chart := filepath.Join(dir, "controller/deploy/charts/postgresql")
			if err := os.MkdirAll(chart, 0o700); err != nil {
				t.Fatal(err)
			}
			switch tc.entry {
			case "Chart.lock":
				if err := os.WriteFile(filepath.Join(chart, tc.entry), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			case "charts":
				if err := os.Mkdir(filepath.Join(chart, tc.entry), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dir, "helm"), []byte(helm), 0o700); err != nil {
				t.Fatal(err)
			}
			cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
			cmd.Dir = dir
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"),
				"METADATA="+tc.metadata, "DIGEST="+tc.digest)
			output, err := cmd.CombinedOutput()
			args, readErr := os.ReadFile(filepath.Join(dir, "packaged"))
			if tc.refusal != "" {
				if err == nil || !strings.Contains(string(output), tc.refusal) || !os.IsNotExist(readErr) {
					t.Fatalf("expected refusal before packaging: %s (%v, %v)", output, err, readErr)
				}
			} else if err != nil || readErr != nil || string(args) != "package controller/deploy/charts/postgresql --destination charts\n" {
				t.Fatalf("expected unmodified chart: %q %s (%v, %v)", args, output, err, readErr)
			}
		})
	}
}

func TestNVKEOverlayPinsStayAligned(t *testing.T) {
	paths, err := filepath.Glob("../../../inputs/catalogs/node-images/variants/*")
	if err != nil || len(paths) == 0 {
		t.Fatalf("enumerate overlays: %v", err)
	}
	for _, path := range paths {
		t.Run(filepath.Base(path), func(t *testing.T) {
			overlay, err := LoadOverlayContext(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			// Source-role copies follow the release; frozen copies keep their reviewed pins.
			tag, commit := nvkeFrozenTag, nvkeFrozenCommit
			tree, epoch := nvkeFrozenTree, nvkeFrozenEpoch
			if filepath.Base(path) == "ubuntu24.json" {
				tag, commit, tree, epoch = nvkeReleaseTag, nvkeReleaseCommit, nvkeReleaseTree, nvkeReleaseEpoch
			}
			if filepath.Base(path) == "current-main-doca-ovs.json" {
				if overlay.Name != "nvke-current-main-doca-ovs" || len(overlay.Components) != 1 || overlay.Components["nvke-image-inputs"].Component == nil {
					t.Fatal("current-main DOCA overlay must replace only image composition")
				}
				// This reviewed Git revision is the static baseline for the
				// nightly-only overlay. Runtime source selection rebinds it.
				tag, commit = "82c8b7e8a3d4fa0ca301cb8eead4a6abea043755", "82c8b7e8a3d4fa0ca301cb8eead4a6abea043755"
				tree, epoch = "94b1b7a18148ef98bdc1bee6118cdcdcf2632df5", 1793307557
			}
			for name, replacement := range overlay.Components {
				c := replacement.Component
				if c == nil || strings.TrimSuffix(c.Repo, ".git") != "https://github.com/dsx-ai-factory/nvke" {
					continue
				}
				wantTag, wantCommit, wantTree, wantEpoch := tag, commit, tree, epoch
				// Remove this nvke-os source binding exception once an NVKE rc includes
				// https://github.com/dsx-ai-factory/nvke/pull/2419.
				if filepath.Base(path) == "diagnostic-arm64-kvm.yaml" && name == "nvke-node-image-diagnostic" {
					wantTag, wantCommit, wantTree, wantEpoch = nvkeIMDSCommit, nvkeIMDSCommit, nvkeIMDSTree, nvkeIMDSEpoch
				}
				if filepath.Base(path) == "ubuntu24.json" {
					// These source-bound copies follow nvke-os. DOCA keeps its
					// own source pin, and frozen overlays keep their reviewed pins.
					// Remove this exception once an NVKE rc includes
					// https://github.com/dsx-ai-factory/nvke/pull/2419.
					switch name {
					case "nvke-agent", "nvke-node-fde-amd64", "nvke-node-fde-arm64", "nvke-node-image", "nvke-node-image-amd64":
						wantTag, wantCommit, wantTree, wantEpoch = nvkeIMDSCommit, nvkeIMDSCommit, nvkeIMDSTree, nvkeIMDSEpoch
					}
				}
				if c.Tag != wantTag || c.Commit != wantCommit || c.TreeHash != wantTree || c.SourceDate != wantEpoch {
					t.Fatalf("%s replaces the reviewed %s source identity", name, wantTag)
				}
			}
		})
	}
}

// The maintained NVKE release's image-input composer requires a doca-ovs archive whose debs
// match the image's Ubuntu series.
func TestNVKEImageInputsSelectSeriesDOCAOVS(t *testing.T) {
	for _, directory := range []string{"node-images"} {
		t.Run(directory, func(t *testing.T) {
			bound, err := BindContext(t.Context(), Dir(filepath.Join("../../../inputs/catalogs", directory)))
			if err != nil {
				t.Fatal(err)
			}
			registry, err := readRegistry(bound)
			if err != nil {
				t.Fatal(err)
			}
			if got := registry.Components["nvke-image-inputs"].Materials["doca-ovs"]; got != "nvke-doca-ovs" {
				t.Fatalf("image inputs bind doca-ovs to %q", got)
			}
			if got := registry.Components["nvke-doca-ovs"].Source; got != "nvke-doca-ovs-source" {
				t.Fatalf("DOCA producer selects source %q", got)
			}
			vendor := strings.Join(registry.Sources["nvke-doca-ovs-source"].VendorCommand, "\n")
			if !strings.Contains(vendor, "make -C os-image/packages/doca-ovs debs") || !strings.Contains(vendor, "UBUNTU_SERIES=26.04") {
				t.Fatal("release DOCA source must stage NVKE's locked Ubuntu 26.04 debs")
			}
		})
	}
	overlay, err := LoadOverlayContext(t.Context(), "../../../inputs/catalogs/node-images/variants/ubuntu24.json")
	if err != nil {
		t.Fatal(err)
	}
	replacement := overlay.Components["nvke-doca-ovs"].Component
	if replacement == nil || !strings.Contains(strings.Join(replacement.VendorCommand, "\n"), "UBUNTU_SERIES=24.04") {
		t.Fatal("Ubuntu 24 images must stage the 24.04 DOCA debs")
	}
}

func TestNVKERetainedCompilerRejectsBadAcquisition(t *testing.T) {
	sha256sum, err := exec.LookPath("sha256sum")
	if err != nil {
		t.Skip("compiler acquisition requires sha256sum")
	}
	bound, err := BindContext(t.Context(), Dir("../../../inputs/catalogs/node-images"))
	if err != nil {
		t.Fatal(err)
	}
	registry, err := readRegistry(bound)
	if err != nil {
		t.Fatal(err)
	}
	overlay, err := LoadOverlayContext(t.Context(), "../../../inputs/catalogs/node-images/variants/ubuntu24.json")
	if err != nil {
		t.Fatal(err)
	}
	vendors := map[string][]string{
		"native":   registry.Sources["nvke-os"].VendorCommand,
		"ubuntu24": overlay.Components["nvke-agent"].Component.VendorCommand,
	}
	for _, name := range []string{"nvke-node-fde-amd64", "nvke-node-fde-arm64", "nvke-node-image", "nvke-node-image-amd64"} {
		vendors["ubuntu24/"+name] = overlay.Components[name].Component.VendorCommand
	}
	diagnostic, err := LoadOverlayContext(t.Context(), "../../../inputs/catalogs/node-images/variants/diagnostic-arm64-kvm.yaml")
	if err != nil {
		t.Fatal(err)
	}
	vendors["diagnostic-arm64"] = diagnostic.Components["nvke-node-image-diagnostic"].Component.VendorCommand
	for directory, vendor := range vendors {
		for _, arch := range []string{"x86_64", "aarch64", "unsupported"} {
			t.Run(directory+"/"+arch, func(t *testing.T) {
				command := append([]string(nil), vendor...)
				_, compiler, found := strings.Cut(command[2], "# Retain the source-required compiler;")
				if !found {
					t.Fatal("missing retained compiler")
				}
				_, compiler, _ = strings.Cut(compiler, "\n")
				command[2] = compiler
				root := t.TempDir()
				bin := filepath.Join(root, "bin")
				if err := os.Mkdir(bin, 0700); err != nil {
					t.Fatal(err)
				}
				for name, body := range map[string]string{
					"uname":     "#!/bin/sh\necho " + arch + "\n",
					"curl":      "#!/bin/sh\nprintf '%s\\n' \"$@\" > curl-args\nprintf corrupt > .nvkr-tools/go.tar.gz\n",
					"tar":       "#!/bin/sh\ntouch extracted\nexit 99\n",
					"sha256sum": "#!/bin/sh\ncat > checksum-input\nexec \"$REAL_SHA256SUM\" \"$@\" < checksum-input\n",
				} {
					if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0700); err != nil {
						t.Fatal(err)
					}
				}
				cmd := exec.CommandContext(t.Context(), command[0], command[1:]...)
				cmd.Dir = root
				cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "REAL_SHA256SUM="+sha256sum)
				output, err := cmd.CombinedOutput()
				if err == nil {
					t.Fatalf("invalid compiler acquisition succeeded: %s", output)
				}
				if _, err := os.Stat(filepath.Join(root, "extracted")); !os.IsNotExist(err) {
					t.Fatal("extracted compiler before verifying its checksum")
				}
				if arch == "unsupported" && !strings.Contains(string(output), "Unsupported Go execution architecture") {
					t.Fatalf("unexpected failure: %s", output)
				}
				if arch != "unsupported" && !strings.Contains(string(output), "did NOT match") {
					t.Fatalf("checksum was not checked: %s", output)
				}
				if arch != "unsupported" {
					wantChecksum := map[string]string{
						"x86_64":  "174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91",
						"aarch64": "6646f0fca41f88090aef3ebbfc2b93a80b33c329f16f8a140302809eea0ebbdb",
					}[arch]
					checksum, err := os.ReadFile(filepath.Join(root, "checksum-input"))
					if err != nil || string(checksum) != wantChecksum+"  .nvkr-tools/go.tar.gz\n" {
						t.Fatalf("compiler checksum input = %q, %v", checksum, err)
					}
					goArch := map[string]string{"x86_64": "amd64", "aarch64": "arm64"}[arch]
					args, err := os.ReadFile(filepath.Join(root, "curl-args"))
					if err != nil || !strings.Contains(string(args), "https://go.dev/dl/go1.27.5.linux-"+goArch+".tar.gz\n") {
						t.Fatalf("compiler acquisition must match the pinned source's Go requirement and execution architecture: %s (%v)", args, err)
					}
				}
			})
		}
	}
}
