// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"encoding/json"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/runir"
)

func TestGitHubExpressionOperands(t *testing.T) {
	for _, tc := range []struct{ name, value, operand string }{
		{"ordinary", "build-1", "'build-1'"},
		{"quotes", `a'b"c`, `'a''b"c'`},
		{"shell", "$(example) `example`", "'$(example) `example`'"},
		{"lines", "a\r\nb", `fromJSON('"a\r\nb"')`},
		{"expression", "${{ example }}", `fromJSON('"$\u007b\u007b example \u007d\u007d"')`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := tc.value
			index := "[" + tc.operand + "]"
			if got := githubVariableExpression("github:" + id); got != "${{ vars"+index+" }}" {
				t.Errorf("variable: %s", got)
			}
			if got := githubPartitionResultExpression(id, map[string]string{id: id}); got != "needs"+index {
				t.Errorf("inline result: %s", got)
			}
			if got := githubPartitionStatusesFragment([]string{id}); got != "format('{0}', needs"+index+".result)" {
				t.Errorf("status: %s", got)
			}
			plan := &Plan{}
			source := githubYAMLMap("if", githubYAMLString("${{ "+githubDispatchCondition(plan)+" }}"))
			job, err := projectGitHubPartitionJob(plan, "job", source, []string{id}, nil, runir.AfterSuccess)
			if err != nil {
				t.Fatal(err)
			}
			if got := githubYAMLValue(job, "if"); !strings.HasSuffix(got, " && fromJSON(inputs.dependencies)"+index+".result == 'success' }}") {
				t.Errorf("worker guard: %s", got)
			}
		})
	}
	plan := &Plan{}
	plan.Environment.GitHubDispatchBranches = []string{"dev's"}
	if got := githubDispatchCondition(plan); !strings.HasSuffix(got, " || github.ref == 'refs/heads/dev''s')") {
		t.Errorf("dispatch guard: %s", got)
	}
}

func TestGitHubPartitionNestedQuoting(t *testing.T) {
	// The same key appears as a JSON member inside format(), as a lookup,
	// and in the missing-worker fallback (which is not a format template).
	const id = `a'b"\{0}${{ x }}` + "\n"
	const key = `"a''b\"\\\u007b0\u007d$\u007b\u007b x \u007d\u007d\n"`
	const lookup = `[fromJSON('` + key + `')]`
	ids := []string{id}
	inline := map[string]string{id: id}
	worker := map[string]string{id: "w'1"}
	for _, tc := range []struct{ name, got, want string }{
		{"fragment", githubPartitionResultsFragment(ids), `format('` + key + `:{0}', toJSON(needs` + lookup + `))`},
		{"inline", githubPartitionResultsExpression("c", ids, inline), `format('{{` + key + `:{0}}}', toJSON(needs` + lookup + `))`},
		{"fallback", githubPartitionResultsExpression("c'1", ids, worker), `format('{{{0}}}', (needs['w''1'].outputs['c''1'] || '` + key + `:null'))`},
		{"worker", githubPartitionResultExpression(id, worker), `fromJSON(needs['w''1'].outputs.results || '{}')` + lookup},
		{"status", githubPartitionStatusesExpression("c'1", ids, worker), `format('{0}', (needs['w''1'].outputs['c''1-statuses'] || ''))`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Fatalf("got %s, want %s", tc.got, tc.want)
			}
		})
	}
	var decoded string
	if err := json.Unmarshal([]byte(strings.ReplaceAll(key, "''", "'")), &decoded); err != nil || decoded != id {
		t.Fatalf("JSON member round trip: %q, %v", decoded, err)
	}
}

func TestGitLabBootstrapPlatformTokens(t *testing.T) {
	for _, tc := range []struct{ platform, arch string }{
		{"linux/amd64", "amd64"}, {"linux/arm64", "arm64"},
		{"linux/386", ""}, {`linux/amd64'"`, ""}, {"linux/$(example)", ""},
		{"linux/`example`", ""}, {"linux/arm64\n", ""}, {"linux/${{ example }}", ""},
	} {
		t.Run(tc.platform, func(t *testing.T) {
			for _, directory := range []func(string) string{gitlabBootstrapDirectory, gitlabDiskBootstrapDirectory} {
				job, err := gitlabBootstrap("image", tc.platform, directory, nil, "flags", githubRunnerRelease{})
				if tc.arch == "" {
					assertFactoryErrorCode(t, err, e.CodeEngineCapability)
					if job != nil {
						t.Fatal("unsupported platform emitted a bootstrap")
					}
					continue
				}
				if err != nil {
					t.Fatal(err)
				}
				script := job["script"].([]string)[0]
				for _, want := range []string{
					`test "$(go env GOHOSTOS)/$(go env GOHOSTARCH)" = ` + tc.platform + "\n",
					"GOOS=linux GOARCH=" + tc.arch + " GOBIN=",
					"mv nvkr-exec " + directory(tc.platform) + "/nvkr-exec\n",
				} {
					if !strings.Contains(script, want) {
						t.Errorf("bootstrap missing %q", want)
					}
				}
			}
		})
	}
}
