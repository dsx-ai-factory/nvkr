// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/testutil"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

type ovnReplay struct {
	plan      *Plan
	producers []Node
	archive   Artifact
	runtime   BuildPlan
	tool      InternalToolPlan
	publisher ir.Node
	version   string
}

// Compile the maintained plain disk, then follow its actual image-inputs edge.
// Only the OVN producer closure and the publisher's runtime and source are run.
func selectOVNReplay(t *testing.T, arch string) ovnReplay {
	t.Helper()
	const path = "inputs/definitions/nvke/disks.yaml"
	envPath := "inputs/environments/local-linux-" + arch + "-kvm.yaml"
	doc := nvkeSplitDefinition(t, path)
	name := "nvke-node-image-" + arch
	doc.Outputs = slices.DeleteFunc(doc.Outputs, func(o definition.DefinitionOutput) bool { return o.Name != name })
	if len(doc.Outputs) != 1 || doc.Outputs[0].Platform != "linux/"+arch {
		t.Fatalf("missing maintained disk %s for linux/%s", name, arch)
	}
	tool := doc.Outputs[0].RuntimeTools["nvke-image-inputs"]
	doc.InternalTools = slices.DeleteFunc(doc.InternalTools, func(i definition.InternalTool) bool { return i.Name != tool })
	plan, err := CompileDocuments(t.Context(), path, doc, envPath, nvkeSplitEnvironment(t, envPath), "ovn-replay")
	if err != nil {
		t.Fatal(err)
	}
	_, artifacts := planIndex(plan)
	consumer, err := producerInstructionFor(plan, artifacts["artifact/"+name+"/nvke-image-inputs"])
	if err != nil {
		t.Fatal(err)
	}
	var producer string
	for _, input := range consumer.Materials {
		if input.Binding == "ovn" {
			producer = input.Component
		}
	}
	if producer != "nvke-cni-ovn" || len(plan.InternalTools) != 1 {
		t.Fatalf("unexpected OVN producer %q or runtime selection", producer)
	}
	r := ovnReplay{plan: plan, tool: plan.InternalTools[0]}
	for _, b := range plan.Builds {
		if b.Name == r.tool.BuildTarget {
			r.runtime = b
		}
		if b.Name == name {
			for _, n := range b.Graph.Nodes {
				if n.Kind == ir.KindFetch && n.Dest == consumer.SourceDest {
					r.publisher = n
				}
			}
		}
	}
	for _, env := range consumer.Env {
		if env.Name == "NVKR_SOURCE_TAG" {
			r.version = env.Value
		}
	}
	if r.version == "" || r.runtime.Graph == nil || r.publisher.ProducedToolchain == nil || consumer.ProducedToolchain == nil ||
		*consumer.ProducedToolchain != *r.publisher.ProducedToolchain || r.tool.Name != tool ||
		r.publisher.ProducedToolchain.BuildDigest != r.tool.BuildDigest || r.publisher.Commit != consumer.SourceCommit {
		t.Fatal("image-inputs must select its source version and in-Run runtime")
	}
	t.Logf("select definition=%s output=%s platform=%s publisher=%s version=%s runtime=%s build=%s",
		path, name, consumer.Platform, consumer.SourceCommit, r.version, tool, r.tool.BuildDigest)
	r.archive = artifacts["artifact/"+name+"/"+producer]
	ordered := topologicalFactoryNodes(plan.Graph)
	needed := map[string]bool{r.archive.Producer: true}
	for _, n := range slices.Backward(ordered) {
		if needed[n.ID] {
			for _, input := range n.Inputs {
				needed[artifacts[input].Producer] = true
			}
		}
	}
	var builds []string
	for _, n := range ordered {
		if !needed[n.ID] {
			continue
		}
		_, instruction, err := plan.producerInstruction(n)
		if err != nil || n.BuildTarget != name || (n.Kind != NodeFetch && n.Kind != NodeBuild) {
			t.Fatalf("unexpected OVN dependency %s: %v", n.ID, err)
		}
		if n.Kind == NodeBuild {
			builds = append(builds, instruction.Component)
			t.Logf("select producer=%s commit=%s toolchain=%s", instruction.Component, instruction.SourceCommit, instruction.Toolchain)
			if instruction.Component == producer {
				for _, p := range ovnFixture(arch) {
					if len(instruction.SourceCommit) < 12 || p.version != "1+git."+instruction.SourceCommit[:12] {
						t.Fatalf("review OVN fixture: %s version %s does not match pin %s", p.name, p.version, instruction.SourceCommit)
					}
				}
			}
		}
		r.producers = append(r.producers, n)
	}
	slices.Sort(builds)
	if !slices.Equal(builds, []string{"nvke-cni-ovn", "ovn-kube-ubuntu", "ovn-kubernetes-chart"}) {
		t.Fatalf("unexpected OVN builds: %v", builds)
	}
	if err := pipeline.ValidateProducedImageProducer(r.runtime.Graph, r.tool.BuildDigest, r.tool.Component); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestOVNRepositorySelection(t *testing.T) {
	testutil.RequireExtended(t) // Disk compilation resolves source pin sets over the network.
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			t.Chdir("../../..")
			selectOVNReplay(t, arch)
		})
	}
}

func TestOVNRepositoryReplay(t *testing.T) {
	if os.Getenv("NVKR_VERIFY_OVN_REPOSITORY") != "1" {
		t.Skip("run make verify-ovn-repository on native Linux with Docker")
	}
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Fatal("verify-ovn-repository needs native linux/amd64 or linux/arm64 with Docker")
	}
	if err := pipeline.AdmitIsolatedCommandUser(); err != nil {
		t.Fatal(err)
	}
	fixture, err := filepath.Abs("testdata/ovn-repository")
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir("../../..")
	r := selectOVNReplay(t, runtime.GOARCH)
	t.Log("scope: native node-images only; other architecture and standalone OVN flavors not exercised")
	t.Chdir(t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Hour)
	defer cancel()
	placement := compiledPlacement(r.plan)
	// The chart and Debian builds write directly into the test directory.
	// BuildKit uses its own rootless volumes and fixed container identity.
	placement.producer = func(n ir.Node, opts pipeline.RunOptions) (*pipeline.ArtifactResult, error) {
		opts.BuildAsCaller = n.Kind == ir.KindBuild && n.BuilderType == ir.BuilderOCIHermetic
		return (pipeline.Local{}).ExecNode(n, opts)
	}
	session := newOperationSession(r.plan, placement, os.Stdout, os.Stderr)
	for _, node := range r.producers {
		t.Logf("produce %s", node.ID)
		if err := session.dispatch(ctx, r.plan, node); err != nil {
			t.Fatal(err)
		}
	}
	debs, reports := t.TempDir(), t.TempDir()
	_, artifacts := planIndex(r.plan)
	observed, err := observeProducerPayload(ctx, r.plan, r.archive, artifacts)
	if err != nil {
		t.Fatal(err)
	}
	want := ovnMembers(t, r.archive.Path, debs, runtime.GOARCH, observed.SHA256)
	r.consume(ctx, t, fixture, debs, reports)
	raw, err := readBoundedFactoryFile(ctx, filepath.Join(reports, "Packages"), "OVN Packages", 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	if err := compareOVNIndex(raw, want); err != nil {
		t.Fatal(err)
	}
	for _, p := range want {
		t.Logf("compare Packages: %s %s %s %s %s sha256=%s", p.name, p.version, p.arch, p.section, p.priority, p.digest)
	}
}

func (r ovnReplay) consume(ctx context.Context, t *testing.T, fixture, debs, reports string) {
	t.Helper()
	opts := pipeline.RunOptions{Ctx: ctx, Launch: true, Runtime: "docker", SourceRoot: "runtime", ImageAccess: pipeline.ImageAnonymous}
	engine := pipeline.Local{}
	for _, node := range r.runtime.Graph.Nodes {
		if node.Kind == ir.KindFetch {
			t.Logf("consume runtime=%s commit=%s", r.tool.Name, node.Commit)
			if _, err := engine.ExecNode(node, opts); err != nil {
				t.Fatal(err)
			}
		}
	}
	result, image, err := engine.ExecuteProducedImage(r.runtime.Graph, r.tool.BuildDigest, r.tool.Component, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := image.Close(); err != nil {
			t.Error(err)
		}
	}()
	t.Logf("consume runtime archive=%s", result.SHA256)
	if _, err := image.Load(ctx, opts.Runtime); err != nil {
		t.Fatal(err)
	}
	workspace, err := pipeline.HoldSourceWorkspace(ctx)
	if err != nil {
		t.Fatal(err)
	}
	opts.SourceRoot, opts.SourceWorkspace, opts.RuntimeImage = "publisher", workspace, image
	_, err = engine.ExecNode(r.publisher, opts)
	if closeErr := workspace.Close(); closeErr != nil {
		t.Error(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	var output ovnDiagnostic
	err = image.Use(ctx, opts.Runtime, r.tool.Platform, func(id string) error {
		return pipeline.RunIsolatedCommand(ctx, pipeline.IsolatedCommand{
			Image: id, Platform: r.tool.Platform, Offline: true, Timeout: 20 * time.Minute,
			Source: filepath.Join(root, opts.SourceRoot, r.publisher.Dest), WorkingDirectory: "os-image",
			Cache: t.TempDir(), Reports: reports, Inputs: []pipeline.IsolatedMount{
				{Source: fixture, Target: "/inputs/replay"},
				{Source: debs, Target: "/inputs/debs"},
			},
			Environment: []string{"HOME=/cache", "TMPDIR=/cache", "GOENV=off", "GOWORK=off", "GOTOOLCHAIN=local",
				"GOPROXY=off", "CGO_ENABLED=0", "NVKR_SOURCE_TAG=" + r.version},
			Command: []string{"/src/.nvkr-tools/go/bin/go", "test", "-mod=vendor", "-overlay=/inputs/replay/overlay.json",
				"-count=1", "-v", "-timeout=15m", "-run=^TestOVNImport$", "./internal/publish"},
		}, &output, &output)
	})
	t.Logf("%s", output)
	if err != nil {
		t.Fatalf("pinned OVN import: %v", err)
	}
}

// The fresh Packages file, not test output, is the required result.
type ovnDiagnostic []byte

func (d *ovnDiagnostic) Write(p []byte) (int, error) {
	*d = append(*d, p[:min(len(p), 4096-len(*d))]...)
	return len(p), nil
}
