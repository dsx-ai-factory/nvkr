// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testimager"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestImagerPackagePlanFreezesOriginalProfile(t *testing.T) {
	base, err := catalog.LoadContext(t.Context(), testCatalogProvider(t))
	if err != nil {
		t.Fatal(err)
	}
	stack, err := catalog.ApplyStack(base)
	if err != nil {
		t.Fatal(err)
	}
	doc, environment := fixtureInputs("imager", "qcow-imager-amd64", "")
	doc.Outputs[0].Components = []string{"kubectl"}
	doc.Outputs[0].Imager = &definition.ImagerOutput{Member: "qcow-imager.efi", Profile: "original-v1"}
	first, err := Compile(t.Context(), doc, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	before, err := first.Digest()
	if err != nil {
		t.Fatal(err)
	}
	doc.Outputs[0].Imager.Profile = "other-v2"
	second, err := Compile(t.Context(), doc, environment, stack, "test")
	if err != nil {
		t.Fatal(err)
	}
	after, err := second.Digest()
	if err != nil || before == after || first.Definition.Outputs[0].Imager.Profile != "original-v1" {
		t.Fatalf("original profile lost from frozen Plan: %v", err)
	}
}

func TestImagerPackageUsesOriginalDefinitionBinding(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		for _, scenario := range []string{"valid", "wrong kernel", "opaque bytes", "wrong producer", "wrong input type",
			"wrong build target", "wrong declared platform", "extra member"} {
			t.Run(arch+"/"+scenario, func(t *testing.T) {
				name := "qcow-imager-" + arch
				platform := "linux/" + arch
				root := t.TempDir()
				input := filepath.Join(root, "payload")
				raw := testimager.UKI(arch)
				switch scenario {
				case "wrong kernel":
					clear(raw[1024:2048])
				case "opaque bytes":
					raw = []byte("not firmware")
				}
				if err := os.WriteFile(input, raw, 0o600); err != nil {
					t.Fatal(err)
				}
				plan := &Plan{Builds: []BuildPlan{{Name: name, Platform: platform}},
					Definition: definition.Definition{Outputs: []definition.DefinitionOutput{{Name: name, Format: definition.OutputExecutable, Platform: platform,
						Components: []string{"producer"}, Imager: &definition.ImagerOutput{Member: "qcow-imager.efi", Profile: "original-v1"}}}},
					Environment: definition.Environment{Publication: &definition.Publication{BootSelection: &definition.BootSelection{
						Imagers: []definition.BootImager{{Output: name, Member: "consumer.efi", Profile: "consumer-v2", Platform: platform}}}}}}
				inputs := []Artifact{{Name: "producer", Component: "producer", Kind: "host-package", BuildTarget: name, Path: input}}
				want := e.CodeVerifyFailed
				switch scenario {
				case "wrong producer":
					inputs[0].Component = "other"
					want = e.CodePipelineDrift
				case "wrong input type":
					inputs[0].Kind = "tarball"
					want = e.CodePipelineDrift
				case "wrong build target":
					plan.Builds = append(plan.Builds, BuildPlan{Name: "sibling", Platform: platform})
					inputs[0].BuildTarget = "sibling"
					want = e.CodePipelineDrift
				case "wrong declared platform":
					other := "linux/arm64"
					if arch == "arm64" {
						other = "linux/amd64"
					}
					plan.Definition.Outputs[0].Platform = other
					want = e.CodePipelineDrift
				case "extra member":
					inputs = append(inputs, inputs[0])
					want = e.CodePipelineDrift
				}
				out := Artifact{Name: name, Path: filepath.Join(root, "bundle")}
				err := executeBinaryPackage(t.Context(), plan, out, inputs)
				if scenario != "valid" {
					if factoryErrorCode(err) != want {
						t.Fatalf("wrong refusal: %v; want %s", err, want)
					}
					if _, err := os.Lstat(out.Path); !os.IsNotExist(err) {
						t.Fatalf("refusal exposed output: %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				bundle, _, err := delivery.InspectBinaryBundle(t.Context(), out.Path)
				if err != nil || bundle.Boot == nil || bundle.Boot.Inspection != delivery.ImagerInspectionVersion {
					t.Fatalf("missing inspection: %+v, %v", bundle, err)
				}
				entry, err := bundle.BootMember(definition.BootImager{Output: name, Member: "qcow-imager.efi", Profile: "original-v1", Platform: platform})
				if err != nil || entry.Size != int64(len(raw)) || entry.Mode != 0o644 || entry.InstallPath != "/efi/qcow-imager.efi" {
					t.Fatalf("original binding changed: %+v, %v", entry, err)
				}
				// Lifecycle observation maps this member back to the one component.
				if member, err := imagerBundleMember(plan, name, platform, bundle); err != nil || member != "qcow-imager.efi" {
					t.Fatalf("lifecycle member = %q, %v", member, err)
				}
				plan.Definition.Outputs[0].Imager.Profile = "other-v2"
				if _, err := imagerBundleMember(plan, name, platform, bundle); factoryErrorCode(err) != e.CodeVerifyFailed {
					t.Fatalf("changed profile accepted: %v", err)
				}
			})
		}
	}
}
