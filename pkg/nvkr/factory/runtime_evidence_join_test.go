// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// These private adapters exercise joins after capability admission. They cannot
// populate a Run or issue a pipeline capability; native execution is separate.
type imageBorrowFixture struct {
	binding       pipeline.ProducedImageBinding
	expected      pipeline.ArtifactResult
	authenticated bool
}

func (f *imageBorrowFixture) BindingContext(context.Context) (pipeline.ProducedImageBinding, error) {
	return f.binding, nil
}
func (f *imageBorrowFixture) AuthenticateResultContext(_ context.Context, result pipeline.ArtifactResult) error {
	f.authenticated = true
	if !reflect.DeepEqual(result, f.expected) {
		return e.New(e.CodeVerifyFailed, "runtime result differs from original producer")
	}
	return nil
}

func TestInternalImageBorrowRechecksArchiveAndEvidence(t *testing.T) {
	for _, fault := range []string{"swapped archive", "result authentication refused", "missing completed evidence", "changed completed evidence"} {
		t.Run(fault, func(t *testing.T) {
			_, plan := internalRuntimePlanFixture(t, "linux/amd64")
			t.Chdir(t.TempDir())
			tool := plan.InternalTools[0]
			nodes, artifacts := planIndex(plan)
			payload := artifacts[tool.ArtifactID]
			instruction, err := producerInstructionFor(plan, payload)
			if err != nil {
				t.Fatal(err)
			}
			raw := []byte("controlled runtime archive")
			write := func(path string, raw []byte) {
				t.Helper()
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(payload.Path, raw)
			result := pipeline.ArtifactResult{Component: tool.Component, OutputType: instruction.OutputType,
				SHA256: pipeline.FileDigest(raw), Size: int64(len(raw)), Toolchain: instruction.Toolchain,
				BuilderType: instruction.BuilderType, Path: instruction.ArtifactPath}
			record, err := canonical.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			write(artifacts[tool.ResultArtifactID].Path, record)
			// Prove the fixture reaches the new owner-to-observation comparison.
			if _, err := observeProducerPayload(t.Context(), plan, payload, artifacts); err != nil {
				t.Fatal(err)
			}
			image := &imageBorrowFixture{expected: result, binding: pipeline.ProducedImageBinding{BuildDigest: tool.BuildDigest,
				Component: tool.Component, Platform: tool.Platform, ArchiveDigest: result.SHA256}}
			evidence := map[string]string{}
			want, message := e.CodeVerifyFailed, "runtime archive changed after production"
			switch fault {
			case "swapped archive":
				image.binding.ArchiveDigest = "sha256:" + strings.Repeat("f", 64)
			case "result authentication refused":
				image.expected.Component = "foreign-producer"
				message = "runtime result differs from original producer"
			case "missing completed evidence":
				want, message = e.CodeProvenanceMissing, "required internal tool evidence has not completed"
			case "changed completed evidence":
				observation := artifacts[tool.ObservationArtifactID]
				node := nodes[observation.Producer]
				observed := factoryObservation{SchemaVersion: "nvkr.dev/factory-observation/v2",
					BuildDigest: tool.BuildDigest, BuildTarget: tool.BuildTarget, Qualification: TierStaticUnqualified}
				for _, id := range node.Inputs {
					input := artifacts[id]
					if _, err := os.Stat(input.Path); os.IsNotExist(err) {
						write(input.Path, []byte("controlled input"))
					}
					digest, err := digestFactoryPath(t.Context(), input.Path)
					if err != nil {
						t.Fatal(err)
					}
					observed.Inputs = append(observed.Inputs, factoryObservedInput{ArtifactID: id, Kind: input.Kind, Digest: digest})
				}
				raw, err := canonical.Marshal(observed)
				if err != nil {
					t.Fatal(err)
				}
				write(observation.Path, raw)
				if err := validateInternalToolEvidence(t.Context(), plan, tool, node, artifacts); err != nil {
					t.Fatal(err)
				}
				evidence[nodes[observation.Producer].Kind] = "sha256:" + strings.Repeat("f", 64)
				message = "internal tool evidence changed after completion"
			}
			err = validateInternalImageBorrow(t.Context(), plan, tool, image, evidence)
			assertFactoryErrorCode(t, err, want)
			if !strings.Contains(err.Error(), message) {
				t.Fatalf("wrong guard: %v", err)
			}
			if image.authenticated != (fault != "swapped archive") {
				t.Fatal("unexpected result-authentication ordering")
			}
		})
	}
}

type guestReportFixture struct{ scanner string }

func (f guestReportFixture) GuestSBOMContext(context.Context) ([]byte, string, error) {
	return []byte("controlled report"), f.scanner, nil
}

func TestOriginalGuestInventoryRejectsForeignScannerAfterCollection(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		for _, foreign := range []bool{false, true} {
			plan := diskPublicationPlanFixture(t, platform)
			output := plan.LifecycleOutputs[0]
			_, artifacts := planIndex(plan)
			root := artifacts[output.ArtifactID]
			scanner := "sha256:" + strings.Repeat("a", 64)
			for i := range plan.Builds {
				build := &plan.Builds[i]
				if build.Name != output.Name {
					continue
				}
				for j := range build.Graph.Nodes {
					node := &build.Graph.Nodes[j]
					if node.Kind != ir.KindBuild || node.Component != root.Component {
						continue
					}
					packer := *node.Packer
					packer.GuestSBOMFile, packer.GuestScannerBinding = "guest.cdx.json", "scanner"
					node.Packer = &packer
					node.Materials = append(node.Materials, ir.MaterialBinding{Binding: "scanner", Producer: "guest-scanner"})
				}
				build.Graph.Nodes = append(build.Graph.Nodes, ir.Node{ID: "guest-scanner", Kind: ir.KindPull,
					Platform: platform, Digest: scanner, ExecutableArchive: &ir.ExecutableArchive{}})
			}
			observed := scanner
			if foreign {
				observed = "sha256:" + strings.Repeat("b", 64)
			}
			raw, got, err := readOriginalGuestInventory(t.Context(), plan, output, root, guestReportFixture{observed})
			if foreign {
				assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
				if raw != nil || got != "" || !strings.Contains(err.Error(), "guest scanner differs from its pinned material") {
					t.Fatalf("foreign scanner escaped: %s %s %v", raw, got, err)
				}
			} else if err != nil || got != scanner || string(raw) != "controlled report" {
				t.Fatalf("exact scanner refused: %v", err)
			}
		}
	}
}
