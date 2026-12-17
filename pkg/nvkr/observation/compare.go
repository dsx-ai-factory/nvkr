// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

import (
	"context"
	"maps"
	"slices"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/conformance"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/safetext"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
	"github.com/google/go-containerregistry/pkg/name"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"
)

const maxPlacements = 64

// FrozenComparisonPlan owns a deep copy of authenticated selection and explicit
// requirements. No caller-owned map or slice remains live after admission.
type FrozenComparisonPlan struct {
	admitted      bool
	releaseID     string
	outputs       []lifecycle.Artifact
	profile       ComparisonProfile
	chartArchives map[string]string
	known         map[string]conformance.OCIDigestKind
}

func AdmitComparisonPlan(baseline *Baseline, profile ComparisonProfile) (*FrozenComparisonPlan, error) {
	d, err := baseline.Description()
	if err != nil {
		return nil, err
	}
	return freezeComparison(d, profile)
}

// Only AdmitComparisonPlan crosses the receipt boundary; this helper has no
// exported path from a detached description back into a capability.
func freezeComparison(d lifecycle.ObservationBaselineDescription, profile ComparisonProfile) (*FrozenComparisonPlan, error) {
	bad := func() (*FrozenComparisonPlan, error) {
		return nil, e.New(e.CodeUsage, "observation: invalid comparison profile")
	}
	if len(profile.Placements) > maxPlacements || len(profile.NonApplicable) > len(d.Artifacts) || !safeOptional(profile.ExpectedClusterUID) {
		return bad()
	}
	p := &FrozenComparisonPlan{releaseID: d.ReleaseID, outputs: cloneBaselineArtifacts(d.Artifacts), profile: profile, chartArchives: maps.Clone(d.ChartArchiveDigests), known: map[string]conformance.OCIDigestKind{}}
	p.profile.Placements = slices.Clone(profile.Placements)
	p.profile.NonApplicable = slices.Clone(profile.NonApplicable)
	outputs := map[string]bool{}
	for _, a := range p.outputs {
		outputs[a.Name] = true
		if a.Kind != lifecycle.OutputOCI {
			continue
		}
		if a.ImageIndex != nil {
			p.known[a.Digest] = conformance.OCIDigestKindImageIndex
			for _, c := range a.ImageIndex.Children {
				p.known[c.ManifestDigest] = conformance.OCIDigestKindNativeManifest
			}
		} else {
			p.known[a.Digest] = conformance.OCIDigestKindNativeManifest
		}
	}
	na := map[string]bool{}
	for _, n := range p.profile.NonApplicable {
		if !outputs[n.OutputName] || na[n.OutputName] || !safeRequired(n.Reason) {
			return bad()
		}
		na[n.OutputName] = true
	}
	seen := map[string]bool{}
	for _, v := range p.profile.Placements {
		if !safeRequired(v.PlacementID) || seen[v.PlacementID] || !outputs[v.OutputName] || na[v.OutputName] || v.ExpectedCount < 1 || v.ExpectedCount > MaxContainers ||
			len(validation.IsDNS1123Label(v.Selector.Namespace)) != 0 || !safeRequired(v.Selector.Namespace) || !safeOptional(v.Selector.PodNamePrefix) || !safeOptional(v.Selector.LabelSelector) || !safeOptional(v.Selector.ContainerName) {
			return bad()
		}
		if _, err := labels.Parse(v.Selector.LabelSelector); err != nil {
			return bad()
		}
		switch v.Selector.ContainerType {
		case "", ContainerRegular, ContainerInit, ContainerEphemeral:
		default:
			return bad()
		}
		switch v.ExpectedPlatform {
		case "", "linux/amd64", "linux/arm64":
		default:
			return bad()
		}
		switch v.RequiredIdentityLevel {
		case "", conformance.OCIIdentityLevelIndex, conformance.OCIIdentityLevelNativeManifest:
		default:
			return bad()
		}
		seen[v.PlacementID] = true
	}
	slices.SortFunc(p.profile.Placements, func(a, b ExpectedPlacement) int { return strings.Compare(a.PlacementID, b.PlacementID) })
	slices.SortFunc(p.profile.NonApplicable, func(a, b NonApplicableOutput) int { return strings.Compare(a.OutputName, b.OutputName) })
	p.admitted = true
	return p, nil
}
func safeRequired(s string) bool { return safetext.Valid(s, 4096, false) && strings.TrimSpace(s) == s }
func safeOptional(s string) bool { return s == "" || safeRequired(s) }
func admittedPlan(p *FrozenComparisonPlan) error {
	if p == nil || !p.admitted {
		return e.New(e.CodeUnverifiedRef, "observation: comparison plan was not admitted from a lifecycle baseline")
	}
	return nil
}

// LiveCollectRequest reuses the live owner's request rather than another client.
type LiveCollectRequest = LiveOptions

// CollectAndCompareLive checks the frozen requirements before any collection.
// A collection failure retains its exact coded cause and available diagnostics.
func CollectAndCompareLive(ctx context.Context, req LiveCollectRequest, plan *FrozenComparisonPlan) (*Snapshot, *ComparisonReport, error) {
	if err := admittedPlan(plan); err != nil {
		return nil, nil, err
	}
	if ctx == nil {
		return nil, nil, e.New(e.CodeUsage, "observation: context is required")
	}
	req.Scope.Namespaces = slices.Clone(req.Scope.Namespaces)
	for _, p := range plan.profile.Placements {
		if !slices.Contains(req.Scope.Namespaces, p.Selector.Namespace) || !selectorCovers(req.Scope.PodLabelSelector, p.Selector.LabelSelector) {
			return nil, nil, e.New(e.CodeUsage, "observation: live scope does not cover frozen requirements")
		}
		req.comparisonSelectors = append(req.comparisonSelectors, p.Selector.LabelSelector)
	}
	if req.ExpectedClusterUID != "" && req.ExpectedClusterUID != plan.profile.ExpectedClusterUID {
		return nil, nil, e.New(e.CodeUsage, "observation: live target differs from frozen comparison target")
	}
	// A plan-only UID is a diagnostic comparison. An explicit collection UID
	// remains a read restriction enforced before Nodes or Pods are requested.
	snap, captureErr := CollectLive(ctx, req)
	if snap == nil {
		return nil, nil, captureErr
	}
	compareCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultLiveTimeout)
	defer cancel()
	report, compareErr := CompareSnapshot(compareCtx, snap, plan)
	if captureErr != nil {
		return snap, report, captureErr
	}
	return snap, report, compareErr
}

// selectorCovers deliberately proves only the all-Pod scope or identical parsed
// selectors. Logical implication between arbitrary selectors remains unsupported.
func selectorCovers(captured, required string) bool {
	c, ce := labels.Parse(captured)
	r, re := labels.Parse(required)
	return ce == nil && re == nil && (c.Empty() || c.String() == r.String())
}

// CompareSnapshot evaluates the independently frozen requirements. Imported
// scope metadata is descriptive reporter evidence, never authenticated coverage.
func CompareSnapshot(ctx context.Context, snap *Snapshot, plan *FrozenComparisonPlan) (*ComparisonReport, error) {
	if err := admittedPlan(plan); err != nil {
		return nil, err
	}
	if ctx == nil || snap == nil {
		return nil, e.New(e.CodeUsage, "observation: context and snapshot are required")
	}
	if err := ctx.Err(); err != nil {
		return nil, e.Wrap(e.CodeTimeout, err, "observation: comparison interrupted")
	}
	if len(snap.Containers) > MaxContainers {
		return nil, e.New(e.CodeUsage, "observation: comparison row budget exceeded")
	}
	r := &ComparisonReport{Assertion: Assertion, Source: snap.Source, CaptureCoverage: snap.Coverage, Gaps: slices.Clone(snap.Gaps), ReleaseID: plan.releaseID, BaselineAuthenticated: true, OverallOutcome: OutcomeMatched}
	if snap.collectedLive {
		r.Assertion = liveAssertion
	}
	if len(plan.profile.Placements) == 0 && plan.profile.ExpectedClusterUID == "" {
		r.OverallOutcome = OutcomeExplicitlyNonApplicable
	}
	meta := captureMetadata(snap)
	r.TargetIdentity = TargetIdentityCheck{ExpectedClusterUID: plan.profile.ExpectedClusterUID, Status: OutcomeExplicitlyNonApplicable}
	if meta != nil {
		r.TargetIdentity.ObservedClusterUID = meta.ClusterUID
	}
	if r.TargetIdentity.ExpectedClusterUID != "" {
		r.TargetIdentity.Status = OutcomeUnverified
		if r.TargetIdentity.ObservedClusterUID != "" {
			r.TargetIdentity.Status = OutcomeMatched
			if r.TargetIdentity.ObservedClusterUID != r.TargetIdentity.ExpectedClusterUID {
				r.TargetIdentity.Status = OutcomeMismatched
			}
		}
	}
	if !snap.collectedLive {
		r.TargetIdentity.Status = OutcomeUnverified
	}
	// Duplicate or conflicting keys cannot supply additional replicas or identity.
	rows := slices.Clone(snap.Containers)
	sortContainers(rows)
	counts := map[[4]string]int{}
	conflicts := conflictingPodIdentities(rows)
	selectors := indexSelectorMatches(meta, plan.profile.Placements)
	for _, row := range rows {
		counts[instanceKey(row)]++
	}
	placements := make([]PlacementComparison, len(plan.profile.Placements))
	observedPods := make([]map[string]bool, len(placements))
	for i, p := range plan.profile.Placements {
		placements[i] = PlacementComparison{PlacementID: p.PlacementID, Selector: p.Selector, ExpectedCount: p.ExpectedCount, ExpectedPlatform: p.ExpectedPlatform, RequiredIdentityLevel: p.RequiredIdentityLevel, Coverage: requirementCoverage(snap, meta, p)}
		observedPods[i] = map[string]bool{}
	}
	for _, row := range rows {
		if err := ctx.Err(); err != nil {
			return nil, e.Wrap(e.CodeTimeout, err, "observation: comparison interrupted")
		}
		var matches []int
		unknown := false
		for i, p := range plan.profile.Placements {
			match, known := matchesSelector(row, p.Selector, selectors)
			if match {
				matches = append(matches, i)
			}
			if !known {
				unknown = true
				placements[i].Coverage.Status = "unknown"
				placements[i].Coverage.SelectorCovered = false
			}
		}
		ambiguous := len(matches) > 1 || counts[instanceKey(row)] > 1 || conflicts[[2]string{row.Namespace, row.Pod}] || row.PodUID == "" || unknown
		if len(matches) == 0 {
			if unknown {
				r.Ambiguous = append(r.Ambiguous, row)
			} else {
				r.Unexpected = append(r.Unexpected, row)
			}
			continue
		}
		if ambiguous {
			r.Ambiguous = append(r.Ambiguous, row)
		}
		for _, i := range matches {
			p := plan.profile.Placements[i]
			a := findOutput(plan.outputs, p.OutputName)
			instance := compareInstance(row, a, p, plan.known)
			if !nodeInCapture(meta, row.Node) {
				instance.Outcome = OutcomeUnverified
				instance.Reason = "node-join-unverified"
				instance.Measurement.IdentityLevel = conformance.OCIIdentityLevelNone
				instance.Measurement.NativeChildMeasured = false
				instance.Measurement.ExpectedNativeDigest = ""
			}
			if ambiguous {
				instance.Outcome = OutcomeUnverified
				instance.Reason = "ambiguous-join"
				placements[i].AmbiguousInstances = append(placements[i].AmbiguousInstances, instance)
			} else {
				if !observedPods[i][row.PodUID] {
					observedPods[i][row.PodUID] = true
					placements[i].ObservedCount++
				}
				placements[i].Instances = append(placements[i].Instances, instance)
			}
			if row.Node.Name == "" || row.Node.UID == "" || nodePlatform(row.Node) == "" || !nodeInCapture(meta, row.Node) {
				placements[i].Coverage.NodesCovered = false
				if placements[i].Coverage.Status == "complete" {
					placements[i].Coverage.Status = "incomplete"
				}
			}
		}
	}
	for i := range placements {
		evaluatePlacement(&placements[i])
	}
	for _, a := range plan.outputs {
		output := OutputComparison{Selected: selectedClaim(a, plan.chartArchives), Outcome: OutcomeUnverified, Installation: InstallationAttributionClaim{Status: "unmapped"}, Reason: "unmapped"}
		for _, na := range plan.profile.NonApplicable {
			if na.OutputName == a.Name {
				output.Outcome = OutcomeExplicitlyNonApplicable
				output.Installation = InstallationAttributionClaim{Status: "explicitly-non-applicable", Detail: na.Reason}
				output.Reason = "explicitly-non-applicable"
			}
		}
		for i, p := range plan.profile.Placements {
			if p.OutputName == a.Name {
				output.Placements = append(output.Placements, placements[i])
			}
		}
		if output.Outcome != OutcomeExplicitlyNonApplicable {
			if a.Kind != lifecycle.OutputOCI {
				output.Installation.Status = "owner-record-unavailable"
				output.Reason = "unsupported-installation-join"
			} else if len(output.Placements) > 0 {
				output.Outcome = OutcomeMatched
				output.Installation.Status = "profile-placement"
				output.Reason = "placements-evaluated"
				for _, p := range output.Placements {
					output.Outcome = combineOutcome(output.Outcome, p.Outcome)
					if len(p.AmbiguousInstances) > 0 {
						output.Installation.Status = "ambiguous-join"
					}
				}
			}
		}
		r.Outputs = append(r.Outputs, output)
		r.OverallOutcome = combineOutcome(r.OverallOutcome, output.Outcome)
	}
	r.OverallOutcome = combineOutcome(r.OverallOutcome, r.TargetIdentity.Status)
	// Only the live collector can establish overall and target matches. Exported
	// metadata and serialized projections retain per-requirement diagnostics.
	if !snap.collectedLive || !captureScopeRecorded(meta) || snap.Coverage != CoverageComplete {
		r.OverallOutcome = combineOutcome(r.OverallOutcome, OutcomeUnverified)
	}
	return r, nil
}
func instanceKey(r ContainerImage) [4]string {
	return [4]string{r.Namespace, r.Pod, string(r.ContainerType), r.Container}
}

// Both directions must agree before any row can contribute a replica. A Pod
// UID identifies one object, including its namespace, across all container rows.
func conflictingPodIdentities(rows []ContainerImage) map[[2]string]bool {
	names := map[[2]string]string{}
	uids := map[string][2]string{}
	conflicts := map[[2]string]bool{}
	for _, row := range rows {
		if row.PodUID == "" {
			continue
		}
		name := [2]string{row.Namespace, row.Pod}
		if uid, ok := names[name]; ok && uid != row.PodUID {
			conflicts[name] = true
		}
		if old, ok := uids[row.PodUID]; ok && old != name {
			conflicts[old], conflicts[name] = true, true
		}
		names[name], uids[row.PodUID] = row.PodUID, name
	}
	return conflicts
}
func findOutput(outputs []lifecycle.Artifact, n string) lifecycle.Artifact {
	for _, a := range outputs {
		if a.Name == n {
			return a
		}
	}
	return lifecycle.Artifact{}
}
func nodePlatform(n Node) string {
	if n.OS == "" || n.Architecture == "" {
		return ""
	}
	return n.OS + "/" + n.Architecture
}
func nodeInCapture(m *CaptureMetadata, n Node) bool {
	if m == nil || n.Name == "" || n.UID == "" {
		return false
	}
	matches := 0
	for _, candidate := range m.Nodes {
		if candidate.Name == n.Name || candidate.UID == n.UID {
			if candidate != n {
				return false
			}
			matches++
		}
	}
	return matches == 1
}

type selectorDecision struct {
	matched, known bool
}

type selectorIndex struct {
	facts    map[[3]string]selectorDecision
	captured map[string]bool
}

func indexSelectorMatches(m *CaptureMetadata, placements []ExpectedPlacement) selectorIndex {
	index := selectorIndex{facts: map[[3]string]selectorDecision{}, captured: map[string]bool{}}
	if m == nil {
		return index
	}
	for _, fact := range m.SelectorMatches {
		key := [3]string{fact.Namespace, fact.PodUID, fact.Selector}
		old, found := index.facts[key]
		if !found {
			index.facts[key] = selectorDecision{matched: fact.Matched, known: true}
		} else if !old.known || old.matched != fact.Matched {
			// Once disputed, later repetitions cannot restore a known result.
			index.facts[key] = selectorDecision{}
		}
	}
	capture, _ := labels.Parse(m.Scope.PodLabelSelector)
	for _, p := range placements {
		selected, _ := labels.Parse(p.Selector.LabelSelector)
		index.captured[p.Selector.LabelSelector] = selected != nil && capture != nil && !capture.Empty() && selected.String() == capture.String()
	}
	return index
}

func matchesSelector(r ContainerImage, s WorkloadSelector, index selectorIndex) (bool, bool) {
	if r.Namespace != s.Namespace || !strings.HasPrefix(r.Pod, s.PodNamePrefix) || (s.ContainerName != "" && r.Container != s.ContainerName) || (s.ContainerType != "" && r.ContainerType != s.ContainerType) {
		return false, true
	}
	if s.LabelSelector == "" {
		return true, true
	}
	if decision, found := index.facts[[3]string{r.Namespace, r.PodUID, s.LabelSelector}]; found {
		if index.captured[s.LabelSelector] && !decision.matched {
			return false, false
		}
		return decision.matched, decision.known
	}
	if index.captured[s.LabelSelector] {
		return true, true
	}
	return false, false
}
func compareInstance(row ContainerImage, a lifecycle.Artifact, p ExpectedPlacement, known map[string]conformance.OCIDigestKind) ObservedInstanceComparison {
	expected := conformance.ExpectedOCIArtifact{NativeManifests: map[string]string{}, KnownOtherManifestDigests: known}
	if ref, err := name.NewDigest(a.Reference, name.StrictValidation); err == nil {
		expected.Repository = ref.Context().Name()
	}
	if a.ImageIndex != nil {
		expected.ImageIndex = a.Digest
		for _, c := range a.ImageIndex.Children {
			expected.NativeManifests[c.Platform] = c.ManifestDigest
		}
	} else {
		expected.NativeManifests[a.OS+"/"+a.Arch] = a.Digest
	}
	input := conformance.RuntimeImageInput{RequestedImage: row.RequestedImage, RawImageID: row.RuntimeImageID, NodePlatform: nodePlatform(row.Node), ExpectedPlatform: p.ExpectedPlatform, ObservedDigestKind: conformance.OCIDigestKindUnknown}
	if a.Kind != lifecycle.OutputOCI || row.Status != RowObserved || row.Node.Name == "" || row.Node.UID == "" {
		input.RawImageID = ""
	}
	c := conformance.ClassifyRuntimeImage(input, expected, conformance.ObservationOCIAdmissionPolicy())
	if c.Status == conformance.OCIClassificationMatched && p.RequiredIdentityLevel == conformance.OCIIdentityLevelNativeManifest && !c.NativeChildMeasured {
		c.Status = conformance.OCIClassificationUnverified
		c.Reason = "required-native-manifest-unmeasured"
	}
	return ObservedInstanceComparison{Namespace: row.Namespace, PodName: row.Pod, PodUID: row.PodUID, NodeName: row.Node.Name, NodeUID: row.Node.UID, NodePlatform: nodePlatform(row.Node), ContainerName: row.Container, ContainerType: row.ContainerType, RequestedImage: row.RequestedImage, RawImageID: row.RuntimeImageID, Outcome: ComparisonOutcome(c.Status), Reason: c.Reason,
		Measurement: RuntimeMeasurementClaim{IdentityLevel: c.IdentityLevel, ObservedDigest: c.Parsed.Digest, ObservedDigestKind: c.ResolvedDigestKind, LocalConfigID: c.Parsed.LocalConfigID, ExpectedNativeDigest: c.ExpectedNativeDigest, NativeChildMeasured: c.NativeChildMeasured, RequestedMatchesIndex: c.RequestedMatchesIndex, ScopeNote: "API-reported image identity only; no writable-layer or memory measurement; index identity does not independently measure its native child"}}
}
func evaluatePlacement(p *PlacementComparison) {
	p.Outcome = OutcomeMatched
	p.Reason = "required-instances-matched"
	for _, i := range p.Instances {
		p.Outcome = combineOutcome(p.Outcome, i.Outcome)
	}
	if len(p.AmbiguousInstances) > 0 {
		p.Outcome = combineOutcome(p.Outcome, OutcomeUnverified)
		p.Reason = "ambiguous-join"
		return
	}
	if p.Coverage.Status != "complete" {
		p.Outcome = combineOutcome(p.Outcome, OutcomeUnverified)
		p.Reason = "required-coverage-unverified"
		return
	}
	if p.ObservedCount < p.ExpectedCount {
		p.Outcome = combineOutcome(p.Outcome, OutcomeNotObserved)
		p.Reason = "required-instances-not-observed"
	}
}
func combineOutcome(a, b ComparisonOutcome) ComparisonOutcome {
	rank := map[ComparisonOutcome]int{OutcomeExplicitlyNonApplicable: 0, OutcomeMatched: 1, OutcomeNotObserved: 2, OutcomeUnverified: 3, OutcomeMismatched: 4}
	if rank[b] > rank[a] {
		return b
	}
	return a
}
func selectedClaim(a lifecycle.Artifact, chartArchives map[string]string) SelectedArtifactClaim {
	c := SelectedArtifactClaim{OutputName: a.Name, SubjectDigest: a.Digest, Class: ArtifactClass(a.Kind)}
	switch a.Kind {
	case lifecycle.OutputOCI:
		c.Class = ArtifactClassOCIImage
		c.DigestDomain = "oci-native-manifest"
		c.ExpectedNativeManifests = map[string]string{}
		if ref, err := name.NewDigest(a.Reference, name.StrictValidation); err == nil {
			c.Repository = ref.Context().Name()
		}
		if a.ImageIndex != nil {
			c.DigestDomain = "oci-image-index"
			for _, v := range a.ImageIndex.Children {
				c.ExpectedNativeManifests[v.Platform] = v.ManifestDigest
			}
		} else {
			c.ExpectedNativeManifests[a.OS+"/"+a.Arch] = a.Digest
		}
	case lifecycle.OutputHelm:
		c.Class = ArtifactClassHelmChart
		c.DigestDomain = "helm-chart-archive"
		c.SubjectDigest = chartArchives[a.Name]
	case lifecycle.OutputDiskImage:
		c.Class = ArtifactClassOSImage
		c.DigestDomain = "os-disk-image"
		if a.Disk != nil {
			c.SubjectDigest = a.Disk.PayloadDigest
		}
	case lifecycle.OutputAPT, lifecycle.OutputDebianPackage:
		c.Class = ArtifactClassPackage
		c.DigestDomain = "package"
	case lifecycle.OutputExecutable:
		c.Class = ArtifactClassExecutable
		c.DigestDomain = "binary-bundle-manifest"
	default:
		c.DigestDomain = "unsupported"
	}
	return c
}

// CaptureMetadata documents scope independently of successful rows. For imports
// these fields, like the rows, are reporter-asserted. The AICR file importer does
// not invent them when the source format does not document them.
type CaptureMetadata struct {
	Scope LiveScope
	// PodLabelSelectorRecorded distinguishes an explicit empty all-Pod selector
	// from an omitted selector. A non-empty selector records its own presence.
	PodLabelSelectorRecorded bool
	Lists                    []LiveList
	Nodes                    []Node
	ClusterUID               string
	SelectorMatches          []PodSelectorMatch
}

// PodSelectorMatch retains only a predicate result for an admitted selector,
// not private Pod labels. Unknown predicate results never establish absence.
type PodSelectorMatch struct {
	Namespace, PodUID, Selector string
	Matched                     bool
}

func captureMetadata(s *Snapshot) *CaptureMetadata {
	if s.Live != nil {
		return &CaptureMetadata{Scope: s.Live.Scope, PodLabelSelectorRecorded: true, Lists: s.Live.Lists, Nodes: s.Live.Nodes, ClusterUID: s.Live.ClusterUID, SelectorMatches: s.Live.SelectorMatches}
	}
	return s.Capture
}

func captureScopeRecorded(m *CaptureMetadata) bool {
	return m != nil && len(m.Scope.Namespaces) > 0 && (m.PodLabelSelectorRecorded || m.Scope.PodLabelSelector != "")
}

func requirementCoverage(s *Snapshot, m *CaptureMetadata, p ExpectedPlacement) RequirementCoverage {
	c := RequirementCoverage{Status: "unknown"}
	if !captureScopeRecorded(m) {
		return c
	}
	c.NamespaceCovered = slices.Contains(m.Scope.Namespaces, p.Selector.Namespace)
	c.SelectorCovered = selectorCovers(m.Scope.PodLabelSelector, p.Selector.LabelSelector)
	if !c.NamespaceCovered || !c.SelectorCovered {
		c.Status = "not-covered"
		return c
	}
	pods, nodes := false, true
	nodeLists, podLists := 0, 0
	for _, l := range m.Lists {
		complete := l.Complete && l.Pages > 0 && len(l.ResourceVersions) == l.Pages
		for _, version := range l.ResourceVersions {
			if version == "" || version != l.ResourceVersions[0] {
				complete = false
			}
		}
		if l.Resource == "pods" && l.Namespace == p.Selector.Namespace {
			podLists++
			pods = complete
		}
		if l.Resource == "nodes" {
			nodeLists++
			nodes = nodes && complete
		}
	}
	if nodeLists == 0 {
		nodes = false
	}
	if podLists != 1 {
		pods = false
	}

	c.NodesCovered = nodes
	c.Status = "complete"
	if !pods || !nodes {
		c.Status = "incomplete"
	}
	for _, g := range s.Gaps {
		// Runtime identity gaps are evaluated per row, not as absent list coverage.
		if g.Code == GapRuntimeIdentityAbsent || g.Code == GapRuntimeDigestAbsent || g.Code == GapTimestampUnparseable {
			continue
		}
		if g.Detail == "kube-system namespace" {
			continue
		}
		if g.Code == gapLiveRead || g.Code == gapLiveBudget {
			detail := strings.TrimPrefix(g.Detail, "unread ")
			if ns, ok := strings.CutPrefix(detail, "namespace "); ok && ns != "" && len(validation.IsDNS1123Label(ns)) == 0 && ns != p.Selector.Namespace {
				continue
			}
		}
		c.Gaps = append(c.Gaps, g)
		c.Status = "incomplete"
	}
	return c
}

func cloneBaselineArtifacts(input []lifecycle.Artifact) []lifecycle.Artifact {
	out := slices.Clone(input)
	for i := range out {
		out[i].Components = slices.Clone(out[i].Components)
		out[i].ImageIndex = out[i].ImageIndex.Clone()
		out[i].ExecutableIndex = out[i].ExecutableIndex.Clone()
		out[i].Derived = out[i].Derived.Clone()
		if out[i].Disk != nil {
			d := *out[i].Disk
			out[i].Disk = &d
		}
	}
	return out
}
