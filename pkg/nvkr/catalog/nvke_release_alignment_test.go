// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The provisioned-provider and seed PostgreSQL charts retain their independently reviewed
// commit pin. Migrating their packaging stream to the maintained release is a separate change.
const nvkeProvisionedChartSource = "nvke-provisioned-provider"

// Local-KVM and TCG overlays retain this release until their own reviewed change.
const (
	nvkeFrozenTag    = "v0.23.0"
	nvkeFrozenCommit = "2cfd00081b468d85a4894ec17e9deac13c9d8169"
	nvkeFrozenTree   = "a377abf5f0d584db9c86cc9981b2fdaa8bb4ac53"
	nvkeFrozenEpoch  = int64(1793236039)
)

func nvkeReleasePin(t *testing.T) Pin {
	t.Helper()
	lock, err := LoadLockContext(t.Context(), "../../../inputs/catalogs/nvke")
	if err != nil {
		t.Fatal(err)
	}
	pin := lock.Pins["nvke"]
	if !strings.HasPrefix(pin.Tag, "v") || !exactPinSetVersion(pin.Tag) {
		t.Fatalf("expected a tagged NVKE release, got %+v", pin)
	}
	return pin
}

func TestNVKEReleasePinsStayAligned(t *testing.T) {
	release := nvkeReleasePin(t)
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
			if directory == "node-images" {
				for _, name := range []string{"nvke-node-sysconfig", "nvke-node-boot", "nvke-node-identity"} {
					if registry.Components[name].Source != "nvke-node-sysconfig-source" {
						t.Fatalf("%s must select the release-aligned OS-config source", name)
					}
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
					if source.Constraint != release.Tag || source.TagPrefix != "" || pin.Tag != release.Tag ||
						pin.Commit != release.Commit || pin.TreeHash != release.TreeHash || pin.SourceDateEpoch != release.SourceDateEpoch {
						t.Fatalf("%s must select NVKE %+v: constraint=%q tagPrefix=%q pin=%+v", name, release, source.Constraint, source.TagPrefix, pin)
					}
				case "https://github.com/dsx-ai-factory/nvke-telemetry-pipeline":
					nktpSources++
					if name != "management-nktp" {
						t.Fatalf("%s builds NKTP from source; only management may, and NVKE installs NKTP from NGC", name)
					}
					if directory != "nvke" || source.TagPrefix != "nktp/v" || !exactPinSetVersion(source.Constraint) || pin.Tag != source.QualifiedTag(source.Constraint) {
						t.Fatalf("management NKTP must select its own release %q: %+v", source.Constraint, pin)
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
	release := nvkeReleasePin(t)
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
			// Frozen image builds must retain the matching composer, whose fixed
			// binding set predates the three OS configuration packages.
			switch filepath.Base(path) {
			case "nvidia-tcg.json", "nvidia-local-kvm.json", "upstream-local-kvm.json", "native-local-kvm.json", "current-main-doca-ovs.json":
				composer := overlay.Components["nvke-image-inputs"].Component
				if composer == nil {
					t.Fatal("frozen image overlay must pin its matching composer")
				}
				for _, binding := range []string{"nvke-node-boot", "nvke-node-identity", "nvke-node-sysconfig"} {
					if _, ok := composer.Materials[binding]; ok {
						t.Fatalf("older composer does not consume %s", binding)
					}
				}
			}
			// Source-role copies follow the release; frozen copies keep their reviewed pins.
			tag, commit := nvkeFrozenTag, nvkeFrozenCommit
			tree, epoch := nvkeFrozenTree, nvkeFrozenEpoch
			if filepath.Base(path) == "ubuntu24.json" || filepath.Base(path) == "nvidia-amd64-kvm.json" {
				tag, commit, tree, epoch = release.Tag, release.Commit, release.TreeHash, release.SourceDateEpoch
			}
			// Replacing only the disk keeps the base composer, so its fixes reach the nightly.
			if filepath.Base(path) == "nvidia-amd64-kvm.json" && (len(overlay.Components) != 1 || overlay.Components["nvke-node-image-amd64"].Component == nil) {
				t.Fatal("AMD64 KVM overlay must replace only the node image")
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
				// The diagnostic node image is built from the nvke-os source role, so it
				// follows the release. The overlay's other components stay frozen.
				if filepath.Base(path) == "diagnostic-arm64-kvm.yaml" && name == "nvke-node-image-diagnostic" {
					wantTag, wantCommit, wantTree, wantEpoch = release.Tag, release.Commit, release.TreeHash, release.SourceDateEpoch
				}
				if c.Tag != wantTag || c.Commit != wantCommit || c.TreeHash != wantTree || c.SourceDate != wantEpoch {
					t.Fatalf("%s replaces the reviewed %s source identity", name, wantTag)
				}
			}
		})
	}
}

// These replacements feed the default AMD64 Definition's CLI, controller and
// installer. A stale replacement can request a kubeadm package the image lacks,
// even when every base catalog pin is aligned.
func TestNVKENightlyConsumersStayReleaseAligned(t *testing.T) {
	release := nvkeReleasePin(t)
	for _, tc := range []struct {
		directory string
		consumers []string
	}{
		{"nvke", []string{"nvke-controller-native-site", "nvkectl-native-site"}},
		{"tools", []string{"nvke-installer-sources", "nvkectl"}},
	} {
		t.Run(tc.directory, func(t *testing.T) {
			root := filepath.Join("../../../inputs/catalogs", tc.directory)
			base, err := LoadContext(t.Context(), Dir(root))
			if err != nil {
				t.Fatal(err)
			}
			overlay, err := LoadOverlayContext(t.Context(), filepath.Join(root, "variants/nightly-go.json"))
			if err != nil {
				t.Fatal(err)
			}
			stack, err := ApplyStack(base, overlay)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range tc.consumers {
				c := stack.Catalog.Components[name]
				if c.Tag != release.Tag || c.Commit != release.Commit || c.TreeHash != release.TreeHash || c.SourceDate != release.SourceDateEpoch {
					t.Fatalf("%s must select the complete reviewed NVKE identity %s", name, release.Tag)
				}
				// Nightly runtime selection must be able to re-render these
				// stamps for its frozen main commit instead of claiming the release.
				for key, value := range overlay.Components[name].Component.VersionStamp {
					if !strings.Contains(value, "{{.") {
						t.Fatalf("%s stamp %s must retain its runtime source template", name, key)
					}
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

func repositoryGoVersion(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("../../../.go-version")
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

func TestNVKERetainedCompilerRejectsBadAcquisition(t *testing.T) {
	sha256sum, err := exec.LookPath("sha256sum")
	if err != nil {
		t.Skip("compiler acquisition requires sha256sum")
	}
	raw, err := os.ReadFile("../../../toolchains/nvkr-packer/toolchain.lock.json")
	if err != nil {
		t.Fatal(err)
	}
	var lock struct {
		Go struct {
			Version  string
			Archives map[string]string
		}
	}
	if err := json.Unmarshal(raw, &lock); err != nil {
		t.Fatal(err)
	}
	if want := repositoryGoVersion(t); lock.Go.Version != want || want == "" {
		t.Fatalf("Packer Go version = %q, want %q", lock.Go.Version, want)
	}
	sources, err := ReadSourcesContext(t.Context(), Dir("../../../inputs/catalogs/node-images"))
	if err != nil {
		t.Fatal(err)
	}
	overlay, err := LoadOverlayContext(t.Context(), "../../../inputs/catalogs/node-images/variants/ubuntu24.json")
	if err != nil {
		t.Fatal(err)
	}
	vendors := map[string][]string{
		"native":   sources["nvke-os"].VendorCommand,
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
					goArch := map[string]string{"x86_64": "amd64", "aarch64": "arm64"}[arch]
					want := lock.Go.Archives[goArch]
					checksum, err := os.ReadFile(filepath.Join(root, "checksum-input"))
					if err != nil || !digestPinned.MatchString(want) || string(checksum) != strings.TrimPrefix(want, "sha256:")+"  .nvkr-tools/go.tar.gz\n" {
						t.Fatalf("compiler checksum input = %q, want %s (%v)", checksum, want, err)
					}
					args, err := os.ReadFile(filepath.Join(root, "curl-args"))
					url := "https://go.dev/dl/go" + lock.Go.Version + ".linux-" + goArch + ".tar.gz"
					if err != nil || !slices.Contains(strings.Fields(string(args)), url) {
						t.Fatalf("compiler acquisition = %q, want %s (%v)", args, url, err)
					}
				}
			})
		}
	}
}
