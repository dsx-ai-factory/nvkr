// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"slices"
	"strings"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// InternalToolAttribution records a required producer's declaring member. It is
// descriptive membership, never a delivered output or execution capability.
type InternalToolAttribution struct {
	Tool   string `json:"tool"`
	Member string `json:"member"`
}

func mergeMemberInternalTools(effective *Definition, source Definition, member AdmittedMember, compositePath string, stack Catalog) error {
	for _, tool := range source.InternalTools {
		if slices.ContainsFunc(effective.InternalTools, func(previous InternalTool) bool { return previous.Name == tool.Name }) {
			return e.New(e.CodeInvalidCatalog, "composite internal tool %q is declared by multiple members", tool.Name)
		}
		toolStack := stack
		if tool.Catalog != nil {
			var err error
			toolStack, err = rebaseCatalog(member.Path, compositePath, *tool.Catalog)
			if err != nil {
				return e.Wrap(e.CodeInvalidCatalog, err, "composite member %q internal tool %q catalog", member.Name, tool.Name)
			}
		}
		if tool.Catalog != nil || len(source.Catalogs) == 0 {
			tool.Catalog = &toolStack
		}
		effective.InternalTools = append(effective.InternalTools, tool)
	}
	return nil
}

// InternalToolAttribution returns the complete, sorted internal producer ownership.
func (composition Composition) InternalToolAttribution() []InternalToolAttribution {
	var result []InternalToolAttribution
	for _, member := range composition.members {
		for _, tool := range member.Definition.InternalTools {
			result = append(result, InternalToolAttribution{Tool: tool.Name, Member: member.Name})
		}
	}
	slices.SortFunc(result, func(a, b InternalToolAttribution) int { return strings.Compare(a.Tool, b.Tool) })
	return result
}

func (record CompositionRecord) validateInternalToolAttribution(effective *Definition) error {
	if err := record.authenticateInternalToolMembers(); err != nil {
		return err
	}
	previous := ""
	for _, attribution := range record.InternalTools {
		if !namePattern.MatchString(attribution.Tool) || attribution.Tool <= previous ||
			!slices.ContainsFunc(record.Members, func(member MemberIdentity) bool { return member.Name == attribution.Member }) {
			return e.New(e.CodeUnverifiedRef, "composition internal tools require sorted unique names and listed member attribution")
		}
		previous = attribution.Tool
	}
	if effective != nil {
		if len(record.InternalTools) != len(effective.InternalTools) {
			return e.New(e.CodeUnverifiedRef, "composition record must attribute every internal tool exactly once")
		}
		for i, tool := range effective.InternalTools {
			if record.InternalTools[i].Tool != tool.Name {
				return e.New(e.CodeUnverifiedRef, "composition internal tool attribution differs from the effective Definition")
			}
		}
	}
	return nil
}

// InternalToolMemberOf returns the member declaring tool, if any.
func (record CompositionRecord) InternalToolMemberOf(tool string) (string, bool) {
	for _, attribution := range record.InternalTools {
		if attribution.Tool == tool {
			return attribution.Member, true
		}
	}
	return "", false
}

// Carry exact declaring Definitions so attribution can be checked against the
// pinned member digests even when the original input files are unavailable.
func (composition Composition) internalToolMembers() []Definition {
	var members []Definition
	for _, member := range composition.members {
		if len(member.Definition.InternalTools) != 0 {
			members = append(members, member.Definition.Clone())
		}
	}
	return members
}

func (record CompositionRecord) authenticateInternalToolMembers() error {
	if len(record.InternalToolMembers) > len(record.Members) {
		return e.New(e.CodeUnverifiedRef, "composition carries excess internal tool member Definitions")
	}
	var expected []InternalToolAttribution
	previous := ""
	for _, definition := range record.InternalToolMembers {
		name := definition.Metadata.Name
		if name <= previous || len(definition.InternalTools) == 0 {
			return e.New(e.CodeUnverifiedRef, "internal tool member Definitions must be sorted, unique and declare tools")
		}
		previous = name
		index := slices.IndexFunc(record.Members, func(member MemberIdentity) bool { return member.Name == name })
		digest, err := definition.Digest()
		if err != nil || index < 0 || digest != record.Members[index].Digest {
			return e.New(e.CodeUnverifiedRef, "internal tool member Definition %q does not match its pinned identity", name)
		}
		for _, tool := range definition.InternalTools {
			expected = append(expected, InternalToolAttribution{Tool: tool.Name, Member: name})
		}
	}
	slices.SortFunc(expected, func(a, b InternalToolAttribution) int { return strings.Compare(a.Tool, b.Tool) })
	if !slices.Equal(expected, record.InternalTools) {
		return e.New(e.CodeUnverifiedRef, "internal tool attribution differs from its pinned declaring members")
	}
	return nil
}
