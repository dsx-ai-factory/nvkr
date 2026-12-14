// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

// PlanStoreDirectory contains frozen Plan records and script blobs shared by
// generated GitHub bundles. Manifests describe ownership; legacy manifests
// additionally bind exact bytes. A path alone grants no execution authority.
const PlanStoreDirectory = ".github/nvkr-plan-store"

func planStorePath(raw []byte, extension string) string {
	return PlanStoreDirectory + "/" + strings.TrimPrefix(pipeline.FileDigest(raw), "sha256:") + extension
}

// Named addresses are deterministic for one object's logical role and exact
// bytes. The suffix is a locator; Plan admission validates the complete records.
func namedPlanStorePath(logical string, raw []byte, extension string) (string, error) {
	name := PlanStoreDirectory + "/" + logical + "@" + strings.TrimPrefix(pipeline.FileDigest(raw), "sha256:")[:12] + extension
	if !isPlanStorePath(name) {
		return "", e.New(e.CodePipelineDrift, "unsafe logical Plan object name %q", logical)
	}
	return name, nil
}

func isPlanStorePath(name string) bool {
	if strings.ContainsFunc(name, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) || !safeGeneratedPath(name) || !strings.HasPrefix(name, PlanStoreDirectory+"/") || (path.Ext(name) != ".json" && path.Ext(name) != ".sh") {
		return false
	}
	base := strings.TrimSuffix(path.Base(name), path.Ext(name))
	if path.Dir(name) == PlanStoreDirectory {
		// Previous generated manifests retain retirement authority during migration.
		return canonical.IsDigest("sha256:" + base)
	}
	kind, _, _ := strings.Cut(strings.TrimPrefix(name, PlanStoreDirectory+"/"), "/")
	switch kind {
	case "plan", "catalogs", "components", "sources", "steps", "resolved-components", "scripts", "graph", "definition", "composition", "environment", "actions", "overlays", "tools", "outputs", "routes", "runtime-inputs", "targets", "records":
	default:
		return false
	}
	at := strings.LastIndex(base, "@")
	if at < 0 {
		return path.Ext(name) == ".json" && (kind == "plan" || kind == "steps") && base != "" && !strings.HasPrefix(base, ".")
	}
	if at <= 0 || len(base)-at-1 != 12 {
		return false
	}
	suffix := base[at+1:]
	for _, c := range suffix {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

func planStoreMatches(name string, raw []byte) bool {
	if !isPlanStorePath(name) {
		return false
	}
	if path.Dir(name) == PlanStoreDirectory {
		return planStorePath(raw, path.Ext(name)) == name
	}
	base := strings.TrimSuffix(path.Base(name), path.Ext(name))
	if !strings.Contains(base, "@") {
		return true
	} // Stable records are validated when the complete Plan is reconstructed.
	suffix := base[strings.LastIndex(base, "@")+1:]
	return suffix == strings.TrimPrefix(pipeline.FileDigest(raw), "sha256:")[:12]
}

func isPlanStoreRecord(name string) bool { return isPlanStorePath(name) && path.Ext(name) == ".json" }
func isPlanStoreScript(name string) bool { return isPlanStorePath(name) && path.Ext(name) == ".sh" }

// Other manifests describe shared-file ownership, not executable authority.
// Inspect only the finite producer namespace, never arbitrary repository paths.
// Keep present bundles even when their manifests own no shared records.
func planStoreOwnership(ctx context.Context, root string, except ...string) (map[string]planStoreOwner, map[string]bool, error) {
	result := map[string]planStoreOwner{}
	observedBytes := int64(0)
	bundles := map[string]bool{}
	if err := validateGeneratedDirectoryChain(root, ".github"); err != nil {
		return nil, nil, err
	}
	directory, _, err := securepath.OpenDirectory(filepath.Join(root, ".github"))
	if err != nil {
		return nil, nil, e.Wrap(e.CodePipelineDrift, err, "opening shared Plan owners")
	}
	defer func() { _ = directory.Close() }()
	entries, err := directory.ReadDir(maxGeneratedDirEntries + 1)
	if (err != nil && !errors.Is(err, io.EOF)) || len(entries) > maxGeneratedDirEntries {
		return nil, nil, e.New(e.CodePipelineDrift, "shared Plan owners exceed directory bound")
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, nil, e.Wrap(e.CodeTimeout, err, "reading shared Plan owners")
		}
		layout, ok := githubWorkflowNamespace(".github/workflows/" + entry.Name() + ".yml")
		if !ok || slices.Contains(except, layout.manifestPath) {
			continue
		}
		if err := validateGeneratedDirectoryChain(root, path.Dir(layout.manifestPath)); err != nil {
			return nil, nil, e.Wrap(e.CodePipelineDrift, err, "unsafe Plan owner directory")
		}
		if _, err := os.Lstat(filepath.Join(root, layout.manifestPath)); errors.Is(err, os.ErrNotExist) {
			continue
		}
		owner := &GeneratedBundle{Engine: EngineGitHub, WorkflowPath: layout.workflowPath, ManifestPath: layout.manifestPath, PlanPath: layout.planPath}
		members, err := priorGeneratedMembers(ctx, root, owner)
		if err != nil {
			return nil, nil, err
		}
		bundles[entry.Name()] = true
		for _, member := range members {
			if !isPlanStorePath(member.Path) {
				continue
			}
			prior := result[member.Path]
			if member.SHA256 == "" {
				// A v2 owner describes paths, not bytes. Observe its existing
				// member before admitting an incoming write at that shared path.
				if prior.Observed == nil {
					raw, err := readPathOwnedStoreMember(ctx, root, member.Path, maxPlanTreeBytes-observedBytes)
					if err != nil {
						return nil, nil, err
					}
					observedBytes += int64(len(raw))
					prior.Observed = raw
				}
				member.SHA256 = pipeline.FileDigest(prior.Observed)
			}
			if prior.Member.Path != "" && prior.Member.SHA256 != member.SHA256 {
				return nil, nil, e.New(e.CodePipelineDrift, "shared Plan owners disagree on full digest for %s", member.Path)
			}
			prior.Member = member
			prior.Bundles = append(prior.Bundles, entry.Name())
			result[member.Path] = prior
			if len(result) > maxGeneratedDirEntries {
				return nil, nil, e.New(e.CodePipelineDrift, "shared Plan store exceeds member bound")
			}
		}
	}
	return result, bundles, nil
}

// Store-wide admission belongs to generation and drift checks, never Plan loads.
// Checks report garbage without mutating it. A writer holds the store lock from
// this inventory through manifest publication and the subsequent sweep.
func checkPlanStore(ctx context.Context, root string, bundle *GeneratedBundle) error {
	_, err := inspectPlanStore(ctx, root, bundle, false)
	return err
}

func inspectPlanStore(ctx context.Context, root string, bundle *GeneratedBundle, writing bool) ([]GeneratedMember, error) {
	return inspectPlanStoreSet(ctx, root, []*GeneratedBundle{bundle}, writing)
}

func inspectPlanStoreSet(ctx context.Context, root string, bundles []*GeneratedBundle, writing bool) ([]GeneratedMember, error) {
	bundle := bundles[0]
	if bundle.Engine != EngineGitHub {
		return nil, nil
	}
	except := make([]string, 0, len(bundles))
	prior := map[string]map[string]bool{}
	incoming := map[string][]byte{}
	for _, next := range bundles {
		except = append(except, next.ManifestPath)
		if writing && next.ManifestPath != "" {
			members, err := priorGeneratedMembers(ctx, root, next)
			if err != nil {
				return nil, err
			}
			for _, member := range members {
				if prior[member.Path] == nil {
					prior[member.Path] = map[string]bool{}
				}
				prior[member.Path][member.SHA256] = true
			}
		}
		for name, raw := range next.Files {
			incoming[name] = raw
		}
	}
	owners, _, err := planStoreOwnership(ctx, root, except...)
	if err != nil {
		return nil, err
	}
	allowed := map[string]string{}
	for name, owner := range owners {
		allowed[name] = owner.Member.SHA256
	}
	for _, next := range bundles {
		for name, raw := range next.Files {
			if isPlanStorePath(name) {
				if observed := owners[name].Observed; observed != nil && !bytes.Equal(observed, raw) {
					return nil, e.New(e.CodePipelineDrift, "conflicting Plan record at %s; regenerate all owning bundles together", name)
				}
				digest := pipeline.FileDigest(raw)
				if prior := allowed[name]; prior != "" && prior != digest {
					return nil, e.New(e.CodePipelineDrift, "conflicting Plan record at %s; regenerate all owning bundles together", name)
				}
				allowed[name] = digest
				owner := owners[name]
				owner.Member = GeneratedMember{Path: name, SHA256: digest, Mode: 0o644}
				owner.Bundles = append(owner.Bundles, path.Base(path.Dir(next.ManifestPath)))
				owners[name] = owner
			}
		}
	}
	if len(allowed) > maxGeneratedDirEntries {
		return nil, e.New(e.CodePipelineDrift, "shared Plan store exceeds member bound")
	}
	entries, directories, err := planStoreInventory(ctx, root)
	if err != nil {
		return nil, err
	}
	plannedEntries := map[string]bool{}
	addEntry := func(name string) {
		for current := strings.TrimPrefix(name, PlanStoreDirectory+"/"); current != "."; current = path.Dir(current) {
			plannedEntries[current] = true
		}
	}
	for name := range allowed {
		addEntry(name)
	}
	for _, name := range entries {
		addEntry(PlanStoreDirectory + "/" + name)
	}
	for _, name := range directories {
		addEntry(PlanStoreDirectory + "/" + name)
	}
	if len(plannedEntries) > maxGeneratedDirEntries {
		return nil, e.New(e.CodePipelineDrift, "shared Plan store exceeds directory bound")
	}
	seen := map[string]bool{}
	var garbage []GeneratedMember
	total := int64(0)
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nil, e.Wrap(e.CodeTimeout, err, "reading shared Plan inventory")
		}
		name := PlanStoreDirectory + "/" + entry
		// The former descriptive index has no owner. Admit only its exact
		// reserved path for bounded retirement, never as a current record.
		legacyIndex := name == PlanStoreIndexPath
		staging := strings.HasPrefix(path.Base(name), ".nvkr-run-stage-")
		if !isPlanStorePath(name) && !staging && !legacyIndex {
			return nil, e.New(e.CodePipelineDrift, "unexpected shared Plan store member %q", name)
		}
		filename := filepath.Join(root, filepath.FromSlash(name))
		info, err := os.Lstat(filename)
		if err != nil || !info.Mode().IsRegular() || (info.Mode().Perm() != 0o644 && !(staging && info.Mode().Perm() == 0o600)) {
			return nil, e.New(e.CodePipelineDrift, "shared Plan member %q is unsafe or has changed mode", name)
		}
		remaining := maxPlanTreeBytes - total
		if legacyIndex {
			remaining = maxGeneratedFileBytes
		}
		if info.Size() > remaining {
			return nil, e.New(e.CodePipelineDrift, "shared Plan store exceeds size bound")
		}
		raw, err := readGeneratedContext(ctx, filename)
		if err != nil {
			return nil, e.Wrap(e.CodePipelineDrift, err, "reading shared Plan member")
		}
		if legacyIndex {
			// The retired index retains its separate file bound and exact-byte
			// removal guard; it never consumed the shared-record byte budget.
			garbage = append(garbage, GeneratedMember{Path: name, SHA256: pipeline.FileDigest(raw), Mode: uint32(info.Mode().Perm())})
			continue
		}
		total += int64(len(raw))
		if writing && len(incoming[name]) > len(raw) {
			total += int64(len(incoming[name]) - len(raw))
		}
		if total > maxPlanTreeBytes || (!staging && !planStoreMatches(name, raw)) {
			return nil, e.New(e.CodePipelineDrift, "shared Plan member %q differs from its content address", name)
		}
		seen[name] = true
		if expected := allowed[name]; expected != "" && pipeline.FileDigest(raw) != expected && !(writing && incoming[name] != nil && (prior[name][""] || prior[name][pipeline.FileDigest(raw)])) {
			return nil, e.New(e.CodePipelineDrift, "shared Plan member %q differs from its owning manifest", name)
		}
		if allowed[name] == "" {
			if len(prior[name]) != 0 && !prior[name][""] && !prior[name][pipeline.FileDigest(raw)] {
				return nil, e.New(e.CodePipelineDrift, "obsolete shared Plan member differs from its prior manifest")
			}
			garbage = append(garbage, GeneratedMember{Path: name, SHA256: pipeline.FileDigest(raw), Mode: uint32(info.Mode().Perm())})
		}
	}
	for _, name := range sortedKeys(allowed) {
		if seen[name] {
			continue
		}
		raw, present := incoming[name]
		if !writing || !present {
			bundles := owners[name].Bundles
			slices.Sort(bundles)
			return nil, e.New(e.CodePipelineDrift, "shared Plan member %q is missing; regenerate owning bundles %q", name, bundles)
		}
		total += int64(len(raw))
		if total > maxPlanTreeBytes {
			return nil, e.New(e.CodePipelineDrift, "shared Plan store exceeds size bound")
		}
	}
	if !writing && len(garbage) != 0 {
		names := make([]string, 0, len(garbage))
		for _, member := range garbage {
			names = append(names, member.Path)
		}
		return nil, e.New(e.CodePipelineDrift, "unreferenced shared Plan members %q; run generate with the same Definition and Environment without --check to sweep them", names)
	}

	if !writing {
		if len(allowed) == 0 {
			if _, err := os.Lstat(filepath.Join(root, PlanStoreDirectory)); errors.Is(err, os.ErrNotExist) {
				return nil, nil // Packed legacy bundles need no shared store.
			}
		}
		files, directories := map[string]bool{}, map[string]bool{".": true}
		for name := range allowed {
			rel := strings.TrimPrefix(name, PlanStoreDirectory+"/")
			files[rel] = true
			for parent := path.Dir(rel); parent != "."; parent = path.Dir(parent) {
				directories[parent] = true
			}
		}
		if err := checkGeneratedInventory(ctx, filepath.Join(root, PlanStoreDirectory), files, directories); err != nil {
			return nil, fmt.Errorf("%w; if this is unexpected empty-directory drift, run generate with the same Definition and Environment without --check to prune empty directories", err)
		}
	}
	return garbage, nil
}

func readPathOwnedStoreMember(ctx context.Context, root, name string, remaining int64) ([]byte, error) {
	if err := validateGeneratedDirectoryChain(root, path.Dir(name)); err != nil {
		return nil, e.Wrap(e.CodePipelineDrift, err, "unsafe path-owned Plan member")
	}
	filename := filepath.Join(root, filepath.FromSlash(name))
	info, err := os.Lstat(filename)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0o644 || info.Size() > remaining {
		return nil, e.New(e.CodePipelineDrift, "path-owned Plan member %q is missing, unsafe or oversized", name)
	}
	raw, err := readGeneratedContext(ctx, filename)
	if err != nil {
		if ctx.Err() != nil {
			return nil, e.Wrap(e.CodeTimeout, ctx.Err(), "reading path-owned Plan member")
		}
		return nil, e.Wrap(e.CodePipelineDrift, err, "reading path-owned Plan member")
	}
	if int64(len(raw)) > remaining || !planStoreMatches(name, raw) {
		return nil, e.New(e.CodePipelineDrift, "path-owned Plan member %q exceeds bounds or differs from its content address", name)
	}
	return raw, nil
}
