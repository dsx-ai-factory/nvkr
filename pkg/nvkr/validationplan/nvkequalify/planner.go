// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package nvkequalify plans end-to-end targets with NVKE's qualification
// planner. It is the only package that imports NVKE's release module, and it
// reads NVKE's three documents (subject, policy and registry) from NVKR's own
// authored inputs.
//
// A component the authenticated release supplies resolves through the
// strategies in resolver.go. NVKE's built-in strategies resolve the rest, from
// the source tree the release was built from, imported at the repository,
// commit and tree hash the release's SBOMs record.
package nvkequalify

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/dsx-ai-factory/nvke/release/pkg/qualification"
	"github.com/dsx-ai-factory/nvke/release/pkg/resolve"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/validationplan"
)

const (
	// Name is the planner's name in a planners configuration.
	Name = "nvke-qualify"

	// VarOverrides is the run-scoped variable holding overrides in the form
	// NVKE's qualify plan takes: comma-separated name=value pairs, with no comma
	// inside a value. NVKE checks each name against the subject.
	VarOverrides = "overrides"

	targetPrefix = "e2e/"
)

// Planner plans for NVKE's end-to-end suite. It keeps no state.
type Planner struct {
	// SourceEnvironment is the environment source import reads, as a list of
	// NAME=value fields. Nil means this process's environment. A planner that
	// runs in a child process is given the environment the process was started
	// with, because the process itself has had its Git variables removed.
	SourceEnvironment []string
}

func (p Planner) sourceEnvironment() []string {
	if p.SourceEnvironment != nil {
		return p.SourceEnvironment
	}
	return os.Environ()
}

// Plan resolves the release into one NVKE plan and one target for each stream
// in it. It fails closed on a plan with more than one combination, which none
// of the maintained subjects can produce.
func (p Planner) Plan(ctx context.Context, in validationplan.Input) (validationplan.Result, error) {
	if err := ctx.Err(); err != nil {
		return validationplan.Result{}, e.Wrap(e.CodeTimeout, err, "%s planning canceled", Name)
	}
	root, rel, err := plannerFile(in)
	if err != nil {
		return validationplan.Result{}, err
	}
	docs, err := loadDocuments(root, rel, in.Vars)
	if err != nil {
		return validationplan.Result{}, err
	}
	defer docs.cleanup()
	cfg, paths, policy, registry, overrides := docs.cfg, docs.paths, docs.policy, docs.registry, docs.overrides

	// The release is planned against the source it was built from, at the commit
	// and tree hash its SBOMs record.
	if len(in.Release.Sources) == 0 {
		return validationplan.Result{}, e.New(e.CodeUsage, "planner %q requires a release that lists the sources it was built from", Name)
	}
	source, err := sourceOf(registry, in.Release, cfg.treeInput())
	if err != nil {
		return validationplan.Result{}, e.Wrap(e.CodeUsage, err, "choosing the source tree from %q", cfg.treeInput())
	}
	lockSources, err := checkLockCommits(registry, in.Release, source)
	if err != nil {
		return validationplan.Result{}, err
	}
	tree, cleanup, err := acquireTree(ctx, p.sourceEnvironment(), source, lockSources...)
	if err != nil {
		return validationplan.Result{}, err
	}
	defer cleanup()
	versions, locations, err := qualification.BuildResolvers(registry, tree, resolve.Options{}, strategies(in.Release))
	if err != nil {
		return validationplan.Result{}, e.Wrap(e.CodeUsage, err, "building the %s resolvers", Name)
	}

	planner := &qualification.Planner{
		Policy:            policy,
		Registry:          registry,
		VersionResolvers:  versions,
		LocationResolvers: locations,
		Root:              tree,
		SubjectFile:       paths.subject,
		Overrides:         overrides,
		// The subject's version is the release digest, which names no commit in
		// the NVKE tree, so components are resolved from their own pins.
		ResolveAtCommit: false,
	}
	plan, err := planner.Plan(cfg.Subject, "", cfg.Scope)
	if err != nil {
		return validationplan.Result{}, e.Wrap(e.CodeUsage, err, "planning %s with %s", cfg.Subject, Name)
	}
	if len(plan.Combinations) != 1 {
		return validationplan.Result{}, e.New(e.CodeUnsupported, "%s resolved %d combinations, and only one is supported", Name, len(plan.Combinations))
	}

	embedded, err := validationplan.NewPlannerPlan(Name, plan)
	if err != nil {
		return validationplan.Result{}, err
	}

	roleVersions, err := roleVersions(registry, in.Release)
	if err != nil {
		return validationplan.Result{}, err
	}
	identities, err := releaseIdentities(registry, in.Release)
	if err != nil {
		return validationplan.Result{}, err
	}
	combination := plan.Combinations[0]
	if err := checkStreamNames(cfg, combination); err != nil {
		return validationplan.Result{}, err
	}
	origins := map[string]*validationplan.TestOrigin{}
	targets := make([]validationplan.Target, 0, len(combination.Streams))
	for _, stream := range combination.Streams {
		components, err := streamComponents(combination, stream, roleVersions, identities, overrides)
		if err != nil {
			return validationplan.Result{}, err
		}
		input := cfg.originInput(stream.Name)
		c, ok := components[input]
		if !ok {
			return validationplan.Result{}, e.New(e.CodeUsage, "stream %q takes its tests from %q, but the stream has no component of that name", stream.Name, input)
		}
		if err := checkTestOriginComponent(stream.Name, input, c); err != nil {
			return validationplan.Result{}, err
		}
		origin, seen := origins[input]
		if !seen {
			origin, err = testOrigin(registry, in.Release, input)
			if err != nil {
				return validationplan.Result{}, e.Wrap(e.CodeUsage, err, "stream %q takes its tests from %q", stream.Name, input)
			}
			origins[input] = origin
		}
		targets = append(targets, validationplan.Target{
			ID: targetPrefix + stream.Name,
			Inputs: validationplan.Inputs{
				Suite:        cfg.Suite,
				TestEnv:      stream.Name,
				TestOrigin:   origin,
				Capabilities: cloneCapabilities(stream.Capabilities),
				TestParams:   testParams(stream.Parameters),
				Components:   components,
			},
			Source: validationplan.Source{Planner: Name, PlannerPlanDigest: embedded.Digest, Combination: combination.ID},
		})
	}
	return validationplan.Result{Targets: targets, Plans: []validationplan.PlannerPlan{embedded}}, nil
}

// Admit checks the planner's own documents and values before a release is
// reached. It loads the configuration, reads the subject, policy and registry the
// configuration names, parses them with NVKE's loaders and holds the registry to
// the strategies the planner admits, so a missing or malformed file fails with no
// provider work.
func (Planner) Admit(root, config string, vars map[string]string) error {
	rel, err := filepath.Rel(root, config)
	if err != nil || !filepath.IsLocal(rel) {
		return e.New(e.CodeUsage, "the %s configuration is not inside the planners directory", Name)
	}
	docs, err := loadDocuments(root, rel, vars)
	if err != nil {
		return err
	}
	docs.cleanup()
	return nil
}

// documents is everything the planner reads from its own files, before it
// touches a release.
type documents struct {
	cfg       Config
	paths     files
	policy    *qualification.Policy
	registry  *qualification.Registry
	overrides map[string]string
	cleanup   func()
}

// loadDocuments reads and checks the planner's configuration, its documents and
// its values. The caller calls cleanup when it is done with the staged
// documents. It returns no documents with an error.
func loadDocuments(root, rel string, vars map[string]string) (documents, error) {
	cfg, names, err := loadConfig(root, rel)
	if err != nil {
		return documents{}, err
	}
	paths, cleanup, err := materialize(root, names)
	if err != nil {
		return documents{}, err
	}
	fail := func(err error) (documents, error) {
		cleanup()
		return documents{}, err
	}
	overrides, err := splitVars(vars)
	if err != nil {
		return fail(err)
	}
	policy, err := qualification.LoadPolicy(paths.policy)
	if err != nil {
		return fail(e.Wrap(e.CodeUsage, err, "loading the %s policy", Name))
	}
	registry, err := qualification.LoadRegistry(paths.registry)
	if err != nil {
		return fail(e.Wrap(e.CodeUsage, err, "loading the %s registry", Name))
	}
	subject, err := qualification.LoadSubject(paths.subject)
	if err != nil {
		return fail(e.Wrap(e.CodeUsage, err, "loading the %s subject", Name))
	}
	if err := checkPairedSelectors(registry); err != nil {
		return fail(err)
	}
	if err := checkStrategies(registry); err != nil {
		return fail(err)
	}
	if err := checkWithKeys(registry); err != nil {
		return fail(err)
	}
	if err := checkSelections(cfg, policy, subject, registry, overrides); err != nil {
		return fail(err)
	}
	return documents{cfg: cfg, paths: paths, policy: policy, registry: registry, overrides: overrides, cleanup: cleanup}, nil
}

// plannerFile returns the planners directory and the planner's configuration
// file relative to it. With no directory named, the directory the configuration
// is in is the root.
func plannerFile(in validationplan.Input) (root, rel string, err error) {
	root = in.Root
	if root == "" {
		return filepath.Dir(in.Config), filepath.Base(in.Config), nil
	}
	rel, err = filepath.Rel(root, in.Config)
	if err != nil || !filepath.IsLocal(rel) {
		return "", "", e.New(e.CodeUsage, "the %s configuration is not inside the planners directory", Name)
	}
	return root, rel, nil
}

// splitVars reads the one variable the planner takes and rejects any other, so a
// misspelled name cannot read as an omission. Overrides keep NVKE's own grammar
// and are parsed by NVKE's parser.
func splitVars(vars map[string]string) (overrides map[string]string, err error) {
	if err := validationplan.RejectUnknownVars(Name, vars, VarOverrides); err != nil {
		return nil, err
	}
	overrides, err = qualification.ParseOverrides(vars[VarOverrides])
	if err != nil {
		return nil, e.Wrap(e.CodeUsage, err, "the %s variable of planner %q", VarOverrides, Name)
	}
	return overrides, nil
}

// cloneCapabilities copies the stream's capabilities, so no two targets share
// a map.
func cloneCapabilities(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	return maps.Clone(in)
}

// testParams states the stream's run settings by NVKE's own names. A setting
// the policy leaves unset is absent, which leaves the run as it is.
func testParams(p qualification.Parameters) map[string]string {
	out := map[string]string{}
	if p.Environment != "" {
		out["environment"] = p.Environment
	}
	if p.TenantWorkers != 0 {
		out["tenantWorkers"] = strconv.Itoa(p.TenantWorkers)
	}
	if p.SuiteTimeoutMinutes != 0 {
		out["suiteTimeoutMinutes"] = strconv.Itoa(p.SuiteTimeoutMinutes)
	}
	if p.TestGridGroup != "" {
		out["testGridGroup"] = p.TestGridGroup
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// versionStrategies and locationStrategies are the strategies a registry may
// name. A registry decides where a plan reads its values from, so one that names
// another of NVKE's strategies could read outside the source tree or fetch over
// the network while planning.
var (
	versionStrategies  = map[string]bool{StrategyVersion: true, StrategySourceRef: true, StrategyDeclared: true, "lockedPackage": true, "makeVar": true}
	locationStrategies = map[string]bool{StrategyLocation: true, "url": true}
)

// checkStrategies refuses a registry entry that names a strategy outside those
// sets, and a makeVar entry that names a file of its own.
func checkStrategies(registry *qualification.Registry) error {
	for _, c := range registry.Spec.Components {
		if rule := c.Resolve.Version; rule != nil {
			if !versionStrategies[rule.Strategy] {
				return e.New(e.CodeInvalidCatalog, "registry component %q resolves its version with %q, which the %s planner does not admit", c.Name, rule.Strategy, Name)
			}
			if _, named := rule.With["path"]; rule.Strategy == "makeVar" && named {
				return e.New(e.CodeInvalidCatalog, "registry component %q names a path for makeVar, which reads only the tool pins file of the source tree", c.Name)
			}
		}
		if rule := c.Resolve.Location; rule != nil && !locationStrategies[rule.Strategy] {
			return e.New(e.CodeInvalidCatalog, "registry component %q resolves its location with %q, which the %s planner does not admit", c.Name, rule.Strategy, Name)
		}
	}
	return nil
}

// checkWithKeys applies to every registry entry the key checks the planner's
// strategies make when they are built, which need no release, so a misspelled
// or missing key fails at admission and not after the release is read.
func checkWithKeys(registry *qualification.Registry) error {
	for _, c := range registry.Spec.Components {
		var err error
		if rule := c.Resolve.Version; rule != nil {
			switch rule.Strategy {
			case StrategySourceRef:
				_, _, err = sourceRefWith(rule.With)
			case StrategyVersion:
				_, err = outputOf(rule.With)
			case StrategyDeclared:
				err = checkDeclaredTable(rule.With)
			}
			if err != nil {
				return e.Wrap(e.CodeInvalidCatalog, err, "registry component %q resolves its version with %s", c.Name, rule.Strategy)
			}
		}
		if rule := c.Resolve.Location; rule != nil && rule.Strategy == StrategyLocation {
			cfg, err := locationWith(registry.StrategyConfig(rule))
			if err == nil && cfg.output == "" {
				err = fmt.Errorf("strategy %s needs %q in with", StrategyLocation, withOutput)
			}
			if err == nil && cfg.path != "" && cfg.base == "" {
				err = fmt.Errorf("strategy %s takes %q only with a CDN source", StrategyLocation, withPath)
			}
			if err != nil {
				return e.Wrap(e.CodeInvalidCatalog, err, "registry component %q resolves its location with %s", c.Name, rule.Strategy)
			}
		}
	}
	return nil
}

// checkSelections fails when the configuration or the run's values name
// something the documents do not hold: a scope the policy lacks, a subject other
// than the one the file describes, an override for a name the subject does not
// list, or a component that takes no release output as the source of the tree or
// of the tests. Each of these would otherwise fail in Plan after the release was
// read and the source fetched.
func checkSelections(cfg Config, policy *qualification.Policy, subject *qualification.Subject, registry *qualification.Registry, overrides map[string]string) error {
	if _, ok := policy.Spec.Scopes[cfg.Scope]; !ok {
		return e.New(e.CodeUsage, "scope %q is not a scope of the %s policy", cfg.Scope, Name)
	}
	if subject.Spec.Subject != cfg.Subject {
		return e.New(e.CodeUsage, "the %s subject file describes %q, not %q", Name, subject.Spec.Subject, cfg.Subject)
	}
	listed := map[string]bool{}
	for _, c := range subject.Spec.Components {
		listed[c.Name] = true
	}
	for _, d := range subject.Spec.Dependencies {
		listed[d.Name] = true
	}
	names := make([]string, 0, len(overrides))
	for name := range overrides {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if !listed[name] {
			return e.New(e.CodeUsage, "the value for %q names no component or dependency of subject %q", name, subject.Spec.Subject)
		}
	}
	// The default component is the source of the tests only for a stream that
	// neither the configuration nor the stream names, and of the tree only when
	// sourceTree is absent, so a registry without it is fine once every
	// selection names another. The streams are those the policy declares, which
	// include every stream of the scope.
	inputs := []string{cfg.treeInput()}
	if cfg.TestOrigin != nil {
		inputs = append(inputs, cfg.TestOrigin.FromInput)
	} else {
		for _, stream := range policy.Spec.Streams {
			if _, named := cfg.Streams[stream.Name]; !named {
				inputs = append(inputs, defaultTestOriginInput)
				break
			}
		}
	}
	for _, s := range cfg.Streams {
		inputs = append(inputs, s.TestOrigin.FromInput)
	}
	for _, input := range inputs {
		if _, err := componentOutput(registry, input); err != nil {
			return e.Wrap(e.CodeUsage, err, "the %s configuration selects %q as a source", Name, input)
		}
	}
	return nil
}

// checkPairedSelectors fails when a registry entry takes the version, or the
// source ref, of one release output and the location of another, or the
// release's own version with an output's location. Such an entry would tell a job to fetch one thing at the
// version of another.
func checkPairedSelectors(registry *qualification.Registry) error {
	for _, c := range registry.Spec.Components {
		var outputs []string
		for _, rule := range []*qualification.Rule{c.Resolve.Version, c.Resolve.Location} {
			if takesOutput(rule) {
				outputs = append(outputs, rule.With[withOutput])
			}
		}
		if len(outputs) == 2 && outputs[0] != outputs[1] {
			return e.New(e.CodeInvalidCatalog, "registry component %q pairs the version of %s with the location of %s", c.Name, outputName(outputs[0]), outputName(outputs[1]))
		}
	}
	return nil
}

// takesOutput reports whether a rule reads the release, by naming an output or
// by taking the release's own version.
func takesOutput(rule *qualification.Rule) bool {
	return rule != nil && (rule.Strategy == StrategyVersion || rule.Strategy == StrategyLocation || rule.Strategy == StrategySourceRef)
}

// outputName names an output, or the release itself when none is named.
func outputName(name string) string {
	if name == "" {
		return "the release"
	}
	return "output " + name
}

// checkStreamNames fails when the configuration names a stream the plan does
// not contain, so a misspelled stream cannot read as an omission.
func checkStreamNames(cfg Config, combination qualification.Combination) error {
	planned := map[string]bool{}
	for _, s := range combination.Streams {
		planned[s.Name] = true
	}
	var unknown []string
	for name := range cfg.Streams {
		if !planned[name] {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) == 0 {
		return nil
	}
	sort.Strings(unknown)
	return e.New(e.CodeUsage, "the %s configuration names stream %s, which the plan does not contain", Name, strings.Join(unknown, ", "))
}

// checkTestOriginComponent refuses a component whose value a person supplied for
// this run. The release's SBOMs record what built its bytes and say nothing
// about bytes a person substituted, so tests taken from its source
// would not match the component the target is given.
func checkTestOriginComponent(stream, input string, c validationplan.Component) error {
	if c.Origin == validationplan.OriginOverride {
		return e.New(e.CodeUsage, "stream %q takes its tests from %q, whose value was supplied for this run and is not the release's build", stream, input)
	}
	return nil
}

// testOrigin resolves the source the tests are checked out from. The named
// component must come from one release output, and that output must have been
// built from one source at one commit.
func testOrigin(registry *qualification.Registry, release validationplan.Release, input string) (*validationplan.TestOrigin, error) {
	source, err := sourceOf(registry, release, input)
	if err != nil {
		return nil, err
	}
	return &validationplan.TestOrigin{Repo: redactRepo(source.Repo), Commit: source.Commit, TreeHash: source.TreeHash, Tag: source.Tag, Component: input}, nil
}

// sourceOf returns the one source, at one commit, that built the release output
// a registry component takes. It fails when the component takes no output, or
// when the output was built from no recorded source or from several.
func sourceOf(registry *qualification.Registry, release validationplan.Release, input string) (validationplan.BuiltSource, error) {
	output, err := componentOutput(registry, input)
	if err != nil {
		return validationplan.BuiltSource{}, err
	}
	built, err := release.Output(output)
	if err != nil {
		return validationplan.BuiltSource{}, err
	}
	return singleSource(built, built.Components)
}

// singleSource returns the one source, at one commit and one tag, that built the
// named components of an output. Two records of one commit under different tags
// name no single source, because either tag could be the one recorded in the plan.
func singleSource(built validationplan.Output, components []string) (validationplan.BuiltSource, error) {
	output := built.Name
	// Only the sources this output's own build resolved count, because a sibling
	// output can resolve the same component name to another source.
	found := map[[3]string]validationplan.BuiltSource{}
	for _, name := range components {
		for _, source := range built.Sources {
			if slices.Contains(source.Components, name) {
				found[[3]string{repoKey(source.Repo), source.Commit, source.Tag}] = source
			}
		}
	}
	switch len(found) {
	case 0:
		return validationplan.BuiltSource{}, e.New(e.CodeProvenanceMissing, "output %q was built from no source the release's SBOMs record", output)
	case 1:
	default:
		return validationplan.BuiltSource{}, e.New(e.CodeAmbiguous, "output %q was built from %d sources, so it names no single source", output, len(found))
	}
	for _, source := range found {
		return source, nil
	}
	return validationplan.BuiltSource{}, nil
}

// checkLockCommits checks the sources the registry reads package locks at against the source tree, and returns the
// commits the tree has to gain before the lock strategies can read them.
//
// NVKE's lock strategies run git in the one tree, at the ref of the component they name. That tree is imported at the
// commit of the component the configuration names as the source tree, which is often another commit than the one the
// node images were built from, because the images are built from components at their own commits. Reading a lock at a
// commit the tree does not hold fails, and reading it at the wrong commit gives an image a package version its own
// commit does not lock. So:
//
//   - every component the registry reads locks at must come from the tree's repository, because only that
//     repository's history is in the tree, and from one commit, because one commit is what the lock strategies read for
//     all of them;
//   - when that commit is not the tree's own, it is returned, and the caller fetches it into the tree.
//
// Anything else is refused as ambiguous, before any fetch.
func checkLockCommits(registry *qualification.Registry, release validationplan.Release, tree validationplan.BuiltSource) ([]validationplan.BuiltSource, error) {
	treeRepo := repoKey(tree.Repo)
	var (
		read     validationplan.BuiltSource
		readWhat string
		have     bool
	)
	for _, c := range registry.Spec.Components {
		for _, rule := range []*qualification.Rule{c.Resolve.Version, c.Resolve.Location} {
			if rule == nil || rule.With[withOutput] == "" {
				continue
			}
			var component string
			switch rule.Strategy {
			case StrategySourceRef:
				component = rule.With[withComponent]
			case StrategyLocation:
				component = rule.With[withVersionComponent]
			}
			if component == "" {
				continue
			}
			built, err := release.Output(rule.With[withOutput])
			if err != nil {
				return nil, e.Wrap(e.CodeUsage, err, "reading the source of %s", c.Name)
			}
			source, err := singleSource(built, []string{component})
			if err != nil {
				return nil, err
			}
			what := fmt.Sprintf("component %q of output %q", component, built.Name)
			if repoKey(source.Repo) != treeRepo {
				return nil, e.New(e.CodeAmbiguous, "%s was built at commit %s of %s, and the source tree is commit %s of %s, but the lock files are read from one tree", what, source.Commit, redactRepo(source.Repo), tree.Commit, redactRepo(tree.Repo))
			}
			if !have {
				read, readWhat, have = source, what, true
				continue
			}
			if source.Commit != read.Commit {
				return nil, e.New(e.CodeAmbiguous, "%s was built at commit %s of %s, and %s at commit %s of %s, but the lock files are read from one tree", what, source.Commit, redactRepo(source.Repo), readWhat, read.Commit, redactRepo(read.Repo))
			}
		}
	}
	if have && read.Commit != tree.Commit {
		return []validationplan.BuiltSource{read}, nil
	}
	return nil, nil
}

// componentOutput returns the release output a registry component takes its
// version or location from. It fails when the component takes neither from the
// release, or from two different outputs.
func componentOutput(registry *qualification.Registry, name string) (string, error) {
	for _, c := range registry.Spec.Components {
		if c.Name != name {
			continue
		}
		output := ""
		for _, rule := range []*qualification.Rule{c.Resolve.Version, c.Resolve.Location} {
			if !takesOutput(rule) || rule.With[withOutput] == "" {
				continue
			}
			if output != "" && output != rule.With[withOutput] {
				return "", e.New(e.CodeInvalidCatalog, "component %q takes its version and location from different outputs", name)
			}
			output = rule.With[withOutput]
		}
		if output == "" {
			return "", e.New(e.CodeUsage, "component %q is not built from a release output", name)
		}
		return output, nil
	}
	return "", e.New(e.CodeUsage, "the registry has no component %q", name)
}

// releaseIdentities maps each registry component that takes an output from the
// release to that output, so the plan can state the output's reference and raw
// digest whatever location the component resolved to. It fails when a component
// names an output the release does not have, which the strategies refuse first.
func releaseIdentities(registry *qualification.Registry, release validationplan.Release) (map[string]validationplan.Output, error) {
	identities := map[string]validationplan.Output{}
	for _, c := range registry.Spec.Components {
		for _, rule := range []*qualification.Rule{c.Resolve.Version, c.Resolve.Location} {
			if rule == nil || (rule.Strategy != StrategyVersion && rule.Strategy != StrategyLocation) || rule.With[withOutput] == "" {
				continue
			}
			out, err := release.Output(rule.With[withOutput])
			if err != nil {
				return nil, e.Wrap(e.CodeUsage, err, "reading the release output of %s", c.Name)
			}
			identities[c.Name] = out
		}
	}
	return identities, nil
}

// roleVersions gives each registry component that names a versionComponent the
// tag of the source that built that component of its release output. NVKE's
// resolution leaves such a component with a location and no version, so the
// version is read from the release. It fails when the release has no tag for
// the named component.
func roleVersions(registry *qualification.Registry, release validationplan.Release) (map[string]string, error) {
	versions := map[string]string{}
	for _, c := range registry.Spec.Components {
		rule := c.Resolve.Location
		if rule == nil || rule.Strategy != StrategyLocation || rule.With[withVersionComponent] == "" {
			continue
		}
		output, err := release.Output(rule.With[withOutput])
		if err != nil {
			return nil, e.Wrap(e.CodeUsage, err, "resolving the version of %s", c.Name)
		}
		tag := output.ComponentVersions[rule.With[withVersionComponent]]
		if tag == "" {
			return nil, e.New(e.CodeUsage, "%s takes its version from component %q of output %q, which was built from no tagged source", c.Name, rule.With[withVersionComponent], output.Name)
		}
		versions[c.Name] = moduleTag(tag)
	}
	return versions, nil
}

// streamComponents lists everything one stream's suite is given: the
// combination's components, the dependencies shared by every stream, and the
// ones that depend on this stream. It fails closed on a stream that gets
// nothing from the release, and on a name that appears twice.
func streamComponents(combination qualification.Combination, stream qualification.Stream, roleVersions map[string]string, identities map[string]validationplan.Output, overrides map[string]string) (map[string]validationplan.Component, error) {
	components := map[string]validationplan.Component{}
	fromRelease := false
	for _, list := range [][]qualification.ComponentVersion{combination.Components, combination.Dependencies, stream.Dependencies} {
		for _, v := range list {
			if _, dup := components[v.Name]; dup {
				return nil, e.New(e.CodeInvalidCatalog, "%s resolved component %q more than once for stream %q", Name, v.Name, stream.Name)
			}
			c, err := component(v)
			if err != nil {
				return nil, e.Wrap(e.CodeUsage, err, "component %q of stream %q", v.Name, stream.Name)
			}
			// A value a person supplied for this run is recorded as that. A URL
			// for an output the release names by raw digest only moves where to
			// fetch bytes that digest authenticates, so it leaves the origin alone.
			// A URL with no such digest behind it is unauthenticated.
			if value, supplied := overrides[v.Name]; supplied && (!isHTTPS(value) || identities[v.Name].PayloadDigest == "") {
				c.Origin = validationplan.OriginOverride
			}
			// The role version is the release's, so a component whose value a person
			// supplied does not take it.
			if tag, ok := roleVersions[v.Name]; ok && c.Origin != validationplan.OriginOverride {
				c.Version = tag
			}
			// A component whose value was supplied for this run carries none of the
			// release's identity, so the plan never pairs a person's value with
			// bytes the release vouches for.
			if out, ok := identities[v.Name]; ok && c.Origin != validationplan.OriginOverride {
				if c.Reference == "" {
					c.Reference = out.Reference
				}
				c.PayloadDigest = out.PayloadDigest
			}
			fromRelease = fromRelease || c.Origin == validationplan.OriginRelease
			components[v.Name] = c
		}
	}
	if !fromRelease {
		return nil, e.New(e.CodeInvalidCatalog, "stream %q takes nothing from the release", stream.Name)
	}
	return components, nil
}

// component converts one resolved value. An https location only says where to
// fetch the bytes. What identifies them is the release's reference and sha256,
// which streamComponents adds for a component that takes an output from the
// release, so a URL a person supplies or a CDN layout assumes does not change a
// component's origin. A release reference carries the digest the pull checks.
//
// It fails on a location that is neither an https URL nor a registry reference,
// so a download URL never lands in the reference field, and on a component whose
// version and location come from different kinds of source, because one origin
// cannot say who vouches for each.
func component(v qualification.ComponentVersion) (validationplan.Component, error) {
	c := validationplan.Component{Version: v.Version, Origin: validationplan.OriginResolved}
	switch {
	case isHTTPS(v.URL):
		// Whatever strategy produced it, a location the plan prints is held to the
		// rule a served URL is: a host, no credentials, no query and no fragment.
		normal := normalizeHTTPS(v.URL)
		if !servedURL(normal) {
			return validationplan.Component{}, fmt.Errorf("its https location must have a host and no credentials, query or fragment")
		}
		c.URL = normal
	case strings.Contains(v.URL, "://"):
		return validationplan.Component{}, fmt.Errorf("its location is not an https URL or a registry reference")
	case v.URL != "":
		c.Reference = v.URL
	}
	versionFromRelease := v.VersionStrategy == StrategyVersion || v.VersionStrategy == StrategySourceRef
	locationFromRelease := v.LocationStrategy == StrategyLocation
	if v.VersionStrategy != "" && v.LocationStrategy != "" && versionFromRelease != locationFromRelease {
		return validationplan.Component{}, fmt.Errorf("its version comes from %s and its location from %s, which are not the same kind of source", v.VersionStrategy, v.LocationStrategy)
	}
	switch {
	case versionFromRelease || locationFromRelease:
		c.Origin = validationplan.OriginRelease
	case v.VersionStrategy == StrategyDeclared:
		c.Origin = validationplan.OriginDeclared
	}
	return c, nil
}

// repoKey names a repository so that its equivalent spellings compare equal.
func repoKey(repo string) string { return validationplan.RepositoryKey(repo) }

// redactRepo drops the credentials a repository URL carries, so an error never
// prints them.
func redactRepo(repo string) string {
	parsed, err := url.Parse(repo)
	if err != nil || parsed.User == nil {
		return repo
	}
	parsed.User = nil
	return parsed.String()
}

// isHTTPS reports whether s starts with the https scheme, whatever its case,
// because URL parsing treats the scheme as case-insensitive.
func isHTTPS(s string) bool {
	return len(s) >= len("https://") && strings.EqualFold(s[:len("https://")], "https://")
}

// normalizeHTTPS writes the scheme in lower case.
func normalizeHTTPS(s string) string { return "https://" + s[len("https://"):] }

var _ validationplan.Planner = Planner{}
