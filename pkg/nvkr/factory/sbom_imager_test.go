// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testimager"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/sbom"
)

func TestImagerSBOMProducerToPublication(t *testing.T) {
	const dir = "inputs/experiments/qcow-imager/"
	const name = "qcow-imager-amd64"
	plan, err := CompileAuthoredFiles(t.Context(), "../../..", dir+"definition-amd64.yaml", dir+"environment-local-amd64.yaml", "test")
	if err != nil {
		t.Fatal(err)
	}
	_, artifacts := planIndex(plan)
	node := planNode(plan, name+"/sbom")
	payload := artifacts["artifact/"+name+"/"+name]
	producer := planNode(plan, payload.Producer)
	if plan.Definition.SBOMTool == "" || !slices.Contains(node.Inputs, "tool/"+plan.Definition.SBOMTool) ||
		!slices.Contains(node.Inputs, payload.ID) || node.Network != ir.NetworkNone {
		t.Fatal("missing offline executable SBOM inputs")
	}
	for _, tc := range []struct {
		name string
		edit func(*Plan, *Artifact, *ir.Node)
	}{
		{"no binary scan fallback", func(p *Plan, _ *Artifact, _ *ir.Node) { p.Definition.Outputs[0].Imager = nil }},
		{"wrong member", func(p *Plan, _ *Artifact, _ *ir.Node) { p.Definition.Outputs[0].Imager.Member = "other.efi" }},
		{"wrong output format", func(p *Plan, _ *Artifact, _ *ir.Node) { p.Definition.Outputs[0].Format = "other" }},
		{"wrong platform", func(p *Plan, _ *Artifact, _ *ir.Node) { p.Definition.Outputs[0].Platform = "linux/arm64" }},
		{"extra component", func(p *Plan, _ *Artifact, _ *ir.Node) { p.Definition.Outputs[0].Components = []string{name, "extra"} }},
		{"wrong component", func(_ *Plan, a *Artifact, _ *ir.Node) { a.Component = "sibling" }},
		{"wrong artifact", func(_ *Plan, a *Artifact, _ *ir.Node) { a.ID = "other" }},
		{"wrong producer", func(_ *Plan, a *Artifact, _ *ir.Node) { a.Producer = "other" }},
		// Each nested-producer condition alone: the other two stay valid.
		{"wrong builder", func(_ *Plan, _ *Artifact, n *ir.Node) { n.BuilderType = ir.BuilderPinnedTool }},
		{"other profile", func(_ *Plan, _ *Artifact, n *ir.Node) { n.BuildKitProfile, n.BuildKitProfileGrant = "other", "other" }},
		{"ungranted profile", func(_ *Plan, _ *Artifact, n *ir.Node) { n.BuildKitProfileGrant = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other, input := *plan, payload
			other.Definition.Outputs = slices.Clone(plan.Definition.Outputs)
			imager := *other.Definition.Outputs[0].Imager
			other.Definition.Outputs[0].Imager = &imager
			// Builds and their graph nodes are shared with plan; edit copies.
			other.Builds = slices.Clone(plan.Builds)
			var instruction *ir.Node
			for i, build := range other.Builds {
				if build.Name != payload.BuildTarget || build.Graph == nil {
					continue
				}
				graph := *build.Graph
				graph.Nodes = slices.Clone(graph.Nodes)
				other.Builds[i].Graph = &graph
				for j := range graph.Nodes {
					if graph.Nodes[j].ID == producer.IRNode {
						instruction = &graph.Nodes[j]
					}
				}
			}
			if instruction == nil {
				t.Fatal("missing producer instruction")
			}
			tc.edit(&other, &input, instruction)
			_, err := other.sbomPayloadKind(input)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
		})
	}
	raw := testimager.UKI("amd64")
	digest := pipeline.FileDigest(raw)
	report := strings.TrimPrefix(digest, "sha256:") + "  qcow-imager.efi\n" + `{
		"manifest_version":1,"config":{"name":"image","distribution":"ubuntu","architecture":"x86-64","output_format":"uki","release":"resolute"},
		"packages":[{"type":"deb","name":"systemd","version":"259.1","architecture":"amd64"}],"extension":{}}`
	identity, err := plan.IdentityDigest()
	if err != nil {
		t.Fatal(err)
	}
	// Each case refuses at one stage; later stages do not run.
	const (
		atProducer    = "producer"
		atSBOM        = "sbom"
		atPublication = "publication"
	)
	for _, tc := range []struct {
		name, stage string
		want        e.Code
	}{
		{"exact", "", ""},
		{"no Run owner at the producer", atProducer, e.CodeEngineCapability},
		{"owner of another Plan", atProducer, e.CodeVerifyFailed},
		{"missing", atProducer, e.CodeProvenanceMissing},
		{"oversize", atProducer, e.CodeVerifyFailed},
		{"undeclared report", atProducer, e.CodeVerifyFailed},
		{"wrong subject", atSBOM, e.CodeVerifyFailed},
		{"changed EFI", atSBOM, e.CodeVerifyFailed},
		{"no Run owner at the SBOM", atSBOM, e.CodeEngineCapability},
		{"closed Run at the SBOM", atSBOM, e.CodeGateUnmet},
		{"report recorded in the result file", atPublication, e.CodeProvenanceMissing},
		{"no Run owner at publication", atPublication, e.CodeEngineCapability},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			owner := &LocalRunResult{PlanDigest: identity}
			if tc.name == "owner of another Plan" {
				owner.PlanDigest = "sha256:" + strings.Repeat("0", 64)
			}
			held := *plan
			held.runOwner = owner
			// Substitute only nested execution. The producer writes the real
			// result slot and the SBOM node reopens both it and the EFI.
			launched := false
			run := func(n ir.Node, opts pipeline.RunOptions) (*pipeline.ArtifactResult, error) {
				launched = true
				if opts.CollectImagerInventory == (tc.name == "undeclared report") {
					t.Fatal("producer changed its in-build inventory request")
				}
				body, inventory := raw, report
				switch tc.name {
				case "missing":
					inventory = ""
				case "oversize":
					inventory = report + strings.Repeat(" ", sbom.MaxImagerInventoryBytes)
				case "wrong subject":
					inventory = strings.Repeat("0", 64) + report[64:]
				case "changed EFI":
					body = []byte("other EFI")
				}
				if err := writeFactoryFile(t.Context(), payload.Path, body, 0o644); err != nil {
					return nil, err
				}
				return &pipeline.ArtifactResult{
					Component: n.Component, BuilderType: n.BuilderType, Toolchain: n.Toolchain, OutputType: n.OutputType,
					Path: n.ArtifactPath, AbsPath: payload.Path, SHA256: digest, Size: int64(len(raw)), ImagerInventory: inventory,
				}, nil
			}
			access := producerRuntimeAccess{admitNested: func(context.Context, *Plan, BuildPlan, ir.Node, string, pipeline.ImageAccess) (*pipeline.NestedBuildAdmission, error) {
				return &pipeline.NestedBuildAdmission{}, nil
			}}
			producerPlan := &held
			if tc.name == "no Run owner at the producer" {
				producerPlan = plan
			}
			if tc.name == "undeclared report" {
				// Without a scanner selection nothing requests the report.
				undeclared := held
				undeclared.Definition.SBOMTool = ""
				producerPlan = &undeclared
			}
			resultPath := artifacts["result/"+name+"/"+name].Path
			err := executeProducerWithRuntime(t.Context(), producerPlan, producer, "docker", 1, io.Discard, io.Discard, run, nil, access)
			if tc.stage == atProducer {
				assertFactoryErrorCode(t, err, tc.want)
				if tc.want == e.CodeEngineCapability && launched {
					t.Fatal("producer launched before admitting its Run owner")
				}
				if _, err := os.Stat(resultPath); !os.IsNotExist(err) {
					t.Fatalf("refusal recorded a producer result: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			record, err := os.ReadFile(resultPath)
			if err != nil || bytes.Contains(record, []byte("systemd")) {
				t.Fatalf("the producer result carries the package report: %v", err)
			}
			// Like the archive reader, this method does not run the scanner.
			set := artifacts[node.Outputs[0]]
			sbomPlan := &held
			switch tc.name {
			case "no Run owner at the SBOM":
				sbomPlan = plan
			case "closed Run at the SBOM":
				if err := owner.Close(); err != nil {
					t.Fatal(err)
				}
			}
			err = executeSBOM(t.Context(), sbomPlan, node, artifacts, io.Discard)
			if tc.stage == atSBOM {
				assertFactoryErrorCode(t, err, tc.want)
				if _, err := os.Stat(set.Path); !os.IsNotExist(err) {
					t.Fatalf("refusal exposed SBOM output: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			publicationPlan := &held
			switch tc.name {
			case "no Run owner at publication":
				publicationPlan = plan
			case "report recorded in the result file":
				// A caller-supplied report cannot reach the projection.
				forged := bytes.Replace(record, []byte("{"), []byte(`{"imagerInventory":`+strconv.Quote(report)+`,`), 1)
				if err := os.WriteFile(resultPath, forged, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			objects, err := sbomPublicationObjects(t.Context(), publicationPlan, set, artifacts, func(path string) (string, error) { return path, nil })
			if tc.stage == atPublication {
				assertFactoryErrorCode(t, err, tc.want)
				return
			}
			if err != nil || len(objects) != 2 {
				t.Fatalf("publication objects=%d: %v", len(objects), err)
			}
			var bom sbom.BOM
			if err := canonical.UnmarshalExact(bytes.TrimSpace(objects[1].Bytes), &bom); err != nil {
				t.Fatal(err)
			}
			if "sha256:"+bom.Metadata.Component.Hashes[0].Content != digest || len(bom.Components) != 1 ||
				bom.Components[0].PURL != "pkg:deb/ubuntu/systemd@259.1?arch=amd64&distro=resolute" ||
				!slices.Contains(bom.Metadata.Props, sbom.Property{Name: "nvkr:dependencyInspection", Value: sbom.ImagerInventoryMethod}) {
				t.Fatalf("wrong EFI inventory: %+v", bom)
			}
			// A self-consistent replacement document and index still differ from
			// the projection of the report the Run holds.
			current, err := canonical.Marshal(bom)
			if err != nil {
				t.Fatal(err)
			}
			var replaced sbom.BOM
			if err := canonical.UnmarshalExact(bytes.ReplaceAll(current, []byte("259.1"), []byte("259.2")), &replaced); err != nil {
				t.Fatal(err)
			}
			replacedDigest, err := replaced.Digest()
			if err != nil {
				t.Fatal(err)
			}
			replacedRaw, err := canonical.Marshal(replaced)
			if err != nil {
				t.Fatal(err)
			}
			indexRaw, err := os.ReadFile(filepath.Join(set.Path, "index.json"))
			if err != nil {
				t.Fatal(err)
			}
			var index sbom.Index
			if err := canonical.UnmarshalExact(bytes.TrimSpace(indexRaw), &index); err != nil {
				t.Fatal(err)
			}
			index.Entries[0].SBOMDigest = replacedDigest
			indexOut, err := canonical.Marshal(index)
			if err != nil {
				t.Fatal(err)
			}
			for file, body := range map[string][]byte{name + ".cdx.json": replacedRaw, "index.json": indexOut} {
				if err := os.WriteFile(filepath.Join(set.Path, file), append(body, '\n'), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			_, err = sbomPublicationObjects(t.Context(), &held, set, artifacts, func(path string) (string, error) { return path, nil })
			assertFactoryErrorCode(t, err, e.CodeVerifyFailed)
			if !strings.Contains(err.Error(), "in-build package manifest") {
				t.Fatalf("an earlier check refused the replacement: %v", err)
			}
			// A later Run, or this one once closed, has no report to reproduce.
			if err := owner.Close(); err != nil {
				t.Fatal(err)
			}
			_, err = sbomPublicationObjects(t.Context(), &held, set, artifacts, func(path string) (string, error) { return path, nil })
			assertFactoryErrorCode(t, err, e.CodeGateUnmet)
		})
	}
}

// The package report lives only in the open local Run. Its readers run in that
// process, relocation keeps the owner, and no generated engine can carry it.
func TestImagerReportStaysWithItsLocalRun(t *testing.T) {
	const dir = "inputs/experiments/qcow-imager/"
	const name = "qcow-imager-amd64"
	plan, err := CompileAuthoredFiles(t.Context(), "../../..", dir+"definition-amd64.yaml", dir+"environment-local-amd64.yaml", "test")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.hasImagerReports() || !plan.imagerReportTarget(name) {
		t.Fatal("the imager output does not select its package report")
	}
	for _, engine := range []string{EngineGitHub, EngineGitLab, EngineTekton} {
		assertFactoryErrorCode(t, admitGenerationEnvironment(plan, engine), e.CodeEngineCapability)
	}
	// Each engine renderer admits on its own, so a direct caller cannot skip the refusal.
	tekton := *plan
	tekton.Environment.Tekton = &definition.TektonExecution{}
	for _, tc := range []struct {
		engine string
		render func() (*GeneratedBundle, error)
	}{
		{EngineGitHub, func() (*GeneratedBundle, error) { return RenderGitHub(t.Context(), plan) }},
		{EngineGitLab, func() (*GeneratedBundle, error) { return RenderGitLab(t.Context(), plan) }},
		{EngineTekton, func() (*GeneratedBundle, error) { return renderTekton(t.Context(), &tekton) }},
	} {
		t.Run(tc.engine, func(t *testing.T) {
			_, err := tc.render()
			// Every earlier refusal is also EngineCapability; the message names this one.
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), "imager package report") {
				t.Fatalf("%s renderer did not refuse the imager report: %v", tc.engine, err)
			}
		})
	}
	without := *plan
	without.Definition.SBOMTool = ""
	if without.hasImagerReports() || admitGenerationEnvironment(&without, EngineGitHub) != nil {
		t.Fatal("an imager output without a scanner selection collects no report")
	}
	owner := &LocalRunResult{}
	held := *plan
	held.runOwner = owner
	relocated, err := relocateFactoryPlan(&held, "work")
	if err != nil || relocated.runOwner != owner {
		t.Fatalf("relocation dropped the Run owner: %v", err)
	}
	// A publication Plan adds the SBOM set to packaging; that reader joins the Run.
	reader := held
	reader.Graph.Nodes = slices.Clone(plan.Graph.Nodes)
	for i, node := range reader.Graph.Nodes {
		if node.ID == "package/"+name {
			reader.Graph.Nodes[i].Inputs = append(slices.Clone(node.Inputs), "sbom/"+name)
		}
	}
	for _, tc := range []struct {
		plan *Plan
		node string
		want operationRoute
	}{
		{&held, name + "/sbom", routeOwned},
		{&held, "package/" + name, routeContained},
		{&reader, "package/" + name, routeOwned},
	} {
		session := localOperationSession(tc.plan, LocalRunOptions{}, nil, nil)
		if got := session.route(planNode(tc.plan, tc.node)); got != tc.want {
			t.Fatalf("%s routes %s, want %s", tc.node, got, tc.want)
		}
	}
}

// The local Run installs itself as the report owner on the Plan its operations
// receive, so producer, SBOM and packaging reach the same open Run.
func TestLocalRunOwnsImagerReports(t *testing.T) {
	plan, err := CompileAuthoredFiles(t.Context(), "../../..", "inputs/experiments/qcow-imager/definition-amd64.yaml",
		"inputs/experiments/qcow-imager/environment-local-amd64.yaml", "test")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	var mu sync.Mutex
	seen := map[string]*LocalRunResult{}
	deps := localRunDeps{
		prepareRunner: func(context.Context, *Plan, LocalRunOptions, []string) (map[string]string, error) { return nil, nil },
		executeNode: func(_ context.Context, plan *Plan, node Node, _ LocalRunOptions, _ map[string]string) error {
			mu.Lock()
			defer mu.Unlock()
			seen[node.ID] = plan.runOwner
			return nil
		},
	}
	result, err := runLocal(t.Context(), plan, withLocalDefaults(LocalRunOptions{Workspace: ".nvkr/imager"}), deps)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := result.Close(); err != nil {
			t.Fatal(err)
		}
	}()
	if len(seen) != len(plan.Graph.Nodes) {
		t.Fatalf("ran %d of %d operations", len(seen), len(plan.Graph.Nodes))
	}
	for id, owner := range seen {
		if owner != result {
			t.Fatalf("%s did not receive its Run as report owner", id)
		}
	}
}
