// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestGitLabRootPolicyDefaults(t *testing.T) {
	for _, test := range []struct {
		name, layout, configPath, wantLayout, wantPath string
		sources, wantSources                           []string
	}{
		{name: "omitted", wantLayout: GitLabRootLayoutSingleInclude, wantPath: GitLabDefaultCIConfigPath, wantSources: []string{"push", "web"}},
		{name: "explicit defaults", layout: GitLabRootLayoutSingleInclude, configPath: GitLabDefaultCIConfigPath, wantLayout: GitLabRootLayoutSingleInclude, wantPath: GitLabDefaultCIConfigPath, wantSources: []string{"push", "web"}},
		{name: "bridge", layout: GitLabRootLayoutBridge, configPath: "ci/root.yml", wantLayout: GitLabRootLayoutBridge, wantPath: "ci/root.yml", wantSources: []string{"parent_pipeline"}},
		{name: "authored sources", sources: []string{"api", "web"}, wantLayout: GitLabRootLayoutSingleInclude, wantPath: GitLabDefaultCIConfigPath, wantSources: []string{"api", "web"}},
		{name: "authored child source", layout: GitLabRootLayoutBridge, sources: []string{"parent_pipeline"}, wantLayout: GitLabRootLayoutBridge, wantPath: GitLabDefaultCIConfigPath, wantSources: []string{"parent_pipeline"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			policy := GitLab{RootLayout: test.layout, CIConfigPath: test.configPath, PipelineSources: slices.Clone(test.sources)}
			if policy.EffectiveRootLayout() != test.wantLayout || policy.EffectiveCIConfigPath() != test.wantPath {
				t.Fatal("incorrect effective root policy")
			}
			sources := policy.AdmittedPipelineSources()
			if !slices.Equal(sources, test.wantSources) {
				t.Fatalf("sources = %v, want %v", sources, test.wantSources)
			}
			sources[0] = "mutated"
			if !slices.Equal(policy.AdmittedPipelineSources(), test.wantSources) || policy.RootLayout != test.layout || policy.CIConfigPath != test.configPath {
				t.Fatal("effective helpers mutated authored policy")
			}
		})
	}
	// Retain the pre-layout JSON bytes when the new fields are omitted.
	raw, err := json.Marshal(GitLab{})
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"apiURL":"","projectID":0,"apiReadCredentialRef":"","apiReadCredentialKind":"","runners":null}` {
		t.Fatalf("omitted root fields changed existing JSON: %s", raw)
	}
}

func TestGitLabRootPolicyAdmission(t *testing.T) {
	for _, test := range []struct {
		name, layout, configPath string
		sources                  []string
		code                     e.Code
	}{
		{name: "omitted"},
		{name: "explicit defaults", layout: GitLabRootLayoutSingleInclude, configPath: GitLabDefaultCIConfigPath},
		{name: "custom path", configPath: "ci/root.yml"},
		{name: "gitlab operator path", configPath: ".gitlab/operator.yml"},
		{name: "gitlab directory", configPath: ".gitlab", code: e.CodeInvalidCatalog},
		{name: "namespace sibling", configPath: ".gitlab/nvkr-run-root.yml"},
		{name: "maximum path bytes", configPath: strings.Repeat("a", 255)},
		{name: "remote URL", configPath: "https://example.com/ci.yml", code: e.CodeEngineCapability},
		{name: "file at project", configPath: "ci.yml@group/project", code: e.CodeEngineCapability},
		{name: "traversal", configPath: "../ci.yml", code: e.CodeInvalidCatalog},
		{name: "deep traversal", configPath: "../../ci.yml", code: e.CodeInvalidCatalog},
		{name: "parent", configPath: "..", code: e.CodeInvalidCatalog},
		{name: "grandparent", configPath: "../..", code: e.CodeInvalidCatalog},
		{name: "current directory", configPath: ".", code: e.CodeInvalidCatalog},
		{name: "absolute", configPath: "/ci.yml", code: e.CodeInvalidCatalog},
		{name: "backslash", configPath: `ci\root.yml`, code: e.CodeInvalidCatalog},
		{name: "dot prefix", configPath: "./ci.yml", code: e.CodeInvalidCatalog},
		{name: "internal traversal", configPath: "ci/../root.yml", code: e.CodeInvalidCatalog},
		{name: "repeated slash", configPath: "ci//root.yml", code: e.CodeInvalidCatalog},
		{name: "trailing slash", configPath: "ci/", code: e.CodeInvalidCatalog},
		{name: "leading whitespace", configPath: " ci.yml", code: e.CodeInvalidCatalog},
		{name: "trailing whitespace", configPath: "ci.yml\u00a0", code: e.CodeInvalidCatalog},
		{name: "control", configPath: "ci/ro\x00ot.yml", code: e.CodeInvalidCatalog},
		{name: "unicode control", configPath: "ci/ro\u0085ot.yml", code: e.CodeInvalidCatalog},
		{name: "too many bytes", configPath: strings.Repeat("é", 128), code: e.CodeInvalidCatalog},
		{name: "namespace directory", configPath: ".gitlab/nvkr-run", code: e.CodeInvalidCatalog},
		{name: "generated workflow", configPath: ".gitlab/nvkr-run/pipeline.yml", code: e.CodeInvalidCatalog},
		{name: "nested namespace", configPath: ".gitlab/nvkr-run/sub/ci.yml", code: e.CodeInvalidCatalog},
		{name: "invalid layout", layout: "child", code: e.CodeEngineCapability},
		{name: "bridge omitted sources", layout: GitLabRootLayoutBridge},
		{name: "bridge explicit child source", layout: GitLabRootLayoutBridge, sources: []string{"parent_pipeline"}},
		{name: "bridge push source", layout: GitLabRootLayoutBridge, sources: []string{"push"}, code: e.CodeEngineCapability},
		{name: "bridge mixed sources", layout: GitLabRootLayoutBridge, sources: []string{"parent_pipeline", "push"}, code: e.CodeEngineCapability},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := gitlabTestEnvironment()
			input.GitLab.RootLayout, input.GitLab.CIConfigPath, input.GitLab.PipelineSources = test.layout, test.configPath, test.sources
			err := input.Validate()
			if test.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != test.code {
				t.Fatalf("want %s, got %v", test.code, err)
			}
		})
	}
}

func TestValidateGitLabCIConfigPath(t *testing.T) {
	for _, test := range []struct {
		path string
		code e.Code
	}{
		{path: ""},
		{path: GitLabDefaultCIConfigPath},
		{path: "ci/operator.yml"},
		{path: ".gitlab/operator.yml"},
		{path: ".gitlab", code: e.CodeInvalidCatalog},
		{path: ".gitlab/nvkr-run/pipeline.yml", code: e.CodeInvalidCatalog},
		{path: "../x.yml", code: e.CodeInvalidCatalog},
		{path: "/x.yml", code: e.CodeInvalidCatalog},
		{path: "https://example.test/ci.yml", code: e.CodeEngineCapability},
		{path: "ci.yml@project", code: e.CodeEngineCapability},
	} {
		t.Run(test.path, func(t *testing.T) {
			err := ValidateGitLabCIConfigPath(test.path)
			if test.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != test.code {
				t.Fatalf("want %s, got %v", test.code, err)
			}
		})
	}
}

func gitlabTestEnvironment() Environment {
	return Environment{APIVersion: EnvironmentAPIVersion, Kind: EnvironmentKind,
		Metadata: Metadata{Name: "test"}, UtilityPlatform: "linux/amd64",
		UtilityContainer: "busybox@sha256:" + strings.Repeat("a", 64),
		GitLab: &GitLab{APIURL: "https://gitlab.example.com/api/v4", ProjectID: 123, APIReadCredentialRef: "gitlab:NVKR_API_READ", APIReadCredentialKind: "private-token", Runners: map[string]GitLabRunner{"linux/amd64": {
			Tags: []string{"native-amd64"}, BootstrapImage: "registry.example.com/tools/go@sha256:" + strings.Repeat("b", 64),
		}}}}
}

func TestGitLabEnvironmentAdmission(t *testing.T) {
	for _, test := range []struct {
		name   string
		change func(*Environment)
		code   e.Code
	}{
		{name: "explicit route", change: func(*Environment) {}},
		{name: "omitted unchanged", change: func(e *Environment) { e.GitLab = nil }},
		{name: "empty map", change: func(e *Environment) { e.GitLab.Runners = nil }, code: e.CodeInvalidCatalog},
		{name: "missing project", change: func(e *Environment) { e.GitLab.ProjectID = 0 }, code: e.CodeInvalidCatalog},
		{name: "explicit sources", change: func(e *Environment) { e.GitLab.PipelineSources = []string{"api", "push"} }},
		{name: "unknown source", change: func(e *Environment) { e.GitLab.PipelineSources = []string{"future-event"} }, code: e.CodeEngineCapability},
		{name: "duplicate source", change: func(e *Environment) { e.GitLab.PipelineSources = []string{"push", "push"} }, code: e.CodeEngineCapability},
		{name: "unsorted sources", change: func(e *Environment) { e.GitLab.PipelineSources = []string{"web", "push"} }, code: e.CodeEngineCapability},
		{name: "explicit branch", change: func(e *Environment) { e.GitLab.AdditionalRefs = []string{"release/0.23"} }},
		{name: "glob branch", change: func(e *Environment) { e.GitLab.AdditionalRefs = []string{"release/*"} }, code: e.CodeInvalidCatalog},
		{name: "duplicate branch", change: func(e *Environment) { e.GitLab.AdditionalRefs = []string{"main", "main"} }, code: e.CodeInvalidCatalog},
		{name: "variable branch", change: func(e *Environment) { e.GitLab.AdditionalRefs = []string{"$CI_DEFAULT_BRANCH"} }, code: e.CodeInvalidCatalog},
		{name: "lock branch", change: func(e *Environment) { e.GitLab.AdditionalRefs = []string{"release.lock"} }, code: e.CodeInvalidCatalog},
		{name: "invalid certificate", change: func(e *Environment) { e.GitLab.CertificateAuthority = "not a PEM certificate" }, code: e.CodeTrustPolicyMissing},
		{name: "oversized certificate", change: func(e *Environment) { e.GitLab.CertificateAuthority = strings.Repeat("x", (64<<10)+1) }, code: e.CodeTrustPolicyMissing},
		{name: "insecure api", change: func(e *Environment) { e.GitLab.APIURL = "http://gitlab.example.com/api/v4" }, code: e.CodeInvalidCatalog},
		{name: "hostname missing", change: func(e *Environment) { e.GitLab.APIURL = "https://:443/api/v4" }, code: e.CodeInvalidCatalog},
		{name: "explicit port", change: func(e *Environment) { e.GitLab.APIURL = "https://gitlab.example.com:8443/api/v4" }},
		{name: "IPv6 hostname", change: func(e *Environment) { e.GitLab.APIURL = "https://[::1]:8443/api/v4" }},
		{name: "foreign api path", change: func(e *Environment) { e.GitLab.APIURL = "https://gitlab.example.com/other" }, code: e.CodeInvalidCatalog},
		{name: "embedded api credential", change: func(e *Environment) { e.GitLab.APIURL = "https://user:password@gitlab.example.com/api/v4" }, code: e.CodeInvalidCatalog},
		{name: "query api", change: func(e *Environment) { e.GitLab.APIURL = "https://gitlab.example.com/api/v4?token=value" }, code: e.CodeInvalidCatalog},
		{name: "empty query api", change: func(e *Environment) { e.GitLab.APIURL += "?" }, code: e.CodeInvalidCatalog},
		{name: "empty fragment api", change: func(e *Environment) { e.GitLab.APIURL += "#" }, code: e.CodeInvalidCatalog},
		{name: "fragment api", change: func(e *Environment) { e.GitLab.APIURL += "#fragment" }, code: e.CodeInvalidCatalog},
		{name: "opaque api", change: func(e *Environment) { e.GitLab.APIURL = "https:gitlab.example.com/api/v4" }, code: e.CodeInvalidCatalog},
		{name: "escaped api path", change: func(e *Environment) { e.GitLab.APIURL = "https://gitlab.example.com/api/%764" }, code: e.CodeInvalidCatalog},
		{name: "wrong credential provider", change: func(e *Environment) { e.GitLab.APIReadCredentialRef = "github:NVKR_API_READ" }, code: e.CodeInvalidCatalog},
		{name: "native token as private reader", change: func(e *Environment) { e.GitLab.APIReadCredentialRef = "gitlab:CI_JOB_TOKEN" }, code: e.CodeInvalidCatalog},
		{name: "native registry password as private reader", change: func(e *Environment) { e.GitLab.APIReadCredentialRef = "gitlab:CI_REGISTRY_PASSWORD" }, code: e.CodeInvalidCatalog},
		{name: "native token as job reader", change: func(e *Environment) {
			e.GitLab.APIReadCredentialRef = "gitlab:CI_JOB_TOKEN"
			e.GitLab.APIReadCredentialKind = "job-token"
		}, code: e.CodeInvalidCatalog},
		{name: "native registry password as job reader", change: func(e *Environment) {
			e.GitLab.APIReadCredentialRef = "gitlab:CI_REGISTRY_PASSWORD"
			e.GitLab.APIReadCredentialKind = "job-token"
		}, code: e.CodeInvalidCatalog},
		{name: "separate job reader", change: func(e *Environment) { e.GitLab.APIReadCredentialKind = "job-token" }},
		{name: "unknown credential kind", change: func(e *Environment) { e.GitLab.APIReadCredentialKind = "auto" }, code: e.CodeEngineCapability},
		{name: "unsupported platform", change: func(e *Environment) { e.GitLab.Runners["darwin/arm64"] = e.GitLab.Runners["linux/amd64"] }, code: e.CodeEngineCapability},
		{name: "two native routes", change: func(e *Environment) {
			r := e.GitLab.Runners["linux/amd64"]
			r.Tags = []string{"native-arm64"}
			e.GitLab.Runners["linux/arm64"] = r
		}},
		{name: "too many routes", change: func(e *Environment) {
			r := e.GitLab.Runners["linux/amd64"]
			e.GitLab.Runners["linux/arm64"], e.GitLab.Runners["linux/ppc64le"] = r, r
		}, code: e.CodeInvalidCatalog},
		{name: "mixed provider", change: func(e *Environment) { e.GitHubBundle = "other" }, code: e.CodeEngineCapability},
		{name: "legacy runner", change: func(e *Environment) { e.RunsOn = "ubuntu-latest" }, code: e.CodeEngineCapability},
		{name: "empty tags", change: func(e *Environment) {
			r := e.GitLab.Runners["linux/amd64"]
			r.Tags = nil
			e.GitLab.Runners["linux/amd64"] = r
		}, code: e.CodeInvalidCatalog},
		{name: "unsorted tags", change: func(e *Environment) {
			r := e.GitLab.Runners["linux/amd64"]
			r.Tags = []string{"z", "a"}
			e.GitLab.Runners["linux/amd64"] = r
		}, code: e.CodeInvalidCatalog},
		{name: "variable selector", change: func(e *Environment) {
			r := e.GitLab.Runners["linux/amd64"]
			r.Tags = []string{"$RUNNER_TAG"}
			e.GitLab.Runners["linux/amd64"] = r
		}, code: e.CodeInvalidCatalog},
		{name: "maximum tag count", change: func(e *Environment) {
			r := e.GitLab.Runners["linux/amd64"]
			r.Tags = strings.Fields("a b c d e f g h i j k l m n o p")
			e.GitLab.Runners["linux/amd64"] = r
		}},
		{name: "too many tags", change: func(e *Environment) {
			r := e.GitLab.Runners["linux/amd64"]
			r.Tags = strings.Fields("a b c d e f g h i j k l m n o p q")
			e.GitLab.Runners["linux/amd64"] = r
		}, code: e.CodeInvalidCatalog},
		{name: "maximum tag length", change: func(e *Environment) {
			r := e.GitLab.Runners["linux/amd64"]
			r.Tags = []string{strings.Repeat("a", 128)}
			e.GitLab.Runners["linux/amd64"] = r
		}},
		{name: "tag too long", change: func(e *Environment) {
			r := e.GitLab.Runners["linux/amd64"]
			r.Tags = []string{strings.Repeat("a", 129)}
			e.GitLab.Runners["linux/amd64"] = r
		}, code: e.CodeInvalidCatalog},
		{name: "control in tag", change: func(e *Environment) {
			r := e.GitLab.Runners["linux/amd64"]
			r.Tags = []string{"native\nrunner"}
			e.GitLab.Runners["linux/amd64"] = r
		}, code: e.CodeInvalidCatalog},
		{name: "backslash in tag", change: func(e *Environment) {
			r := e.GitLab.Runners["linux/amd64"]
			r.Tags = []string{"native\\runner"}
			e.GitLab.Runners["linux/amd64"] = r
		}, code: e.CodeInvalidCatalog},
		{name: "backtick in tag", change: func(e *Environment) {
			r := e.GitLab.Runners["linux/amd64"]
			r.Tags = []string{"native`runner"}
			e.GitLab.Runners["linux/amd64"] = r
		}, code: e.CodeInvalidCatalog},
		{name: "floating image", change: func(e *Environment) {
			r := e.GitLab.Runners["linux/amd64"]
			r.BootstrapImage = "registry.example.com/tools/go:latest"
			e.GitLab.Runners["linux/amd64"] = r
		}, code: e.CodeUnpinnedSource},
		{name: "variable image authority", change: func(e *Environment) {
			r := e.GitLab.Runners["linux/amd64"]
			r.BootstrapImage = "$REGISTRY.example.com/tools/go@sha256:" + strings.Repeat("b", 64)
			e.GitLab.Runners["linux/amd64"] = r
		}, code: e.CodeUnpinnedSource},
		{name: "invalid repository", change: func(e *Environment) {
			r := e.GitLab.Runners["linux/amd64"]
			r.BootstrapImage = "invalid repository@sha256:" + strings.Repeat("b", 64)
			e.GitLab.Runners["linux/amd64"] = r
		}, code: e.CodeUnpinnedSource},
		{name: "control in image", change: func(e *Environment) {
			r := e.GitLab.Runners["linux/amd64"]
			r.BootstrapImage += "\n"
			e.GitLab.Runners["linux/amd64"] = r
		}, code: e.CodeUnpinnedSource},
	} {
		t.Run(test.name, func(t *testing.T) {
			input := gitlabTestEnvironment()
			test.change(&input)
			err := input.Validate()
			if test.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != test.code {
				t.Fatalf("want %s, got %v", test.code, err)
			}
			if strings.Contains(err.Error(), "user:password") || strings.Contains(err.Error(), "token=value") {
				t.Fatal("API URL refusal echoed credential-bearing input")
			}
		})
	}
}

func TestGitLabEnvironmentCloneAndIdentity(t *testing.T) {
	input := gitlabTestEnvironment()
	input.GitLab.AdditionalRefs = []string{"release/0.23"}
	input.GitLab.PipelineSources = []string{"api", "web"}
	before, err := input.Digest()
	if err != nil {
		t.Fatal(err)
	}
	copied := input.Clone()
	copied.GitLab.AdditionalRefs[0] = "release/0.24"
	copied.GitLab.PipelineSources[0] = "push"
	if input.GitLab.AdditionalRefs[0] != "release/0.23" || input.GitLab.PipelineSources[0] != "api" {
		t.Fatal("clone shares mutable pipeline admission policy")
	}
	runner := copied.GitLab.Runners["linux/amd64"]
	runner.Tags[0] = "other-amd64"
	copied.GitLab.Runners["linux/amd64"] = runner
	if input.GitLab.Runners["linux/amd64"].Tags[0] != "native-amd64" {
		t.Fatal("clone shares mutable tags")
	}
	after, err := copied.Digest()
	if err != nil || before == after {
		t.Fatalf("runner policy must bind Environment identity: %v", err)
	}
	delete(copied.GitLab.Runners, "linux/amd64")
	if len(input.GitLab.Runners) != 1 {
		t.Fatal("clone shares mutable routes")
	}
}

func TestGitLabPipelinePolicyDefaultsAndCertificateIdentity(t *testing.T) {
	input := gitlabTestEnvironment()
	defaults := input.GitLab.AdmittedPipelineSources()
	if strings.Join(defaults, ",") != "push,web" {
		t.Fatal("ordinary invocation defaults changed")
	}
	defaults[0] = "api"
	if input.GitLab.AdmittedPipelineSources()[0] != "push" {
		t.Fatal("caller mutated default policy")
	}
	before, err := input.Digest()
	if err != nil {
		t.Fatal(err)
	}
	input.GitLab.CertificateAuthority = tektonEnvironmentFixture(t).Tekton.CertificateAuthority
	if err := input.Validate(); err != nil {
		t.Fatal(err)
	}
	after, err := input.Digest()
	if err != nil || before == after {
		t.Fatalf("CA must bind Environment identity: %v", err)
	}
}

func TestGitLabDiskRunnerTags(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		for _, test := range []struct {
			name  string
			tags  []string
			valid bool
		}{
			{"literal", []string{"disk", "native"}, true},
			{"empty", nil, false}, {"unsorted", []string{"z", "a"}, false}, {"duplicate", []string{"a", "a"}, false},
			{"too many", strings.Fields("a b c d e f g h i j k l m n o p q"), false},
			{"variable", []string{"$RUNNER"}, false}, {"backtick", []string{"`runner`"}, false}, {"backslash", []string{"a\\b"}, false},
			{"control", []string{"a\nb"}, false}, {"whitespace", []string{" disk"}, false}, {"oversize", []string{strings.Repeat("x", 129)}, false},
		} {
			t.Run(platform+"/"+test.name, func(t *testing.T) {
				env := gitlabTestEnvironment()
				r := env.GitLab.Runners["linux/amd64"]
				r.Disk = &GitLabDiskRunner{Tags: test.tags}
				env.GitLab.Runners = map[string]GitLabRunner{platform: r}
				env.UtilityPlatform = platform
				err := env.Validate()
				if test.valid {
					if err != nil {
						t.Fatal(err)
					}
				} else {
					var coded *e.Error
					if !errors.As(err, &coded) || coded.Code != e.CodeInvalidCatalog {
						t.Fatalf("err=%v", err)
					}
					if !strings.Contains(err.Error(), "gitlab.runners."+platform+".disk.tags") {
						t.Fatalf("missing disk tag path: %v", err)
					}
				}
			})
		}
	}
}

func TestGitLabRunnerTagErrorPaths(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		for _, tags := range [][]string{nil, {"z", "a"}} {
			env := gitlabTestEnvironment()
			runner := env.GitLab.Runners["linux/amd64"]
			runner.Tags = tags
			env.GitLab.Runners = map[string]GitLabRunner{platform: runner}
			env.UtilityPlatform = platform
			err := env.Validate()
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeInvalidCatalog || !strings.Contains(err.Error(), "gitlab.runners."+platform+".tags") {
				t.Fatalf("tags %v: %v", tags, err)
			}
		}
	}
}

func TestGitLabDiskRunnerClone(t *testing.T) {
	env := gitlabTestEnvironment()
	r := env.GitLab.Runners["linux/amd64"]
	r.Disk = &GitLabDiskRunner{Tags: []string{"disk"}}
	env.GitLab.Runners["linux/amd64"] = r
	clone := env.Clone()
	clone.GitLab.Runners["linux/amd64"].Disk.Tags[0] = "changed"
	if env.GitLab.Runners["linux/amd64"].Disk.Tags[0] != "disk" {
		t.Fatal("clone shares disk tags")
	}
}

func TestGitLabDiskRunnerUnknownField(t *testing.T) {
	raw := []byte(`{"gitlab":{"runners":{"linux/amd64":{"disk":{"tags":["disk"],"privileged":true}}}}}`)
	_, err := DecodeEnvironment(raw)
	var coded *e.Error
	if !errors.As(err, &coded) || coded.Code != e.CodeInvalidCatalog || !strings.Contains(err.Error(), "privileged") {
		t.Fatalf("unknown disk field admitted: %v", err)
	}
}

func TestGitLabDiskTagRouteSeparation(t *testing.T) {
	for _, pairing := range []string{"same platform ordinary", "other platform ordinary", "other platform disk"} {
		for _, tc := range []struct {
			name    string
			tags    []string
			invalid bool
		}{
			{"equal", []string{"a", "b"}, true},
			{"strict subset", []string{"a"}, true},
			{"strict superset", []string{"a", "b", "c"}, true},
			{"disjoint", []string{"c"}, false},
			{"overlapping neither contains", []string{"b", "c"}, false},
		} {
			t.Run(pairing+"/"+tc.name, func(t *testing.T) {
				env := gitlabTestEnvironment()
				amd := env.GitLab.Runners["linux/amd64"]
				amd.Tags = []string{"ordinary-amd64"}
				amd.Disk = &GitLabDiskRunner{Tags: tc.tags}
				arm := amd
				arm.Tags = []string{"ordinary-arm64"}
				arm.Disk = nil
				otherPath := "gitlab.runners.linux/amd64.tags"
				switch pairing {
				case "same platform ordinary":
					amd.Tags = []string{"a", "b"}
				case "other platform ordinary":
					arm.Tags = []string{"a", "b"}
					otherPath = "gitlab.runners.linux/arm64.tags"
				case "other platform disk":
					arm.Disk = &GitLabDiskRunner{Tags: []string{"a", "b"}}
					otherPath = "gitlab.runners.linux/arm64.disk.tags"
				}
				env.GitLab.Runners["linux/amd64"] = amd
				env.GitLab.Runners["linux/arm64"] = arm
				err := env.Validate()
				if !tc.invalid {
					if err != nil {
						t.Fatal(err)
					}
					return
				}
				var coded *e.Error
				if !errors.As(err, &coded) || coded.Code != e.CodeInvalidCatalog || !strings.Contains(err.Error(), "gitlab.runners.linux/amd64.disk.tags") || !strings.Contains(err.Error(), otherPath) {
					t.Fatalf("expected both conflicting tag paths and invalid-catalog: %v", err)
				}
			})
		}
	}
}

func TestGitLabDiskInspectionProfilesRefusedForDiskOutputs(t *testing.T) {
	for _, format := range []string{"disk-image", "binary"} {
		t.Run(format, func(t *testing.T) {
			env := gitlabTestEnvironment()
			env.DiskInspectionProfiles = map[string]DiskInspectionProfile{"linux/amd64": {}}
			err := env.ValidateDiskEvidenceOutputs(Definition{Outputs: []DefinitionOutput{{Name: "image", Format: format}}})
			if format != "disk-image" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeEngineCapability || !strings.Contains(err.Error(), "diskInspectionProfiles") {
				t.Fatalf("expected inspection-profile capability refusal: %v", err)
			}
		})
	}
}
