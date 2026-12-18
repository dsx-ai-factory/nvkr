// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	yaml "go.yaml.in/yaml/v3"
)

const localNVKERepository = "https://github.com/dsx-ai-factory/nvke"

// NVKE pins its CAPI SPIFFE exec-auth images in these source overlays, and main
// moves them independently of the tagged release. Exact-main preparation
// therefore acquires the images that the frozen commit selects. NVKR still
// reviews each repository, and the runtime still compares each overlay exactly.
const localNVKECAPIAuthOverlays = "controller/deploy/k8s/capi-spiffe-exec-auth/"

var (
	localNVKECAPIAuthControllers = []string{"capd-controller-manager", "capi-controller-manager",
		"capi-kubeadm-bootstrap-controller-manager", "capi-kubeadm-control-plane-controller-manager"}
	localNVKECAPIAuthImages = map[string]string{"native-capi-exec-init-image": "init", "native-capi-exec-plugin-image": "plugin"}
)

// The production seam reads the frozen tree and the registry; contract tests
// replace it to keep the whole-graph preparation hermetic.
var acquireFrozenCAPIAuthImages = func(ctx context.Context, revision *catalog.SourceRevision, acquired map[string]catalog.Component) (map[string]catalog.Component, error) {
	paths := make([]string, 0, len(localNVKECAPIAuthControllers))
	for _, controller := range localNVKECAPIAuthControllers {
		paths = append(paths, localNVKECAPIAuthOverlays+controller+".yaml")
	}
	files, err := revision.ReadFiles(ctx, paths)
	if err != nil {
		return nil, err
	}
	references, err := frozenCAPIAuthReferences(files)
	if err != nil {
		return nil, err
	}
	selected := make(map[string]catalog.Component, len(acquired))
	for _, name := range slices.Sorted(maps.Keys(acquired)) {
		if selected[name], err = catalog.AcquireSourceImage(ctx, name, acquired[name], references[name]); err != nil {
			return nil, err
		}
	}
	return selected, nil
}

// PrepareLocalNVKESource freezes an exact main revision into fresh unsigned local
// inputs. The ordinary Run captures and replays these predecessor-pinned overlays;
// neither authored inputs nor the NVKE checkout are changed.
func PrepareLocalNVKESource(ctx context.Context, repository, definitionPath, environmentPath, out, commit string) (NativeBuildPreparation, error) {
	if ctx == nil || !runtimeSourceCommitValid(commit) {
		return NativeBuildPreparation{}, e.New(e.CodeUsage, "local NVKE source preparation requires a context and full commit")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	root, err := filepath.EvalSymlinks(repository)
	if err != nil {
		return NativeBuildPreparation{}, e.Wrap(e.CodeUsage, err, "resolve local source repository")
	}
	cwd, err := os.Getwd()
	if err == nil {
		cwd, err = filepath.EvalSymlinks(cwd)
	}
	if err != nil || cwd != root {
		return NativeBuildPreparation{}, e.New(e.CodeUsage, "local source preparation must run from its build repository")
	}
	// Local source selection has one maintained consumer, not an arbitrary graph
	// rewrite or a publication/qualification path.
	if definitionPath != "inputs/definitions/demo/amd64-nvidia-local-kvm.json" || environmentPath != "inputs/environments/local-amd64-kvm.json" {
		return NativeBuildPreparation{}, e.New(e.CodeEngineCapability, "local NVKE source preparation requires the default AMD64 NVIDIA inputs")
	}
	if filepath.IsAbs(out) || filepath.Clean(out) != out || !strings.HasPrefix(out, ".nvkr/") || strings.ContainsAny(out, "\r\n\x00") {
		return NativeBuildPreparation{}, e.New(e.CodeUsage, "local source preparation requires a fresh repository-relative .nvkr directory")
	}
	if _, err := os.Lstat(out); !os.IsNotExist(err) {
		return NativeBuildPreparation{}, e.New(e.CodeUsage, "local source preparation output already exists or cannot be inspected")
	}
	definition, err := authored.LoadDefinition(ctx, definitionPath)
	if err != nil {
		return NativeBuildPreparation{}, err
	}
	environment, err := authored.LoadEnvironment(ctx, environmentPath)
	if err != nil {
		return NativeBuildPreparation{}, err
	}
	if environment.Publication != nil || environment.Signing != nil {
		return NativeBuildPreparation{}, e.New(e.CodeEngineCapability, "local source preparation requires unsigned inputs")
	}
	// Hold each admitted stack for this preparation only. Shared outputs must
	// not repeatedly acquire the same pinned metadata during the three passes.
	type admittedStack struct {
		selection authored.Catalog
		stack     *catalog.Stack
	}
	var stacks []admittedStack
	loadStack := func(ctx context.Context, selection authored.Catalog) (*catalog.Stack, error) {
		if err := ctx.Err(); err != nil {
			return nil, e.Wrap(e.CodeTimeout, err, "local source catalog admission canceled")
		}
		for _, admitted := range stacks {
			if admitted.selection.Base == selection.Base && slices.Equal(admitted.selection.Overlays, selection.Overlays) {
				return admitted.stack, nil
			}
		}
		stack, err := loadFactoryCatalogStack(ctx, definitionPath, selection)
		if err != nil {
			return nil, err
		}
		selection.Overlays = slices.Clone(selection.Overlays)
		stacks = append(stacks, admittedStack{selection: selection, stack: stack})
		return stack, nil
	}
	baseline, err := compileDocumentsWithLoader(ctx, definitionPath, definition, environmentPath, environment, "local-source-preparation", loadStack)
	if err != nil {
		return NativeBuildPreparation{}, err
	}
	revision, err := catalog.ResolveSourceRevisionAtRef(ctx, localNVKERepository, "refs/heads/main", commit)
	if err != nil {
		return NativeBuildPreparation{}, err
	}
	components := make(map[string]map[string]catalog.Component)
	for _, output := range definition.Outputs {
		selection := definition.Catalog
		if output.Catalog != nil {
			selection = *output.Catalog
		} else if len(baseline.CatalogCandidates) != 0 {
			candidate, err := selectCatalogCandidate(output, baseline.CatalogCandidates)
			if err != nil {
				return NativeBuildPreparation{}, err
			}
			selection = candidate.Selection
		}
		stack, err := loadStack(ctx, selection)
		if err != nil {
			return NativeBuildPreparation{}, err
		}
		frozen, err := catalog.ApplySourceRevision(stack, revision)
		if err != nil {
			return NativeBuildPreparation{}, err
		}
		components[output.Name] = frozen.Catalog.Components
	}
	acquired, err := capiAuthAcquisitions(components)
	if err != nil {
		return NativeBuildPreparation{}, err
	}
	if acquired, err = acquireFrozenCAPIAuthImages(ctx, revision, acquired); err != nil {
		return NativeBuildPreparation{}, err
	}
	prepared, err := prepareLocalInputsWithScope(ctx, definitionPath, environmentPath, out, map[string]any{}, func(*authored.Environment, string) error { return nil },
		func(output authored.DefinitionOutput, name string, original catalog.Component) (catalog.Component, bool, error) {
			selected, ok := components[output.Name][name]
			if !ok {
				return original, false, e.New(e.CodeInvalidCatalog, "source preparation lost component %q", name)
			}
			if frozen, ok := acquired[name]; ok {
				return frozen, true, nil
			}
			if !selected.FromSource || strings.TrimSuffix(selected.Repo, ".git") != localNVKERepository {
				return original, false, nil
			}
			if name == "nvke-image-inputs" {
				// Exact-main composition requires a version; the frozen release's
				// composer predates that option and keeps its original command.
				selected.BuildCommand = []string{"python3", "/src/os-image/packer/scripts/compose-image-inputs.py",
					"--version", selected.Tag,
					"--architecture", "{{.Arch}}",
					"--materials-dir", "/nvkr/inputs/materials",
					"--source-files-dir", "/src/os-image/files",
					"--output", "/src/nvkr-output/image-inputs.tar",
					"--source-date-epoch", strconv.FormatInt(selected.SourceDate, 10)}
			}
			return selected, true, nil
		}, true, loadStack)
	if err != nil {
		return NativeBuildPreparation{}, err
	}
	return NativeBuildPreparation{Definition: prepared.Definition, Environment: prepared.Environment}, nil
}

// capiAuthAcquisitions selects each CAPI acquisition once across the frozen
// output catalogs. Both roles are required, and sibling outputs cannot diverge.
func capiAuthAcquisitions(components map[string]map[string]catalog.Component) (map[string]catalog.Component, error) {
	acquired := make(map[string]catalog.Component, len(localNVKECAPIAuthImages))
	for _, output := range slices.Sorted(maps.Keys(components)) {
		for name := range localNVKECAPIAuthImages {
			component, ok := components[output][name]
			if previous, seen := acquired[name]; ok && seen && !reflect.DeepEqual(previous, component) {
				return nil, e.New(e.CodeInvalidCatalog, "local NVKE source outputs select different %q acquisitions", name)
			} else if ok {
				acquired[name] = component
			}
		}
	}
	if len(acquired) != len(localNVKECAPIAuthImages) {
		return nil, e.New(e.CodeInvalidCatalog, "local NVKE main source requires both CAPI authentication acquisitions %q", slices.Sorted(maps.Keys(localNVKECAPIAuthImages)))
	}
	return acquired, nil
}

// frozenCAPIAuthReferences maps each acquisition to the one image reference
// that every frozen controller overlay selects for its role.
func frozenCAPIAuthReferences(files map[string][]byte) (map[string]string, error) {
	roles := make(map[string]string)
	for _, controller := range localNVKECAPIAuthControllers {
		path := localNVKECAPIAuthOverlays + controller + ".yaml"
		raw, ok := files[path]
		if !ok {
			return nil, e.New(e.CodeInvalidCatalog, "frozen NVKE source lacks CAPI authentication overlay %s", path)
		}
		var overlay struct {
			Spec struct {
				Template struct {
					Spec struct {
						InitContainers []struct{ Name, Image string } `yaml:"initContainers"`
						Volumes        []struct {
							Name  string
							Image struct{ Reference string }
						}
					}
				}
			}
		}
		if err := yaml.Unmarshal(raw, &overlay); err != nil {
			return nil, e.Wrap(e.CodeInvalidCatalog, err, "decoding frozen NVKE CAPI authentication overlay %s", path)
		}
		found := make(map[string][]string)
		for _, init := range overlay.Spec.Template.Spec.InitContainers {
			if init.Name == "install-spiffe-exec-plugin" {
				found["init"] = append(found["init"], init.Image)
			}
		}
		for _, volume := range overlay.Spec.Template.Spec.Volumes {
			if volume.Name == "spiffe-exec-plugin" {
				found["plugin"] = append(found["plugin"], volume.Image.Reference)
			}
		}
		for _, role := range []string{"init", "plugin"} {
			if len(found[role]) != 1 || found[role][0] == "" || roles[role] != "" && roles[role] != found[role][0] {
				return nil, e.New(e.CodeInvalidCatalog, "frozen NVKE CAPI authentication overlays do not select one %s image (%s: %q)", role, path, found[role])
			}
			roles[role] = found[role][0]
		}
	}
	references := make(map[string]string, len(localNVKECAPIAuthImages))
	for name, role := range localNVKECAPIAuthImages {
		references[name] = roles[role]
	}
	return references, nil
}
