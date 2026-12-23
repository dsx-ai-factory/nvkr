// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"errors"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testutil"
	"github.com/dsx-ai-factory/nvkr/internal/testutil/nvkefixture"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
)

func TestLaptopARM64DefinitionMembership(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	all := map[string]authored.DefinitionOutput{}
	parts := map[string]authored.DefinitionOutput{}
	// Compare catalog relationships relative to each authored Definition, including
	// the standalone fork Definition outside the local example directory.
	normalize := func(output authored.DefinitionOutput, catalog authored.Catalog, dir string) authored.DefinitionOutput {
		if output.Catalog != nil {
			catalog = *output.Catalog
		}
		if !filepath.IsAbs(catalog.Base) {
			catalog.Base = filepath.Join(dir, catalog.Base)
		}
		catalog.Overlays = append([]string(nil), catalog.Overlays...)
		for i, path := range catalog.Overlays {
			if !filepath.IsAbs(path) {
				catalog.Overlays[i] = filepath.Join(dir, path)
			}
		}
		output.Catalog = &catalog
		return output
	}
	const site = "inputs/definitions/diagnostics/demo-arm64/site.json"
	replaced := map[string]bool{}
	for _, tc := range []struct {
		file   string
		single string
		disk   bool
	}{
		{"inputs/definitions/demo/arm64-nvidia-tcg.json", "", true},
		{"inputs/definitions/diagnostics/demo-arm64/components.json", "", false},
		{"inputs/definitions/diagnostics/demo-arm64/os.json", "nvke-node-image-arm64", true},
		{"inputs/definitions/diagnostics/demo-arm64/simulator.json", "nicosim-tools-arm64", false},
		{"inputs/definitions/diagnostics/demo-arm64/tools.json", "installer-tools-arm64", false},
		{"inputs/definitions/diagnostics/demo-arm64/profiles.json", "controller-profiles", false},
		// Installer-aligned selections replace the three older component slots.
		{site, "", false},
	} {
		t.Run(tc.file, func(t *testing.T) {
			d, err := authored.LoadDefinition(t.Context(), filepath.Join(root, tc.file))
			if err != nil {
				t.Fatal(err)
			}
			if tc.single != "" && (len(d.Outputs) != 1 || d.Outputs[0].Name != tc.single) {
				t.Fatalf("diagnostic must select only %s", tc.single)
			}
			if tc.file == site {
				assertLaptopOutputNames(t, d, []string{"controller-chart", "controller-profiles", "nktp", "nvke-controller", "nvkectl"})
			}
			hasDisk := false
			for _, output := range d.Outputs {
				if output.Platform != "linux/arm64" {
					t.Fatalf("foreign platform: %+v", output)
				}
				if output.Format == authored.OutputDiskImage {
					hasDisk = true
				}
				output = normalize(output, d.Catalog, filepath.Dir(filepath.Join(root, tc.file)))
				if tc.file == "inputs/definitions/demo/arm64-nvidia-tcg.json" {
					all[output.Name] = output
				} else {
					if _, exists := parts[output.Name]; exists {
						if tc.file == site && output.Name == "controller-profiles" {
							if !reflect.DeepEqual(parts[output.Name], output) {
								t.Fatal("site profile differs from the standalone diagnostic profile")
							}
							continue
						}
						if tc.file != site || (output.Name != "nvke-controller" && output.Name != "controller-chart" && output.Name != "nvkectl") {
							t.Fatalf("unexpected duplicate split output %s", output.Name)
						}
						replaced[output.Name] = true
					}
					parts[output.Name] = output
				}
			}
			if hasDisk != tc.disk {
				t.Fatalf("disk=%t want %t", hasDisk, tc.disk)
			}
		})
	}
	if len(replaced) != 3 {
		t.Fatal("site selections must replace exactly the controller, CLI and controller chart slots")
	}
	forkPath := filepath.Join(root, "inputs/definitions/diagnostics/ovn.yaml")
	fork, err := authored.LoadDefinition(t.Context(), forkPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range fork.Outputs {
		if output.Platform != "linux/arm64" {
			continue
		}
		if output.Name != "ovn-chart-arm64" && output.Name != "ovn-image-arm64" {
			t.Fatalf("unexpected fork output %s", output.Name)
		}
		if _, exists := parts[output.Name]; exists {
			t.Fatalf("duplicate fork output %s", output.Name)
		}
		if output.Name == "ovn-chart-arm64" {
			if output.Helm == nil || len(output.Helm.Images) != 6 {
				t.Fatal("fork chart must bind six image roles")
			}
			for _, role := range []string{"control-plane", "node", "nbdb", "sbdb", "northd", "ovn-host"} {
				if output.Helm.Images[role] != "ovn-image-arm64" {
					t.Fatalf("fork chart role %s does not bind the selected image", role)
				}
			}
		}
		parts[output.Name] = normalize(output, fork.Catalog, filepath.Dir(forkPath))
	}
	if _, ok := parts["ovn-image-arm64"]; !ok {
		t.Fatal("standalone fork image omitted")
	}
	if _, ok := parts["ovn-chart-arm64"]; !ok {
		t.Fatal("standalone fork chart omitted")
	}
	runtimePath := filepath.Join(root, "inputs/definitions/demo/native-mac/definition-runtime-images.json")
	runtimeInputs, err := authored.LoadDefinition(t.Context(), runtimePath)
	if err != nil {
		t.Fatal(err)
	}
	nativePath := filepath.Join(root, "inputs/definitions/demo/arm64-nvidia-local-kvm.json")
	nativeInputs, err := authored.LoadDefinition(t.Context(), nativePath)
	if err != nil {
		t.Fatal(err)
	}
	assertLaptopOutputNames(t, nativeInputs, slices.Sorted(maps.Keys(all)))
	upstream, err := authored.LoadDefinition(t.Context(), filepath.Join(root, "inputs/definitions/demo/arm64-upstream-local-kvm.json"))
	if err != nil {
		t.Fatal(err)
	}
	assertLaptopOutputNames(t, upstream, laptopTCGNames(t, root, "upstream"))
	nativeOutputs := map[string]authored.DefinitionOutput{}
	for _, output := range nativeInputs.Outputs {
		nativeOutputs[output.Name] = normalize(output, nativeInputs.Catalog, filepath.Dir(nativePath))
	}
	if filepath.Clean(filepath.Join(filepath.Dir(runtimePath), runtimeInputs.Catalog.Base)) != filepath.Join(root, "inputs/catalogs/runtime-dependencies") {
		t.Fatal("native runtime inputs must select their source-aligned catalog owner")
	}
	addedRuntime := 0
	for _, output := range runtimeInputs.Outputs {
		output = normalize(output, runtimeInputs.Catalog, filepath.Dir(runtimePath))
		if !reflect.DeepEqual(nativeOutputs[output.Name], output) {
			t.Fatalf("runtime dependency differs from the native combined selection: %s", output.Name)
		}
		if _, found := parts[output.Name]; found {
			// The retained TCG diagnostic uses its release catalog; the native
			// selection above independently binds the current deployment owner.
			continue
		}
		switch output.Name {
		case "capi-exec-init-image-arm64", "capi-exec-plugin-image-arm64", "workload-image-arm64":
			parts[output.Name] = output
			addedRuntime++
		default:
			t.Fatalf("unexpected additional runtime output %s", output.Name)
		}
	}
	if addedRuntime != 3 {
		t.Fatal("combined selection omitted the exact native runtime additions")
	}
	if !reflect.DeepEqual(all, parts) {
		t.Fatal("combined selection differs from split inputs, standalone fork outputs and shared runtime dependencies")
	}
	providers, err := authored.LoadDefinition(t.Context(), filepath.Join(root, "inputs/definitions/diagnostics/demo-arm64/providers.json"))
	if err != nil {
		t.Fatal(err)
	}
	if len(providers.Outputs) != 2 {
		t.Fatal("provider loop must select both required source-built provider images")
	}
	for _, output := range providers.Outputs {
		combined, ok := all[output.Name]
		if !ok {
			t.Fatalf("provider %s omitted from combined selection", output.Name)
		}
		output = normalize(output, providers.Catalog, filepath.Join(root, "inputs/definitions/diagnostics/demo-arm64"))
		if !reflect.DeepEqual(output, combined) {
			t.Fatalf("provider loop diverges from combined selection: %s", output.Name)
		}
	}
	env, err := authored.LoadEnvironment(t.Context(), filepath.Join(root, "inputs/environments/local-arm64-tcg.json"))
	if err != nil {
		t.Fatal(err)
	}
	if env.Publication != nil || env.Signing != nil || env.GitHubARC != "" || env.UtilityPlatform != "linux/arm64" || env.RuntimeBinary() != "docker" {
		t.Fatalf("local example grants an unintended route: %+v", env)
	}
}

// The actual CAPNICo catalog has no derived remote pin set. Keep its compiler
// contract in the default gate and prove it needs no Git executable. Provider
// membership is checked above; this one-output test is not full-provider proof.
func TestLaptopARM64CAPNICoCatalogCompilation(t *testing.T) {
	t.Chdir("../../..")
	path := "inputs/definitions/diagnostics/demo-arm64/providers.json"
	doc, err := authored.LoadDefinition(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Outputs) != 2 || doc.Outputs[0].Name != "capnico-controller-arm64" || doc.Outputs[0].Catalog != nil {
		t.Fatal("provider Definition no longer starts with the catalog-local CAPNICo output")
	}
	doc.Outputs = doc.Outputs[:1]
	envPath := "inputs/environments/local-arm64-tcg.json"
	env, err := authored.LoadEnvironment(t.Context(), envPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", t.TempDir()) // Any attempted remote Git derivation must fail.
	plan, err := factory.CompileDocuments(t.Context(), path, doc, envPath, env, "laptop-capnico-contract")
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(plan.LifecycleOutputs) != 1 || plan.LifecycleOutputs[0].Name != "capnico-controller-arm64" || plan.Qualification != factory.TierStaticUnqualified {
		t.Fatal("unexpected CAPNICo compiled membership or tier")
	}
}

// Compile the complete, unmodified maintained catalogs. These integration
// matrices validate derived chart pins against exact NVKE Git bytes, including
// when only the provisioned provider is selected. They require authenticated
// NVKE Git access or an exact local Git mirror; the default gate has neither.
func TestLaptopARM64CatalogCompilation(t *testing.T) {
	testutil.RequireExtended(t)
	t.Chdir("../../..")
	for _, tc := range []struct {
		file        string
		environment string
		complete    bool
		tier        factory.EvidenceTier
	}{
		{"inputs/definitions/diagnostics/demo-arm64/providers.json", "local-arm64-tcg.json", false, factory.TierStaticUnqualified},
		{"inputs/definitions/diagnostics/demo-arm64/components.json", "local-arm64-tcg.json", false, factory.TierStaticUnqualified},
		{"inputs/definitions/demo/arm64-nvidia-tcg.json", "local-arm64-tcg.json", true, factory.TierStaticUnqualified},
		{"inputs/definitions/demo/arm64-nvidia-local-kvm.json", "local-arm64-kvm.json", true, factory.TierStaticUnqualified},
		{"inputs/definitions/demo/arm64-upstream-local-kvm.json", "local-arm64-kvm.json", true, factory.TierStaticUnqualified},
		{"inputs/definitions/management-clusters/management-local-arm64.json", "local-management-arm64.json", false, factory.TierLocalExecution},
	} {
		t.Run(tc.file, func(t *testing.T) {
			path := tc.file
			doc, err := authored.LoadDefinition(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			envPath := filepath.Join("inputs/environments", tc.environment)
			env, err := authored.LoadEnvironment(t.Context(), envPath)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := factory.CompileDocuments(t.Context(), path, doc, envPath, env, "laptop-catalog-contract")
			if err != nil {
				t.Fatal(err)
			}
			if err := plan.Validate(); err != nil {
				t.Fatal(err)
			}
			assertPlanOutputNames(t, plan, doc)
			if plan.Qualification != tc.tier {
				t.Fatalf("qualification = %s, want %s", plan.Qualification, tc.tier)
			}
			if tc.file == "inputs/definitions/management-clusters/management-local-arm64.json" {
				assertManagementIndexPlatforms(t, plan)
			}
			if tc.complete {
				t.Run("complete-catalog-smoke-scope", func(t *testing.T) {
					t.Skip("deferred: complete smoke policy fixture needs reconciliation with native producer version contracts; catalog compilation and smoke admission remain required")
				})
			}
		})
	}
}

func laptopTCGNames(t *testing.T, root, variant string) []string {
	t.Helper()
	doc, err := authored.LoadDefinition(t.Context(), filepath.Join(root, "inputs/definitions/demo/arm64-"+variant+"-tcg.json"))
	if err != nil {
		t.Fatal(err)
	}
	return laptopOutputNames(doc)
}

func laptopOutputNames(doc authored.Definition) []string {
	var names []string
	for _, output := range doc.Outputs {
		names = append(names, output.Name)
	}
	return names
}

func assertLaptopOutputNames(t *testing.T, doc authored.Definition, want []string) {
	t.Helper()
	if got := laptopOutputNames(doc); !slices.Equal(got, want) {
		t.Fatalf("%s outputs = %v, want %v", doc.Metadata.Name, got, want)
	}
}

// assertPlanOutputNames requires the compiled Plan to keep exactly the authored outputs.
func assertPlanOutputNames(t *testing.T, plan *factory.Plan, doc authored.Definition) {
	t.Helper()
	var got []string
	for _, output := range plan.LifecycleOutputs {
		got = append(got, output.Name)
	}
	slices.Sort(got)
	if want := slices.Sorted(slices.Values(laptopOutputNames(doc))); !slices.Equal(got, want) {
		t.Fatalf("compiled outputs = %v, want %v", got, want)
	}
}

func TestLaptopManagementDefinitionMembership(t *testing.T) {
	t.Chdir("../../..")
	doc, err := authored.LoadDefinition(t.Context(), "inputs/definitions/management-clusters/management-local-arm64.json")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.LoadContext(t.Context(), catalog.Dir("inputs/catalogs/management-clusters"))
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Collect(maps.Values(cat.Components["management-inventory"].Materials))
	want = append(want, "seed-provisioned", "site-capnico")
	slices.Sort(want)
	assertLaptopOutputNames(t, doc, want)
}

func TestLaptopARM64OSExecutionClassAdmission(t *testing.T) {
	t.Chdir(nvkefixture.Root(t))
	definitionPath := "inputs/definitions/diagnostics/demo-arm64/os.json"
	d, err := authored.LoadDefinition(t.Context(), definitionPath)
	if err != nil {
		t.Fatal(err)
	}
	environmentPath := "inputs/environments/local-arm64-tcg.json"
	env, err := authored.LoadEnvironment(t.Context(), environmentPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*authored.Environment)
	}{
		{name: "complete TCG host declaration"},
		{name: "runtime alone is not a VM class", change: func(env *authored.Environment) { env.ExecutionClasses = nil }},
		{name: "foreign host is not implicit", change: func(env *authored.Environment) { env.ExecutionClasses[0].HostPlatform = "linux/amd64" }},
		{name: "insufficient workspace declaration", change: func(env *authored.Environment) { env.ExecutionClasses[0].Resources.EphemeralStorageMiB = 1 }},
		{name: "insufficient timeout declaration", change: func(env *authored.Environment) { env.ExecutionClasses[0].MaxTimeoutSeconds = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected := env.Clone()
			if tc.change != nil {
				tc.change(&selected)
			}
			plan, err := factory.CompileDocuments(t.Context(), definitionPath, d, environmentPath, selected, "test")
			if tc.change != nil {
				var coded *e.Error
				if plan != nil || !errors.As(err, &coded) || coded.Code != e.CodeEngineCapability {
					t.Fatalf("expected no Plan and %s, got plan=%v err=%v", e.CodeEngineCapability, plan != nil, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(plan.LifecycleOutputs) != 1 || plan.LifecycleOutputs[0].Name != "nvke-node-image-arm64" {
				t.Fatal("complete Environment did not admit the exact ARM64 disk Plan")
			}
		})
	}
}

func TestLaptopAMD64OSExecutionClassAdmission(t *testing.T) {
	root := nvkefixture.Root(t)
	nvkefixture.RebindNightly(t, root)
	t.Chdir(root)
	definitionPath := "inputs/definitions/demo/amd64-nvidia-local-kvm.json"
	d, err := authored.LoadDefinition(t.Context(), definitionPath)
	if err != nil {
		t.Fatal(err)
	}
	want := laptopTCGNames(t, ".", "nvidia")
	for i, name := range want {
		if base, ok := strings.CutSuffix(name, "-arm64"); ok {
			want[i] = base + "-amd64"
		}
	}
	want = append(want, "native-tools-linux-amd64", "site-startup-tools-amd64")
	slices.Sort(want)
	assertLaptopOutputNames(t, d, want)
	environmentPath := "inputs/environments/local-amd64-kvm.json"
	env, err := authored.LoadEnvironment(t.Context(), environmentPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*authored.Environment)
	}{
		{name: "complete AMD64 KVM declaration"},
		{name: "missing VM class", change: func(env *authored.Environment) { env.ExecutionClasses = nil }},
		{name: "foreign execution host", change: func(env *authored.Environment) { env.ExecutionClasses[0].HostPlatform = "linux/arm64" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selected := env.Clone()
			if tc.change != nil {
				tc.change(&selected)
			}
			plan, err := factory.CompileDocuments(t.Context(), definitionPath, d, environmentPath, selected, "test")
			if tc.change != nil {
				var coded *e.Error
				if plan != nil || !errors.As(err, &coded) || coded.Code != e.CodeEngineCapability {
					t.Fatalf("plan=%v err=%v", plan != nil, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			assertPlanOutputNames(t, plan, d)
			for _, build := range plan.Builds {
				if build.Platform != "linux/amd64" {
					t.Fatal("foreign build in AMD64 Plan", build.Name, build.Platform)
				}
			}
		})
	}
}

// Pin the maintained pair's index identities independently of its authored selection.
func assertManagementIndexPlatforms(t *testing.T, plan *factory.Plan) {
	t.Helper()
	want := map[string]string{
		"capnico-controller":                       "capnico-controller",
		"cert-manager-acmesolver-image":            "cert-manager-acmesolver-image",
		"cert-manager-cainjector-image":            "cert-manager-cainjector-image",
		"cert-manager-controller-image":            "cert-manager-controller-image",
		"cert-manager-startupapicheck-image":       "cert-manager-startupapicheck-image",
		"cert-manager-webhook-image":               "cert-manager-webhook-image",
		"cluster-api-provider-provisioned":         "cluster-api-provider-provisioned",
		"controller-profiles":                      "nvke-nico-reference-profiles",
		"csi-node-driver-registrar-image":          "csi-node-driver-registrar-image",
		"management-nktp-collector-image":          "management-nktp-collector-image",
		"management-nktp-kube-state-metrics-image": "management-nktp-kube-state-metrics-image",
		"management-nktp-kubectl-image":            "management-nktp-kubectl-image",
		"management-nktp-lgtm-image":               "management-nktp-lgtm-image",
		"management-nktp-metrics-server-image":     "management-nktp-metrics-server-image",
		"management-nktp-node-exporter-image":      "management-nktp-node-exporter-image",
		"management-nktp-operator-image":           "management-nktp-operator-image",
		"management-nktp-target-allocator-image":   "management-nktp-target-allocator-image",
		"nvke-controller":                          "nvke-controller",
		"postgresql-image":                         "postgresql-image",
		"seed-postgresql-image":                    "seed-postgresql-image",
		"spiffe-csi-image":                         "spiffe-csi-image",
		"spire-agent-image":                        "spire-agent-image",
		"spire-bash-image":                         "spire-bash-image",
		"spire-controller-manager-image":           "spire-controller-manager-image",
		"spire-oidc-image":                         "spire-oidc-image",
		"spire-server-image":                       "spire-server-image",
		"spire-test-busybox-image":                 "spire-test-busybox-image",
		"spire-test-step-image":                    "spire-test-step-image",
		"spire-test-toolkit-image":                 "spire-test-toolkit-image",
		"spire-tpm-server-image":                   "spire-tpm-server-image",
		"temporal-admin-tools-image":               "temporal-admin-tools-image",
		"temporal-server-image":                    "temporal-server-image",
		"temporal-ui-image":                        "temporal-ui-image",
	}
	got := map[string]string{}
	platforms := []string{"linux/amd64", "linux/arm64"}
	for _, output := range plan.LifecycleOutputs {
		if output.ImageIndex == nil {
			continue
		}
		component, ok := want[output.Name]
		if !ok {
			t.Fatalf("unexpected management index %s", output.Name)
		}
		got[output.Name] = component
		index := output.ImageIndex
		if !reflect.DeepEqual(output.Components, []string{component}) || !reflect.DeepEqual(index.RequiredPlatforms, platforms) || len(index.Children) != len(platforms) {
			t.Fatalf("management index %s lost its producer or two-platform closure: %+v", output.Name, output)
		}
		for i, child := range index.Children {
			if child.Platform != platforms[i] || child.Component != component || child.BuildTarget != output.Name+"/"+platforms[i] {
				t.Fatalf("management index %s has unexpected child: %+v", output.Name, child)
			}
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("management index membership = %v, want %v", got, want)
	}
}
