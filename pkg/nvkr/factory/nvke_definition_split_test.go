// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testutil"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

var nvkeSplitFamilies = []struct {
	name string
	disk bool
}{
	{"core", false},
	{"services", false},
	{"disks", true},
	{"disks-ubuntu24", true},
}

// Combined-only outputs belong to no family. Each maps to the family output that
// delivers the same selection under another name: one Release cannot publish the
// same image under two outputs, and NVKE requires the controller-profiles name.
var nvkeCombinedOnlyOutputs = map[string]string{"nico-reference-profiles-fixture": "controller-profiles"}

var nvkeExecutableAggregates = map[string]bool{"nvkectl": true, "operator-tools": true}

// Shared non-disk outputs keep their family independently of the combined
// Definition, so a coordinated move between core and services fails here.
var nvkeSharedOutputFamilies = map[string]string{
	"capi-controller-image":                  "core",
	"capi-controller-image-arm64":            "core",
	"capi-kubeadm-bootstrap-image":           "core",
	"capi-kubeadm-bootstrap-image-arm64":     "core",
	"capi-kubeadm-control-plane-image":       "core",
	"capi-kubeadm-control-plane-image-arm64": "core",
	"capnico-chart":                          "core",
	"capnico-controller":                     "core",
	"cert-manager":                           "core",
	"cert-manager-acmesolver-image":          "core",
	"cert-manager-cainjector-image":          "core",
	"cert-manager-controller-image":          "core",
	"cert-manager-startupapicheck-image":     "core",
	"cert-manager-webhook-image":             "core",
	"cluster-api-provider-provisioned":       "core",
	"controller-chart":                       "core",
	"nvke-controller":                        "core",
	"csi-node-driver-registrar-image":        "services",
	"postgresql":                             "services",
	"postgresql-image":                       "services",
	"spiffe-csi-image":                       "services",
	"spire":                                  "services",
	"spire-agent-image":                      "services",
	"spire-bash-image":                       "services",
	"spire-controller-manager-image":         "services",
	"spire-crds":                             "services",
	"spire-oidc-image":                       "services",
	"spire-server-image":                     "services",
	"spire-test-busybox-image":               "services",
	"spire-test-step-image":                  "services",
	"spire-test-toolkit-image":               "services",
	"spire-tpm-server-image":                 "services",
	"temporal":                               "services",
	"temporal-admin-tools-image":             "services",
	"temporal-server-image":                  "services",
	"temporal-ui-image":                      "services",
}

// Family-only outputs are not in the combined Definition. Each declaration is
// pinned exactly so a valid but unintended selection fails here rather than only
// after regeneration; the Ubuntu 24.04 disks must keep the Ubuntu 24 overlay.
// The ARM64 operator declaration is the native baseline now folded into its index.
var nvkeFamilyOnlyOutputs = map[string]struct {
	family string
	output definition.DefinitionOutput
}{
	"nico":                               {"core", nvkeFamilyOnlyOutput("nico", "linux/amd64", "nico", definition.OutputHelm, "nico-chart", nil)},
	"nico-flow":                          {"core", nvkeFamilyOnlyOutput("nico-flow", "linux/amd64", "nico", definition.OutputHelm, "nico-flow-chart", nil)},
	"nico-prereqs":                       {"core", nvkeFamilyOnlyOutput("nico-prereqs", "linux/amd64", "nico", definition.OutputHelm, "nico-prereqs-chart", nil)},
	"nico-core-image":                    {"core", definition.DefinitionOutput{Name: "nico-core-image", Platforms: []string{"linux/amd64", "linux/arm64"}, Catalog: &definition.Catalog{Base: "../../catalogs/nico"}, Components: []string{"nico-core-image"}, Format: definition.OutputOCI}},
	"nico-flow-image":                    {"core", definition.DefinitionOutput{Name: "nico-flow-image", Platforms: []string{"linux/amd64", "linux/arm64"}, Catalog: &definition.Catalog{Base: "../../catalogs/nico"}, Components: []string{"nico-flow-image"}, Format: definition.OutputOCI}},
	"controller-profiles":                {"core", definition.DefinitionOutput{Name: "controller-profiles", Platforms: []string{"linux/amd64", "linux/arm64"}, Catalog: &definition.Catalog{Base: "../../catalogs/nvke"}, Components: []string{"nvke-nico-reference-profiles"}, Format: definition.OutputOCI}},
	"provisioned-provider-chart":         {"core", nvkeFamilyOnlyOutput("provisioned-provider-chart", "linux/amd64", "nvke", definition.OutputHelm, "cluster-api-provider-provisioned-chart", map[string]string{"manager": "cluster-api-provider-provisioned"})},
	"local-path-helper-image":            {"services", nvkeFamilyOnlyOutput("local-path-helper-image", "linux/amd64", "local-path-provisioner", definition.OutputOCI, "local-path-helper-image", nil)},
	"local-path-helper-image-arm64":      {"services", nvkeFamilyOnlyOutput("local-path-helper-image-arm64", "linux/arm64", "local-path-provisioner", definition.OutputOCI, "local-path-helper-image", nil)},
	"local-path-provisioner":             {"services", nvkeFamilyOnlyOutput("local-path-provisioner", "linux/amd64", "local-path-provisioner", definition.OutputHelm, "local-path-provisioner-chart", map[string]string{"helper": "local-path-helper-image", "provisioner": "local-path-provisioner-image"})},
	"local-path-provisioner-arm64":       {"services", nvkeFamilyOnlyOutput("local-path-provisioner-arm64", "linux/arm64", "local-path-provisioner", definition.OutputHelm, "local-path-provisioner-chart", map[string]string{"helper": "local-path-helper-image-arm64", "provisioner": "local-path-provisioner-image-arm64"})},
	"local-path-provisioner-image":       {"services", nvkeFamilyOnlyOutput("local-path-provisioner-image", "linux/amd64", "local-path-provisioner", definition.OutputOCI, "local-path-provisioner-image", nil)},
	"local-path-provisioner-image-arm64": {"services", nvkeFamilyOnlyOutput("local-path-provisioner-image-arm64", "linux/arm64", "local-path-provisioner", definition.OutputOCI, "local-path-provisioner-image", nil)},
	"operator-tools-linux-arm64":         {"core", definition.DefinitionOutput{Name: "operator-tools-linux-arm64", Platform: "linux/arm64", Catalog: &definition.Catalog{Base: "../../catalogs/tools"}, Components: []string{"helm-operator", "kubectl-operator"}, Format: definition.OutputExecutable}},
	"nvke-node-fde-ubuntu24-amd64":       {"disks-ubuntu24", nvkeUbuntu24Disk("nvke-node-fde-ubuntu24-amd64", "linux/amd64", "nvke-node-fde-amd64")},
	"nvke-node-fde-ubuntu24-arm64":       {"disks-ubuntu24", nvkeUbuntu24Disk("nvke-node-fde-ubuntu24-arm64", "linux/arm64", "nvke-node-fde-arm64")},
	"nvke-node-image-ubuntu24-amd64":     {"disks-ubuntu24", nvkeUbuntu24Disk("nvke-node-image-ubuntu24-amd64", "linux/amd64", "nvke-node-image-amd64")},
	"nvke-node-image-ubuntu24-arm64":     {"disks-ubuntu24", nvkeUbuntu24Disk("nvke-node-image-ubuntu24-arm64", "linux/arm64", "nvke-node-image")},
}

// TestNVKEUbuntu24DisksMatchDiagnostics binds each maintained Ubuntu 24.04 disk to
// the build-only diagnostic selection whose 24.04 producers, ISO and Packer series
// the lifecycle tests resolve (nvke_ubuntu24_test.go), so that coverage applies here.
func TestNVKEUbuntu24DisksMatchDiagnostics(t *testing.T) {
	nvkeSplitRepository(t)
	family := nvkeSplitDefinition(t, "inputs/definitions/nvke/disks-ubuntu24.yaml")
	const prefix = "inputs/definitions/diagnostics/ubuntu24/definition-github-"
	diagnostics, err := filepath.Glob(prefix + "*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(diagnostics) != len(family.Outputs) {
		t.Fatalf("Ubuntu 24.04 has %d hosted diagnostics but %d maintained disks", len(diagnostics), len(family.Outputs))
	}
	for _, output := range family.Outputs {
		t.Run(output.Name, func(t *testing.T) {
			variant := strings.Replace(strings.TrimPrefix(output.Name, "nvke-node-"), "-ubuntu24", "", 1)
			diagnostic := nvkeSplitDefinition(t, prefix+variant+".yaml")
			if len(diagnostic.Outputs) != 1 || diagnostic.Outputs[0].Catalog == nil {
				t.Fatalf("diagnostic %s does not select one catalog-scoped output", variant)
			}
			// The diagnostic Definition sits one directory deeper, so its catalog
			// paths carry one extra "../" to reach the same inputs/catalogs files.
			want := diagnostic.Outputs[0]
			stack := *want.Catalog
			stack.Base = strings.TrimPrefix(stack.Base, "../")
			stack.Overlays = nil
			for _, overlay := range want.Catalog.Overlays {
				stack.Overlays = append(stack.Overlays, strings.TrimPrefix(overlay, "../"))
			}
			want.Catalog = &stack
			if !bytes.Equal(nvkeSplitCanonical(t, output), nvkeSplitCanonical(t, want)) {
				t.Fatalf("maintained %s diverges from its diagnostic selection", output.Name)
			}
		})
	}
}

// nvkeUbuntu24Disk is a native disk with its complete material closure, selected
// through the release node-image stack plus the Ubuntu 24 overlay.
func nvkeUbuntu24Disk(name, platform, root string) definition.DefinitionOutput {
	installer, patched := "ubuntu-installer-iso", "nvke-patched-installer-iso"
	if platform == "linux/amd64" {
		installer, patched = installer+"-amd64", patched+"-amd64"
	}
	return definition.DefinitionOutput{
		Name:     name,
		Platform: platform,
		Catalog: &definition.Catalog{Base: "../../catalogs/node-images", Overlays: []string{
			"../../catalogs/node-images/variants/ubuntu24.json"}},
		Format: definition.OutputDiskImage,
		Components: slices.Sorted(slices.Values([]string{"dsx-imds-node-attestor-agent", "guest-syft", "nvke-agent", "nvke-cni-calico", "nvke-cni-ovn", "nvke-doca-ovs", "nvke-image-inputs",
			"nvke-kubeadm-distro", "nvke-node-boot", "nvke-node-identity", root, "nvke-node-sysconfig", patched, "nvke-spire-agent", "ovn-kube-ubuntu", "ovn-kubernetes-chart", installer})),
		RuntimeTools: map[string]string{
			"nvke-cni-calico": name + "-runtime", "nvke-doca-ovs": name + "-runtime",
			"nvke-node-boot": name + "-runtime", "nvke-node-identity": name + "-runtime",
			"nvke-image-inputs": name + "-runtime", "nvke-node-sysconfig": name + "-runtime", "nvke-kubeadm-distro": name + "-runtime",
			root: name + "-runtime", patched: name + "-runtime", "nvke-spire-agent": name + "-runtime",
		},
	}
}

func nvkeFamilyOnlyOutput(name, platform, catalog, format, component string, images map[string]string) definition.DefinitionOutput {
	output := definition.DefinitionOutput{
		Name:       name,
		Platform:   platform,
		Catalog:    &definition.Catalog{Base: "../../catalogs/" + catalog},
		Components: []string{component},
		Format:     format,
	}
	if images != nil {
		output.Helm = &definition.HelmOutput{Images: images}
	}
	return output
}

// Family-only catalogs declare no pin set to revalidate, so they load from disk:
// these public catalogs, plus each pinned family-only overlay stack.
var nvkeFamilyOnlyCatalogs = map[string]bool{"../../catalogs/local-path-provisioner": true, "../../catalogs/nico": true, "../../catalogs/tools": true}

func TestNVKEDefinitionSplitPreservesCompleteMembership(t *testing.T) {
	nvkeSplitRepository(t)
	combined := nvkeSplitDefinition(t, "inputs/definitions/nvke/definition.yaml")
	candidates, err := loadCatalogCandidates(t.Context(), combined.Catalogs, nvkeSplitCatalogLoader(t, nvkeBaselinePlan(t)))
	if err != nil {
		t.Fatal(err)
	}
	original := make(map[string][]byte, len(combined.Outputs))
	for _, output := range combined.Outputs {
		if output.Catalog == nil {
			candidate, err := selectCatalogCandidate(output, candidates)
			if err != nil {
				t.Fatal(err)
			}
			output.Catalog = &candidate.Selection
		}
		original[output.Name] = nvkeSplitCanonical(t, output)
	}
	seen := make(map[string]string)
	for _, family := range nvkeSplitFamilies {
		t.Run(family.name, func(t *testing.T) {
			path, _ := nvkeSplitPaths(family.name)
			doc := nvkeSplitDefinition(t, path)
			if !bytes.Equal(nvkeSplitCanonical(t, doc.Catalog), nvkeSplitCanonical(t, combined.Catalog)) ||
				doc.SBOMTool != combined.SBOMTool || doc.CosignTool != combined.CosignTool {
				t.Fatal("family changed the shared catalog or evidence tools")
			}
			for _, output := range doc.Outputs {
				if previous, exists := seen[output.Name]; exists {
					t.Fatalf("output %q is required by both %s and %s", output.Name, previous, family.name)
				}
				seen[output.Name] = family.name
				if (output.Format == definition.OutputDiskImage) != family.disk {
					t.Fatalf("output %q has the wrong execution family %s", output.Name, family.name)
				}
				if nvkeExecutableAggregates[output.Name] {
					if family.name != "core" {
						t.Fatal("executable index escaped the core family")
					}
					if output.Catalog == nil {
						output.Catalog = &doc.Catalog
					}
					assertNVKEExecutableAggregateSelection(t, output, original)
					// The index also selects the former standalone ARM64 output.
					arm64 := output.Name + "-linux-arm64"
					if previous, exists := seen[arm64]; exists {
						t.Fatalf("index %q duplicates %q in %s", output.Name, arm64, previous)
					}
					seen[arm64] = family.name
					continue
				}
				if want, ok := nvkeFamilyOnlyOutputs[output.Name]; ok {
					if want.family != family.name {
						t.Fatalf("family-only output %q belongs to %s, not %s", output.Name, want.family, family.name)
					}
					if !bytes.Equal(nvkeSplitCanonical(t, output), nvkeSplitCanonical(t, want.output)) {
						t.Fatalf("family-only output %q changed its declared selection", output.Name)
					}
					if _, combinedAlso := original[output.Name]; combinedAlso {
						t.Fatalf("family-only output %q is also in the combined Definition", output.Name)
					}
					continue
				}
				if output.Catalog == nil {
					output.Catalog = &doc.Catalog
				}
				// The whole declaration includes catalog/overlay selection, exact
				// material membership, native platforms and chart image bindings.
				if !bytes.Equal(nvkeSplitCanonical(t, output), original[output.Name]) {
					t.Fatalf("output %q is added or changes the combined selection", output.Name)
				}
				if !family.disk && nvkeSharedOutputFamilies[output.Name] != family.name {
					t.Fatalf("shared output %q belongs to %q, not %s", output.Name, nvkeSharedOutputFamilies[output.Name], family.name)
				}
			}
		})
	}
	for name, replacement := range nvkeCombinedOnlyOutputs {
		if family, exists := seen[name]; exists {
			t.Fatalf("combined-only output %q is required by %s", name, family)
		}
		pinned, ok := nvkeFamilyOnlyOutputs[replacement]
		if !ok {
			t.Fatalf("combined-only %q names undeclared family output %q", name, replacement)
		}
		want := pinned.output
		want.Name = name
		if !bytes.Equal(nvkeSplitCanonical(t, want), original[name]) {
			t.Fatalf("%q no longer delivers the selection of combined-only %q", replacement, name)
		}
	}
	if t.Failed() {
		return // A failed family may have recorded only part of its outputs.
	}
	for name := range original {
		if _, combinedOnly := nvkeCombinedOnlyOutputs[name]; !combinedOnly && seen[name] == "" {
			t.Errorf("no family selects combined output %q", name)
		}
	}
	for name, only := range nvkeFamilyOnlyOutputs {
		if seen[name] == "" {
			t.Errorf("missing family-only output %q in %s", name, only.family)
		}
	}
	for name, family := range nvkeSharedOutputFamilies {
		if seen[name] != family {
			t.Errorf("shared output %q is selected by %q, want %s", name, seen[name], family)
		}
	}
	for name := range nvkeExecutableAggregates {
		if seen[name] != "core" {
			t.Errorf("executable index %q is selected by %q, want core", name, seen[name])
		}
	}
}

// nvkeSplitExpectedTotals derives the family aggregate from the authored combined
// Definition, less its combined-only outputs, plus the pinned family-only declarations.
func nvkeSplitExpectedTotals(combined definition.Definition) (outputs, native int) {
	for _, output := range combined.Outputs {
		if _, combinedOnly := nvkeCombinedOnlyOutputs[output.Name]; !combinedOnly {
			outputs++
			native += max(1, len(output.Platforms))
		}
	}
	for _, only := range nvkeFamilyOnlyOutputs {
		native += max(1, len(only.output.Platforms))
	}
	return outputs + len(nvkeFamilyOnlyOutputs) - len(nvkeExecutableAggregates), native
}

func assertNVKEExecutableAggregateSelection(t *testing.T, output definition.DefinitionOutput, original map[string][]byte) {
	t.Helper()
	if output.Format != definition.OutputExecutable || output.Platform != "" || strings.Join(output.Platforms, ",") != "linux/amd64,linux/arm64" {
		t.Fatal("executable index lost its exact native platform set")
	}
	for _, platform := range output.Platforms {
		native := output
		native.Platform, native.Platforms = platform, nil
		if platform == "linux/arm64" {
			native.Name += "-linux-arm64"
		}
		want := original[native.Name]
		if only, exists := nvkeFamilyOnlyOutputs[native.Name]; exists {
			want = nvkeSplitCanonical(t, only.output)
		}
		if !bytes.Equal(nvkeSplitCanonical(t, native), want) {
			t.Fatalf("index %s changes native selection %s", output.Name, platform)
		}
	}
}

func TestNVKEDefinitionSplitEnvironmentIsolation(t *testing.T) {
	nvkeSplitRepository(t)
	combined := nvkeSplitEnvironment(t, "inputs/environments/github-release.yaml")
	for _, family := range nvkeSplitFamilies {
		t.Run(family.name, func(t *testing.T) {
			_, path := nvkeSplitPaths(family.name)
			env := nvkeSplitEnvironment(t, path)
			bundleName := "nvke-" + family.name
			workflow := ".github/workflows/nvkr-run-" + bundleName + ".yml"
			identity := "https://github.com/dsx-ai-factory/nvkr/" + workflow
			policy, err := regexp.Compile(env.Signing.Identity)
			if err != nil {
				t.Fatal(err)
			}
			for _, candidate := range nvkeSplitFamilies {
				for _, ref := range []string{"refs/heads/main", "refs/heads/main-other", "refs/heads/feature/split", "refs/tags/main"} {
					subject := "https://github.com/dsx-ai-factory/nvkr/.github/workflows/nvkr-run-nvke-" + candidate.name + ".yml@" + ref
					if got, want := policy.MatchString(subject), candidate.name == family.name && ref == "refs/heads/main"; got != want {
						t.Fatalf("signer policy admits %q = %t, want %t", subject, got, want)
					}
				}
			}
			if policy.MatchString("https://github.com/dsx-ai-factory/nvkr/.github/workflows/nvkr-run.yml@refs/heads/main") ||
				!policy.MatchString(identity+"@refs/heads/main") {
				t.Fatal("family signer is not isolated from the transitional combined producer")
			}

			// Preserve the complete execution/publication policy except the
			// explicitly scoped family identity, credentials and disk capability.
			want := combined.Clone()
			want.Metadata = env.Metadata
			want.GitHubBundle = bundleName
			want.Publication.RepositoryPrefix += "/" + family.name
			want.Signing.Identity = "^" + regexp.QuoteMeta(identity) + "@refs/heads/main$"
			// Each family's workflow fits flat; only the combined producer partitions.
			want.GitHubExecutionPartitions = false
			// Families have no release qualifier, so only the combined release publishes results (ADR-31).
			want.QualificationResults = nil
			if !family.disk {
				want.GitHubARC, want.DiskEvidence = "", ""
				want.ExecutionClasses = nil
				want.ToolchainAccess = &definition.ToolchainAccess{PublicRoots: []string{
					"docker.io/alpine/helm", "docker.io/library/busybox", "docker.io/library/golang", "docker.io/moby/buildkit",
				}}
			}
			// Every family reads public sources and catalog pin sets anonymously.
			if len(env.SourceAccess) != 0 || len(want.SourceAccess) != 0 || !bytes.Equal(nvkeSplitCanonical(t, env), nvkeSplitCanonical(t, want)) {
				t.Fatal("family changes policy outside its namespace or retains the wrong source/disk capabilities")
			}
		})
	}
}

// Keep stale authored selections visible in the default suite without catalog
// loading, full compilation or rendering. The extended contract below separately
// compares complete producer records and every generated bundle member.
func TestNVKEDefinitionSplitCommittedPlanBindings(t *testing.T) {
	nvkeSplitRepository(t)
	plan, err := LoadPlanContext(t.Context(), maintainedNVKEPlanPath)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Composition == nil {
		t.Fatal("maintained NVKE Plan must bind its family members")
	}
	for _, family := range nvkeSplitFamilies {
		t.Run(family.name, func(t *testing.T) {
			path, _ := nvkeSplitPaths(family.name)
			digest, err := nvkeSplitDefinition(t, path).Digest()
			if err != nil {
				t.Fatal(err)
			}
			for _, member := range plan.Composition.Members {
				if member.Name == "nvke-"+family.name {
					if member.Digest != digest {
						t.Fatal("stale family member digest")
					}
					return
				}
			}
			t.Fatal("family missing from maintained composite")
		})
	}
}

func TestNVKEDefinitionSplitRejectsCrossFamilyChartBinding(t *testing.T) {
	nvkeSplitRepository(t)
	for _, image := range []string{"missing-controller", "spire-agent-image"} {
		t.Run(image, func(t *testing.T) {
			doc := nvkeSplitDefinition(t, "inputs/definitions/nvke/core.yaml")
			found := false
			for index := range doc.Outputs {
				if doc.Outputs[index].Name == "controller-chart" {
					doc.Outputs[index].Helm.Images["controller"] = image
					found = true
				}
			}
			if !found {
				t.Fatal("core selection omitted its bound controller chart")
			}
			assertFactoryErrorCode(t, doc.Validate(), e.CodeInvalidCatalog)
		})
	}
}

// Full product compilation/rendering remains opt-in. This test establishes
// local identity and generation contracts, never hosted or Release acceptance.
func TestNVKEDefinitionSplitCompiledIdentityAndGeneratedBundles(t *testing.T) {
	testutil.RequireExtended(t)
	nvkeSplitRepository(t)
	combined := nvkeCombinedPlan(t)
	if !bytes.Equal(nvkeSplitCanonical(t, combined.Definition), nvkeSplitCanonical(t, nvkeSplitDefinition(t, combined.DefinitionPath))) {
		t.Fatal("transitional Plan no longer represents the combined authored selection")
	}
	builds := make(map[string][]byte, len(combined.Builds))
	// SelectedCatalog describes list resolution; legacy families omit it.
	for _, build := range combined.Builds {
		build.SelectedCatalog = nil
		builds[build.Name] = nvkeSplitCanonical(t, build)
	}
	outputs := make(map[string][]byte, len(combined.LifecycleOutputs))
	for _, output := range combined.LifecycleOutputs {
		outputs[output.Name] = nvkeSplitCanonical(t, output)
	}
	loadStack := nvkeSplitCatalogLoader(t, combined)
	ownedFiles := make(map[string][]byte)
	buildCount, outputCount := 0, 0
	for _, family := range nvkeSplitFamilies {
		t.Run(family.name, func(t *testing.T) {
			definitionPath, environmentPath := nvkeSplitPaths(family.name)
			doc := nvkeSplitDefinition(t, definitionPath)
			env := nvkeSplitEnvironment(t, environmentPath)
			plan, err := compileDocumentsWithLoader(t.Context(), definitionPath, doc, environmentPath, env, combined.GeneratorVersion, loadStack)
			if err != nil {
				t.Fatal(err)
			}
			for _, build := range plan.Builds {
				// The chart's runtime is selected by core with its chart producer.
				if family.name == "core" && build.Name == "internal/provisioned-provider-chart-runtime" {
					continue
				}
				name, _, _ := strings.Cut(build.Name, "/")
				if nvkeExecutableAggregates[name] {
					build.Name = name
					if build.Platform == "linux/arm64" {
						build.Name += "-linux-arm64"
					}
				}
				// Multi-platform outputs name each native build <output>/<os>/<arch>.
				if _, familyOnly := nvkeFamilyOnlyOutputs[strings.SplitN(build.Name, "/", 2)[0]]; familyOnly {
					continue
				}
				if !bytes.Equal(nvkeSplitCanonical(t, build), builds[build.Name]) {
					t.Fatalf("native build %q changed its identity, catalog or complete producer graph", build.Name)
				}
			}
			for _, output := range plan.LifecycleOutputs {
				if nvkeExecutableAggregates[output.Name] {
					if output.ExecutableIndex == nil {
						t.Fatal("compiled executable index lost native membership")
					}
					if err := output.ExecutableIndex.ValidateFor(output.Name, output.BuildDigest, output.Components); err != nil {
						t.Fatal(err)
					}
					continue
				}
				if _, familyOnly := nvkeFamilyOnlyOutputs[output.Name]; familyOnly {
					continue
				}
				if !bytes.Equal(nvkeSplitCanonical(t, output), outputs[output.Name]) {
					t.Fatalf("output %q changed its named artifact, evidence or native-child binding", output.Name)
				}
			}
			buildCount += len(plan.Builds) - len(plan.InternalTools)
			outputCount += len(plan.LifecycleOutputs)
			bundle, err := RenderGitHub(t.Context(), plan)
			if err != nil {
				t.Fatal(err)
			}
			workflowDocument := decodeGitHubWorkflow(t, bundle.Files[bundle.WorkflowPath])
			for id, job := range workflowDocument.Jobs {
				if strings.HasPrefix(id, "build-runner-") && job.If != "${{ "+githubExecutionCondition+" }}" {
					t.Fatalf("family helper %s permits nondefault-ref execution: %q", id, job.If)
				}
			}
			if !family.disk {
				assertNoPrivateToolchainPreparation(t, bundle)
			}
			if bundle.WorkflowPath != ".github/workflows/nvkr-run-nvke-"+family.name+".yml" ||
				bundle.PlanPath != ".github/nvkr-run-nvke-"+family.name+"/plan.json" ||
				bundle.ManifestPath != ".github/nvkr-run-nvke-"+family.name+"/manifest.json" {
				t.Fatal("family does not own its independent named bundle")
			}
			for name, raw := range bundle.Files {
				if previous, exists := ownedFiles[name]; exists {
					if !isPlanStorePath(name) || !bytes.Equal(previous, raw) {
						t.Fatalf("generated file %q has conflicting ownership or bytes", name)
					}
				}
				ownedFiles[name] = raw
			}
			root := t.TempDir()
			if err := WriteGeneratedBundle(t.Context(), root, bundle); err != nil {
				t.Fatal(err)
			}
			if err := CheckGeneratedBundle(t.Context(), root, bundle); err != nil {
				t.Fatal(err)
			}
			assertFactoryErrorCode(t, ValidateGitHubBundle(t.Context(), combined, bundle), e.CodePipelineDrift)
			workflow := bundle.Files[bundle.WorkflowPath]
			events, err := countGitHubWorkflowYAMLNodes(workflow)
			if err != nil {
				t.Fatal(err)
			}
			if len(workflow) > maxGitHubWorkflowBytes*95/100 || events > maxGitHubWorkflowYAMLNodes*95/100 ||
				int64(len(bundle.Files[bundle.PlanPath])) > MaxPlanBytes {
				t.Fatal("family exhausted workflow headroom or cannot reload its generated Plan")
			}
			jobs := decodeGitHubWorkflow(t, workflow).Jobs
			t.Logf("%d outputs, %d native builds, %d nodes, %d jobs, %d workflow bytes, %d Plan bytes, %d YAML events",
				len(plan.LifecycleOutputs), len(plan.Builds)-len(plan.InternalTools), len(plan.Graph.Nodes), len(jobs), len(workflow), len(bundle.Files[bundle.PlanPath]), events)
		})
	}
	if wantOutputs, wantNative := nvkeSplitExpectedTotals(combined.Definition); buildCount != wantNative || outputCount != wantOutputs {
		t.Fatalf("compiled families retain %d native output builds and %d outputs, want %d and %d", buildCount, outputCount, wantNative, wantOutputs)
	}
}

func nvkeSplitCatalogLoader(t *testing.T, combined *Plan) func(context.Context, definition.Catalog) (*catalog.Stack, error) {
	t.Helper()
	// Compare compilation against the validated baseline's exact resolved
	// catalogs, without fetching private pin sets in a local regression test.
	// CLI generation and workflows-check separately authenticate current inputs;
	// CheckGeneratedBundle above checks the scratch bundle produced by this comparison.
	// Standalone family bytes are no longer committed; maintained drift is checked separately.
	stacks := map[string]*catalog.Stack{
		string(nvkeSplitCanonical(t, combined.Definition.Catalog)): {
			Catalog: combined.CatalogSnapshot, Digest: combined.CatalogDigest, Applied: combined.AppliedOverlays,
		},
	}
	for _, build := range combined.Builds {
		selection, ok := combined.selectionForBuild(build.Name)
		if !ok {
			t.Fatalf("baseline build %q has no authored output", build.Name)
		}
		spec := combined.Definition.Catalog
		if build.SelectedCatalog != nil {
			spec = *build.SelectedCatalog
		} else if selection.Catalog != nil {
			spec = *selection.Catalog
		}
		key := string(nvkeSplitCanonical(t, spec))
		stack := &catalog.Stack{Catalog: build.CatalogSnapshot, Digest: build.CatalogDigest, Applied: build.AppliedOverlays}
		if previous, exists := stacks[key]; exists && (!bytes.Equal(nvkeSplitCanonical(t, previous), nvkeSplitCanonical(t, stack)) ||
			!bytes.Equal(nvkeSplitCanonical(t, previous.Catalog), nvkeSplitCanonical(t, stack.Catalog))) {
			t.Fatalf("catalog selection is inconsistent for baseline build %q", build.Name)
		}
		stacks[key] = stack
	}
	return func(ctx context.Context, spec definition.Catalog) (*catalog.Stack, error) {
		if err := ctx.Err(); err != nil {
			return nil, e.Wrap(e.CodeTimeout, err, "split fixture catalog load canceled")
		}
		stack, ok := stacks[string(nvkeSplitCanonical(t, spec))]
		if !ok && (nvkeFamilyOnlyCatalogs[spec.Base] && len(spec.Overlays) == 0 || nvkeFamilyOnlyStack(t, spec)) {
			return loadFactoryCatalogStack(ctx, "inputs/definitions/nvke/core.yaml", spec)
		}
		if !ok {
			return nil, e.New(e.CodeInvalidCatalog, "split selected a catalog outside the combined baseline")
		}
		return stack, nil
	}
}

// nvkeFamilyOnlyStack admits exactly a pinned family-only output's catalog stack.
func nvkeFamilyOnlyStack(t *testing.T, spec definition.Catalog) bool {
	t.Helper()
	for _, only := range nvkeFamilyOnlyOutputs {
		if only.output.Catalog != nil && len(only.output.Catalog.Overlays) != 0 &&
			bytes.Equal(nvkeSplitCanonical(t, *only.output.Catalog), nvkeSplitCanonical(t, spec)) {
			return true
		}
	}
	return false
}

func nvkeSplitRepository(t *testing.T) {
	t.Helper()
	root, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
}

func nvkeSplitPaths(family string) (string, string) {
	return "inputs/definitions/nvke/" + family + ".yaml", "inputs/environments/github-nvke-" + family + ".yaml"
}

func nvkeSplitDefinition(t *testing.T, path string) definition.Definition {
	t.Helper()
	doc, err := definition.LoadDefinition(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func nvkeSplitEnvironment(t *testing.T, path string) definition.Environment {
	t.Helper()
	env, err := definition.LoadEnvironment(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

func nvkeSplitCanonical(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := canonical.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// Maintained repository selection is distinct from the generic default namespace.
const maintainedNVKEPlanPath = ".github/nvkr-run-nvke/plan.json"

func nvkeBaselinePlan(t *testing.T) *Plan {
	t.Helper()
	plan, err := LoadPlanContext(t.Context(), maintainedNVKEPlanPath)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func nvkeFamilyPlan(t *testing.T, family string) *Plan {
	t.Helper()
	baseline := nvkeBaselinePlan(t)
	path, env := nvkeSplitPaths(family)
	plan, err := compileDocumentsWithLoader(t.Context(), path, nvkeSplitDefinition(t, path), env,
		nvkeSplitEnvironment(t, env), baseline.GeneratorVersion, nvkeSplitCatalogLoader(t, baseline))
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

// The former combined selection remains a comparison fixture, never a maintained bundle.
func nvkeCombinedPlan(t *testing.T) *Plan {
	t.Helper()
	baseline := nvkeBaselinePlan(t)
	const path = "inputs/definitions/nvke/definition.yaml"
	const env = "inputs/environments/github-release.yaml"
	plan, err := compileDocumentsWithLoader(t.Context(), path, nvkeSplitDefinition(t, path), env,
		nvkeSplitEnvironment(t, env), baseline.GeneratorVersion, nvkeSplitCatalogLoader(t, baseline))
	if err != nil {
		t.Fatal(err)
	}
	return plan
}
