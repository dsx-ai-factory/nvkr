// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package definition

import (
	"context"
	"io/fs"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"sigs.k8s.io/yaml"
)

const (
	CompositeAPIVersion = "nvkr.dev/composite-definition/v1"
	CompositeKind       = "CompositeDefinition"
	// MaxCompositeMembers bounds one composite before any member is read (ADR-26 §8).
	MaxCompositeMembers = 16
	// maxCompositeInputBytes is the compile-input capture aggregate shared by the
	// composite and its member documents.
	maxCompositeInputBytes = catalog.MaxCatalogTotalBytes
)

// CompositeDefinition joins complete member Definitions pinned by exact
// nvkr.definition digest. It may additionally declare source-less derived bundles (ADR-26 §1).
type CompositeDefinition struct {
	Exports        []Export                 `json:"exports,omitempty"`
	Outputs        []DefinitionOutput       `json:"outputs,omitempty"`
	APIVersion     string                   `json:"apiVersion"`
	Kind           string                   `json:"kind"`
	Metadata       Metadata                 `json:"metadata"`
	Members        []CompositeMember        `json:"members"`
	Variants       []DeclaredVariant        `json:"variants,omitempty"`
	DerivedOutputs []CompositeDerivedOutput `json:"derivedOutputs,omitempty"`
}

// CompositeMember locates one member document; only Digest is its identity.
type CompositeMember struct {
	Name       string `json:"name"`
	Definition string `json:"definition"`
	Digest     string `json:"digest"`
}

// DeclaredVariant lets the listed members resolve different effective
// producers for one component (ADR-26 §3). Any undeclared cross-member
// divergence still fails compilation.
type DeclaredVariant struct {
	Component string   `json:"component"`
	Members   []string `json:"members"`
}

// MemberIdentity is the identity-bearing part of one member pin.
type MemberIdentity struct {
	Name   string `json:"name"`
	Digest string `json:"digest"`
}

type compositeIdentity struct {
	Exports        []Export                 `json:"exports,omitempty"`
	Outputs        []DefinitionOutput       `json:"outputs,omitempty"`
	Metadata       Metadata                 `json:"metadata"`
	Members        []MemberIdentity         `json:"members"`
	Variants       []DeclaredVariant        `json:"variants,omitempty"`
	DerivedOutputs []CompositeDerivedOutput `json:"derivedOutputs,omitempty"`
}

// InputReader returns one bounded regular file named by a clean root-relative
// slash path, without following symlinks.
type InputReader func(ctx context.Context, name string) ([]byte, error)

// Validate checks the composite's own schema and member bounds. Member
// documents are admitted only by AdmitComposite.
func (composite CompositeDefinition) Validate() error {
	if err := validateExports(composite.Exports); err != nil {
		return err
	}
	if composite.APIVersion != CompositeAPIVersion || composite.Kind != CompositeKind {
		return e.New(e.CodeInvalidCatalog, "composite definition has unsupported apiVersion/kind %q/%q", composite.APIVersion, composite.Kind)
	}
	if err := validateCompositeIdentity(composite.Metadata, composite.MemberIdentities(), composite.Variants); err != nil {
		return err
	}
	if err := validateCompositeDerived(composite.DerivedOutputs); err != nil {
		return err
	}
	if err := validateCompositeOutputs(composite.Outputs); err != nil {
		return err
	}
	if len(composite.Outputs) != 0 && len(composite.DerivedOutputs) != 0 {
		return e.New(e.CodeInvalidCatalog, "composite outputs cannot coexist with retired derivedOutputs")
	}
	for _, member := range composite.Members {
		if err := validateLocator(member.Definition); err != nil {
			return err
		}
	}
	return nil
}

func validateCompositeIdentity(metadata Metadata, members []MemberIdentity, variants []DeclaredVariant) error {
	if !namePattern.MatchString(metadata.Name) {
		return e.New(e.CodeInvalidCatalog, "composite definition requires a canonical name")
	}
	if len(members) == 0 {
		return e.New(e.CodeInvalidCatalog, "composite definition requires members")
	}
	if len(members) > MaxCompositeMembers {
		return e.New(e.CodeInvalidCatalog, "composite definition has %d members; at most %d are admitted", len(members), MaxCompositeMembers)
	}
	digests := make(map[string]bool, len(members))
	for i, member := range members {
		if !namePattern.MatchString(member.Name) {
			return e.New(e.CodeInvalidCatalog, "composite member name %q is not canonical", member.Name)
		}
		if i > 0 && member.Name == members[i-1].Name {
			return e.New(e.CodeInvalidCatalog, "composite member %q is repeated", member.Name)
		}
		if i > 0 && member.Name < members[i-1].Name {
			return e.New(e.CodeInvalidCatalog, "composite members must be sorted by name")
		}
		if !canonical.IsDigest(member.Digest) {
			return e.New(e.CodeInvalidCatalog, "composite member %q requires an exact sha256 digest", member.Name)
		}
		if digests[member.Digest] {
			return e.New(e.CodeInvalidCatalog, "composite member digest %s is repeated", member.Digest)
		}
		digests[member.Digest] = true
	}
	return validateVariants(members, variants)
}

// validateVariants requires variants sorted by unique component, each naming
// at least two sorted, unique, listed members.
func validateVariants(members []MemberIdentity, variants []DeclaredVariant) error {
	listed := make(map[string]bool, len(members))
	for _, member := range members {
		listed[member.Name] = true
	}
	for i, variant := range variants {
		if !namePattern.MatchString(variant.Component) {
			return e.New(e.CodeInvalidCatalog, "composite variant component %q is not canonical", variant.Component)
		}
		if i > 0 && variant.Component <= variants[i-1].Component {
			return e.New(e.CodeInvalidCatalog, "composite variants must be sorted by unique component")
		}
		if len(variant.Members) < 2 {
			return e.New(e.CodeInvalidCatalog, "composite variant of component %q must name at least two members", variant.Component)
		}
		for j, member := range variant.Members {
			if !listed[member] {
				return e.New(e.CodeInvalidCatalog, "composite variant of component %q names unlisted member %q", variant.Component, member)
			}
			if j > 0 && member <= variant.Members[j-1] {
				return e.New(e.CodeInvalidCatalog, "composite variant of component %q must list sorted unique members", variant.Component)
			}
		}
	}
	return nil
}

// Digest is the nvkr.composite-definition identity: metadata, the sorted
// member (name, digest) list and declared variants. Locators are transport
// and are excluded.
func (composite CompositeDefinition) Digest() (string, error) {
	if err := composite.Validate(); err != nil {
		return "", err
	}
	return compositeDigestWithExports(composite.Metadata, composite.MemberIdentities(), composite.Variants, composite.DerivedOutputs, composite.Outputs, composite.Exports)
}

// MemberIdentities returns the sorted identity-bearing member pins.
func (composite CompositeDefinition) MemberIdentities() []MemberIdentity {
	members := make([]MemberIdentity, 0, len(composite.Members))
	for _, member := range composite.Members {
		members = append(members, MemberIdentity{Name: member.Name, Digest: member.Digest})
	}
	return members
}

// CompositeDigest recomputes a composite identity from recorded metadata,
// member pins and declared variants, without composite-derived outputs or
// member locators. Use CompositionRecord.DefinitionDigest for complete records.
func CompositeDigest(metadata Metadata, members []MemberIdentity, variants ...DeclaredVariant) (string, error) {
	return compositeDigest(metadata, members, variants, nil)
}

func compositeDigest(metadata Metadata, members []MemberIdentity, variants []DeclaredVariant, derived []CompositeDerivedOutput, owned ...[]DefinitionOutput) (string, error) {
	if len(owned) > 1 {
		return "", e.New(e.CodeInvalidCatalog, "multiple composite output sets")
	}
	var outputs []DefinitionOutput
	if len(owned) == 1 {
		outputs = owned[0]
	}
	return compositeDigestWithExports(metadata, members, variants, derived, outputs, nil)
}

func compositeDigestWithExports(metadata Metadata, members []MemberIdentity, variants []DeclaredVariant, derived []CompositeDerivedOutput, outputs []DefinitionOutput, exports []Export) (string, error) {
	if err := validateCompositeIdentity(metadata, members, variants); err != nil {
		return "", err
	}
	if err := validateCompositeDerived(derived); err != nil {
		return "", err
	}
	if err := validateCompositeOutputs(outputs); err != nil {
		return "", err
	}
	if len(outputs) != 0 && len(derived) != 0 {
		return "", e.New(e.CodeInvalidCatalog, "composite outputs cannot coexist with retired derivedOutputs")
	}
	if err := validateExports(exports); err != nil {
		return "", err
	}
	return canonical.Digest(canonical.KindCompositeDefinition, compositeIdentity{Metadata: metadata, Members: members, Variants: variants, DerivedOutputs: derived, Outputs: outputs, Exports: exports})
}

// Clone returns an independent composite value.
func (composite CompositeDefinition) Clone() CompositeDefinition {
	composite.Exports = append([]Export(nil), composite.Exports...)
	composite.Members = append([]CompositeMember(nil), composite.Members...)
	composite.Variants = cloneVariants(composite.Variants)
	composite.DerivedOutputs = cloneCompositeDerived(composite.DerivedOutputs)
	composite.Outputs = cloneDefinitionOutputs(composite.Outputs)
	return composite
}

// checkVariantSelection requires each declared variant member to select its
// component in an output attributed to it (ADR-26 §3). Selection is authored,
// so admission and record validation check it without catalogs.
func checkVariantSelection(effective Definition, attribution []OutputAttribution, variants []DeclaredVariant) error {
	owners := make(map[string]string, len(attribution))
	for _, owner := range attribution {
		owners[owner.Output] = owner.Member
	}
	selected := map[[2]string]bool{}
	for _, output := range effective.Outputs {
		for _, component := range output.Components {
			selected[[2]string{owners[output.Name], component}] = true
		}
	}
	for _, variant := range variants {
		for _, member := range variant.Members {
			if !selected[[2]string{member, variant.Component}] {
				return e.New(e.CodeInvalidCatalog, "declared variant of component %q names member %q, which does not select it", variant.Component, member)
			}
		}
	}
	return nil
}

func cloneVariants(variants []DeclaredVariant) []DeclaredVariant {
	if len(variants) == 0 {
		return nil
	}
	cloned := make([]DeclaredVariant, len(variants))
	for i, variant := range variants {
		cloned[i] = DeclaredVariant{Component: variant.Component, Members: append([]string(nil), variant.Members...)}
	}
	return cloned
}

// DecodeComposite strictly decodes and validates bounded composite bytes.
func DecodeComposite(raw []byte) (CompositeDefinition, error) {
	var composite CompositeDefinition
	if err := decodeStrict(raw, "composite definition", &composite); err != nil {
		return CompositeDefinition{}, err
	}
	if err := composite.Validate(); err != nil {
		return CompositeDefinition{}, err
	}
	return composite, nil
}

// DocumentKind reports the authored kind of bounded Definition-form bytes
// without admitting them. Unknown kinds are rejected.
func DocumentKind(raw []byte) (string, error) {
	if int64(len(raw)) > maxDocumentBytes {
		return "", e.New(e.CodeInvalidCatalog, "definition document exceeds its byte bound")
	}
	var header struct {
		APIVersion string `json:"apiVersion"`
		Kind       string `json:"kind"`
	}
	if err := yaml.Unmarshal(raw, &header); err != nil {
		return "", e.Wrap(e.CodeInvalidCatalog, err, "parsing definition kind")
	}
	if err := requireSingleDocument(raw, "definition"); err != nil {
		return "", err
	}
	switch {
	case header.APIVersion == DefinitionAPIVersion && header.Kind == DefinitionKind:
		return DefinitionKind, nil
	case header.APIVersion == CompositeAPIVersion && header.Kind == CompositeKind:
		return CompositeKind, nil
	case header.Kind == CompositeKind || header.APIVersion == CompositeAPIVersion:
		return "", e.New(e.CodeInvalidCatalog, "composite definition has unsupported apiVersion/kind %q/%q", header.APIVersion, header.Kind)
	default:
		return "", e.New(e.CodeInvalidCatalog, "definition has unsupported apiVersion/kind %q/%q", header.APIVersion, header.Kind)
	}
}

// AdmittedMember is one member Definition admitted under its exact pin.
type AdmittedMember struct {
	Name       string
	Path       string
	Digest     string
	Definition Definition
}

// Composition is an admitted composite: every member was read through the
// bounded reader, is a complete plain Definition and equals its pinned digest.
// Its fields are unexported so callers cannot assemble one without admission.
type Composition struct {
	path        string
	composite   CompositeDefinition
	digest      string
	members     []AdmittedMember
	effective   Definition
	attribution []OutputAttribution
}

// Path is the root-relative composite locator. It is transport, not identity.
func (composition Composition) Path() string { return composition.path }

// Digest is the admitted nvkr.composite-definition identity.
func (composition Composition) Digest() string { return composition.digest }

// Composite returns an independent copy of the admitted composite document.
func (composition Composition) Composite() CompositeDefinition { return composition.composite.Clone() }

// Members returns independent copies of the admitted members in name order.
func (composition Composition) Members() []AdmittedMember {
	members := make([]AdmittedMember, 0, len(composition.members))
	for _, member := range composition.members {
		member.Definition = member.Definition.Clone()
		members = append(members, member)
	}
	return members
}

// LoadComposite admits the composite at a clean path beneath root. Every read
// stays beneath root and refuses symlinks and non-regular files.
func LoadComposite(ctx context.Context, root, compositePath string) (Composition, error) {
	if ctx == nil {
		return Composition{}, e.New(e.CodeUsage, "composite definition load requires a context")
	}
	if err := ctx.Err(); err != nil {
		return Composition{}, e.Wrap(e.CodeTimeout, err, "composite definition load canceled")
	}
	read := RootReader(root)
	raw, err := read(ctx, compositePath)
	if err != nil {
		return Composition{}, err
	}
	composite, err := DecodeComposite(raw)
	if err != nil {
		return Composition{}, err
	}
	if err := composite.ValidateAuthored(); err != nil {
		return Composition{}, err
	}
	composition, err := AdmitComposite(ctx, compositePath, raw, read)
	if err != nil {
		return Composition{}, err
	}
	if err := composition.Effective().ValidateAuthored(); err != nil {
		return Composition{}, err
	}
	return composition, nil
}

// RootReader returns the bounded, no-follow regular-file reader beneath root.
func RootReader(root string) InputReader {
	provider := catalog.Dir(root).(catalog.ContextDataProvider)
	return func(ctx context.Context, name string) ([]byte, error) {
		if err := validateRootPath(name); err != nil {
			return nil, err
		}
		raw, err := provider.ReadFileContext(ctx, name)
		if err != nil {
			if ctx.Err() != nil {
				return nil, e.Wrap(e.CodeTimeout, ctx.Err(), "reading %s canceled", name)
			}
			return nil, e.Wrap(e.CodeInvalidCatalog, err, "reading %s", name)
		}
		return raw, nil
	}
}

// AdmitComposite applies ADR-26 §2 in order: the composite schema and bounds,
// then each member's bounded read, plain-kind check, strict admission, name and
// exact digest, and finally the §3 merge into a validated effective Definition.
// It performs no catalog, network, subprocess or output work.
func AdmitComposite(ctx context.Context, compositePath string, raw []byte, read InputReader) (Composition, error) {
	if ctx == nil {
		return Composition{}, e.New(e.CodeUsage, "composite definition admission requires a context")
	}
	if err := ctx.Err(); err != nil {
		return Composition{}, e.Wrap(e.CodeTimeout, err, "composite definition admission canceled")
	}
	if read == nil {
		return Composition{}, e.New(e.CodeUsage, "composite definition admission requires a reader")
	}
	if err := validateRootPath(compositePath); err != nil {
		return Composition{}, err
	}
	composite, err := DecodeComposite(raw)
	if err != nil {
		return Composition{}, err
	}
	for _, output := range composite.Outputs {
		if _, err := rebaseCatalog(compositePath, compositePath, *output.Catalog); err != nil {
			return Composition{}, e.Wrap(e.CodeInvalidCatalog, err, "composite output %q catalog", output.Name)
		}
	}
	digest, err := composite.Digest()
	if err != nil {
		return Composition{}, err
	}
	paths, err := resolveMembers(compositePath, composite)
	if err != nil {
		return Composition{}, err
	}
	total := int64(len(raw))
	composition := Composition{path: compositePath, composite: composite.Clone(), digest: digest}
	for i, member := range composite.Members {
		if err := ctx.Err(); err != nil {
			return Composition{}, e.Wrap(e.CodeTimeout, err, "composite definition admission canceled")
		}
		definition, size, err := loadMember(ctx, read, member, paths[i], maxCompositeInputBytes-total)
		if err != nil {
			return Composition{}, err
		}
		total += size
		memberDigest, err := definition.Digest()
		if err != nil {
			return Composition{}, err
		}
		if memberDigest != member.Digest {
			return Composition{}, e.New(e.CodeUnverifiedRef, "composite member %q has digest %s, not its pinned %s; run definition pin", member.Name, memberDigest, member.Digest)
		}
		composition.members = append(composition.members, AdmittedMember{Name: member.Name, Path: paths[i], Digest: memberDigest, Definition: definition})
	}
	if composition.effective, composition.attribution, err = mergeComposite(compositePath, composite.Metadata, composition.members); err != nil {
		return Composition{}, err
	}
	composition.effective.Exports = append([]Export(nil), composite.Exports...)
	if err := appendCompositeDerived(&composition.effective, &composition.attribution, composite.DerivedOutputs); err != nil {
		return Composition{}, err
	}
	if err := appendCompositeOutputs(&composition.effective, &composition.attribution, composite.Outputs); err != nil {
		return Composition{}, err
	}
	if err := checkVariantSelection(composition.effective, composition.attribution, composite.Variants); err != nil {
		return Composition{}, err
	}
	return composition, nil
}

// resolveMembers resolves every locator beneath the input root and rejects two
// members resolving to one file.
func resolveMembers(compositePath string, composite CompositeDefinition) ([]string, error) {
	locators := make(map[string]string, len(composite.Members))
	paths := make([]string, 0, len(composite.Members))
	for _, member := range composite.Members {
		resolved, err := ResolveInputPath(compositePath, member.Definition, false)
		if err != nil {
			return nil, err
		}
		if previous, repeated := locators[resolved]; repeated {
			return nil, e.New(e.CodeInvalidCatalog, "composite members %q and %q resolve to the same file %q", previous, member.Name, resolved)
		}
		locators[resolved] = member.Name
		paths = append(paths, resolved)
	}
	return paths, nil
}

// loadMember reads one member through the bounded reader and admits it as a
// complete plain Definition named by its pin. It does not compare digests.
func loadMember(ctx context.Context, read InputReader, member CompositeMember, resolved string, remaining int64) (Definition, int64, error) {
	raw, err := read(ctx, resolved)
	if err != nil {
		if ctx.Err() != nil {
			return Definition{}, 0, e.Wrap(e.CodeTimeout, ctx.Err(), "reading composite member %q canceled", member.Name)
		}
		return Definition{}, 0, e.Wrap(e.CodeInvalidCatalog, err, "reading composite member %q", member.Name)
	}
	if int64(len(raw)) > remaining {
		return Definition{}, 0, e.New(e.CodeInvalidCatalog, "composite and member documents exceed the %d-byte input bound", maxCompositeInputBytes)
	}
	kind, err := DocumentKind(raw)
	if err != nil {
		return Definition{}, 0, e.Wrap(e.CodeInvalidCatalog, err, "composite member %q", member.Name)
	}
	if kind != DefinitionKind {
		return Definition{}, 0, e.New(e.CodeInvalidCatalog, "composite member %q is a nested composite; members must be plain Definitions", member.Name)
	}
	definition, err := DecodeDefinition(raw)
	if err != nil {
		return Definition{}, 0, e.Wrap(e.CodeInvalidCatalog, err, "admitting composite member %q", member.Name)
	}
	if definition.Metadata.Name != member.Name {
		return Definition{}, 0, e.New(e.CodeInvalidCatalog, "composite member %q names Definition %q", member.Name, definition.Metadata.Name)
	}
	return definition, int64(len(raw)), nil
}

// ResolveInputPath joins a relative authored locator to the directory of a
// root-relative file. The result must stay beneath the admitted input root.
func ResolveInputPath(from, value string, directory bool) (string, error) {
	if err := validateLocator(value); err != nil {
		return "", err
	}
	name := path.Join(path.Dir(from), value)
	if directory && name == "." {
		return name, nil
	}
	if err := validateRootPath(name); err != nil {
		return "", e.Wrap(e.CodeInvalidCatalog, err, "input reference %q leaves the admitted input root", value)
	}
	return name, nil
}

func validateLocator(value string) error {
	if value == "" || len(value) > 4096 || path.IsAbs(value) || filepath.IsAbs(value) || !utf8.ValidString(value) ||
		strings.ContainsAny(value, "\\:") || strings.ContainsFunc(value, unicode.IsControl) {
		return e.New(e.CodeInvalidCatalog, "input reference %q is not root-relative", value)
	}
	return nil
}

func validateRootPath(name string) error {
	if len(name) > 4096 || !utf8.ValidString(name) || name == "." || !fs.ValidPath(name) ||
		strings.ContainsAny(name, "\\:") || strings.ContainsFunc(name, unicode.IsControl) {
		return e.New(e.CodeInvalidCatalog, "unsafe root-relative input path %q", name)
	}
	return nil
}
