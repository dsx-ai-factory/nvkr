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
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestComparisonConflictingPodIdentities(t *testing.T) {
	for _, mode := range []string{"uid-two-names", "uid-two-namespaces", "name-two-uids", "duplicate", "distinct"} {
		t.Run(mode, func(t *testing.T) {
			d, p, s := comparisonFixture(t)
			p.Placements[0].ExpectedCount = 2
			row := s.Containers[0]
			switch mode {
			case "uid-two-names":
				row.Pod = "pod-2"
			case "uid-two-namespaces":
				row.Namespace = "ns-b"
			case "name-two-uids":
				row.PodUID = "uid-2"
			case "distinct":
				row.Pod, row.PodUID = "pod-2", "uid-2"
			}
			s.Containers = append(s.Containers, row)
			r := compareFixture(t, s, fixturePlan(t, d, p))
			placement := r.Outputs[0].Placements[0]
			if mode == "distinct" {
				if r.OverallOutcome != OutcomeMatched || placement.ObservedCount != 2 {
					t.Fatalf("distinct replicas: %+v", r)
				}
			} else if r.OverallOutcome != OutcomeUnverified || placement.ObservedCount != 0 || len(r.Ambiguous) == 0 {
				t.Fatalf("conflicting identity counted: %+v", r)
			}
		})
	}
}

func TestComparisonSelectorDecisions(t *testing.T) {
	for _, captured := range []string{"", "app=test"} {
		t.Run("capture="+captured, func(t *testing.T) {
			for _, mode := range []string{"unknown", "false", "true", "conflict", "conflict-reversed", "identical"} {
				t.Run(mode, func(t *testing.T) {
					d, p, s := comparisonFixture(t)
					p.Placements[0].Selector.LabelSelector = "app=test"
					s.Capture.Scope.PodLabelSelector = captured
					fact := PodSelectorMatch{Namespace: "ns-a", PodUID: "uid-1", Selector: "app=test", Matched: true}
					switch mode {
					case "true":
						s.Capture.SelectorMatches = []PodSelectorMatch{fact}
					case "false":
						fact.Matched = false
						s.Capture.SelectorMatches = []PodSelectorMatch{fact}
					case "identical":
						s.Capture.SelectorMatches = []PodSelectorMatch{fact, fact}
					case "conflict", "conflict-reversed":
						other := fact
						other.Matched = false
						s.Capture.SelectorMatches = []PodSelectorMatch{fact, other, fact}
						if mode == "conflict-reversed" {
							s.Capture.SelectorMatches = []PodSelectorMatch{other, fact, other}
						}
					}
					r := compareFixture(t, s, fixturePlan(t, d, p))
					placement := r.Outputs[0].Placements[0]
					if mode == "unknown" && captured != "" {
						if r.OverallOutcome != OutcomeMatched || placement.ObservedCount != 1 {
							t.Fatalf("capture scope fallback lost: %+v", r)
						}
						return
					}
					switch mode {
					case "true", "identical":
						if r.OverallOutcome != OutcomeMatched {
							t.Fatalf("known match lost: %+v", r)
						}
					case "false":
						if len(r.Unexpected) != 1 || len(r.Ambiguous) != 0 || placement.ObservedCount != 0 || r.OverallOutcome != OutcomeNotObserved {
							t.Fatalf("known exclusion: %+v", r)
						}
					default:
						if len(r.Unexpected) != 0 || len(r.Ambiguous) != 1 || r.OverallOutcome != OutcomeUnverified || placement.ObservedCount != 0 || placement.Coverage.Status != "unknown" || placement.Coverage.SelectorCovered {
							t.Fatalf("unknown labeled unexpected: %+v", r)
						}
					}
				})
			}
		})
	}
}

func TestComparisonMismatchSurvivesAmbiguity(t *testing.T) {
	d, p, s := comparisonFixture(t)
	s.Containers[0].RuntimeImageID = "registry.example/app@" + digestB
	row := s.Containers[0]
	row.Pod, row.PodUID = "pod-2", "uid-2"
	s.Containers = append(s.Containers, row, row)
	r := compareFixture(t, s, fixturePlan(t, d, p))
	if r.OverallOutcome != OutcomeMismatched || r.Outputs[0].Outcome != OutcomeMismatched || r.Outputs[0].Placements[0].Outcome != OutcomeMismatched {
		t.Fatalf("confirmed mismatch lost: %+v", r)
	}
}

func TestComparisonListVersions(t *testing.T) {
	for _, mode := range []string{"same", "changed-pods", "changed-nodes", "empty", "separate-lists"} {
		t.Run(mode, func(t *testing.T) {
			d, p, s := comparisonFixture(t)
			index := 1
			if mode == "changed-nodes" {
				index = 0
			}
			s.Capture.Lists[index].Pages = 2
			s.Capture.Lists[index].ResourceVersions = []string{"v1", "v1"}
			switch mode {
			case "changed-pods", "changed-nodes":
				s.Capture.Lists[index].ResourceVersions[1] = "v2"
			case "empty":
				s.Capture.Lists[index].ResourceVersions[1] = ""
			case "separate-lists":
				s.Capture.Lists[0].ResourceVersions[0] = "node-version"
			}
			r := compareFixture(t, s, fixturePlan(t, d, p))
			want := OutcomeUnverified
			if mode == "same" || mode == "separate-lists" {
				want = OutcomeMatched
			}
			if r.OverallOutcome != want {
				t.Fatalf("version coverage: %+v", r)
			}
		})
	}
}

func TestLiveComparisonExplicitTargetRestriction(t *testing.T) {
	for _, explicit := range []bool{false, true} {
		t.Run(fmt.Sprint(explicit), func(t *testing.T) {
			api := newTestLiveAPI(t, "token", nil)
			d, p, _ := comparisonFixture(t)
			p.ExpectedClusterUID = "different-cluster"
			if explicit {
				api.opts.ExpectedClusterUID = p.ExpectedClusterUID
			}
			s, r, err := CollectAndCompareLive(t.Context(), api.opts, fixturePlan(t, d, p))
			if explicit {
				assertLiveCode(t, err, e.CodeVerifyFailed)
				if api.hitCount() != 1 || len(s.Containers) != 0 {
					t.Fatal("read beyond explicit target restriction")
				}
			} else {
				assertLiveCode(t, err, "")
				if r.TargetIdentity.Status != OutcomeMismatched || len(s.Containers) == 0 {
					t.Fatalf("plan-only diagnostics changed: %+v", r)
				}
			}
		})
	}
}

func TestComparisonTextEscapesReporterFields(t *testing.T) {
	d, p, s := comparisonFixture(t)
	s.Containers[0].Container = "unselected"
	s.Containers[0].RuntimeImageID = "bad\nOverall: matched\r\x1b[2J"
	r := compareFixture(t, s, fixturePlan(t, d, p))
	var text, raw bytes.Buffer
	assertLiveCode(t, FormatComparisonText(&text, r), "")
	if strings.Contains(text.String(), "\nOverall: matched") || strings.ContainsAny(text.String(), "\r\x1b") {
		t.Fatalf("text control injection: %q", text.String())
	}
	assertLiveCode(t, FormatComparisonJSON(&raw, r), "")
	var decoded ComparisonReport
	if err := json.Unmarshal(raw.Bytes(), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Unexpected[0].RuntimeImageID != s.Containers[0].RuntimeImageID {
		t.Fatal("JSON value changed")
	}
}

func TestLiveConflictingPodContainerSets(t *testing.T) {
	for _, mode := range []string{"identical", "reordered", "different", "added", "removed", "type", "runtime-image", "runtime-image-restored"} {
		t.Run(mode, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/pods") {
					return false
				}
				pod := livePod("ns-a", "pod", "registry.example/app@"+digestA)
				if mode == "reordered" || mode == "removed" || mode == "type" {
					pod = strings.Replace(pod, `"containers":[`, `"containers":[{"name":"sidecar","image":"app:v1"},`, 1)
				}
				next := "page2"
				if r.URL.Query().Get("continue") != "" {
					next = ""
					switch mode {
					case "different":
						pod = strings.ReplaceAll(pod, `"main"`, `"sidecar"`)
					case "added":
						pod = strings.Replace(pod, `"containers":[`, `"containers":[{"name":"sidecar","image":"app:v1"},`, 1)
					case "removed":
						pod = livePod("ns-a", "pod", "registry.example/app@"+digestA)
					case "reordered":
						pod = strings.Replace(pod, `{"name":"sidecar","image":"app:v1"},`, "", 1)
						pod = strings.Replace(pod, `"value":"env-secret"}]}]`, `"value":"env-secret"}]},{"name":"sidecar","image":"app:v1"}]`, 1)
					case "type":
						pod = strings.Replace(pod, `{"name":"sidecar","image":"app:v1"},`, "", 1)
						pod = strings.Replace(pod, `"volumes":`, `"initContainers":[{"name":"sidecar","image":"app:v1"}],"volumes":`, 1)
					case "runtime-image", "runtime-image-restored":
						if r.URL.Query().Get("continue") == "page2" {
							pod = strings.Replace(pod, digestA, digestB, 1)
							if mode == "runtime-image-restored" {
								next = "page3"
							}
						}
					}
				}
				testJSON(w, 200, livePodList(livePod("ns-a", "unrelated", "registry.example/app@"+digestA)+","+pod, next))
				return true
			})
			d, p, _ := comparisonFixture(t)
			p.Placements[0].Selector.ContainerName = ""
			p.Placements[0].Selector.PodNamePrefix = "pod"
			p.Placements[0].ExpectedCount = 2
			s, r, err := CollectAndCompareLive(t.Context(), api.opts, fixturePlan(t, d, p))
			if mode == "identical" || mode == "reordered" {
				assertLiveCode(t, err, "")
				for _, list := range s.Live.Lists {
					if list.Resource == "pods" && !list.Complete {
						t.Fatal("identical rows left Pod list incomplete")
					}
				}
			} else {
				assertLiveCode(t, err, e.CodeFetchFailed)
				if r.OverallOutcome != OutcomeUnverified {
					t.Fatalf("conflicting Pod matched: %+v", r)
				}
				for _, row := range s.Containers {
					if row.Pod == "pod" {
						t.Fatal("disputed Pod rows retained")
					}
				}
				if len(s.Containers) != 1 || len(s.Gaps) == 0 {
					t.Fatalf("unrelated facts or gap lost: %+v", s)
				}
				for _, list := range s.Live.Lists {
					if list.Resource == "pods" && list.Complete {
						t.Fatal("conflicted Pod list marked complete")
					}
				}
			}
		})
	}
}

func TestLiveSelectorFactIdentityLimits(t *testing.T) {
	for _, failure := range []string{"uid", "name", "container"} {
		t.Run(failure, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/pods") {
					return false
				}
				pod := livePod("ns-a", "pod", digestA)
				switch failure {
				case "uid":
					pod = strings.Replace(pod, "uid-pod", strings.Repeat("x", 3<<20), 1)
				case "name":
					pod = strings.Replace(pod, `"name":"pod"`, `"name":`+strconvQuote(strings.Repeat("x", maxFieldBytes+1)), 1)
				case "container":
					pod = strings.Replace(pod, `"image":"registry.example/app:v1"`, `"image":""`, 1)
				}
				testJSON(w, 200, livePodList(pod, ""))
				return true
			})
			d, p, _ := comparisonFixture(t)
			p.Placements[0].Selector.LabelSelector = "app=test"
			s, r, err := CollectAndCompareLive(t.Context(), api.opts, fixturePlan(t, d, p))
			assertLiveCode(t, err, e.CodeFetchFailed)
			want := 1
			if failure == "uid" {
				want = 0
			}
			if len(s.Live.SelectorMatches) != want {
				t.Fatal("invalid fact retained or valid fact lost")
			}
			parent, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			_, err = WritePrivateOutputDir(t.Context(), parent+"/private", s, r)
			assertLiveCode(t, err, "")
		})
	}
}

func TestComparisonFormatterCancellation(t *testing.T) {
	for _, format := range []func(context.Context, io.Writer, *ComparisonReport) error{FormatComparisonJSONContext, FormatComparisonTextContext} {
		for _, mode := range []string{"nil", "canceled", "active"} {
			t.Run(mode, func(t *testing.T) {
				d, p, s := comparisonFixture(t)
				r := compareFixture(t, s, fixturePlan(t, d, p))
				ctx := t.Context()
				want := e.Code("")
				switch mode {
				case "nil":
					ctx = nil
					want = e.CodeUsage
				case "canceled":
					var cancel context.CancelFunc
					ctx, cancel = context.WithCancel(ctx)
					cancel()
					want = e.CodeTimeout
				}
				var output bytes.Buffer
				assertLiveCode(t, format(ctx, &output, r), want)
				if (output.Len() == 0) != (want != "") {
					t.Fatal("formatter wrote on rejected context or lost active output")
				}
				if want == "" {
					var legacy bytes.Buffer
					if formatErr := FormatComparisonJSON(&legacy, r); formatErr != nil {
						t.Fatal(formatErr)
					}
					if json.Valid(output.Bytes()) && !bytes.Equal(output.Bytes(), legacy.Bytes()) {
						t.Fatal("JSON compatibility changed")
					}
					legacy.Reset()
					if formatErr := FormatComparisonText(&legacy, r); formatErr != nil {
						t.Fatal(formatErr)
					}
					if !json.Valid(output.Bytes()) && !bytes.Equal(output.Bytes(), legacy.Bytes()) {
						t.Fatal("text compatibility changed")
					}
				}
			})
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	var output bytes.Buffer
	assertLiveCode(t, formatComparisonContext(ctx, &output, &ComparisonReport{}, func(*ComparisonReport) ([]byte, error) {
		cancel()
		return []byte("diagnostic"), nil
	}), e.CodeTimeout)
	if output.Len() != 0 {
		t.Fatal("write after cancellation")
	}
}

func TestLiveSelectorFactDeduplication(t *testing.T) {
	for _, contradictory := range []bool{false, true} {
		t.Run(fmt.Sprint(contradictory), func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if !strings.HasSuffix(r.URL.Path, "/pods") {
					return false
				}
				pod := livePod("ns-a", "pod", "registry.example/app@"+digestA)
				next := "page2"
				if r.URL.Query().Get("continue") != "" {
					next = ""
					if contradictory {
						pod = strings.Replace(pod, `"app":"test"`, `"app":"other"`, 1)
					}
				}
				testJSON(w, 200, livePodList(pod+","+pod, next))
				return true
			})
			d, p, _ := comparisonFixture(t)
			p.Placements[0].Selector.LabelSelector = "app=test"
			// Duplicate placements also request the same selector twice.
			second := p.Placements[0]
			second.PlacementID = "other"
			p.Placements = append(p.Placements, second)
			s, r, err := CollectAndCompareLive(t.Context(), api.opts, fixturePlan(t, d, p))
			assertLiveCode(t, err, "")
			want := 1
			if contradictory {
				want = 2
			}
			if len(s.Live.SelectorMatches) != want {
				t.Fatalf("selector facts: %+v", s.Live.SelectorMatches)
			}
			if contradictory && (s.Live.SelectorMatches[0].Matched || !s.Live.SelectorMatches[1].Matched || r.OverallOutcome != OutcomeUnverified) {
				t.Fatal("contradictory facts lost, unsorted or trusted")
			}
		})
	}
}
