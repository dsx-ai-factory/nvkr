// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/conformance"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

const digestIndex = "sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

// These pure fixtures model collector-issued provenance without network I/O.
// Only pure comparison fixtures enter the private freeze helper. Lifecycle's
// normal Authenticate entry point and opaque issuance are tested in lifecycle;
// no test-only exported issuer exists in either production package.
func comparisonFixture(t *testing.T) (lifecycle.ObservationBaselineDescription, ComparisonProfile, *Snapshot) {
	t.Helper()
	d := lifecycle.ObservationBaselineDescription{ReleaseID: "registry.example/releases@" + digestIndex, ChartArchiveDigests: map[string]string{"app": digestA}, PolicyDigest: digestA, Artifacts: []lifecycle.Artifact{{Name: "app", Kind: lifecycle.OutputOCI, Digest: digestIndex, Reference: "registry.example/app@" + digestIndex, ImageIndex: &delivery.ImageIndexBinding{Children: []delivery.ImageIndexChildBinding{{Platform: "linux/amd64", ManifestDigest: digestB}, {Platform: "linux/arm64", ManifestDigest: digestA}}}}}}
	profile := ComparisonProfile{ExpectedClusterUID: "cluster-uid", Placements: []ExpectedPlacement{{PlacementID: "main", OutputName: "app", Selector: WorkloadSelector{Namespace: "ns-a", ContainerName: "main"}, ExpectedCount: 1}}}
	node := Node{Name: "node-1", UID: "nuid-1", OS: "linux", Architecture: "arm64"}
	snap := &Snapshot{collectedLive: true, Assertion: liveAssertion, Coverage: CoverageComplete, Containers: []ContainerImage{{Namespace: "ns-a", Pod: "pod-1", PodUID: "uid-1", Container: "main", ContainerType: ContainerRegular, Node: node, RequestedImage: "registry.example/app@" + digestIndex, RuntimeImageID: "registry.example/app@" + digestA, Digest: digestA, Status: RowObserved}}, Capture: &CaptureMetadata{PodLabelSelectorRecorded: true, ClusterUID: "cluster-uid", Scope: LiveScope{Namespaces: []string{"ns-a", "ns-b"}}, Nodes: []Node{node}, Lists: []LiveList{{Resource: "nodes", Complete: true, Pages: 1, ResourceVersions: []string{"v1"}}, {Resource: "pods", Namespace: "ns-a", Complete: true, Pages: 1, ResourceVersions: []string{"v1"}}, {Resource: "pods", Namespace: "ns-b", Complete: true, Pages: 1, ResourceVersions: []string{"v1"}}}}}
	return d, profile, snap
}
func reporterComparisonFixture(t *testing.T) (lifecycle.ObservationBaselineDescription, ComparisonProfile, *Snapshot) {
	t.Helper()
	d, p, s := comparisonFixture(t)
	s.collectedLive = false
	s.Assertion = Assertion
	return d, p, s
}
func fixturePlan(t *testing.T, d lifecycle.ObservationBaselineDescription, p ComparisonProfile) *FrozenComparisonPlan {
	t.Helper()
	plan, err := freezeComparison(d, p)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}
func compareFixture(t *testing.T, s *Snapshot, p *FrozenComparisonPlan) *ComparisonReport {
	t.Helper()
	r, err := CompareSnapshot(t.Context(), s, p)
	assertLiveCode(t, err, "")
	return r
}

func TestBaselineImmutabilityAndAdmission(t *testing.T) {
	for _, b := range []*Baseline{nil, {}} {
		_, err := AdmitComparisonPlan(b, ComparisonProfile{})
		assertLiveCode(t, err, e.CodeUnverifiedRef)
	}
	for _, source := range []*lifecycle.AuthenticatedRelease{nil, {}} {
		_, err := NewBaselineFromLifecycle(source)
		assertLiveCode(t, err, e.CodeUnverifiedRef)
	}
	d, p, s := comparisonFixture(t)
	plan := fixturePlan(t, d, p)
	before := compareFixture(t, s, plan)
	d.Artifacts[0].ImageIndex.Children[1].ManifestDigest = digestB
	p.Placements[0].ExpectedCount = 10
	p.Placements[0].Selector.Namespace = "mutated"
	if after := compareFixture(t, s, plan); !reflect.DeepEqual(before, after) || after.OverallOutcome != OutcomeMatched {
		t.Fatalf("frozen selection drifted: %+v", after)
	}
	// Report maps are detached too.
	before.Outputs[0].Selected.ExpectedNativeManifests["linux/arm64"] = digestB
	if after := compareFixture(t, s, plan); after.OverallOutcome != OutcomeMatched {
		t.Fatal("report changed plan")
	}
	for _, tc := range []struct {
		name   string
		change func(*ComparisonProfile)
	}{
		{"zero count", func(p *ComparisonProfile) { p.Placements[0].ExpectedCount = 0 }},
		{"namespace", func(p *ComparisonProfile) { p.Placements[0].Selector.Namespace = "" }},
		{"selector", func(p *ComparisonProfile) { p.Placements[0].Selector.LabelSelector = "x in (" }},
		{"unknown output", func(p *ComparisonProfile) { p.Placements[0].OutputName = "other" }},
		{"duplicate placement", func(p *ComparisonProfile) { p.Placements = append(p.Placements, p.Placements[0]) }},
		{"platform", func(p *ComparisonProfile) { p.Placements[0].ExpectedPlatform = "host" }},
		{"identity level", func(p *ComparisonProfile) { p.Placements[0].RequiredIdentityLevel = "config" }},
		{"nonapplicable conflicts", func(p *ComparisonProfile) {
			p.NonApplicable = []NonApplicableOutput{{OutputName: "app", Reason: "unused"}}
		}},
		{"nonapplicable missing reason", func(p *ComparisonProfile) {
			p.Placements = nil
			p.NonApplicable = []NonApplicableOutput{{OutputName: "app"}}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, p, _ := comparisonFixture(t)
			tc.change(&p)
			_, err := freezeComparison(d, p)
			assertLiveCode(t, err, e.CodeUsage)
		})
	}
}

func TestRequiredIdentityLevel(t *testing.T) {
	for _, tc := range []struct {
		name       string
		level      conformance.OCIIdentityLevel
		digest     string
		want       ComparisonOutcome
		wantReason string
	}{
		{"default index", "", digestIndex, OutcomeMatched, "index-match-native-child-unmeasured"},
		{"index required", conformance.OCIIdentityLevelIndex, digestIndex, OutcomeMatched, "index-match-native-child-unmeasured"},
		{"index required child observed", conformance.OCIIdentityLevelIndex, digestA, OutcomeMatched, "native-manifest-match"},
		{"native required index observed", conformance.OCIIdentityLevelNativeManifest, digestIndex, OutcomeUnverified, "required-native-manifest-unmeasured"},
		{"native required child observed", conformance.OCIIdentityLevelNativeManifest, digestA, OutcomeMatched, "native-manifest-match"},
		{"native required wrong child", conformance.OCIIdentityLevelNativeManifest, digestB, OutcomeMismatched, "different-manifest"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, p, s := comparisonFixture(t)
			p.Placements[0].RequiredIdentityLevel = tc.level
			s.Containers[0].RuntimeImageID = "registry.example/app@" + tc.digest
			plan := fixturePlan(t, d, p)
			p.Placements[0].RequiredIdentityLevel = ""
			r := compareFixture(t, s, plan)
			if r.OverallOutcome != tc.want || r.Outputs[0].Placements[0].RequiredIdentityLevel != tc.level {
				t.Fatalf("comparison: %+v", r)
			}
			if got := r.Outputs[0].Placements[0].Instances[0].Reason; got != tc.wantReason {
				t.Fatalf("instance reason: got %q, want %q", got, tc.wantReason)
			}
		})
	}
}
func TestLiveComparisonAdmissionAndFrozenScope(t *testing.T) {
	for _, mode := range []string{"nil plan", "zero plan", "wrong namespace", "narrow selector", "changed uid"} {
		t.Run(mode, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", nil)
			d, p, _ := comparisonFixture(t)
			plan := fixturePlan(t, d, p)
			switch mode {
			case "nil plan":
				plan = nil
			case "zero plan":
				plan = &FrozenComparisonPlan{}
			case "wrong namespace":
				api.opts.Scope.Namespaces = []string{"other"}
			case "narrow selector":
				api.opts.Scope.PodLabelSelector = "app=other"
			case "changed uid":
				api.opts.ExpectedClusterUID = "other"
			}
			s, r, err := CollectAndCompareLive(t.Context(), api.opts, plan)
			code := e.CodeUsage
			if mode == "nil plan" || mode == "zero plan" {
				code = e.CodeUnverifiedRef
			}
			assertLiveCode(t, err, code)
			if s != nil || r != nil || api.hitCount() != 0 {
				t.Fatal("collection before comparison admission")
			}
		})
	}
}
func TestCoveragePerRequirement(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  func(*Snapshot)
		want    string
		outcome ComparisonOutcome
	}{
		{"complete", func(*Snapshot) {}, "complete", OutcomeMatched},
		{"digest unavailable", func(s *Snapshot) {
			s.Containers[0].Digest = ""
			s.Containers[0].RuntimeImageID = digestA
			s.Gaps = []Gap{{Code: GapRuntimeDigestAbsent, Detail: runtimeDigestAbsentDetail}}
		}, "complete", OutcomeUnverified},
		{"wrong namespace", func(s *Snapshot) { s.Capture.Scope.Namespaces = []string{"other"} }, "not-covered", OutcomeUnverified},
		{"unknown import scope", func(s *Snapshot) { s.Capture = nil }, "unknown", OutcomeUnverified},
		{"empty capture scope", func(s *Snapshot) { s.Capture.Scope = LiveScope{} }, "unknown", OutcomeUnverified},
		{"empty capture scope absence", func(s *Snapshot) { s.Capture.Scope = LiveScope{}; s.Containers = nil }, "unknown", OutcomeUnverified},
		{"node absent", func(s *Snapshot) { s.Capture.Nodes = nil }, "incomplete", OutcomeUnverified},
		{"node uid absent", func(s *Snapshot) { s.Containers[0].Node.UID = "" }, "incomplete", OutcomeUnverified},
		{"incomplete list", func(s *Snapshot) { s.Capture.Lists[1].Complete = false }, "incomplete", OutcomeUnverified},
		{"successful absence", func(s *Snapshot) { s.Containers = nil }, "complete", OutcomeNotObserved},
		{"failed absence", func(s *Snapshot) { s.Containers = nil; s.Capture.Lists[1].Complete = false }, "incomplete", OutcomeUnverified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, p, s := comparisonFixture(t)
			tc.change(s)
			report := compareFixture(t, s, fixturePlan(t, d, p))
			placement := report.Outputs[0].Placements[0]
			if placement.Coverage.Status != tc.want || report.OverallOutcome != tc.outcome {
				t.Fatalf("coverage/outcome: %+v", report)
			}
		})
	}
	// The failed namespace remains separate from a successfully matched placement.
	d, p, s := comparisonFixture(t)
	p.Placements = append(p.Placements, ExpectedPlacement{PlacementID: "second", OutputName: "app", Selector: WorkloadSelector{Namespace: "ns-b"}, ExpectedCount: 1})
	s.Capture.Lists[2].Complete = false
	s.Gaps = []Gap{{Code: gapLiveRead, Detail: "namespace ns-b"}}
	s.Coverage = CoveragePartial
	report := compareFixture(t, s, fixturePlan(t, d, p))
	placements := report.Outputs[0].Placements
	if placements[0].Outcome != OutcomeMatched || placements[1].Outcome != OutcomeUnverified || report.OverallOutcome == OutcomeMatched {
		t.Fatalf("namespace isolation: %+v", report)
	}
}
func TestImportedSnapshotWithoutCaptureScope(t *testing.T) {
	for _, tc := range []struct {
		name          string
		rows          string
		namespace     string
		nonApplicable bool
	}{
		{name: "matching row", rows: rowObserved, namespace: "kube-system"},
		{name: "empty capture", namespace: "kube-system"},
		{name: "namespace with no row", rows: rowObserved, namespace: "other"},
		{name: "all outputs non-applicable", rows: rowObserved, nonApplicable: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snap, err := LoadSnapshotFile(t.Context(), write(t, "snapshot.yaml", imagesSubtype("complete", tc.rows)))
			assertLiveCode(t, err, "")
			if snap.Capture != nil || snap.Live != nil || snap.Coverage != CoverageComplete || snap.Assertion != Assertion {
				t.Fatalf("import invented capture scope or lost reporter facts: %+v", snap)
			}
			d, p, _ := comparisonFixture(t)
			// Do not let missing imported target identity mask coverage failures.
			p.ExpectedClusterUID = ""
			p.Placements[0].Selector.Namespace = tc.namespace
			if tc.nonApplicable {
				p.Placements = nil
				p.NonApplicable = []NonApplicableOutput{{OutputName: "app", Reason: "not deployed here"}}
			}
			report := compareFixture(t, snap, fixturePlan(t, d, p))
			if report.OverallOutcome != OutcomeUnverified || report.CaptureCoverage != CoverageComplete {
				t.Fatalf("reporter coverage established an overall match: %+v", report)
			}
			output := report.Outputs[0]
			if tc.nonApplicable {
				if output.Outcome != OutcomeExplicitlyNonApplicable {
					t.Fatal("explicit non-applicability lost")
				}
				return
			}
			placement := output.Placements[0]
			if placement.Coverage.Status != "unknown" || placement.Coverage.NamespaceCovered || placement.Coverage.SelectorCovered || placement.Outcome != OutcomeUnverified || placement.Reason != "required-coverage-unverified" {
				t.Fatalf("import inferred required coverage or absence: %+v", placement)
			}
			if tc.namespace == "kube-system" && tc.rows != "" && (placement.ObservedCount != 1 || len(placement.Instances) != 1) {
				t.Fatalf("imported row lost: %+v", placement)
			}
		})
	}
}
func TestComparisonRecordedPodSelector(t *testing.T) {
	for _, scope := range []struct {
		name, selector string
		recorded       bool
	}{
		{name: "omitted"},
		{name: "explicit all Pods", recorded: true},
		{name: "explicit filtered", selector: "app=test"},
	} {
		for _, mode := range []string{"empty capture", "observed row", "all outputs non-applicable"} {
			t.Run(scope.name+"/"+mode, func(t *testing.T) {
				d, p, s := reporterComparisonFixture(t)
				p.ExpectedClusterUID = ""
				p.Placements[0].Selector.LabelSelector = scope.selector
				// Record scope independently of the successful rows.
				m := s.Capture
				s.Capture = &CaptureMetadata{Scope: LiveScope{Namespaces: m.Scope.Namespaces, PodLabelSelector: scope.selector}, PodLabelSelectorRecorded: scope.recorded, Lists: m.Lists, Nodes: m.Nodes}
				if mode != "observed row" {
					s.Containers = nil
				}
				if mode == "all outputs non-applicable" {
					p.Placements = nil
					p.NonApplicable = []NonApplicableOutput{{OutputName: "app", Reason: "not deployed here"}}
				}
				r := compareFixture(t, s, fixturePlan(t, d, p))
				want := OutcomeUnverified
				// Recorded scope preserves placement diagnostics, never a full import match.
				if scope.recorded || scope.selector != "" {
					output := r.Outputs[0]
					placementWant := OutcomeMatched
					if mode == "empty capture" {
						placementWant = OutcomeNotObserved
					}
					if mode == "all outputs non-applicable" {
						placementWant = OutcomeExplicitlyNonApplicable
					}
					if output.Outcome != placementWant {
						t.Fatalf("recorded selector diagnostics lost: %+v", output)
					}
				}
				if r.OverallOutcome != want {
					t.Fatalf("selector presence lost: got %s, want %s: %+v", r.OverallOutcome, want, r)
				}
				if !scope.recorded && scope.selector == "" && len(r.Outputs[0].Placements) > 0 {
					placement := r.Outputs[0].Placements[0]
					if placement.Coverage.Status != "unknown" || placement.Coverage.SelectorCovered || placement.Outcome != OutcomeUnverified {
						t.Fatalf("omitted selector established coverage or absence: %+v", placement)
					}
				}
			})
		}
	}
}

func TestPlacementsAndOutputAccounting(t *testing.T) {
	for _, mode := range []string{"overlap", "labels overlap", "unknown label join", "distribution", "duplicate instance", "unmapped", "unsupported class"} {
		t.Run(mode, func(t *testing.T) {
			d, p, s := comparisonFixture(t)
			switch mode {
			case "overlap", "labels overlap", "unknown label join":
				second := p.Placements[0]
				second.PlacementID = "second"
				second.Selector.PodNamePrefix = "pod"
				p.Placements = append(p.Placements, second)
				if mode != "overlap" {
					p.Placements[1].Selector.LabelSelector = "app=test"
				}
				if mode == "labels overlap" {
					s.Capture.SelectorMatches = []PodSelectorMatch{{Namespace: "ns-a", PodUID: "uid-1", Selector: "app=test", Matched: true}}
				}
			case "distribution":
				p.Placements[0].ExpectedCount = 2
				p.Placements[0].Selector.PodNamePrefix = "a-"
				second := p.Placements[0]
				second.PlacementID = "second"
				second.Selector.PodNamePrefix = "b-"
				p.Placements = append(p.Placements, second)
				row := s.Containers[0]
				s.Containers = nil
				for i := 0; i < 4; i++ {
					v := row
					prefix := "a-"
					if i == 3 {
						prefix = "b-"
					}
					v.Pod = fmt.Sprint(prefix, i)
					v.PodUID = v.Pod
					s.Containers = append(s.Containers, v)
				}
			case "duplicate instance":
				s.Containers = append(s.Containers, s.Containers[0])
			case "unmapped":
				a := d.Artifacts[0]
				a.Name = "other"
				d.Artifacts = append(d.Artifacts, a)
			case "unsupported class":
				d.Artifacts[0].Kind = "unknown-format"
			}
			report := compareFixture(t, s, fixturePlan(t, d, p))
			if report.OverallOutcome == OutcomeMatched {
				t.Fatalf("false match: %+v", report)
			}
			if mode == "distribution" && report.Outputs[0].Placements[1].Outcome != OutcomeNotObserved {
				t.Fatal("pooled replica counts")
			}
			if mode == "overlap" || mode == "labels overlap" || mode == "duplicate instance" {
				if len(report.Ambiguous) == 0 || report.Outputs[0].Placements[0].ObservedCount != 0 {
					t.Fatal("ambiguous replica counted")
				}
			}
			if mode == "unmapped" && (len(report.Outputs) != 2 || report.Outputs[1].Installation.Status != "unmapped") {
				t.Fatal("unmapped output dropped")
			}
		})
	}
}
func TestCompareOutcomesAndSeparateClaims(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*lifecycle.ObservationBaselineDescription, *ComparisonProfile, *Snapshot)
		want   ComparisonOutcome
	}{
		{"native", func(*lifecycle.ObservationBaselineDescription, *ComparisonProfile, *Snapshot) {}, OutcomeMatched},
		{"index", func(_ *lifecycle.ObservationBaselineDescription, _ *ComparisonProfile, s *Snapshot) {
			s.Containers[0].RuntimeImageID = "registry.example/app@" + digestIndex
		}, OutcomeMatched},
		{"wrong child", func(_ *lifecycle.ObservationBaselineDescription, _ *ComparisonProfile, s *Snapshot) {
			s.Containers[0].RuntimeImageID = "registry.example/app@" + digestB
		}, OutcomeMismatched},
		{"unknown digest", func(_ *lifecycle.ObservationBaselineDescription, _ *ComparisonProfile, s *Snapshot) {
			s.Containers[0].RuntimeImageID = "registry.example/app@sha256:" + strings.Repeat("d", 64)
		}, OutcomeUnverified},
		{"missing", func(_ *lifecycle.ObservationBaselineDescription, _ *ComparisonProfile, s *Snapshot) {
			s.Containers = nil
		}, OutcomeNotObserved},
		{"nonapplicable", func(_ *lifecycle.ObservationBaselineDescription, p *ComparisonProfile, _ *Snapshot) {
			p.Placements = nil
			p.NonApplicable = []NonApplicableOutput{{OutputName: "app", Reason: "not deployed here"}}
		}, OutcomeMatched},
		{"uid mismatch", func(_ *lifecycle.ObservationBaselineDescription, _ *ComparisonProfile, s *Snapshot) {
			s.Capture.ClusterUID = "other"
		}, OutcomeMismatched},
		{"uid missing", func(_ *lifecycle.ObservationBaselineDescription, _ *ComparisonProfile, s *Snapshot) {
			s.Capture.ClusterUID = ""
		}, OutcomeUnverified},
		{"chart", func(d *lifecycle.ObservationBaselineDescription, _ *ComparisonProfile, _ *Snapshot) {
			d.Artifacts[0].Kind = lifecycle.OutputHelm
			d.Artifacts[0].ImageIndex = nil
		}, OutcomeUnverified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, p, s := comparisonFixture(t)
			tc.change(&d, &p, s)
			report := compareFixture(t, s, fixturePlan(t, d, p))
			if report.OverallOutcome != tc.want {
				t.Fatalf("outcome: %+v", report)
			}
			if tc.name == "unknown digest" {
				instance := report.Outputs[0].Placements[0].Instances[0]
				if instance.Reason != "unknown-digest-kind" || instance.Measurement.ObservedDigestKind != conformance.OCIDigestKindUnknown || instance.Measurement.IdentityLevel != conformance.OCIIdentityLevelNone || instance.Measurement.NativeChildMeasured {
					t.Fatalf("unclassified digest treated as native-manifest evidence: %+v", instance)
				}
			}
			if tc.name == "chart" && (report.Outputs[0].Selected.SubjectDigest != digestA || report.Outputs[0].Installation.Status != "owner-record-unavailable") {
				t.Fatal("chart installation overclaim")
			}
			if tc.name == "nonapplicable" && report.Outputs[0].Outcome != OutcomeExplicitlyNonApplicable {
				t.Fatal("non-applicability lost")
			}
			if tc.name == "index" {
				m := report.Outputs[0].Placements[0].Instances[0].Measurement
				if m.NativeChildMeasured || m.IdentityLevel != conformance.OCIIdentityLevelIndex || m.ExpectedNativeDigest != digestA {
					t.Fatal(m)
				}
			}
		})
	}
}
func TestCrossLayerRuntimeSchemes(t *testing.T) {
	for _, scheme := range []string{"containerd://", "cri-o://", "docker://", "docker-pullable://", ""} {
		t.Run(scheme, func(t *testing.T) {
			for _, bare := range []bool{false, true} {
				id := scheme + "registry.example/app@" + digestA
				if bare {
					id = scheme + digestA
				}
				api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
					if !strings.HasSuffix(r.URL.Path, "/pods") {
						return false
					}
					ns := strings.Split(r.URL.Path, "/")[4]
					testJSON(w, 200, livePodList(livePod(ns, "pod-1", id), ""))
					return true
				})
				live, err := CollectLive(t.Context(), api.opts)
				assertLiveCode(t, err, "")
				// Import exactly the same runtime ID. No separate reporter digest supplied.
				row := strings.Replace(rowObserved, "docker-pullable://registry.example/team/app@"+digestA, id, 1)
				row = strings.Replace(row, "              runtime-digest: "+digestA+"\n", "", 1)
				path := filepath.Join(t.TempDir(), "snapshot.yaml")
				if err = os.WriteFile(path, []byte(imagesSubtype("complete", row)), 0600); err != nil {
					t.Fatal(err)
				}
				imported, err := LoadSnapshotFile(t.Context(), path)
				assertLiveCode(t, err, "")
				want := digestA
				if bare {
					want = ""
				}
				if live.Containers[0].Digest != want || imported.Containers[0].Digest != want {
					t.Fatal("fact parser changed across layers")
				}
				d, p, _ := comparisonFixture(t)
				report := compareFixture(t, live, fixturePlan(t, d, p))
				expected := OutcomeUnverified
				if !bare && (scheme == "" || scheme == "docker-pullable://") {
					expected = OutcomeMatched
				}
				if report.OverallOutcome != expected {
					t.Fatalf("scheme admission: %+v", report)
				}
			}
		})
	}
}
func TestFormatComparisonAndPrivateExport(t *testing.T) {
	for _, chart := range []bool{false, true} {
		t.Run(fmt.Sprint(chart), func(t *testing.T) {
			d, p, s := comparisonFixture(t)
			s.Containers[0].RuntimeImageID = "registry.example/app@" + digestIndex
			if chart {
				d.Artifacts[0].Kind = lifecycle.OutputHelm
				d.Artifacts[0].ImageIndex = nil
			}
			report := compareFixture(t, s, fixturePlan(t, d, p))
			for formatIndex, format := range []func(*bytes.Buffer) error{func(b *bytes.Buffer) error { return FormatComparisonText(b, report) }, func(b *bytes.Buffer) error { return FormatComparisonJSON(b, report) }} {
				var b bytes.Buffer
				if err := format(&b); err != nil {
					t.Fatal(err)
				}
				base := "comparison-index"
				if chart {
					base = "comparison-chart"
				}
				suffix := ".txt.golden"
				if formatIndex == 1 {
					suffix = ".json.golden"
				}
				golden, err := os.ReadFile(filepath.Join("testdata", base+suffix))
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(b.Bytes(), golden) {
					t.Fatalf("%s differs from golden:\n%s", base+suffix, b.String())
				}
				for _, required := range []string{liveAssertion, report.Outputs[0].Selected.SubjectDigest, string(report.OverallOutcome), "complete"} {
					if !strings.Contains(b.String(), required) {
						t.Fatalf("missing %s: %s", required, b.String())
					}
				}
				if !chart && !strings.Contains(b.String(), digestA) {
					t.Fatal("index result omitted expected child")
				}
				if chart && !strings.Contains(b.String(), "owner-record-unavailable") {
					t.Fatal("chart installation overclaim")
				}
			}
			parent, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(parent, "private")
			result, err := WritePrivateOutputDir(t.Context(), dir, s, report)
			assertLiveCode(t, err, "")
			for path, mode := range map[string]os.FileMode{dir: 0700, result.ObservationPath: 0600, result.ComparisonPath: 0600} {
				info, err := os.Stat(path)
				if err != nil || info.Mode().Perm() != mode {
					t.Fatalf("mode %s: %v %v", path, info, err)
				}
			}
			raw, err := os.ReadFile(result.ComparisonPath)
			if err != nil {
				t.Fatal(err)
			}
			var decoded ComparisonReport
			if err = json.Unmarshal(raw, &decoded); err != nil || !reflect.DeepEqual(report, &decoded) {
				t.Fatalf("JSON round trip: %v", err)
			}
			_, err = WritePrivateOutputDir(t.Context(), dir, s, report)
			assertLiveCode(t, err, e.CodeWriteConflict)
		})
	}
}
func TestCollectAndCompareLivePartial(t *testing.T) {
	for _, status := range []int{200, 403, 404} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if r.URL.Path == "/api/v1/namespaces/ns-b/pods" && status != 200 {
					testJSON(w, status, fmt.Sprintf(`{"kind":"Status","code":%d}`, status))
					return true
				}
				if strings.HasSuffix(r.URL.Path, "/pods") {
					ns := strings.Split(r.URL.Path, "/")[4]
					// Distinct Kubernetes objects cannot share a Pod UID,
					// including when their names agree across namespaces.
					pod := strings.Replace(livePod(ns, "pod-1", "registry.example/app@"+digestA), "uid-pod-1", ns+"-uid-pod-1", 1)
					testJSON(w, 200, livePodList(pod, ""))
					return true
				}
				return false
			})
			api.opts.Scope.Namespaces = []string{"ns-a", "ns-b"}
			d, p, _ := comparisonFixture(t)
			snap, report, err := CollectAndCompareLive(t.Context(), api.opts, fixturePlan(t, d, p))
			code := e.Code("")
			if status == 403 {
				code = e.CodeObservationDenied
			}
			if status == 404 {
				code = e.CodeObservationNotFound
			}
			assertLiveCode(t, err, code)
			if snap == nil || report == nil || len(report.Outputs[0].Placements[0].Instances) != 1 {
				t.Fatal("lost partial facts")
			}
			if status != 200 && (report.OverallOutcome == OutcomeMatched || report.Outputs[0].Placements[0].Outcome != OutcomeMatched) {
				t.Fatalf("failed scope leaked into requirement: %+v", report)
			}
		})
	}
}

// Each permanent cause is exercised before and after a retryable failure, with
// an independently successful namespace retaining its facts in both orders.
func TestLiveComparisonFailurePrecedence(t *testing.T) {
	for _, permanent := range []int{401, 403, 404, 0} {
		for _, permanentFirst := range []bool{true, false} {
			t.Run(fmt.Sprint(permanent, "/", permanentFirst), func(t *testing.T) {
				api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
					if !strings.HasSuffix(r.URL.Path, "/pods") {
						return false
					}
					ns := strings.Split(r.URL.Path, "/")[4]
					if ns == "ns-a" {
						testJSON(w, 200, livePodList(livePod(ns, "good", "registry.example/app@"+digestA), ""))
						return true
					}
					isPermanent := (ns == "ns-b") == permanentFirst
					status := 503
					if isPermanent {
						if permanent == 0 {
							testJSON(w, 200, livePodList("", "another-page"))
							return true
						}
						status = permanent
					}
					testJSON(w, status, fmt.Sprintf(`{"kind":"Status","code":%d}`, status))
					return true
				})
				api.opts.Scope.Namespaces = []string{"ns-a", "ns-b", "ns-c"}
				api.opts.Budgets.MaxPages = 1
				d, p, _ := comparisonFixture(t)
				snap, report, err := CollectAndCompareLive(t.Context(), api.opts, fixturePlan(t, d, p))
				code := e.CodeObservationDenied
				if permanent == 404 {
					code = e.CodeObservationNotFound
				}
				if permanent == 0 {
					code = e.CodeObservationBudgetExceeded
				}
				assertLiveCode(t, err, code)
				if e.Retryable(err) || snap == nil || report == nil || report.OverallOutcome == OutcomeMatched || len(snap.Containers) != 1 || report.Outputs[0].Placements[0].Outcome != OutcomeMatched {
					t.Fatalf("permanent cause or partial facts lost: %v %+v", err, report)
				}
			})
		}
	}
}

func TestPrivateExportRetainsOnlyProjectedLiveFacts(t *testing.T) {
	api := newTestLiveAPI(t, "token", nil)
	d, p, _ := comparisonFixture(t)
	p.Placements[0].Selector.LabelSelector = "app=test"
	snap, report, err := CollectAndCompareLive(t.Context(), api.opts, fixturePlan(t, d, p))
	assertLiveCode(t, err, "")
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	result, err := WritePrivateOutputDir(t.Context(), filepath.Join(parent, "private"), snap, report)
	assertLiveCode(t, err, "")
	for _, path := range []string{result.ObservationPath, result.ComparisonPath} {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, secret := range []string{liveToken, api.server.URL, "annotation-secret", "label-secret", "env-secret", "volume-secret", "unknown-secret", "certificate-authority-data", "kubeconfig"} {
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatalf("private raw field leaked: %s", secret)
			}
		}
	}
}

func TestLiveComparisonRetainsReportOnCancellation(t *testing.T) {
	api := newTestLiveAPI(t, "token", nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	now := api.opts.Now
	calls := 0
	api.opts.Now = func() time.Time {
		calls++
		if calls == 2 {
			cancel()
		}
		return now()
	}
	d, p, _ := comparisonFixture(t)
	snap, report, err := CollectAndCompareLive(ctx, api.opts, fixturePlan(t, d, p))
	assertLiveCode(t, err, e.CodeTimeout)
	if snap == nil || report == nil || report.OverallOutcome == OutcomeMatched || len(report.Outputs) == 0 {
		t.Fatal("cancellation erased retained diagnostics")
	}
}

func TestComparisonAdmissionErrors(t *testing.T) {
	d, p, s := comparisonFixture(t)
	plan := fixturePlan(t, d, p)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		ctx  context.Context
		snap *Snapshot
		code e.Code
	}{
		{"nil snapshot", t.Context(), nil, e.CodeUsage},
		{"nil context", nil, s, e.CodeUsage},
		{"canceled", canceled, s, e.CodeTimeout},
		{"too many rows", t.Context(), &Snapshot{Containers: make([]ContainerImage, MaxContainers+1)}, e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := CompareSnapshot(tc.ctx, tc.snap, plan)
			assertLiveCode(t, err, tc.code)
			if r != nil {
				t.Fatal("partial report on invalid comparison admission")
			}
		})
	}
}

func TestPrivateOutputBudgetBeforeWrites(t *testing.T) {
	for _, mode := range []string{"report string", "report rows", "snapshot string", "snapshot rows"} {
		t.Run(mode, func(t *testing.T) {
			d, p, s := comparisonFixture(t)
			report := compareFixture(t, s, fixturePlan(t, d, p))
			switch mode {
			case "report string":
				report.Outputs[0].Reason = strings.Repeat("x", maxPrivateOutputBytes)
			case "report rows":
				report.Outputs[0].Placements[0].Instances = make([]ObservedInstanceComparison, MaxContainers+1)
			case "snapshot string":
				s.Containers[0].RuntimeImageID = strings.Repeat("x", maxPrivateOutputBytes)
			case "snapshot rows":
				s.Containers = make([]ContainerImage, MaxContainers+1)
			}
			if strings.HasPrefix(mode, "report") {
				for _, format := range []func(io.Writer, *ComparisonReport) error{FormatComparisonJSON, FormatComparisonText} {
					var b bytes.Buffer
					err := format(&b, report)
					assertLiveCode(t, err, e.CodeUsage)
					if b.Len() != 0 {
						t.Fatal("partial output on over-budget report")
					}
				}
			}
			parent, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(parent, "private")
			_, err = WritePrivateOutputDir(t.Context(), dir, s, report)
			assertLiveCode(t, err, e.CodeUsage)
			if _, err := os.Stat(dir); !os.IsNotExist(err) {
				t.Fatal("filesystem work before export admission")
			}
		})
	}
}

func TestNonOCIClassesStayUnverified(t *testing.T) {
	for _, tc := range []struct {
		kind, domain string
		class        ArtifactClass
	}{
		{lifecycle.OutputHelm, "helm-chart-archive", ArtifactClassHelmChart},
		{lifecycle.OutputDiskImage, "os-disk-image", ArtifactClassOSImage},
		{lifecycle.OutputAPT, "package", ArtifactClassPackage},
		{lifecycle.OutputDebianPackage, "package", ArtifactClassPackage},
		{lifecycle.OutputExecutable, "binary-bundle-manifest", ArtifactClassExecutable},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			d, p, s := comparisonFixture(t)
			d.Artifacts[0].Kind = tc.kind
			d.Artifacts[0].ImageIndex = nil
			report := compareFixture(t, s, fixturePlan(t, d, p))
			output := report.Outputs[0]
			if output.Outcome != OutcomeUnverified || output.Installation.Status != "owner-record-unavailable" || output.Selected.Class != tc.class || output.Selected.DigestDomain != tc.domain || output.Selected.SubjectDigest == "" {
				t.Fatalf("non-OCI identity overclaim: %+v", output)
			}
		})
	}
}
