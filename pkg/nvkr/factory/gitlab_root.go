// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/runir"
	"go.yaml.in/yaml/v3"
)

// AdmitGitLabRoot checks the selected operator-owned CI root without modifying it.
func AdmitGitLabRoot(ctx context.Context, plan *Plan, root string) error {
	if err := runir.CheckContext(ctx); err != nil {
		return err
	}
	if plan == nil || plan.Environment.GitLab == nil {
		return e.New(e.CodeEngineCapability, "GitLab root admission requires GitLab policy")
	}
	policy := plan.Environment.GitLab
	if err := definition.ValidateGitLabCIConfigPath(policy.EffectiveCIConfigPath()); err != nil {
		return err
	}
	raw, err := readGitLabRoot(ctx, root, policy.EffectiveCIConfigPath())
	if err != nil {
		var coded *e.Error
		if !errors.As(err, &coded) {
			err = e.Wrap(e.CodeEngineCapability, err, "reading selected operator GitLab root")
		}
		return classifyContext(ctx, err)
	}
	switch policy.EffectiveRootLayout() {
	case definition.GitLabRootLayoutSingleInclude:
		return gitlabRootProfile(raw)
	case definition.GitLabRootLayoutBridge:
		return admitGitLabBridgeRoot(raw)
	default:
		return e.New(e.CodeEngineCapability, "GitLab root layout must be single-include or bridge")
	}
}

func readGitLabRoot(ctx context.Context, root, path string) ([]byte, error) {
	parent, _, err := securepath.OpenDirectory(root)
	if err != nil {
		return nil, err
	}
	defer parent.Close()
	parts := strings.Split(path, "/")
	relative := ""
	for i, part := range parts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		relative = filepath.Join(relative, part)
		info, err := os.Lstat(filepath.Join(root, relative))
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return nil, e.New(e.CodeEngineCapability, "operator GitLab root path must not contain symlinks")
		}
		// Descriptor-relative no-follow opens keep the final read beneath the
		// held root even if a path component changes after Lstat.
		child, _, err := securepath.OpenChild(parent, part, i < len(parts)-1)
		if err != nil {
			return nil, err
		}
		defer child.Close()
		parent = child
	}
	held, err := heldfile.FromReaderContext(ctx, parent, heldfile.Options{Label: "operator GitLab root", MaxBytes: maxSigningRecordBytes})
	if err != nil {
		return nil, err
	}
	defer func() { _ = held.Close() }()
	return held.ReadAllContext(ctx, maxSigningRecordBytes)
}

const (
	gitlabRootMaxNodes = 16384
	gitlabRootMaxDepth = 64
)

func gitlabRootError(rule string) error {
	return e.New(e.CodeEngineCapability, "GitLab bridge root: %s", rule)
}

func gitlabRootString(node *yaml.Node) bool {
	return node != nil && node.Kind == yaml.ScalarNode && node.Tag == "!!str"
}

// go-yaml discards the non-specific ! tag, including its TaggedStyle bit.
// Keep the source to distinguish ! ':name' from ':name': Psych tokenizes the
// former as if it were plain, while the latter remains a literal string.
type gitlabRootSource [][]rune

func newGitLabRootSource(raw []byte) gitlabRootSource {
	if !utf8.Valid(raw) {
		// Source positions cannot establish literal quoting for other encodings.
		return nil
	}
	// Match go-yaml's character-based columns and YAML line breaks (CRLF is one).
	text := strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n").Replace(string(raw))
	var source gitlabRootSource
	for _, line := range strings.Split(text, "\n") {
		source = append(source, []rune(line))
	}
	return source
}

// plain exempts an implicitly tagged scalar only when its source starts with
// the delimiter for its parsed style. The position includes node properties;
// skip only the exact parser-reported anchor and its whitespace/comments, never
// a tag. Unknown source spelling fails closed as plain. Explicit tags retain
// go-yaml's TaggedStyle and are handled by the existing tag checks.
func (source gitlabRootSource) plain(node *yaml.Node) bool {
	if node.Style&yaml.TaggedStyle != 0 {
		return false
	}
	if node.Style == 0 {
		return true
	}
	line, column := node.Line-1, node.Column-1
	if line < 0 || line >= len(source) || column < 0 || column >= len(source[line]) {
		return true
	}
	tail := source[line][column:]
	if node.Anchor != "" && tail[0] == '&' {
		anchor := []rune("&" + node.Anchor)
		if len(tail) < len(anchor) || !slices.Equal(tail[:len(anchor)], anchor) {
			return true
		}
		tail = tail[len(anchor):]
		for {
			for len(tail) > 0 && (tail[0] == ' ' || tail[0] == '\t') {
				tail = tail[1:]
			}
			if len(tail) > 0 && tail[0] != '#' {
				break
			}
			line++
			if line >= len(source) {
				return true
			}
			tail = source[line]
		}
	}
	switch node.Style {
	case yaml.SingleQuotedStyle:
		return tail[0] != '\''
	case yaml.DoubleQuotedStyle:
		return tail[0] != '"'
	case yaml.LiteralStyle:
		return tail[0] != '|'
	case yaml.FoldedStyle:
		return tail[0] != '>'
	default:
		return true
	}
}

// Psych resolves plain :name (including :"name" and :'name') as a Ruby Symbol.
// Refuse that spelling rather than emulate its decoding.
func (source gitlabRootSource) symbol(node *yaml.Node) bool {
	return node != nil && node.Kind == yaml.ScalarNode && source.plain(node) && strings.HasPrefix(node.Value, ":")
}

// Reject ambiguous plain YAML 1.1 boolean and null spellings; quoted and
// explicitly tagged strings retain their string meaning.
func (source gitlabRootSource) yaml11Scalar(node *yaml.Node) bool {
	// Every supported spelling is at most five bytes. Bound folding before
	// alias visits can repeatedly scan and allocate for an unrelated long value.
	if node == nil || node.Kind != yaml.ScalarNode || len(node.Value) > len("false") || !source.plain(node) {
		return false
	}
	switch strings.ToLower(node.Value) {
	case "yes", "no", "on", "off", "true", "false", "null", "~":
		return true
	default:
		return false
	}
}

// walk follows aliases as well as syntax children, bounding expansion and
// rejecting cycles before any selective job-field resolution.
func (budget *gitlabRootBudget) walk(node *yaml.Node, depth int, visit func(*yaml.Node) error) error {
	if err := budget.enter(node, depth); err != nil {
		return err
	}
	defer delete(budget.active, node)
	if err := visit(node); err != nil {
		return err
	}
	if node.Kind == yaml.AliasNode {
		return budget.walk(node.Alias, depth+1, visit)
	}
	for _, child := range node.Content {
		if err := budget.walk(child, depth+1, visit); err != nil {
			return err
		}
	}
	return nil
}

type gitlabRootBudget struct {
	remaining int
	active    map[*yaml.Node]bool
}

func newGitLabRootBudget() *gitlabRootBudget {
	return &gitlabRootBudget{remaining: gitlabRootMaxNodes, active: map[*yaml.Node]bool{}}
}

func (budget *gitlabRootBudget) enter(node *yaml.Node, depth int) error {
	budget.remaining--
	if node == nil || depth > gitlabRootMaxDepth || budget.remaining < 0 || budget.active[node] {
		return gitlabRootError("alias cycle, depth limit or node budget exhausted")
	}
	budget.active[node] = true
	return nil
}

func admitGitLabBridgeRoot(raw []byte) error {
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	var document, extra yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return e.Wrap(e.CodeEngineCapability, err, "GitLab bridge root requires one YAML mapping document")
	}
	if err := decoder.Decode(&extra); err != io.EOF {
		return gitlabRootError("exactly one YAML document is required")
	}
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return gitlabRootError("root must be a mapping")
	}
	source := newGitLabRootSource(raw)
	var nodes []*yaml.Node
	if err := newGitLabRootBudget().walk(document.Content[0], 0, func(node *yaml.Node) error {
		nodes = append(nodes, node)
		if node.Kind == yaml.MappingNode {
			seen := map[string]bool{}
			for i := 0; i < len(node.Content); i += 2 {
				key := node.Content[i]
				// YAML v3 assigns the standard merge tag to an unquoted <<.
				if !gitlabRootString(key) && !gitlabRootMergeKey(key) {
					return gitlabRootError("mapping keys must be scalar strings (alias keys are forbidden)")
				}
				if source.symbol(key) {
					return gitlabRootError("plain symbol mapping keys are forbidden")
				}
				if source.yaml11Scalar(key) {
					return gitlabRootError("plain YAML 1.1 boolean/null mapping keys are forbidden")
				}
				if seen[key.Value] {
					return gitlabRootError("duplicate mapping key " + key.Value)
				}
				seen[key.Value] = true
			}
		}
		if node.Tag == "!reference" {
			for _, item := range node.Content {
				if source.symbol(item) {
					return gitlabRootError("!reference must not contain plain symbols")
				}
				if !gitlabRootString(item) || source.yaml11Scalar(item) {
					return gitlabRootError("!reference elements must be scalar strings")
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}
	root := document.Content[0]
	var bridgeKey, bridge *yaml.Node
	var stages *yaml.Node
	jobs := map[string]map[string][]*yaml.Node{}
	budget := newGitLabRootBudget()
	for i := 0; i < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if gitlabRootMergeKey(key) {
			return gitlabRootError("root << merge keys must not hide root policy or bridge jobs")
		}
		switch key.Value {
		case "include", "workflow", "variables", "default":
			// A root merge key could inject unreviewed jobs, including a second bridge.
			return gitlabRootError("forbidden root key " + key.Value)
		case "stages":
			stages = value
			continue
		case "image", "services", "cache", "before_script", "after_script":
			continue
		}
		fields, err := budget.jobFields(value, 0)
		if err != nil {
			return err
		}
		jobs[key.Value] = fields
		if len(fields["trigger"]) == 0 {
			continue
		}
		if strings.HasPrefix(key.Value, ".") {
			return gitlabRootError("hidden templates must not contain trigger")
		}
		if bridge != nil {
			return gitlabRootError("exactly one bridge is required")
		}
		bridgeKey, bridge = key, value
	}
	if bridge == nil {
		return gitlabRootError("exactly one bridge is required")
	}
	cleanBridge := func(node *yaml.Node) error {
		if node.Anchor != "" || node.Kind == yaml.AliasNode || node.Tag == "!reference" {
			return gitlabRootError("bridge key and subtree forbid anchors, aliases and !reference")
		}
		if node.Kind == yaml.MappingNode {
			for i := 0; i < len(node.Content); i += 2 {
				if gitlabRootMergeKey(node.Content[i]) {
					return gitlabRootError("bridge subtree forbids << merge keys")
				}
			}
		}
		return nil
	}
	if err := cleanBridge(bridgeKey); err != nil {
		return err
	}
	if err := newGitLabRootBudget().walk(bridge, 0, cleanBridge); err != nil {
		return err
	}
	if err := validateGitLabBridge(bridge, stages); err != nil {
		return err
	}
	for _, node := range nodes {
		if node.Tag == "!reference" && (node.Kind != yaml.SequenceNode || len(node.Content) == 0 || !gitlabRootString(node.Content[0]) || node.Content[0].Value == bridgeKey.Value) {
			return gitlabRootError("!reference requires a non-bridge string first element")
		}
	}
	for name, fields := range jobs {
		if name == bridgeKey.Value {
			continue
		}
		// Ruby's merge order is positional, so every candidate value an
		// explicit or merged entry could supply is checked.
		for _, extends := range fields["extends"] {
			if err := budget.admitExtends(extends, bridgeKey.Value, source); err != nil {
				return err
			}
		}
	}
	return nil
}

func (budget *gitlabRootBudget) unalias(node *yaml.Node, depth int) (*yaml.Node, error) {
	if err := budget.enter(node, depth); err != nil {
		return nil, err
	}
	defer delete(budget.active, node)
	if node.Kind == yaml.AliasNode {
		return budget.unalias(node.Alias, depth+1)
	}
	return node, nil
}

func (budget *gitlabRootBudget) admitExtends(extends *yaml.Node, bridge string, source gitlabRootSource) error {
	if err := budget.walk(extends, 0, func(node *yaml.Node) error {
		if source.symbol(node) {
			return gitlabRootError("extends must not contain plain symbols")
		}
		if node.Tag == "!reference" {
			return gitlabRootError("extends must not contain !reference")
		}
		if node.Kind != yaml.AliasNode && node.Kind != yaml.SequenceNode && !gitlabRootString(node) {
			return gitlabRootError("extends requires a string or sequence of strings")
		}
		if gitlabRootString(node) && node.Value == bridge {
			return gitlabRootError("extends must not name the bridge")
		}
		return nil
	}); err != nil {
		return err
	}
	value, err := budget.unalias(extends, 0)
	if err != nil {
		return err
	}
	if value.Kind == yaml.SequenceNode {
		for _, item := range value.Content {
			item, err = budget.unalias(item, 0)
			if err != nil {
				return err
			}
			if !gitlabRootString(item) {
				return gitlabRootError("extends sequence requires string scalars")
			}
		}
	}
	return nil
}

// jobFields projects only top-level job keys as the union of every value an
// explicit or merged entry could supply: Ruby's merge order is positional, so
// admission cannot rely on one winner. Values remain nodes; unrelated operator
// content is never decoded or evaluated.
func (budget *gitlabRootBudget) jobFields(node *yaml.Node, depth int) (map[string][]*yaml.Node, error) {
	if err := budget.enter(node, depth); err != nil {
		return nil, err
	}
	defer delete(budget.active, node)
	if node.Kind == yaml.AliasNode {
		return budget.jobFields(node.Alias, depth+1)
	}
	if node.Tag == "!reference" {
		return nil, gitlabRootError("whole-job !reference cannot establish job fields")
	}
	if node.Kind != yaml.MappingNode {
		return nil, nil
	}
	fields := map[string][]*yaml.Node{}
	for i := 0; i < len(node.Content); i += 2 {
		key, value := node.Content[i], node.Content[i+1]
		if !gitlabRootMergeKey(key) {
			fields[key.Value] = append(fields[key.Value], value)
			continue
		}
		members := []*yaml.Node{value}
		if value.Kind == yaml.SequenceNode {
			members = value.Content
		}
		for _, member := range members {
			resolved, err := budget.jobFields(member, depth+1)
			if err != nil {
				return nil, err
			}
			if resolved == nil {
				return nil, gitlabRootError("<< merge sources must be mappings")
			}
			for name, candidates := range resolved {
				fields[name] = append(fields[name], candidates...)
			}
		}
	}
	return fields, nil
}

// gitlabRootMergeKey follows Ruby's Psych: a plain or quoted << is a merge key;
// only an explicit !!str tag makes it an ordinary key.
func gitlabRootMergeKey(key *yaml.Node) bool {
	return key.Value == "<<" && key.Kind == yaml.ScalarNode &&
		(key.Tag == "!!merge" || key.Style&yaml.TaggedStyle == 0)
}

func gitlabBridgeFields(node *yaml.Node, allowed ...string) (map[string]*yaml.Node, error) {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil, gitlabRootError("bridge, trigger and rule entries must be mappings")
	}
	fields := map[string]*yaml.Node{}
	for i := 0; i < len(node.Content); i += 2 {
		key := node.Content[i].Value
		if !slices.Contains(allowed, key) {
			return nil, gitlabRootError("forbidden bridge/trigger/rule key " + key)
		}
		fields[key] = node.Content[i+1]
	}
	return fields, nil
}

func validateGitLabBridge(bridge, stages *yaml.Node) error {
	fields, err := gitlabBridgeFields(bridge, "stage", "trigger", "rules")
	if err != nil {
		return err
	}
	trigger, err := gitlabBridgeFields(fields["trigger"], "include", "strategy")
	if err != nil {
		return err
	}
	if !gitlabRootString(trigger["strategy"]) || trigger["strategy"].Value != "depend" {
		return gitlabRootError("trigger strategy must be the string depend")
	}
	include := trigger["include"]
	if include != nil && include.Kind == yaml.SequenceNode && len(include.Content) == 1 {
		local, err := gitlabBridgeFields(include.Content[0], "local")
		if err != nil {
			return err
		}
		include = local["local"]
	}
	if !gitlabRootString(include) || include.Value != GitLabWorkflowPath {
		return gitlabRootError("trigger include must select exactly the generated local pipeline")
	}
	if rules := fields["rules"]; rules != nil {
		if rules.Kind != yaml.SequenceNode {
			return gitlabRootError("bridge rules must be a sequence")
		}
		for _, rule := range rules.Content {
			values, err := gitlabBridgeFields(rule, "if", "when")
			if err != nil {
				return err
			}
			if len(values) == 0 {
				return gitlabRootError("bridge rules require non-empty mappings")
			}
			for _, value := range values {
				if !gitlabRootString(value) {
					return gitlabRootError("bridge rule values must be string scalars")
				}
			}
		}
	}
	stage := "test"
	if value := fields["stage"]; value != nil {
		if !gitlabRootString(value) {
			return gitlabRootError("bridge stage must be a string scalar")
		}
		stage = value.Value
	}
	declared := []string{".pre", "build", "test", "deploy", ".post"}
	if stages != nil {
		if stages.Kind != yaml.SequenceNode || stages.Tag != "!!seq" {
			return gitlabRootError("stages must be a sequence of non-empty strings")
		}
		declared = nil
		for _, value := range stages.Content {
			if !gitlabRootString(value) || value.Value == "" {
				return gitlabRootError("stages must be a sequence of non-empty strings")
			}
			declared = append(declared, value.Value)
		}
	}
	if !slices.Contains(declared, stage) {
		return gitlabRootError("bridge stage must belong to the declared stages or GitLab default stages (omitted stage is test)")
	}
	return nil
}
