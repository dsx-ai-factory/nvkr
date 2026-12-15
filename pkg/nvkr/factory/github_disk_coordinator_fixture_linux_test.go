// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package factory

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// This fixture issues original Packer and diagnostic owners through public APIs.
// Its controlled ELF implements only the local daemon protocol needed here; it
// does not run Docker or Packer and supplies no guest inventory or inspection.
type diskCoordinatorFixture struct {
	root, runtime string
	workspace     *os.File
	plan          *Plan
	node          Node
}

func newDiskCoordinatorFixture(t *testing.T, ctx context.Context) diskCoordinatorFixture {
	t.Helper()
	root := t.TempDir()
	// Retained diagnostics are deliberately sealed read-only by their owners.
	// Run after those later-registered owner cleanups, before TempDir deletion.
	t.Cleanup(func() {
		if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return os.Chmod(path, 0o700)
			}
			return nil
		}); err != nil {
			t.Errorf("restoring fixture directory permissions for cleanup: %v", err)
		}
	})
	t.Chdir(root)
	for name, raw := range map[string][]byte{"node.qcow2": testQCOW2HeaderPayload(), "agent.deb": []byte("controlled staged package"), "installer.iso": []byte("controlled installer")} {
		if err := os.WriteFile(filepath.Join(root, name), raw, 0600); err != nil {
			t.Fatal(err)
		}
	}
	arch := runtime.GOARCH
	source := filepath.Join(root, "runtime.go")
	if err := os.WriteFile(source, []byte(diskCoordinatorRuntimeSource), 0600); err != nil {
		t.Fatal(err)
	}
	runtimePath := filepath.Join(root, "docker")
	command := exec.CommandContext(ctx, "go", "build", "-trimpath", "-ldflags", "-X main.fixtureRoot="+root, "-o", runtimePath, source)
	command.Env = append(os.Environ(), "CGO_ENABLED=0")
	if raw, err := command.CombinedOutput(); err != nil {
		t.Fatalf("building controlled native ELF: %v %s", err, raw)
	}
	runtimeBytes, err := os.ReadFile(runtimePath)
	if err != nil {
		t.Fatal(err)
	}
	pin := pipeline.FileDigest(runtimeBytes)
	if err := os.WriteFile(filepath.Join(root, "pin"), []byte(pin), 0600); err != nil {
		t.Fatal(err)
	}
	declared, environment, stack := vmFactoryInputs(t, "linux/"+arch, execution.CapabilityForbidden)
	environment.Runtime.Runtime = "docker"
	environment.ToolchainAccess.PublicRoots = append(environment.ToolchainAccess.PublicRoots, "example.test/packer")
	slices.Sort(environment.ToolchainAccess.PublicRoots)
	image := stack.Catalog.Components["image"]
	image.BuildCommand = nil
	image.Packer = &catalog.PackerConfig{ProjectPath: "os-image/packer", PackerVersion: "1.14.2", BuildName: "image.qemu.node", ArchitectureVariable: "architecture", AcceleratorVariable: "accelerator", MaterialManifestVariable: "material_manifest", OutputDirectoryVariable: "output_directory"}
	image.Materials = map[string]string{"installer-iso": "runtime", "image-inputs": "agent"}
	image.BuildRequirements = execution.Clone(image.BuildRequirements)
	// This controlled executable is compiled for the actual native host only;
	// do not inherit the two-host routes of the general Plan fixture.
	image.Platforms = []string{"linux/" + arch}
	image.BuildRequirements.AllowedHostPlatforms = []execution.HostPlatform{execution.HostPlatform("linux/" + arch)}
	image.BuildRequirements.Resources = &execution.ResourceRequest{CPUMillis: 1000, MemoryMiB: 512, EphemeralStorageMiB: 128}
	image.BuildRequirements.TimeoutSeconds = 60
	image.ToolchainImages = map[string]string{arch: "example.test/packer@" + pin}
	// Declare only this test's minimum TCG route, not the general fixture's
	// fictional 16 GiB KVM grant. LocalVM admission independently observes and
	// authenticates the actual host capacity before executing this fixture.
	for _, class := range environment.ExecutionClasses {
		if class.HostPlatform != execution.HostPlatform("linux/"+arch) {
			continue
		}
		class.Capabilities = nil
		class.Resources = execution.ResourceCapacity{CPUMillis: 1000, MemoryMiB: 512, EphemeralStorageMiB: 128}
		environment.ExecutionClasses = []execution.Class{class}
		break
	}
	// The fixture checkout is genuinely measured and then authenticated by
	// pipeline's normal fetch/materialization owner, never a receipt literal.
	checkout := filepath.Join(root, "source")
	if err := os.MkdirAll(filepath.Join(checkout, "os-image/packer"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(checkout, "os-image/packer/node.pkr.hcl"), []byte("packer {}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", checkout}, args...)...)
		raw, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("controlled source git %v: %v %s", args, err, raw)
		}
		return strings.TrimSpace(string(raw))
	}
	git("init", "-q")
	git("add", ".")
	git("-c", "commit.gpgsign=false", "-c", "user.name=NVKR Test", "-c", "user.email=nvkr@example.test", "commit", "-qm", "controlled source")
	image.Commit, image.TreeHash = git("rev-parse", "HEAD"), git("rev-parse", "HEAD^{tree}")
	stack.Catalog.Components["image"] = image
	for _, entry := range []struct{ component, file, kind string }{{"runtime", "installer.iso", "raw"}, {"agent", "agent.deb", "host-package"}} {
		raw, err := os.ReadFile(filepath.Join(root, entry.file))
		if err != nil {
			t.Fatal(err)
		}
		stack.Catalog.Components[entry.component] = catalog.Component{Platforms: []string{"linux/" + arch}, OutputType: entry.kind, Tag: "v1.0.0", SourceDate: 1,
			Prebuilt: &catalog.Prebuilt{URL: "https://example.test/" + entry.file, Digests: map[string]string{arch: pipeline.FileDigest(raw)}, Evidence: &catalog.ExternalEvidence{None: true}}}
	}
	declared.Outputs[0].Components = []string{"agent", "image", "runtime"}
	stack, err = catalog.ApplyStack(stack.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Compile(ctx, declared, environment, stack, "controlled-test")
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := os.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = workspace.Close() })
	_, artifacts := planIndex(plan)
	var node Node
	for _, selected := range plan.Graph.Nodes {
		if selected.IRNode == "build-image" {
			node = selected
		}
	}
	if node.ID == "" {
		t.Fatal("no compiled root")
	}
	for _, selected := range plan.Builds[0].Graph.Nodes {
		if selected.Kind == ir.KindFetch {
			artifact := artifacts["source/node-image/"+selected.ID]
			if err := os.MkdirAll(filepath.Dir(artifact.Path), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(checkout, artifact.Path); err != nil {
				t.Fatal(err)
			}
		}
	}
	return diskCoordinatorFixture{root: root, runtime: runtimePath, workspace: workspace, plan: plan, node: node}
}

func (fixture diskCoordinatorFixture) produceWithDiagnostics(t *testing.T, ctx context.Context) (*LocalRunResult, *pipeline.PackerArtifact, *pipeline.PackerDiagnosticSink) {
	t.Helper()
	owner := localDiskRunResult(t, fixture.plan)
	t.Cleanup(func() { _ = owner.Close() })
	session, err := pipeline.NewNodeSession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(session.Close)
	_, artifacts := planIndex(fixture.plan)
	for _, instruction := range fixture.plan.Builds[0].Graph.Nodes {
		if instruction.Kind == ir.KindFetch {
			artifact := artifacts["source/node-image/"+instruction.ID]
			sourceRoot := strings.TrimSuffix(artifact.Path, "/"+instruction.Dest)
			if _, err := session.ExecNode(instruction, pipeline.RunOptions{Ctx: ctx, Launch: true, SourceRoot: sourceRoot, Stdout: io.Discard, Stderr: io.Discard}); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, component := range []string{"runtime", "agent"} {
		var operation Node
		for _, node := range fixture.plan.Graph.Nodes {
			if node.BuildTarget == "node-image" && node.IRNode == "pull-"+component {
				operation = node
			}
		}
		_, instruction, err := fixture.plan.producerInstruction(operation)
		if err != nil {
			t.Fatal(err)
		}
		filename := "agent.deb"
		if component == "runtime" {
			filename = "installer.iso"
		}
		raw, err := os.ReadFile(filepath.Join(fixture.root, filename))
		if err != nil {
			t.Fatal(err)
		}
		payload := artifacts["artifact/node-image/"+component]
		if err := os.MkdirAll(filepath.Dir(payload.Path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(payload.Path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		record := &pipeline.ArtifactResult{Component: component, OutputType: instruction.OutputType, SHA256: pipeline.FileDigest(raw), Size: int64(len(raw)), AbsPath: payload.Path, Qualification: pipeline.ArtifactProfileFreeAcquisition, EngineClass: ir.EnginePrebuiltAcquire}
		if err := executeProducer(ctx, fixture.plan, operation, "docker", 1, io.Discard, io.Discard, func(ir.Node, pipeline.RunOptions) (*pipeline.ArtifactResult, error) { return record, nil }, owner); err != nil {
			t.Fatal(err)
		}
	}
	diagnostics, err := pipeline.NewPackerDiagnosticSink(ctx, fixture.workspace)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = diagnostics.Close() })
	executor, err := (localVMPackerResolver{}).Admit(ctx, fixture.plan, session, vmDriverRunConfig{Runtime: fixture.runtime, Diagnostics: diagnostics, Stdout: io.Discard, Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = executor.Close() })
	admission, err := AdmitLocalVMBuild(ctx, fixture.plan, fixture.node.ID, fixture.workspace)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = admission.Close() })
	var original *pipeline.PackerArtifact
	if err := populateDiskProducerCompletion(ctx, fixture.plan, fixture.node.ID, owner, func(ctx context.Context, node Node, _ ir.Node) (*pipeline.PackerArtifact, *pipeline.ArtifactResult, error) {
		artifact, result, err := dispatchAdmittedVMProducer(ctx, admission, fixture.plan, node, executor, owner)
		original = artifact
		return artifact, result, err
	}); err != nil {
		t.Fatal(err)
	}
	if original == nil {
		t.Fatal("real public executor did not issue original artifact")
	}
	return owner, original, diagnostics
}

const diskCoordinatorRuntimeSource = `package main
import("archive/tar";"crypto/sha256";"encoding/json";"fmt";"io";"os";"path/filepath";"runtime";"strings")
var fixtureRoot string
func fail(err error){ if err!=nil {fmt.Fprintln(os.Stderr,err);os.Exit(90)} }
func read(name string) []byte {raw,err:=os.ReadFile(filepath.Join(fixtureRoot,name));fail(err);return raw}
func value(args []string,key string) string {for i,arg:=range args {if arg==key&&i+1<len(args){return args[i+1]};if strings.HasPrefix(arg,key+"="){return strings.TrimPrefix(arg,key+"=")}};return ""}
func id(name string) string{return fmt.Sprintf("%x",sha256.Sum256([]byte(name)))}
func put(name string,v any){raw,err:=json.Marshal(v);fail(err);fail(os.WriteFile(filepath.Join(fixtureRoot,name),raw,0600))}
func container(name string) []string {var args []string;fail(json.Unmarshal(read("container-"+name),&args));return args}
func carrier(name string,raw []byte){w:=tar.NewWriter(os.Stdout);fail(w.WriteHeader(&tar.Header{Name:name,Mode:0600,Typeflag:tar.TypeReg,Format:tar.FormatUSTAR,Size:int64(len(raw))}));_,err:=w.Write(raw);fail(err);fail(w.Close())}
func main(){a:=os.Args[1:];if len(a)==0{os.Exit(96)};pin:=string(read("pin"))
switch a[0]{
case "version":fmt.Print("{\"Client\":{\"Version\":\"fixture\"},\"Server\":{\"Version\":\"fixture\"}}")
case "info":fmt.Print("\"controlled-original-daemon\"")
case "image":ref:=a[len(a)-1];if strings.Contains(ref,"--format"){os.Exit(96)};fail(json.NewEncoder(os.Stdout).Encode(map[string]any{"Id":pin,"RepoDigests":[]string{ref},"Os":"linux","Architecture":runtime.GOARCH,"Config":map[string]any{"Env":[]string{}}}))
case "volume":switch a[1]{case "create":name:=a[len(a)-1];labels:=map[string]string{};for i,arg:=range a {if arg=="--label"&&i+1<len(a){k,v,_:=strings.Cut(a[i+1],"=");labels[k]=v}};put("volume-"+name,map[string]any{"Name":name,"Driver":"local","Options":map[string]string{},"Labels":labels});fmt.Println(name)
case "inspect":_,err:=os.Stdout.Write(read("volume-"+a[len(a)-1]));fail(err)
case "rm":fail(os.Remove(filepath.Join(fixtureRoot,"volume-"+a[len(a)-1])))
default:os.Exit(96)}
case "container":name:=a[len(a)-1];fail(json.NewEncoder(os.Stdout).Encode(map[string]any{"Id":name,"Image":pin}))
case "create":name:=value(a,"--name");put("container-"+name,a);put("container-"+id(name),a);fmt.Print(id(name))
case "cp":if a[1]=="-"{_,err:=io.Copy(io.Discard,os.Stdin);fail(err);break};source:=a[1];switch {case strings.Contains(source,".qcow2"):carrier(filepath.Base(source),read("node.qcow2"));default:carrier("serial.log",[]byte("controlled serial diagnostic"))}
case "start":args:=container(a[len(a)-1]);name:=value(args,"--name");switch {
case strings.Contains(name,"-version"):fmt.Print("Packer v1.14.2\n")
case strings.Contains(name,"-validate"):fmt.Print("The configuration is valid.\n")
default:_,err:=io.Copy(io.Discard,os.Stdin);fail(err)}
case "ps":filter:=value(a,"--filter");for _,entry:=range mustEntries(){if !strings.HasPrefix(entry.Name(),"container-")||len(strings.TrimPrefix(entry.Name(),"container-"))==64{continue};args:=container(strings.TrimPrefix(entry.Name(),"container-"));for _,arg:=range args {if arg=="--"+filter||arg==strings.TrimPrefix(filter,"label="){fmt.Println(id(value(args,"--name")));break}}}
case "rm":for _,target:=range a[1:] {if strings.HasPrefix(target,"-"){continue};args:=container(target);name:=value(args,"--name");fail(os.Remove(filepath.Join(fixtureRoot,"container-"+name)));fail(os.Remove(filepath.Join(fixtureRoot,"container-"+id(name))))}
default:os.Exit(96)}}
func mustEntries() []os.DirEntry {entries,err:=os.ReadDir(fixtureRoot);fail(err);return entries}
`
