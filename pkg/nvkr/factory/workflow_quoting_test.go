// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/runir"
)

func TestGitHubExpressionOperands(t *testing.T) {
	for _, tc := range []struct{ name, value, operand string }{
		{"ordinary", "build-1", "'build-1'"},
		{"quotes", `a'b"c`, `'a''b"c'`},
		{"shell", "$(example) `example`", "'$(example) `example`'"},
		{"CR", "a\rb", `fromJSON('"a\rb"')`},
		{"LF", "a\nb", `fromJSON('"a\nb"')`},
		{"lines", "a\r\nb", `fromJSON('"a\r\nb"')`},
		{"opener", "a ${{ b", `fromJSON('"a $\u007b\u007b b"')`},
		{"closer", "a }} b", `fromJSON('"a \u007d\u007d b"')`},
		{"expression", "${{ example }}", `fromJSON('"$\u007b\u007b example \u007d\u007d"')`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := tc.value
			index := "[" + tc.operand + "]"
			if got := githubSecretExpression("github:" + id); got != "${{ secrets"+index+" }}" {
				t.Errorf("secret: %s", got)
			}
			destination := definition.ObjectStoreDestination{S3: &definition.S3ObjectStoreDestination{ExpectedBucketOwnerRef: "github:" + id}}
			if got := objectBucketOwnerExpression(destination); got != "${{ secrets"+index+" }}" {
				t.Errorf("bucket owner: %s", got)
			}
			if got := githubParametersExpression(id); got != "${{ fromJSON(steps."+githubContextStepID+".outputs.data)"+index+" }}" {
				t.Errorf("parameters: %s", got)
			}
			if got := githubPartitionResultExpression(id, map[string]string{id: id}); got != "needs"+index {
				t.Errorf("inline result: %s", got)
			}
			if got := githubPartitionStatusesFragment([]string{id}); got != "format('{0}', needs"+index+".result)" {
				t.Errorf("status: %s", got)
			}
			if got := githubPartitionStatusesExpression("c", []string{id}, map[string]string{id: id}); got != "format('{0}', needs"+index+".result)" {
				t.Errorf("inline status: %s", got)
			}
			plan := &Plan{}
			plan.Environment.GitHubDispatchBranches = []string{id}
			ref := githubExpressionString("refs/heads/" + id)
			if got := githubDispatchCondition(plan); !strings.HasSuffix(got, " || github.ref == "+ref+")") {
				t.Errorf("dispatch guard: %s", got)
			}
			if got := githubCompletionCondition(plan, []string{id}); !strings.HasSuffix(got, " && needs"+index+".result == 'success' }}") {
				t.Errorf("completion guard: %s", got)
			}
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
}

func TestGitHubObjectRoleQuoting(t *testing.T) {
	_, plan := objectPublicationPlanWith(t, true, func(s3 *definition.S3ObjectStoreDestination) {
		s3.RoleRef = "github:Publish_Role"
	})
	bundle, err := RenderGitHub(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	_, jobs, err := githubStages(plan)
	if err != nil {
		t.Fatal(err)
	}
	nodes, _ := planIndex(plan)
	node := nodes["publish-object/customer"]
	stage := githubStage{ID: jobs[node.ID], Nodes: []Node{node}}
	job := decodeGitHubWorkflow(t, expandedGitHubWorkflow(t, bundle)).Jobs[stage.ID]
	if got := job.Env["NVKR_S3_ROLE_ARN"]; got != "${{ secrets['Publish_Role'] }}" {
		t.Fatalf("rendered role: %s", got)
	}

	// Public rendering rejects invalid names before emission. Exercise the
	// job validator separately so it must compare the encoded operand.
	const roleRef = "github:Publish'Role"
	plan.Environment.Publication.ObjectStores[0].S3.RoleRef = roleRef
	rejected, err := RenderGitHub(t.Context(), plan)
	assertFactoryErrorCode(t, err, e.CodeTrustPolicyMissing)
	if rejected != nil {
		t.Fatal("invalid role emitted a workflow")
	}
	encoded := githubSecretExpression(roleRef)
	if encoded != "${{ secrets['Publish''Role'] }}" {
		t.Fatalf("encoded role: %s", encoded)
	}
	job.Env["NVKR_S3_ROLE_ARN"] = encoded
	if err := validateObjectPublicationJob(plan, node, stage, job); err != nil {
		t.Fatal(err)
	}
	job.Env["NVKR_S3_ROLE_ARN"] = "${{ secrets['Publish'Role'] }}"
	assertFactoryErrorCode(t, validateObjectPublicationJob(plan, node, stage, job), e.CodeEngineCapability)
}

func TestGitHubPartitionNestedQuoting(t *testing.T) {
	// The same key appears as a JSON member inside format(), as a lookup,
	// and in the missing-worker fallback (which is not a format template).
	const id = `a'b"\{0}${{ secrets.QUOTED }}` + "\n"
	const key = `"a''b\"\\\u007b0\u007d$\u007b\u007b secrets.QUOTED \u007d\u007d\n"`
	const lookup = `[fromJSON('` + key + `')]`
	ids := []string{id}
	inline := map[string]string{id: id}
	// Status expressions include the worker name but not the member key.
	worker := map[string]string{id: "w' secrets.OWNER"}
	for _, tc := range []struct{ name, got, want string }{
		{"fragment", githubPartitionResultsFragment(ids), `format('` + key + `:{0}', toJSON(needs` + lookup + `))`},
		{"inline", githubPartitionResultsExpression("c", ids, inline), `format('{{` + key + `:{0}}}', toJSON(needs` + lookup + `))`},
		{"fallback", githubPartitionResultsExpression("c'1", ids, worker), `format('{{{0}}}', (needs['w'' secrets.OWNER'].outputs['c''1'] || '` + key + `:null'))`},
		{"worker", githubPartitionResultExpression(id, worker), `fromJSON(needs['w'' secrets.OWNER'].outputs.results || '{}')` + lookup},
		{"status", githubPartitionStatusesExpression("c'1", ids, worker), `format('{0}', (needs['w'' secrets.OWNER'].outputs['c''1-statuses'] || ''))`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.got != tc.want {
				t.Errorf("got %s, want %s", tc.got, tc.want)
			}
			// Only the reference after the encoded names should be visible.
			body := " " + tc.got + " && secrets.REAL "
			value := "${{" + body + "}}"
			if bodies, err := githubExpressions(value); err != nil || len(bodies) != 1 || bodies[0] != body {
				t.Fatalf("expression bodies=%q, error=%v", bodies, err)
			}
			if names, err := githubPartitionSecretNames(githubYAMLString(value)); err != nil || len(names) != 1 || names[0] != "REAL" {
				t.Fatalf("secret names=%v, error=%v", names, err)
			}
			// The reader resumes after the first closing delimiter, ignores the literal between
			// expressions and returns the names from every expression in sorted order.
			multi := "${{ " + tc.got + " && secrets.REAL }} secrets.OUTSIDE ${{ secrets.FIRST }}"
			if bodies, err := githubExpressions(multi); err != nil || len(bodies) != 2 || bodies[0] != " "+tc.got+" && secrets.REAL " || bodies[1] != " secrets.FIRST " {
				t.Fatalf("multi expression bodies=%q, error=%v", bodies, err)
			}
			if names, err := githubPartitionSecretNames(githubYAMLString(multi)); err != nil || strings.Join(names, ",") != "FIRST,REAL" {
				t.Fatalf("multi secret names=%v, error=%v", names, err)
			}
		})
	}
	// A valid first expression must not hide an unterminated second one.
	_, err := githubPartitionSecretNames(githubYAMLString("${{ secrets.FIRST }} ${{ secrets.OPEN"))
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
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
