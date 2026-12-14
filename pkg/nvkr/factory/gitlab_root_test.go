// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const gitlabTestBridgeRoot = "bridge:\n  trigger:\n    include: .gitlab/nvkr-run/pipeline.yml\n    strategy: depend\n"
const gitlabTestSingleRoot = "include:\n  - local: .gitlab/nvkr-run/pipeline.yml\n"

func TestGitLabBridgeRoot(t *testing.T) {
	tests := []struct {
		name, raw, rule string
	}{
		{"scalar include omitted stage", gitlabTestBridgeRoot, ""},
		{"spec job can be the bridge", strings.Replace(gitlabTestBridgeRoot, "bridge:", "spec:", 1), ""},
		{"spec job cannot hide second bridge", gitlabTestBridgeRoot + strings.Replace(gitlabTestBridgeRoot, "bridge:", "spec:", 1) + "  variables: {X: y}\n", "exactly one bridge"},
		{"spec job cannot extend bridge", gitlabTestBridgeRoot + "spec: {extends: bridge, variables: {X: y}}\n", "extends"},
		{"symbol root variables", gitlabTestBridgeRoot + ":variables: {GIT_STRATEGY: fetch}\n", "symbol"},
		{"symbol root include", gitlabTestBridgeRoot + ":include: [{local: ci/more.yml}]\n", "symbol"},
		{"symbol job trigger", gitlabTestBridgeRoot + "second:\n  :trigger: {include: .gitlab/nvkr-run/pipeline.yml, strategy: depend}\n  variables: {X: y}\n", "symbol"},
		{"symbol job extends", gitlabTestBridgeRoot + "evil:\n  :extends: bridge\n  variables: {X: y}\n", "symbol"},
		{"symbol extends name", gitlabTestBridgeRoot + "other:\n  extends: :bridge\n  variables: {X: y}\n", "symbol"},
		{"symbol extends list", gitlabTestBridgeRoot + "other:\n  extends:\n    - .safe\n    - :bridge\n", "symbol"},
		{"symbol extends alias", gitlabTestBridgeRoot + "name: &name :bridge\nother: {extends: *name}\n", "symbol"},
		{"symbol reference name", gitlabTestBridgeRoot + "job:\n  script: !reference\n    - :bridge\n    - trigger\n", "symbol"},
		{"symbol reference field", gitlabTestBridgeRoot + "job:\n  script: !reference\n    - .safe\n    - :trigger\n", "symbol"},
		{"double quoted symbol syntax", gitlabTestBridgeRoot + ":\"variables\": {X: y}\n", "symbol"},
		{"single quoted symbol syntax", gitlabTestBridgeRoot + ":'variables': {X: y}\n", "symbol"},
		{"non-specific tagged quoted symbols in every position", gitlabTestBridgeRoot + `! ':variables': {GIT_STRATEGY: fetch}
! ':include': [{local: ci/more.yml}]
second:
  ! ":trigger": {include: .gitlab/nvkr-run/pipeline.yml, strategy: depend}
  variables: {X: y}
other:
  extends: ! ':bridge'
  variables: {X: y}
`, "symbol"},
		{"quoted colon strings", gitlabTestBridgeRoot + "':variables': {script: echo}\njob: {extends: ':bridge', script: !reference [':safe', script]}\n", ""},
		{"explicit colon strings", gitlabTestBridgeRoot + "!!str :variables: {script: echo}\njob:\n  extends: !!str :bridge\n  script: !reference\n    - !!str :safe\n    - script\n", ""},
		{"quoted merge bridge name", strings.Replace(gitlabTestBridgeRoot, "bridge:", "'<<':", 1), "merge"},
		{"quoted root merge", gitlabTestBridgeRoot + "'<<': {variables: {A: b}}\n", "merge"},
		{"merge bridge key", strings.Replace(gitlabTestBridgeRoot, "bridge:", "<<:", 1), "merge keys"},
		{"unused anchor", gitlabTestBridgeRoot + ".unused: &unused {script: echo}\n", ""},
		{"unrelated extends aliases", gitlabTestBridgeRoot + "names: &names [.safe]\nname: &name .safe\njob: {extends: *names}\nother: {extends: [*name]}\n", ""},
		{"local include", strings.Replace(gitlabTestBridgeRoot, "include: .gitlab/nvkr-run/pipeline.yml", "include: [{local: .gitlab/nvkr-run/pipeline.yml}]", 1), ""},
		{"declared test omitted stage", "stages: [build, test]\n" + gitlabTestBridgeRoot, ""},
		{"literal stages list", "stages: [.stage-list, test]\n" + gitlabTestBridgeRoot, ""},
		{"reference stages list", "stages: !reference [.stage-list, test]\n" + gitlabTestBridgeRoot, "stages must be a sequence"},
		{"reference stage element", "stages: [test, !reference [.stage-list, stages]]\n" + gitlabTestBridgeRoot, "stages must be a sequence"},
		{"reference scalar stage element", "stages: [!reference test]\n" + gitlabTestBridgeRoot, "stages must be a sequence"},
		{"custom tagged stages list", "stages: !custom [test]\n" + gitlabTestBridgeRoot, "stages must be a sequence"},
		{"custom tagged stage element", "stages: [!custom test]\n" + gitlabTestBridgeRoot, "stages must be a sequence"},
		{"declared explicit member", "stages: [custom]\n" + gitlabTestBridgeRoot + "  stage: custom\n", ""},
		{"if and when rules", gitlabTestBridgeRoot + "  rules:\n    - if: '$CI_COMMIT_BRANCH'\n      when: on_success\n    - when: never\n", ""},
		{"unrelated operator jobs", gitlabTestBridgeRoot + `.base: &base
  script: ['echo hi']
  variables: {BOOL: true}
.other: &other
  image: alpine
job:
  <<: [*base, *other]
  extends: .base
copy: *base
`, ""},
		{"unrelated references", gitlabTestBridgeRoot + "job:\n  script: !reference [.other, script]\n", ""},
		{"nested operator aliases and merges", gitlabTestBridgeRoot + `job:
  variables:
    A: &a {script: echo}
    B: &b {<<: *a, extends: .unrelated}
  <<: *b
`, ""},
		{"explicit extends cannot hide a merged bridge parent", gitlabTestBridgeRoot + `job:
  variables:
    A: &a {extends: bridge}
  <<: *a
  extends: .safe
`, "extends"},
		{"merge order cannot hide a bridge parent", gitlabTestBridgeRoot + `job:
  variables:
    A: &a {extends: .safe}
    B: &b {extends: bridge}
  <<: [*a, *b]
`, "extends"},
		{"quoted merge is a merge key for GitLab's YAML parser", gitlabTestBridgeRoot + "job:\n  '<<': {extends: bridge}\n", "extends"},
		{"zero bridges", "job: {script: echo}\n", "exactly one bridge"},
		{"two bridges", gitlabTestBridgeRoot + strings.Replace(gitlabTestBridgeRoot, "bridge:", "second:", 1), "exactly one bridge"},
		{"whole job reference hides second bridge", gitlabTestBridgeRoot + ".store:\n  payload:\n    trigger: {include: other.yml, strategy: depend}\n    variables: {EXTRA: value}\nsecond: !reference [.store, payload]\n", "whole-job !reference"},
		{"whole job alias to reference", gitlabTestBridgeRoot + ".store:\n  payload: &ref !reference [.other, payload]\nsecond: *ref\n", "whole-job !reference"},
		{"hidden trigger", strings.Replace(gitlabTestBridgeRoot, "bridge:", ".bridge:", 1), "hidden"},
		{"other trigger", gitlabTestBridgeRoot + "job: {trigger: other-project}\n", "exactly one bridge"},
		{"merged trigger", "job:\n  variables:\n    T: &tpl {trigger: {include: .gitlab/nvkr-run/pipeline.yml, strategy: depend}}\n  <<: *tpl\n", "bridge subtree"},
		{"sequence merged trigger", "job:\n  variables:\n    T: &tpl {trigger: {include: .gitlab/nvkr-run/pipeline.yml, strategy: depend}}\n  <<: [*tpl]\n", "bridge subtree"},
		{"nested hidden merged trigger", ".hidden:\n  variables:\n    T: &tpl {trigger: x}\n  <<: *tpl\n", "hidden"},
		{"alias job trigger", "job:\n  variables:\n    T: &tpl {trigger: x}\nother: *tpl\n", "aliases"},
		{"mirror strategy", strings.Replace(gitlabTestBridgeRoot, "depend", "mirror", 1), "strategy"},
		{"missing strategy", strings.Replace(gitlabTestBridgeRoot, "    strategy: depend\n", "", 1), "strategy"},
		{"boolean strategy", strings.Replace(gitlabTestBridgeRoot, "depend", "true", 1), "strategy"},
		{"wrong path", strings.Replace(gitlabTestBridgeRoot, GitLabWorkflowPath, "other.yml", 1), "include"},
		{"missing include", "bridge: {trigger: {strategy: depend}}\n", "include"},
		{"two includes", "bridge: {trigger: {include: [{local: .gitlab/nvkr-run/pipeline.yml}, {local: other.yml}], strategy: depend}}\n", "include"},
		{"extra local key", "bridge: {trigger: {include: [{local: .gitlab/nvkr-run/pipeline.yml, project: other}], strategy: depend}}\n", "project"},
		{"bare mapping include", "bridge: {trigger: {include: {local: .gitlab/nvkr-run/pipeline.yml}, strategy: depend}}\n", "include"},
		{"non mapping trigger", "bridge: {trigger: null}\n", "mappings"},
		{"non mapping rule", gitlabTestBridgeRoot + "  rules: [never]\n", "mappings"},
		{"empty rule", gitlabTestBridgeRoot + "  rules: [{}]\n", "non-empty"},
		{"non sequence rules", gitlabTestBridgeRoot + "  rules: {when: never}\n", "sequence"},
		{"boolean rule value", gitlabTestBridgeRoot + "  rules: [{if: true}]\n", "string scalars"},
		{"omitted declared stage without test", "stages: [build]\n" + gitlabTestBridgeRoot, "stage"},
		{"explicit undeclared stage", "stages: [test]\n" + gitlabTestBridgeRoot + "  stage: build\n", "stage"},
		{"explicit nondefault stage", gitlabTestBridgeRoot + "  stage: custom\n", "stage"},
		{"pre not declared", "stages: [test]\n" + gitlabTestBridgeRoot + "  stage: .pre\n", "stage"},
		{"non sequence stages", "stages: test\n" + gitlabTestBridgeRoot, "stages"},
		{"empty stage member", "stages: [test, '']\n" + gitlabTestBridgeRoot, "stages"},
		{"boolean stage member", "stages: [test, true]\n" + gitlabTestBridgeRoot, "stages"},
		{"null stage", gitlabTestBridgeRoot + "  stage: null\n", "stage"},
		{"extends bridge", gitlabTestBridgeRoot + "job: {extends: bridge}\n", "extends"},
		{"extends bridge list", gitlabTestBridgeRoot + "job: {extends: [.safe, bridge]}\n", "extends"},
		{"extends bridge alias", gitlabTestBridgeRoot + "name: &name bridge\njob: {extends: *name}\n", "extends"},
		{"extends bridge list alias", gitlabTestBridgeRoot + "names: &names [.safe, bridge]\njob: {extends: *names}\n", "extends"},
		{"extends via merge", gitlabTestBridgeRoot + "job:\n  variables:\n    X: &x {extends: bridge}\n  <<: *x\n", "extends"},
		{"extends via merge sequence", gitlabTestBridgeRoot + "job:\n  variables:\n    X: &x {extends: bridge}\n  <<: [*x]\n", "extends"},
		{"extends mapping", gitlabTestBridgeRoot + "job: {extends: {name: other}}\n", "extends"},
		{"extends number", gitlabTestBridgeRoot + "job: {extends: 42}\n", "extends"},
		{"extends nested list", gitlabTestBridgeRoot + "job: {extends: [[.safe]]}\n", "extends"},
		{"reference bridge", gitlabTestBridgeRoot + "job: {script: !reference [bridge, trigger]}\n", "!reference"},
		{"reference empty", gitlabTestBridgeRoot + "job: {script: !reference []}\n", "!reference"},
		{"reference boolean", gitlabTestBridgeRoot + "job: {script: !reference [true, script]}\n", "!reference"},
		{"reference custom tagged second element", gitlabTestBridgeRoot + "job: {script: !reference [.safe, !foo ':trigger']}\n", "!reference"},
		{"reference custom tagged third element", gitlabTestBridgeRoot + "job: {script: !reference [.safe, script, !foo value]}\n", "!reference"},
		{"reference boolean later element", gitlabTestBridgeRoot + "job: {script: !reference [.safe, script, true]}\n", "!reference"},
		{"reference plain yes", gitlabTestBridgeRoot + "job: {script: !reference [.safe, yes]}\n", "!reference"},
		{"reference plain on", gitlabTestBridgeRoot + "job: {script: !reference [on, script]}\n", "!reference"},
		{"reference plain NO", gitlabTestBridgeRoot + "job: {script: !reference [.safe, script, NO]}\n", "!reference"},
		{"reference quoted yes", gitlabTestBridgeRoot + "job: {script: !reference [.safe, 'yes']}\n", ""},
		{"reference explicit string yes", gitlabTestBridgeRoot + "job: {script: !reference [.safe, !!str yes]}\n", ""},
		{"reference explicit string later element", gitlabTestBridgeRoot + "job: {script: !reference [.safe, !!str ':trigger']}\n", ""},
		{"reference scalar", gitlabTestBridgeRoot + "job: {script: !reference other}\n", "!reference"},
		{"reference extends", gitlabTestBridgeRoot + "job: {extends: !reference [.other, extends]}\n", "extends"},
		{"reference within extends", gitlabTestBridgeRoot + "job: {extends: [!reference [.other, extends]]}\n", "extends"},
		{"bridge anchor", strings.Replace(gitlabTestBridgeRoot, "bridge:", "bridge: &b", 1), "anchors"},
		{"bridge key anchor", strings.Replace(gitlabTestBridgeRoot, "bridge:", "&b bridge:", 1), "anchors"},
		{"bridge subtree anchor", strings.Replace(gitlabTestBridgeRoot, "trigger:", "trigger: &t", 1), "anchors"},
		{"alias to bridge", strings.Replace(gitlabTestBridgeRoot, "bridge:", "bridge: &b", 1) + "job: {script: *b}\n", "anchors"},
		{"bridge alias value", "path: &p .gitlab/nvkr-run/pipeline.yml\n" + strings.Replace(gitlabTestBridgeRoot, GitLabWorkflowPath, "*p", 1), "aliases"},
		{"bridge reference", strings.Replace(gitlabTestBridgeRoot, "trigger:", "trigger: !reference", 1), "!reference"},
		{"root merge injects second bridge", gitlabTestBridgeRoot + "jobs: &jobs\n  other: {trigger: {include: other.yml}}\n<<: *jobs\n", "merge keys"},
		{"explicit tagged merge is a merge key", gitlabTestBridgeRoot + "job:\n  !!merge '<<': {extends: bridge}\n", "extends"},
		{"explicit tagged string is not a merge key", gitlabTestBridgeRoot + "!!str '<<': {script: echo}\n", ""},
		{"duplicate root", gitlabTestBridgeRoot + "job: {}\njob: {}\n", "duplicate"},
		{"duplicate bridge", gitlabTestBridgeRoot + "  stage: test\n  stage: test\n", "duplicate"},
		{"duplicate trigger", gitlabTestBridgeRoot + "    strategy: depend\n", "duplicate"},
		{"duplicate operator job", gitlabTestBridgeRoot + "job: {script: echo, script: echo}\n", "duplicate"},
		{"multiple documents", gitlabTestBridgeRoot + "---\n{}\n", "exactly one"},
		{"trailing empty document", gitlabTestBridgeRoot + "---\n", "exactly one"},
		{"root sequence", "[]", "mapping"},
		{"empty document", "", "mapping"},
		{"malformed yaml", "bridge: [", "mapping"},
		{"alias key", "name: &name job\n? *name\n: {}\n" + gitlabTestBridgeRoot, "mapping keys"},
		{"boolean key", "true: {}\n" + gitlabTestBridgeRoot, "mapping keys"},
		{"sequence key", "? [a, b]\n: {}\n" + gitlabTestBridgeRoot, "mapping keys"},
		{"alias cycle", gitlabTestBridgeRoot + "job: &a {value: *a}\n", "cycle"},
		{"merge cycle", gitlabTestBridgeRoot + "job: &a {<<: *a}\n", "cycle"},
		{"bad merge source", gitlabTestBridgeRoot + "job: {<<: true}\n", "merge sources"},
		{"node budget", gitlabTestBridgeRoot + "unused: [" + strings.Repeat("x,", gitlabRootMaxNodes) + "]\n", "budget"},
		{"depth budget", gitlabTestBridgeRoot + "unused: " + strings.Repeat("[", gitlabRootMaxDepth+1) + "x" + strings.Repeat("]", gitlabRootMaxDepth+1), "depth"},
	}
	for _, value := range []string{"no", "off", "oN", "fAlSe", "NuLl"} {
		tests = append(tests, struct{ name, raw, rule string }{
			"reference plain YAML 1.1 scalar " + value, gitlabTestBridgeRoot + "job: {script: !reference [.safe, " + value + "]}\n", "!reference",
		})
	}
	for _, stage := range []string{".pre", "build", "test", "deploy", ".post"} {
		tests = append(tests, struct{ name, raw, rule string }{"default stage " + stage, gitlabTestBridgeRoot + "  stage: " + stage + "\n", ""})
	}
	for _, quote := range []string{"'", `"`} {
		for _, tag := range []string{"! ", "", "!!str "} {
			rule := ""
			if tag == "! " {
				rule = "symbol"
			}
			for _, form := range []struct{ name, before, value, after string }{
				{"root key", "", ":variables", ": {script: echo}\n"},
				{"root include key", "", ":include", ": [{local: ci/more.yml}]\n"},
				{"nested key", "second:\n  ", ":trigger", ": {include: .gitlab/nvkr-run/pipeline.yml, strategy: depend}\n  variables: {X: y}\n"},
				{"extends", "other:\n  extends: ", ":bridge", "\n  variables: {X: y}\n"},
				{"extends list", "other: {extends: [.safe, ", ":bridge", "]}\n"},
				{"reference name", "job: {script: !reference [", ":bridge", ", trigger]}\n"},
				{"reference field", "job: {script: !reference [.safe, ", ":trigger", "]}\n"},
			} {
				tests = append(tests, struct{ name, raw, rule string }{
					form.name + " " + tag + quote,
					gitlabTestBridgeRoot + form.before + tag + quote + form.value + quote + form.after, rule,
				})
			}
			for _, key := range []string{"yes", "no", "oN", "OfF", "true", "fAlSe", "NuLl", "~"} {
				booleanRule := ""
				if tag == "! " {
					booleanRule = "boolean"
				}
				tests = append(tests,
					struct{ name, raw, rule string }{"boolean key " + tag + quote + key, gitlabTestBridgeRoot + tag + quote + key + quote + ": {script: echo}\n", booleanRule},
					struct{ name, raw, rule string }{"nested boolean key " + tag + quote + key, gitlabTestBridgeRoot + "job: {variables: {" + tag + quote + key + quote + ": value}}\n", booleanRule},
				)
			}
		}
	}
	for _, test := range []struct{ name, scalar, rule string }{
		{"anchor before tag", "&name ! ':bridge'", "symbol"},
		{"tag before anchor", "! &name ':bridge'", "symbol"},
		{"anchor then comment then tag", "&name # properties\n    ! ':bridge'", "symbol"},
		{"anchor then comment then quoted string", "&name # ! is only a comment\n    ':bridge'", ""},
		{"anchor then quoted string", "&name ':bridge'", ""},
		{"anchor then explicit string tag", "&name !!str ':bridge'", ""},
		{"explicit string tag then anchor", "!!str &name ':bridge'", ""},
		{"verbatim non-specific tag", "!<!> ':bridge'", "symbol"},
		{"escaped colon with non-specific tag", `! "\x3abridge"`, "symbol"},
		{"escaped quoted colon", `"\x3abridge"`, ""},
		{"literal string", "|-\n    :bridge", ""},
		{"non-specific tagged literal", "! |-\n    :bridge", "symbol"},
		{"folded string", ">-\n    :bridge", ""},
		{"non-specific tagged folded", "! >-\n    :bridge", "symbol"},
	} {
		tests = append(tests, struct{ name, raw, rule string }{
			test.name, gitlabTestBridgeRoot + "job:\n  extends: " + test.scalar + "\n", test.rule,
		})
	}
	for _, newline := range []string{"\n", "\r\n", "\r", "\u0085", "\u2028", "\u2029"} {
		for _, tag := range []string{"! ", ""} {
			rule := ""
			if tag != "" {
				rule = "symbol"
			}
			// A BOM, Unicode before the key, comments and line breaks must not
			// shift source positions into the quoted content after a lost tag.
			raw := "\ufeff" + gitlabTestBridgeRoot + "job: {é: x, " + tag + "':trigger': y}\n"
			tests = append(tests, struct{ name, raw, rule string }{
				"source positions " + tag + newline, strings.ReplaceAll(raw, "\n", newline), rule,
			})
		}
	}
	for _, key := range []string{"include", "workflow", "variables", "default"} {
		tests = append(tests, struct{ name, raw, rule string }{"root key " + key, gitlabTestBridgeRoot + key + ": {}\n", key})
	}
	for _, key := range []string{"image", "services", "cache", "before_script", "after_script"} {
		tests = append(tests, struct{ name, raw, rule string }{
			"global cannot be bridge " + key, strings.Replace(gitlabTestBridgeRoot, "bridge:", key+":", 1), "exactly one bridge",
		})
	}
	for _, key := range []string{"yes", "Yes", "YES", "no", "No", "NO", "on", "On", "ON", "off", "Off", "OFF"} {
		tests = append(tests,
			struct{ name, raw, rule string }{"YAML 1.1 boolean key " + key, gitlabTestBridgeRoot + key + ": {script: echo}\n", "boolean"},
			struct{ name, raw, rule string }{"nested YAML 1.1 boolean key " + key, gitlabTestBridgeRoot + "job: {variables: {" + key + ": value}}\n", "boolean"},
			struct{ name, raw, rule string }{"quoted boolean key " + key, gitlabTestBridgeRoot + "'" + key + "': {script: echo}\n", ""},
			struct{ name, raw, rule string }{"explicit string boolean key " + key, gitlabTestBridgeRoot + "!!str " + key + ": {script: echo}\n", ""},
		)
	}
	// Mixed-case boolean/null keys that go-yaml reads as !!str but Psych would coerce.
	// Standard-case true/false/null/~ are already rejected earlier as !!bool/!!null.
	for _, key := range []string{"tRuE", "TrUe", "fAlSe", "FaLsE", "nUlL", "NuLl", "oN", "OfF"} {
		tests = append(tests,
			struct{ name, raw, rule string }{"YAML boolean/null key " + key, gitlabTestBridgeRoot + key + ": {script: echo}\n", "boolean"},
			struct{ name, raw, rule string }{"nested YAML boolean/null key " + key, gitlabTestBridgeRoot + "job: {variables: {" + key + ": value}}\n", "boolean"},
			struct{ name, raw, rule string }{"quoted boolean/null key " + key, gitlabTestBridgeRoot + "'" + key + "': {script: echo}\n", ""},
			struct{ name, raw, rule string }{"explicit string boolean/null key " + key, gitlabTestBridgeRoot + "!!str " + key + ": {script: echo}\n", ""},
		)
	}
	tests = append(tests, struct{ name, raw, rule string }{"image global with bridge", "image: {name: x}\n" + gitlabTestBridgeRoot, ""})
	for _, key := range []string{"variables", "inherit", "extends", "script", "needs"} {
		tests = append(tests, struct{ name, raw, rule string }{"bridge key " + key, gitlabTestBridgeRoot + "  " + key + ": []\n", key})
	}
	for _, key := range []string{"forward", "project"} {
		tests = append(tests, struct{ name, raw, rule string }{"trigger key " + key, gitlabTestBridgeRoot + "    " + key + ": {}\n", key})
	}
	for _, key := range []string{"variables", "changes", "exists", "needs"} {
		tests = append(tests, struct{ name, raw, rule string }{"rule key " + key, gitlabTestBridgeRoot + "  rules: [{" + key + ": []}]\n", key})
	}
	tests = append(tests, struct{ name, raw, rule string }{"alias expansion budget", gitlabTestBridgeRoot + "unused:\n" + gitlabAliasExpansionFixture(), "budget"})
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := admitGitLabBridgeRoot([]byte(test.raw))
			if test.rule == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), test.rule) {
				t.Fatalf("error %v does not name rule %q", err, test.rule)
			}
		})
	}
}

func TestAdmitGitLabRoot(t *testing.T) {
	for _, test := range []struct {
		name, layout, path, raw                                     string
		missing, directory, canceled, noPolicy, nilPlan, nilContext bool
		code                                                        e.Code
	}{
		{name: "default single include", raw: gitlabTestSingleRoot},
		{name: "bridge", layout: authored.GitLabRootLayoutBridge, raw: gitlabTestBridgeRoot},
		{name: "custom path", layout: authored.GitLabRootLayoutBridge, path: "ci/operator.yml", raw: gitlabTestBridgeRoot},
		{name: "missing", missing: true, code: e.CodeEngineCapability},
		{name: "unreadable directory", directory: true, code: e.CodeEngineCapability},
		{name: "bridge layout mismatch", layout: authored.GitLabRootLayoutBridge, raw: gitlabTestSingleRoot, code: e.CodeEngineCapability},
		{name: "single include layout mismatch", raw: gitlabTestBridgeRoot, code: e.CodeEngineCapability},
		{name: "unknown layout", layout: "unknown", raw: gitlabTestBridgeRoot, code: e.CodeEngineCapability},
		{name: "missing policy", noPolicy: true, code: e.CodeEngineCapability},
		{name: "nil plan", nilPlan: true, code: e.CodeEngineCapability},
		{name: "context first", nilPlan: true, canceled: true, code: e.CodeTimeout},
		{name: "nil context", nilContext: true, code: e.CodeUsage},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := t.TempDir()
			policy := &authored.GitLab{RootLayout: test.layout, CIConfigPath: test.path}
			plan := &Plan{Environment: authored.Environment{GitLab: policy}}
			path := filepath.Join(root, policy.EffectiveCIConfigPath())
			if test.directory {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			} else if !test.missing {
				if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(test.raw), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if test.path != "" {
				// A valid default root must not mask reading the wrong selected file.
				if err := os.WriteFile(filepath.Join(root, ".gitlab-ci.yml"), []byte("invalid: ["), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if test.noPolicy {
				plan.Environment.GitLab = nil
			}
			if test.nilPlan {
				plan = nil
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if test.canceled {
				cancel()
			}
			admissionContext := ctx
			if test.nilContext {
				admissionContext = nil
			}
			err := AdmitGitLabRoot(admissionContext, plan, root)
			if test.code == "" {
				if err != nil {
					t.Fatal(err)
				}
				after, err := os.ReadFile(path)
				if err != nil || string(after) != test.raw {
					t.Fatalf("root changed: %q, %v", after, err)
				}
			} else {
				assertFactoryErrorCode(t, err, test.code)
				if test.missing && !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("missing file cause not preserved: %v", err)
				}
				if test.canceled && !errors.Is(err, context.Canceled) {
					t.Fatalf("context cause not preserved: %v", err)
				}
			}
		})
	}
}

func TestGitLabGenerationCapabilityBeforeRootIO(t *testing.T) {
	for _, check := range []bool{false, true} {
		t.Run(map[bool]string{false: "write", true: "check"}[check], func(t *testing.T) {
			root, plan := gitlabFixture(t, 1)
			environment := plan.Environment.Clone()
			environment.Runtime.Setup = []string{"unsupported setup"}
			writeSnapshotFixtureDocument(t, root, snapshotEnvironment, environment)
			plan, _, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, plan.GeneratorVersion)
			if err != nil {
				t.Fatal(err)
			}
			// No root exists here: capability admission must precede opening it.
			absent := filepath.Join(t.TempDir(), "absent")
			_, err = Generate(t.Context(), plan, EngineGitLab, absent, check)
			assertFactoryErrorCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), "setup hooks") || errors.Is(err, os.ErrNotExist) {
				t.Fatalf("root IO masked capability refusal: %v", err)
			}
			if _, err := os.Stat(absent); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("capability refusal created output: %v", err)
			}
		})
	}
}

func TestAdmitGitLabRootPath(t *testing.T) {
	for _, test := range []struct {
		name, path, symlink string
		code                e.Code
	}{
		{name: "traversal", path: "../operator.yml", code: e.CodeInvalidCatalog},
		{name: "absolute", path: "/operator.yml", code: e.CodeInvalidCatalog},
		{name: "symlink file", path: "ci/operator.yml", symlink: "file", code: e.CodeEngineCapability},
		{name: "symlink directory", path: "ci/operator.yml", symlink: "directory", code: e.CodeEngineCapability},
		{name: "valid nested path", path: "ci/operator.yml"},
	} {
		t.Run(test.name, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "root")
			outside := filepath.Join(base, "operator.yml")
			if err := os.WriteFile(outside, []byte(gitlabTestSingleRoot), 0600); err != nil {
				t.Fatal(err)
			}
			selected := test.path
			if filepath.IsAbs(selected) {
				selected = outside
			}
			// Invalid paths must be rejected before even opening the absent root.
			if test.code != e.CodeInvalidCatalog {
				if err := os.MkdirAll(root, 0700); err != nil {
					t.Fatal(err)
				}
				if test.symlink == "directory" {
					if err := os.Symlink(base, filepath.Join(root, "ci")); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := os.Mkdir(filepath.Join(root, "ci"), 0700); err != nil {
						t.Fatal(err)
					}
					path := filepath.Join(root, selected)
					if test.symlink == "file" {
						if err := os.Symlink(outside, path); err != nil {
							t.Fatal(err)
						}
					} else if err := os.WriteFile(path, []byte(gitlabTestSingleRoot), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			plan := &Plan{Environment: authored.Environment{GitLab: &authored.GitLab{CIConfigPath: selected}}}
			err := AdmitGitLabRoot(t.Context(), plan, root)
			if test.code == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else {
				assertFactoryErrorCode(t, err, test.code)
				var coded *e.Error
				for cause := err; cause != nil; cause = errors.Unwrap(cause) {
					if current, ok := cause.(*e.Error); ok {
						if coded != nil {
							t.Fatalf("root refusal carries multiple codes: %v", err)
						}
						coded = current
					}
				}
			}
		})
	}
}

func TestGitLabRootGenerationPreservesOperatorFile(t *testing.T) {
	for _, test := range []struct {
		name, layout, raw string
		code              e.Code
	}{
		{"single include", authored.GitLabRootLayoutSingleInclude, gitlabTestSingleRoot, ""},
		{"bridge", authored.GitLabRootLayoutBridge, gitlabTestBridgeRoot, ""},
		{"bridge plan single include root", authored.GitLabRootLayoutBridge, gitlabTestSingleRoot, e.CodeEngineCapability},
		{"single include plan bridge root", authored.GitLabRootLayoutSingleInclude, gitlabTestBridgeRoot, e.CodeEngineCapability},
	} {
		t.Run(test.name, func(t *testing.T) {
			root, plan := gitlabFixture(t, 1)
			environment := plan.Environment.Clone()
			environment.GitLab.RootLayout = test.layout
			environment.GitLab.CIConfigPath = "operator.yml"
			writeSnapshotFixtureDocument(t, root, snapshotEnvironment, environment)
			plan, _, err := CaptureCompileFiles(t.Context(), root, snapshotDefinition, snapshotEnvironment, plan.GeneratorVersion)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "operator.yml")
			if err := os.WriteFile(path, []byte(test.raw), 0600); err != nil {
				t.Fatal(err)
			}
			for _, check := range []bool{false, true} {
				_, err := Generate(t.Context(), plan, " GitLab ", root, check)
				if test.code != "" {
					assertFactoryErrorCode(t, err, test.code)
					if _, err := os.Stat(filepath.Join(root, ".gitlab")); !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("check=%t wrote files after root refusal: %v", check, err)
					}
				} else if err != nil {
					t.Fatalf("check=%t: %v", check, err)
				}
				raw, err := os.ReadFile(path)
				if err != nil || string(raw) != test.raw {
					t.Fatalf("check=%t changed operator root: %q, %v", check, raw, err)
				}
				if _, err := os.Stat(filepath.Join(root, ".gitlab-ci.yml")); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("created default operator root: %v", err)
				}
			}
		})
	}
}

// A small syntax tree whose repeated aliases exceed the expansion budget.
func gitlabAliasExpansionFixture() string {
	var raw strings.Builder
	raw.WriteString("  a: &a [x, x]\n")
	for key := byte('b'); key <= 'o'; key++ {
		raw.WriteString("  " + string(key) + ": &" + string(key) + " [*" + string(key-1) + ", *" + string(key-1) + "]\n")
	}
	return raw.String()
}

func TestGitLabBridgeLongReferenceAliases(t *testing.T) {
	raw := []byte(gitlabTestBridgeRoot + "job:\n  script:\n    - &ref !reference [.safe, " + strings.Repeat("MixedCase", 1<<15) + "]\n" + strings.Repeat("    - *ref\n", 256))
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	err := admitGitLabBridgeRoot(raw)
	runtime.ReadMemStats(&after)
	if err != nil {
		t.Fatal(err)
	}
	// Includes YAML decoding, source tracking and alias admission. Repeated
	// folding alone would allocate over 64 MiB for this bounded input.
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 32<<20 {
		t.Fatalf("alias admission allocated %d bytes for %d input bytes", allocated, len(raw))
	}
}
