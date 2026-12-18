// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package catalog

import (
	"context"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"go.yaml.in/yaml/v3"
)

func TestManagementNKTPImageIndexes(t *testing.T) {
	const root = "../../../inputs/catalogs/"
	management, err := LoadContext(t.Context(), Dir(root+"management-clusters"))
	if err != nil {
		t.Fatal(err)
	}
	type target struct {
		Component  string
		ValuesFile string `yaml:"valuesFile"`
		Write      map[string]string
	}
	var bindings struct {
		Images           map[string]struct{ Targets []target }
		IgnoredArtifacts map[string]yaml.Node `yaml:"ignoredArtifacts"`
	}
	raw := management.Components["management-inventory-amd64"].BindingsContent
	if raw == "" || raw != management.Components["management-inventory-arm64"].BindingsContent {
		t.Fatal("both management inventories must capture the same artifact bindings")
	}
	if err := yaml.Unmarshal([]byte(raw), &bindings); err != nil {
		t.Fatal(err)
	}
	// Pin each image to the exact NKTP values it writes, so swapped or misdirected
	// bindings fail here and not only in the Linux render check.
	const stack = "/opentelemetry-kube-stack/"
	ref := func(path string) map[string]string { return map[string]string{"reference": path} }
	writes := map[string][]map[string]string{
		"nktp-collector-image":          {ref("/otelcol_image/repository"), ref(stack + "opentelemetry-operator/manager/collectorImage/repository")},
		"nktp-kube-state-metrics-image": {ref("/kube-state-metrics/image/repository")},
		"nktp-kubectl-image": {{
			"repository": stack + "cleanupJob/image/repository",
			"digest":     stack + "cleanupJob/image/digest",
			"clearTag":   stack + "cleanupJob/image/tag",
		}, ref("/namespace/labeling/image/repository")},
		"nktp-lgtm-image":             {ref("/otel-lgtm/image/repository")},
		"nktp-metrics-server-image":   {ref("/metrics-server/image/repository")},
		"nktp-node-exporter-image":    {ref("/node-exporter/image/repository")},
		"nktp-operator-image":         {ref(stack + "opentelemetry-operator/manager/image/repository")},
		"nktp-target-allocator-image": {ref("/targetallocator_image/repository"), ref(stack + "opentelemetry-operator/manager/targetAllocatorImage/repository")},
		"spire-test-busybox-image":    {ref(stack + "opentelemetry-operator/testFramework/image/repository")},
	}
	for _, tc := range []struct {
		catalog, prefix string
		images          []string
	}{
		{"nvke", "management-", []string{
			"nktp-collector-image", "nktp-kube-state-metrics-image", "nktp-kubectl-image",
			"nktp-lgtm-image", "nktp-metrics-server-image", "nktp-node-exporter-image",
			"nktp-operator-image", "nktp-target-allocator-image",
		}},
		{"runtime-dependencies", "", []string{"spire-test-busybox-image"}},
	} {
		entries, err := InventoryContext(t.Context(), root+tc.catalog)
		if err != nil {
			t.Fatal(err)
		}
		producers := make(map[string]ComponentDescription)
		for _, entry := range entries {
			if entry.Path == "." {
				for _, producer := range entry.Components {
					producers[producer.Name] = producer
				}
			}
		}
		for _, image := range tc.images {
			t.Run(image, func(t *testing.T) {
				if _, ignored := bindings.IgnoredArtifacts[image]; ignored {
					t.Fatalf("%s must not be ignored", image)
				}
				// Targets are independent, so compare writes as a multiset by contents:
				// each actual write consumes one equal expected write.
				want := slices.Clone(writes[image])
				if len(want) == 0 {
					t.Fatalf("%s has no expected NKTP writes", image)
				}
				for _, target := range bindings.Images[image].Targets {
					if target.Component != "nktp" {
						continue
					}
					if target.ValuesFile != "components/nktp/site-values.yaml" {
						t.Fatalf("%s writes NKTP values file %q", image, target.ValuesFile)
					}
					i := slices.IndexFunc(want, func(write map[string]string) bool { return maps.Equal(write, target.Write) })
					if i < 0 {
						t.Fatalf("%s has unexpected or repeated NKTP write %q", image, target.Write)
					}
					want = slices.Delete(want, i, i+1)
				}
				if len(want) > 0 {
					t.Fatalf("%s is missing NKTP writes %q", image, want)
				}
				output := tc.prefix + image
				for _, arch := range []string{"amd64", "arm64"} {
					if got := management.Components["management-inventory-"+arch].Materials[image]; got != output {
						t.Fatalf("%s inventory selects %q, want %q", arch, got, output)
					}
				}
				c := producers[output]
				if !slices.Equal(c.Platforms, []string{"linux/amd64", "linux/arm64"}) ||
					c.Acquisition == nil || !canonical.IsDigest(c.Acquisition.ImageParentDigest) ||
					!canonical.IsDigest(c.Acquisition.Digests["amd64"]) || !canonical.IsDigest(c.Acquisition.Digests["arm64"]) {
					t.Fatalf("%s requires a pinned two-platform image index", output)
				}
			})
		}
	}
}

// Exercise the authored release vendor/build pair without acquiring sources or
// tools. Acquisition and checksum stubs do not prove upstream byte integrity.
func TestReleaseNKTPRetainsHelmForPackaging(t *testing.T) {
	for _, selection := range []struct {
		component, version, dependencies, packageArgs string
	}{
		{"management-nktp-chart", "0.4.0", "metrics-server-3.14.0 opentelemetry-kube-stack-0.28.0 prometheus-node-exporter-4.56.1 prometheus-blackbox-exporter-11.21.2 nvcb-0.1.0", "package nktp --version=0.4.0 --app-version=nktp/v0.4.0 --destination=charts/"},
	} {
		t.Run(selection.component, func(t *testing.T) {
			testNKTPRetainedHelm(t, selection.component, selection.version, selection.dependencies, selection.packageArgs)
		})
	}
}

func testNKTPRetainedHelm(t *testing.T, componentName, version, dependencies, packageArgs string) {
	t.Helper()
	cat, err := LoadContext(t.Context(), Dir("../../../inputs/catalogs/nvke"))
	if err != nil {
		t.Fatal(err)
	}
	component := cat.Components[componentName]
	realCopy, err := exec.LookPath("cp")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, machine, failure, target string
		missing                        bool
	}{
		{name: "amd64", machine: "x86_64"},
		{name: "amd64 host arm64 target", machine: "x86_64", target: "arm64"},
		{name: "arm64 host amd64 target", machine: "aarch64", target: "amd64"},
		{name: "arm64", machine: "aarch64"},
		{name: "missing retained Helm", machine: "x86_64", missing: true},
		{name: "dependency failure", machine: "x86_64", failure: "dependency"},
		{name: "packaging failure", machine: "x86_64", failure: "package"},
		{name: "duplicate checksum filename", machine: "x86_64", failure: "duplicate-checksum"},
		{name: "unexpected archive", machine: "x86_64", failure: "unexpected-archive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			write := func(name, body string, mode os.FileMode) {
				t.Helper()
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), mode); err != nil {
					t.Fatal(err)
				}
			}
			const helmTemplate = `#!/bin/sh
set -eu
case "$0" in .nvkr-tools/helm|"$(pwd -P)"/.nvkr-tools/helm) ;; *) exit 44 ;; esac
printf '%s %s\n' "$0" "$*" >> "$NVKR_HELM_CALLS"
case "$1" in
  repo) exit 0 ;;
  dependency)
    [ "$NVKR_FAILURE" != dependency ] || exit 42
    [ "$*" = 'dependency build nktp --skip-refresh' ] || exit 45
    mkdir -p nktp/charts
    for name in @DEPENDENCIES@; do
      [ "$NVKR_FAILURE:$name" != unexpected-archive:nvcb-0.1.0 ] || continue
      printf 'synthetic dependency\n' > "nktp/charts/$name.tgz"
    done
    if [ "$NVKR_FAILURE" = unexpected-archive ]; then touch nktp/charts/unexpected.tgz; fi ;;
  package)
    [ "$NVKR_FAILURE" != package ] || exit 43
    [ "$*" = '@PACKAGE@' ] || exit 46
    mkdir -p charts
    printf 'synthetic packaged chart\n' > charts/nktp-@VERSION@.tgz ;;
  *) exit 47 ;;
esac
`
			helm := strings.NewReplacer("@DEPENDENCIES@", dependencies, "@PACKAGE@", packageArgs, "@VERSION@", version).Replace(helmTemplate)
			write("fixture/helm", helm, 0o700)
			write("nktp/Chart.yaml", "synthetic chart\n", 0o600)
			var lock strings.Builder
			lock.WriteString("dependencies:\n")
			for _, dependency := range strings.Fields(dependencies) {
				split := strings.LastIndex(dependency, "-")
				name, version := dependency[:split], dependency[split+1:]
				repository := "https://charts.example.com"
				if name == "nvcb" {
					repository = "file://../nvcb/chart"
				}
				lock.WriteString("- name: " + name + "\n  repository: " + repository + "\n  version: " + version + "\n")
			}
			write("nktp/Chart.lock", lock.String(), 0o600)
			for name, body := range map[string]string{
				"uname":   "printf '%s\\n' " + tc.machine + "\n",
				"curl":    "exit 0\n",
				"tar":     "exit 0\n",
				"timeout": "shift\nshift\nexec \"$@\"\n",
				"cp": `case "$1" in /tmp/linux-amd64/helm|/tmp/linux-arm64/helm) ;; *) exit 48 ;; esac
printf '%s\n' "$1" > "$NVKR_RETAINED_ARCH"
exec "$NVKR_REAL_COPY" "$NVKR_HELM_FIXTURE" "$2"
`,
				"sha256sum": `if [ "$1" = -c ]; then
  cat > /dev/null
else
  for file in "$@"; do
    test -f "$file"
    printf 'synthetic-checksum  %s\n' "$file"
  done
fi
`,
				// An ambient Helm would succeed, so refusal cannot be attributed
				// merely to a missing command on PATH.
				"helm": "touch \"$NVKR_AMBIENT_HELM\"\nexit 0\n",
			} {
				write("bin/"+name, "#!/bin/sh\nset -eu\n"+body, 0o700)
			}
			run := func(command []string) (string, error) {
				t.Helper()
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()
				cmd := exec.CommandContext(ctx, command[0], command[1:]...)
				cmd.Dir = root
				cmd.Env = append(os.Environ(), "PATH="+filepath.Join(root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
					"NVKR_RETAINED_ARCH="+filepath.Join(root, "retained-arch"), "NVKR_REAL_COPY="+realCopy, "NVKR_HELM_FIXTURE="+filepath.Join(root, "fixture/helm"),
					"NVKR_HELM_CALLS="+filepath.Join(root, "calls"), "NVKR_AMBIENT_HELM="+filepath.Join(root, "ambient"), "NVKR_FAILURE="+tc.failure)
				cmd.WaitDelay = time.Second
				out, err := cmd.CombinedOutput()
				return string(out), err
			}
			target := tc.target
			if target == "" {
				target = "amd64"
				if tc.machine == "aarch64" {
					target = "arm64"
				}
			}
			vendorCommand := append([]string(nil), component.VendorCommand...)
			vendorCommand[2] = strings.ReplaceAll(vendorCommand[2], "{{.Arch}}", target)
			vendorCommand[2] = strings.ReplaceAll(vendorCommand[2], "/tmp/nktp-", filepath.Join(root, "nktp-"))
			if tc.failure == "duplicate-checksum" {
				vendorCommand[2] = strings.ReplaceAll(vendorCommand[2], "nktp/charts/metrics-server-3.14.0.tgz", "nktp/charts/opentelemetry-kube-stack-0.28.0.tgz")
			}
			out, vendorErr := run(vendorCommand)
			if tc.failure == "duplicate-checksum" || tc.failure == "unexpected-archive" {
				if exit, ok := vendorErr.(*exec.ExitError); !ok || exit.ExitCode() != 1 {
					t.Fatalf("archive set mismatch was not rejected: %v: %s", vendorErr, out)
				}
				return
			}
			if tc.failure == "dependency" {
				if exit, ok := vendorErr.(*exec.ExitError); !ok || exit.ExitCode() != 42 {
					t.Fatalf("dependency failure did not propagate: %v: %s", vendorErr, out)
				}
				return
			}
			if vendorErr != nil {
				t.Fatalf("vendor: %v: %s", vendorErr, out)
			}
			retainedArch, err := os.ReadFile(filepath.Join(root, "retained-arch"))
			if err != nil || strings.TrimSpace(string(retainedArch)) != "/tmp/linux-"+target+"/helm" {
				t.Fatalf("wrong retained Helm architecture: %s, %v", retainedArch, err)
			}
			retained := filepath.Join(root, ".nvkr-tools/helm")
			raw, err := os.ReadFile(retained)
			if err != nil || string(raw) != helm {
				t.Fatalf("vendor did not retain the acquired Helm bytes: %v", err)
			}
			if tc.missing {
				if err := os.Rename(retained, filepath.Join(root, "withheld-helm")); err != nil {
					t.Fatal(err)
				}
			}
			out, buildErr := run(component.BuildCommand)
			if tc.missing || tc.failure == "package" {
				// Shells differ in the status for an absent explicit path. An
				// invoked Helm's own failure code must propagate unchanged.
				if exit, ok := buildErr.(*exec.ExitError); !ok || (tc.failure == "package" && exit.ExitCode() != 43) {
					t.Fatalf("packaging failure did not propagate: %v: %s", buildErr, out)
				}
				if _, err := os.Stat(filepath.Join(root, component.ArtifactPath)); !os.IsNotExist(err) {
					t.Fatal("failed packaging emitted an artifact", err)
				}
			} else {
				if buildErr != nil {
					t.Fatalf("package: %v: %s", buildErr, out)
				}
				if _, err := os.Stat(filepath.Join(root, component.ArtifactPath)); err != nil {
					t.Fatal(err)
				}
				calls, err := os.ReadFile(filepath.Join(root, "calls"))
				if err != nil || !strings.Contains(string(calls), ".nvkr-tools/helm "+packageArgs+"\n") {
					t.Fatal("packaging did not execute the retained path", err)
				}
			}
			if _, err := os.Stat(filepath.Join(root, "ambient")); !os.IsNotExist(err) {
				t.Fatal("packaging fell back to ambient Helm", err)
			}
		})
	}
}
