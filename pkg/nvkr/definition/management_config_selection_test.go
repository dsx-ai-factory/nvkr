// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type managementConfigSelection struct {
	output string
	stage  string // recipe or bundle; both producers of one output must select its config
	config string
	data   []byte
	mode   uint32
	digest string
}

// Compare config identity, not output names: two differently named bundles can
// still select the same config. Captured bytes must match the product-owned file.
func checkManagementConfigSelection(configs map[string][]byte, selected []managementConfigSelection) error {
	seen := make(map[[2]string]string)
	for _, selection := range selected {
		data, exists := configs[selection.config]
		if !exists {
			return fmt.Errorf("output %s selects unknown config %s", selection.output, selection.config)
		}
		key := [2]string{selection.stage, selection.config}
		if prior, exists := seen[key]; exists {
			return fmt.Errorf("outputs %s and %s duplicate config %s for %s", prior, selection.output, selection.config, selection.stage)
		}
		if selection.output != "management-"+strings.TrimSuffix(filepath.Base(selection.config), ".yaml") {
			return fmt.Errorf("output %s %s selects wrong config %s", selection.output, selection.stage, selection.config)
		}
		if !bytes.Equal(data, selection.data) {
			return fmt.Errorf("output %s captured different bytes for %s", selection.output, selection.config)
		}
		if selection.mode != 0444 {
			return fmt.Errorf("output %s captured different mode for %s", selection.output, selection.config)
		}
		if selection.digest != fmt.Sprintf("sha256:%x", sha256.Sum256(data)) {
			return fmt.Errorf("output %s captured different digest for %s", selection.output, selection.config)
		}
		seen[key] = selection.output
	}
	for config := range configs {
		for _, stage := range []string{"recipe", "bundle"} {
			if _, exists := seen[[2]string{stage, config}]; !exists {
				return fmt.Errorf("missing config %s for %s", config, stage)
			}
		}
	}
	return nil
}

// swapStage exchanges the outputs of the first two selections at one stage.
func swapStage(s []managementConfigSelection, stage string) []managementConfigSelection {
	var at []int
	for i := range s {
		if s[i].stage == stage {
			at = append(at, i)
		}
	}
	s[at[0]].output, s[at[1]].output = s[at[1]].output, s[at[0]].output
	return s
}

func TestManagementReleaseConfigSelection(t *testing.T) {
	root := "../../.."
	paths, err := filepath.Glob(filepath.Join(root, "inputs/catalogs/management-clusters/configs/*.yaml"))
	if err != nil || len(paths) != 2 {
		t.Fatalf("expected seed and site configs: %v (%d files)", err, len(paths))
	}
	configs := make(map[string][]byte)
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		configs["configs/"+filepath.Base(path)] = data
	}
	for _, lane := range []string{"nvke-release", "nvke-release-nvkr-run-nvke-nightly"} {
		t.Run(lane, func(t *testing.T) {
			var outputs []struct {
				Name string `json:"name"`
				Kind string `json:"kind"`
			}
			readManagementPlanJSON(t, filepath.Join(root, ".github/nvkr-plan-store/plan/outputs-"+lane+".json"), &outputs)
			var selected []managementConfigSelection
			for _, output := range outputs {
				if output.Kind != OutputBundle {
					continue
				}
				graphs, err := filepath.Glob(filepath.Join(root, ".github/nvkr-plan-store/steps", lane, output.Name, "*.json"))
				if err != nil || len(graphs) == 0 {
					t.Fatalf("bundle %s has no graph: %v", output.Name, err)
				}
				for _, path := range graphs {
					var graph struct {
						ExecutionGraph struct {
							Nodes []managementPlanNode `json:"nodes"`
						} `json:"executionGraph"`
					}
					readManagementPlanJSON(t, path, &graph)
					selections, err := extractManagementConfigSelections(output.Name, graph.ExecutionGraph.Nodes)
					if err != nil {
						t.Fatal(err)
					}
					selected = append(selected, selections...)
				}
			}
			if err := checkManagementConfigSelection(configs, selected); err != nil {
				t.Fatal(err)
			}
			for _, tc := range []struct {
				name      string
				wantError string
				mutate    func([]managementConfigSelection) []managementConfigSelection
			}{
				{"missing config", "missing config", func(s []managementConfigSelection) []managementConfigSelection { return s[1:] }},
				{"missing recipe", "for recipe", func(s []managementConfigSelection) []managementConfigSelection {
					return slices.DeleteFunc(s, func(selection managementConfigSelection) bool { return selection.stage == "recipe" })
				}},
				{"swapped seed and site bundles", "bundle selects wrong config", func(s []managementConfigSelection) []managementConfigSelection {
					return swapStage(s, "bundle")
				}},
				{"swapped seed and site recipes", "recipe selects wrong config", func(s []managementConfigSelection) []managementConfigSelection {
					return swapStage(s, "recipe")
				}},
				{"duplicate under distinct output name", "duplicate config", func(s []managementConfigSelection) []managementConfigSelection {
					duplicate := s[0]
					duplicate.output += "-other-native"
					return append(s, duplicate)
				}},
				{"unknown config", "unknown config", func(s []managementConfigSelection) []managementConfigSelection {
					s[0].config = "configs/unknown.yaml"
					return s
				}},
				{"changed captured mode", "captured different mode", func(s []managementConfigSelection) []managementConfigSelection {
					s[0].mode = 0755
					return s
				}},
				{"changed captured digest", "captured different digest", func(s []managementConfigSelection) []managementConfigSelection {
					s[0].digest = "sha256:" + strings.Repeat("0", 64)
					return s
				}},
				{"changed captured bytes", "captured different bytes", func(s []managementConfigSelection) []managementConfigSelection {
					s[0].data = []byte("different config")
					return s
				}},
			} {
				t.Run(tc.name, func(t *testing.T) {
					if err := checkManagementConfigSelection(configs, tc.mutate(slices.Clone(selected))); err == nil || !strings.Contains(err.Error(), tc.wantError) {
						t.Fatalf("want error containing %q, got %v", tc.wantError, err)
					}
				})
			}
		})
	}
}

func readManagementPlanJSON(t *testing.T, path string, result any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, result); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}

type managementPlanNode struct {
	BuilderType string          `json:"builderType"`
	Tool        string          `json:"tool"`
	Command     json.RawMessage `json:"command"`
	Files       []struct {
		Entries []struct {
			Path   string `json:"path"`
			Data   []byte `json:"data"`
			Mode   uint32 `json:"mode"`
			Digest string `json:"digest"`
		} `json:"entries"`
	} `json:"files"`
}

func extractManagementConfigSelections(output string, nodes []managementPlanNode) ([]managementConfigSelection, error) {
	var selected []managementConfigSelection
	for _, node := range nodes {
		// The executable identifies management independently of the config path.
		if node.BuilderType != "pinned-tool" || node.Tool != "management-aicr" {
			continue
		}
		var command []string
		if err := json.Unmarshal(node.Command, &command); err != nil {
			return nil, err
		}
		if len(command) == 0 || (command[0] != "bundle" && command[0] != "recipe") {
			continue
		}
		i := slices.Index(command, "--config")
		if i < 0 || slices.Contains(command[i+1:], "--config") || slices.ContainsFunc(command, func(arg string) bool { return strings.HasPrefix(arg, "--config=") }) || i+1 >= len(command) || !strings.HasPrefix(command[i+1], "/nvkr/inputs/files/configs/") {
			return nil, fmt.Errorf("management %s %s has missing or unexpected config path", command[0], output)
		}
		selection := managementConfigSelection{output: output, stage: command[0], config: strings.TrimPrefix(command[i+1], "/nvkr/inputs/files/")}
		for _, file := range node.Files {
			for _, entry := range file.Entries {
				if entry.Path == selection.config {
					selection.data, selection.mode, selection.digest = entry.Data, entry.Mode, entry.Digest
				}
			}
		}
		selected = append(selected, selection)
	}
	return selected, nil
}

func TestManagementConfigCommandExtraction(t *testing.T) {
	valid := managementPlanNode{BuilderType: "pinned-tool", Tool: "management-aicr",
		Command: json.RawMessage(`["bundle","--config","/nvkr/inputs/files/configs/site-capnico.yaml"]`)}
	for _, tc := range []struct {
		name      string
		tool      string
		command   string
		wantError bool
		wantCount int
	}{
		{"missing flag", "management-aicr", `["bundle"]`, true, 0},
		{"missing value", "management-aicr", `["bundle","--config"]`, true, 0},
		{"repeated flag", "management-aicr", `["bundle","--config","/nvkr/inputs/files/configs/site-capnico.yaml","--config","/other/config.yaml"]`, true, 0},
		{"earlier equals flag", "management-aicr", `["bundle","--config=/other/config.yaml","--config","/nvkr/inputs/files/configs/site-capnico.yaml"]`, true, 0},
		{"repeated equals flag", "management-aicr", `["bundle","--config","/nvkr/inputs/files/configs/site-capnico.yaml","--config=/other/config.yaml"]`, true, 0},
		{"unexpected path", "management-aicr", `["bundle","--config","/other/config.yaml"]`, true, 0},
		{"unrelated bundle", "aicr", `["bundle","--config","/other/gb200.yaml"]`, false, 1},
		{"recipe missing flag", "management-aicr", `["recipe"]`, true, 0},
		{"recipe unexpected path", "management-aicr", `["recipe","--config","/other/config.yaml"]`, true, 0},
		{"management recipe", "management-aicr", `["recipe","--config","/nvkr/inputs/files/configs/site-capnico.yaml"]`, false, 2},
		{"other management command", "management-aicr", `["version"]`, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extra := managementPlanNode{BuilderType: "pinned-tool", Tool: tc.tool, Command: json.RawMessage(tc.command)}
			selected, err := extractManagementConfigSelections("management-site-capnico", []managementPlanNode{valid, extra})
			if tc.wantError {
				if err == nil || !strings.Contains(err.Error(), "missing or unexpected config path") {
					t.Fatalf("expected malformed command refusal; got %v", err)
				}
			} else if err != nil || len(selected) != tc.wantCount {
				t.Fatalf("got %d selections, error %v; want %d", len(selected), err, tc.wantCount)
			} else if len(selected) > 0 && selected[0].config != "configs/site-capnico.yaml" {
				t.Fatalf("retained wrong selection: %+v", selected[0])
			}
		})
	}
}
