// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/internal/testimager"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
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
			})
		}
	}
}

// Lifecycle observation maps an imager bundle's one member back to the output's
// one component, and refuses every bundle that packaging could not have written.
func TestImagerLifecycleObservationBindsOriginalMember(t *testing.T) {
	const member = "qcow-imager.efi"
	for _, arch := range []string{"amd64", "arm64"} {
		for _, tc := range []struct {
			name     string
			plain    string                             // package without the imager declaration, entry named this
			forge    func(*delivery.BinaryBundle)       // rewrite the packaged bundle's config
			declare  func(*definition.DefinitionOutput) // change the Plan's declaration after packaging
			producer bool                               // change the producer's bytes after packaging
			inspect  bool                               // bundle inspection itself refuses the forged bundle
			packaged bool                               // the one-packaged-member guard refuses the inspected bundle
			want     e.Code
		}{
			{name: "valid"},
			{name: "plain bundle named after the component", plain: "producer", want: e.CodeEngineCapability},
			{name: "plain bundle named after the member", plain: member, want: e.CodeEngineCapability},
			{name: "uninspected binding", forge: func(b *delivery.BinaryBundle) { b.Boot.Inspection = "" }, want: e.CodeEngineCapability},
			{name: "other purpose", forge: func(b *delivery.BinaryBundle) { b.Purpose = "other" }, want: e.CodeVerifyFailed},
			{name: "other profile", declare: func(o *definition.DefinitionOutput) { o.Imager.Profile = "other-v2" }, want: e.CodeVerifyFailed},
			{name: "other member", declare: func(o *definition.DefinitionOutput) { o.Imager.Member = "other.efi" }, want: e.CodeVerifyFailed},
			{name: "other declared platform", declare: func(o *definition.DefinitionOutput) { o.Platform = "linux/riscv64" }, want: e.CodeVerifyFailed},
			{name: "undeclared binding", declare: func(o *definition.DefinitionOutput) { o.Imager = nil }, want: e.CodeVerifyFailed},
			{name: "forged binding on a plain output", plain: "producer", forge: func(b *delivery.BinaryBundle) {
				b.SchemaVersion = delivery.BinaryBootSchemaVersion
				b.Boot = &delivery.BinaryBootBinding{Member: "producer", Profile: "original-v1", Inspection: delivery.ImagerInspectionVersion}
			}, declare: func(o *definition.DefinitionOutput) { o.Imager = nil }, want: e.CodeVerifyFailed},
			{name: "other producer bytes", producer: true, want: e.CodeVerifyFailed},
			// The forged layer keeps the real bytes, so bundle inspection refuses this before
			// the observer. A consistent size change needs other bytes, which the digest comparison refuses first.
			{name: "config size differs from its layer", forge: func(b *delivery.BinaryBundle) { b.Entries[0].Size++ }, inspect: true, want: e.CodeVerifyFailed},
			{name: "extra entry", forge: func(b *delivery.BinaryBundle) {
				extra := b.Entries[0]
				extra.Name, extra.InstallPath = "zz-extra", "/efi/zz-extra"
				b.Entries = append(b.Entries, extra)
			}, packaged: true, want: e.CodeVerifyFailed},
			{name: "executable member", forge: func(b *delivery.BinaryBundle) { b.Entries[0].Mode = 0o755 }, packaged: true, want: e.CodeVerifyFailed},
			{name: "other install path", forge: func(b *delivery.BinaryBundle) { b.Entries[0].InstallPath = "/usr/local/bin/" + member }, packaged: true, want: e.CodeVerifyFailed},
			{name: "release metadata", forge: func(b *delivery.BinaryBundle) {
				b.ReleaseSetDigest, b.InventoryDigest = "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
			}, packaged: true, want: e.CodeVerifyFailed},
		} {
			t.Run(arch+"/"+tc.name, func(t *testing.T) {
				if localBootMockBuild && tc.name == "uninspected binding" {
					t.Skip("mock builds accept an uninspected binding")
				}
				ctx := t.Context()
				root := t.TempDir()
				name, platform := "qcow-imager-"+arch, "linux/"+arch
				rawPath, recordPath := filepath.Join(root, "payload"), filepath.Join(root, "result.json")
				writeProducer := func(raw []byte) {
					t.Helper()
					if err := os.WriteFile(rawPath, raw, 0o600); err != nil {
						t.Fatal(err)
					}
					digest, err := digestFactoryPath(ctx, rawPath)
					if err != nil {
						t.Fatal(err)
					}
					record, err := canonical.Marshal(pipeline.ArtifactResult{Component: "producer", OutputType: "host-package", SHA256: digest, Size: int64(len(raw))})
					if err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(recordPath, record, 0o600); err != nil {
						t.Fatal(err)
					}
				}
				writeProducer(testimager.UKI(arch))
				kind := lifecyclePackageKind("executable")
				input := "producer"
				if tc.plain != "" {
					// The ordinary packager names its entry after the input.
					input = tc.plain
				}
				artifacts := map[string]Artifact{
					"raw":     {ID: "raw", Name: input, Kind: "host-package", BuildTarget: name, Component: "producer", Path: rawPath},
					"result":  {ID: "result", Kind: "producer-result", BuildTarget: name, Component: "producer", Path: recordPath},
					"package": {ID: "package", Name: name, Kind: kind, Producer: "package", Path: filepath.Join(root, "package")},
				}
				node := Node{ID: "package", Kind: NodePackage, PackageKind: kind, Inputs: []string{"raw"}, Outputs: []string{"package"}}
				buildDigest := "sha256:" + strings.Repeat("a", 64)
				imager := &definition.ImagerOutput{Member: member, Profile: "original-v1"}
				plan := &Plan{Builds: []BuildPlan{{Name: name, BuildDigest: buildDigest, Platform: platform,
					Graph: &ir.Graph{Nodes: []ir.Node{{ID: "build", Kind: ir.KindBuild, Component: "producer", OutputType: "host-package", Version: "1.0.0", Platform: platform, Env: []ir.EnvVar{{Name: "SOURCE_DATE_EPOCH", Value: "1733939955"}}}}}}},
					Graph: ArtifactGraph{Nodes: []Node{node}},
					Definition: definition.Definition{Outputs: []definition.DefinitionOutput{{Name: name, Format: definition.OutputExecutable, Platform: platform,
						Components: []string{"producer"}, Imager: imager}}},
					LifecycleOutputs: []LifecycleOutputPlan{{Name: name, Kind: "executable", ArtifactID: "package", BuildDigest: buildDigest, Components: []string{"producer"}}},
				}
				for _, id := range []string{"raw", "result", "package"} {
					plan.Graph.Artifacts = append(plan.Graph.Artifacts, artifacts[id])
				}
				if tc.plain != "" {
					plan.Definition.Outputs[0].Imager = nil
				}
				if err := executePackage(ctx, plan, node, artifacts, io.Discard); err != nil {
					t.Fatal(err)
				}
				plan.Definition.Outputs[0].Imager = imager
				if tc.forge != nil {
					forged := artifacts["package"]
					forged.Path = forgeBinaryBundle(t, forged.Path, tc.forge)
					artifacts["package"] = forged
					// Pin the stage that refuses: inspection here, otherwise the observer.
					inspected, _, err := delivery.InspectBinaryBundle(ctx, forged.Path)
					if tc.inspect && factoryErrorCode(err) != e.CodeVerifyFailed || !tc.inspect && err != nil {
						t.Fatalf("inspection of the forged bundle: %v", err)
					}
					// The one-member guard, not a later producer lookup, refuses these.
					if tc.packaged {
						_, err := imagerBundleMember(plan, plan.LifecycleOutputs[0].Name, "linux/"+arch, inspected)
						if factoryErrorCode(err) != e.CodeVerifyFailed || !strings.Contains(err.Error(), "differs from its one packaged member") {
							t.Fatalf("one-member guard did not refuse the forged bundle: %v", err)
						}
					}
				}
				if tc.declare != nil {
					tc.declare(&plan.Definition.Outputs[0])
				}
				if tc.producer {
					writeProducer(append(testimager.UKI(arch), 0))
				}
				observed, err := ObserveLifecyclePayload(ctx, plan, plan.LifecycleOutputs[0], artifacts)
				if tc.want != "" {
					if factoryErrorCode(err) != tc.want {
						t.Fatalf("code = %q, want %q: %v", factoryErrorCode(err), tc.want, err)
					}
					// A producer lookup refuses with the same code, so pin the observer's reason too.
					if tc.packaged && !strings.Contains(err.Error(), "differs from its one packaged member") {
						t.Fatalf("observer did not refuse through the one-member guard: %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				_, inspected, err := delivery.InspectBinaryBundle(ctx, artifacts["package"].Path)
				if err != nil {
					t.Fatal(err)
				}
				descriptor, err := delivery.PayloadDescriptor(ctx, artifacts["package"].Path)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(observed.Components, []string{"producer"}) || observed.Digest != descriptor.Digest ||
					observed.SemanticDigest != inspected.SemanticDigest || observed.Digest == observed.SemanticDigest {
					t.Fatalf("imager observation = %+v", observed)
				}
				outputs, err := lifecyclePublicationOutputs(ctx, plan, Node{Inputs: []string{"raw", "result", "package"}}, artifacts)
				if err != nil || len(outputs) != 1 || !reflect.DeepEqual(outputs[0].Components, []string{"producer"}) {
					t.Fatalf("publication outputs = %+v, %v", outputs, err)
				}
			})
		}
	}
}

// forgeBinaryBundle copies a packaged bundle into a new layout whose config is
// changed. Its OCI digests still verify, so only the bundle's own validation
// and the observer stand between the change and acceptance.
func forgeBinaryBundle(t *testing.T, src string, change func(*delivery.BinaryBundle)) string {
	t.Helper()
	bundle, _, err := delivery.InspectBinaryBundle(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	change(&bundle)
	semantic, err := bundle.Digest()
	if err != nil {
		t.Fatal(err)
	}
	config, err := canonical.Marshal(bundle)
	if err != nil {
		t.Fatal(err)
	}
	readJSON := func(path string) map[string]any {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var value map[string]any
		if err := json.Unmarshal(raw, &value); err != nil {
			t.Fatal(err)
		}
		return value
	}
	blob := func(digest string) string {
		return filepath.Join("blobs", "sha256", strings.TrimPrefix(digest, "sha256:"))
	}
	dst := filepath.Join(t.TempDir(), "forged")
	if err := os.MkdirAll(filepath.Join(dst, "blobs", "sha256"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(raw []byte) (string, int) {
		t.Helper()
		sum := sha256.Sum256(raw)
		digest := "sha256:" + hex.EncodeToString(sum[:])
		if err := os.WriteFile(filepath.Join(dst, blob(digest)), raw, 0o644); err != nil {
			t.Fatal(err)
		}
		return digest, len(raw)
	}
	index := readJSON(filepath.Join(src, "index.json"))
	descriptor := index["manifests"].([]any)[0].(map[string]any)
	oldManifest := descriptor["digest"].(string)
	manifest := readJSON(filepath.Join(src, blob(oldManifest)))
	configDescriptor := manifest["config"].(map[string]any)
	oldConfig := configDescriptor["digest"].(string)
	configDescriptor["digest"], configDescriptor["size"] = write(config)
	// Inspection streams the layer, so it must carry the forged members as well.
	layerDescriptor := manifest["layers"].([]any)[0].(map[string]any)
	oldLayer := layerDescriptor["digest"].(string)
	layerDescriptor["digest"], layerDescriptor["size"] = write(forgeBinaryLayer(t, filepath.Join(src, blob(oldLayer)), bundle.Entries))
	manifestRaw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	descriptor["digest"], descriptor["size"] = write(manifestRaw)
	descriptor["annotations"].(map[string]any)["dev.nvkr.semantic.digest"] = semantic
	index["annotations"].(map[string]any)["dev.nvkr.semantic.digest"] = semantic
	indexRaw, err := json.Marshal(index)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, "index.json"), indexRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	// Carry every other file over unchanged: the layout marker.
	keep := []string{"oci-layout"}
	entries, err := os.ReadDir(filepath.Join(src, "blobs", "sha256"))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if digest := "sha256:" + entry.Name(); digest != oldManifest && digest != oldConfig && digest != oldLayer {
			keep = append(keep, blob(digest))
		}
	}
	for _, path := range keep {
		raw, err := os.ReadFile(filepath.Join(src, path))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dst, path), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dst
}

// forgeBinaryLayer rewrites a bundle layer to hold exactly the given entries.
// A member keeps its original bytes; a new member copies the first original one.
func forgeBinaryLayer(t *testing.T, src string, entries []delivery.BinaryEntry) []byte {
	t.Helper()
	file, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	gz, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	original := map[string][]byte{}
	var first []byte
	for reader := tar.NewReader(gz); ; {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(reader)
		if err != nil {
			t.Fatal(err)
		}
		if first == nil {
			first = raw
		}
		original[header.Name] = raw
	}
	var layer bytes.Buffer
	out := gzip.NewWriter(&layer)
	writer := tar.NewWriter(out)
	for _, entry := range entries {
		raw, ok := original["files/"+entry.Name]
		if !ok {
			raw = first
		}
		if err := writer.WriteHeader(&tar.Header{Name: "files/" + entry.Name, Mode: int64(entry.Mode), Typeflag: tar.TypeReg, Size: int64(len(raw))}); err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(raw); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(writer.Close(), out.Close()); err != nil {
		t.Fatal(err)
	}
	return layer.Bytes()
}
