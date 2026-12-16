// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package testinput describes a Run's outputs for diagnostic tests (ADR-36).
// A Record is neither evidence nor a capability to read the bytes it describes.
package testinput

import (
	"context"
	"encoding/json"
	"io"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const (
	SchemaVersion = "nvkr.dev/test-inputs/v1"
	SourceRun     = "run"
)

type Record struct {
	SchemaVersion string   `json:"schemaVersion"`
	Source        Source   `json:"source"`
	Outputs       []Output `json:"outputs"`
}

type Source struct {
	Kind           string `json:"kind"`
	Attempt        string `json:"attempt,omitempty"`
	PlanDigest     string `json:"planDigest"`
	ContentSubject string `json:"contentSubject,omitempty"`
}

type Output struct {
	Name          string `json:"name"`
	Format        string `json:"format"`
	Platform      string `json:"platform,omitempty"`
	MultiPlatform bool   `json:"multiPlatform,omitempty"`
	BuildDigest   string `json:"buildDigest"`
	Digest        string `json:"digest,omitempty"`
	// Children are an image index's native builds, sorted by platform. Its
	// producers still report only facts every child shares.
	Children  []Child    `json:"children,omitempty"`
	Producers []Producer `json:"producers"`
}

// Child is one native build of an image index: its platform, Build Digest and
// observed manifest digest.
type Child struct {
	Platform    string `json:"platform"`
	BuildDigest string `json:"buildDigest"`
	Digest      string `json:"digest,omitempty"`
}

type Producer struct {
	Component        string    `json:"component"`
	SubjectDigest    string    `json:"subjectDigest,omitempty"`
	ExecutableMember bool      `json:"executableMember,omitempty"`
	Source           *Revision `json:"source,omitempty"`
	ToolchainImage   string    `json:"toolchainImage,omitempty"`
	ToolchainLocal   bool      `json:"toolchainLocal,omitempty"`
	// ToolchainRefusal is the access rule's reason when the Run's Environment
	// does not admit ToolchainImage locally, so a refusal can name the fix.
	ToolchainRefusal string            `json:"toolchainRefusal,omitempty"`
	VersionStamps    map[string]string `json:"versionStamps,omitempty"`
}

type Revision struct {
	Repository string `json:"repository"`
	Commit     string `json:"commit"`
	Tree       string `json:"tree"`
}

// Decode accepts only canonical v1 descriptions. Lifecycle compares the exact
// stored bytes with its own projection; decoding alone establishes no trust.
func Decode(raw []byte) (Record, error) {
	var header struct {
		SchemaVersion string `json:"schemaVersion"`
	}
	if err := json.Unmarshal(raw, &header); err != nil || header.SchemaVersion != SchemaVersion {
		return Record{}, e.New(e.CodeVerifyFailed, "expected %s", SchemaVersion)
	}
	var record Record
	if err := canonical.UnmarshalExact(raw, &record); err != nil {
		return Record{}, err
	}
	if err := record.Validate(); err != nil {
		return Record{}, err
	}
	return record, nil
}

// Validate checks record structure, not whether any particular suite can run.
func (r Record) Validate() error {
	complete := r.Source.ContentSubject != ""
	if r.SchemaVersion != SchemaVersion || r.Source.Kind != SourceRun || !canonical.IsDigest(r.Source.PlanDigest) ||
		(complete && (r.Source.Attempt == "" || !canonical.IsDigest(r.Source.ContentSubject))) || len(r.Outputs) == 0 {
		return e.New(e.CodeVerifyFailed, "invalid test input source or empty output set")
	}
	previous := ""
	for _, out := range r.Outputs {
		if out.Name <= previous || out.Format == "" || !canonical.IsDigest(out.BuildDigest) || out.Producers == nil ||
			(out.MultiPlatform && out.Platform != "") || (complete && !canonical.IsDigest(out.Digest)) || (!complete && out.Digest != "") {
			return e.New(e.CodeVerifyFailed, "invalid or unordered test input output %q", out.Name)
		}
		previous = out.Name
		if (out.MultiPlatform && out.Format == "oci") != (len(out.Children) > 0) {
			return e.New(e.CodeVerifyFailed, "test input %q must list children exactly when it is an image index", out.Name)
		}
		platform := ""
		for _, child := range out.Children {
			if child.Platform <= platform || !canonical.IsDigest(child.BuildDigest) ||
				(complete && !canonical.IsDigest(child.Digest)) || (!complete && child.Digest != "") {
				return e.New(e.CodeVerifyFailed, "invalid or unordered child of test input %q", out.Name)
			}
			platform = child.Platform
		}
		component := ""
		for _, p := range out.Producers {
			if src := p.Source; src != nil && (src.Repository == "" || src.Commit == "" || src.Tree == "") {
				return e.New(e.CodeVerifyFailed, "incomplete source revision for %q in %q", p.Component, out.Name)
			}
			if p.Component <= component || (p.ToolchainLocal && p.ToolchainImage == "") ||
				(p.ToolchainRefusal != "" && (p.ToolchainLocal || p.ToolchainImage == "")) ||
				(p.ExecutableMember && (out.MultiPlatform || out.Format != "executable")) ||
				(complete && p.ExecutableMember && !canonical.IsDigest(p.SubjectDigest)) ||
				((!complete || !p.ExecutableMember) && p.SubjectDigest != "") {
				return e.New(e.CodeVerifyFailed, "invalid or unordered test input producer for %q", out.Name)
			}
			component = p.Component
		}
	}
	return nil
}

// Inputs owns checked payloads. Hold covers the entire operation, including
// cleanup. Call Close outside the callback; it cancels and joins active uses.
type Inputs interface {
	Record() (Record, error)
	Hold(ctx context.Context, use func(context.Context) error) error
	WriteExecutable(ctx context.Context, output, component string, maxBytes int64, w io.Writer) (digest string, err error)
	WriteImageArchive(ctx context.Context, output, platform, imageName, path string) (manifestDigest, archiveDigest string, err error)
	Close() error
}

type BuildRequest struct {
	Definition, Environment string
	Attempt, AttemptsRoot   string
	GeneratorVersion        string
	Stdout, Stderr          io.Writer
}

// Provider transfers one Close obligation on success. Build requires admission
// of a detached planned record before reserving an attempt or running producers.
type Provider interface {
	Open(ctx context.Context, attemptDirectory string) (Inputs, error)
	Build(ctx context.Context, request BuildRequest, admit func(planned Record) error) (Inputs, error)
}
