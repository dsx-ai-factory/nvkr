// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package kubeprofile owns the self-contained static kubeconfig profile: one
// exact context, an https server with embedded CA data, and exactly one
// embedded authentication method. No external files, plugins, proxies or TLS
// bypass are admitted. Callers map the package's refusals to their own codes.
package kubeprofile

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
	"sigs.k8s.io/yaml"
)

// MaxBytes is the largest kubeconfig the profile admits.
const MaxBytes = 1 << 20

// Refusal is a stable, comparable reason a kubeconfig is outside the profile.
type Refusal struct{ Reason string }

func (r *Refusal) Error() string { return r.Reason }

var (
	ErrNotPrivate          = &Refusal{"kubeconfig must be an owner-only regular file"}
	ErrUnpinned            = &Refusal{"kubeconfig requires an exact digest pin"}
	ErrByteBudget          = &Refusal{"kubeconfig byte budget"}
	ErrUnsupportedPlatform = &Refusal{"private conformance kubeconfig admission requires Linux or macOS"}
	ErrInvalidYAML         = &Refusal{"invalid private kubeconfig YAML"}
	ErrAmbiguous           = &Refusal{"ambiguous private kubeconfig"}
	ErrExternalReferences  = &Refusal{"kubeconfig requires embedded credentials without external files or plugins"}
	ErrContext             = &Refusal{"single exact kubeconfig context required"}
	ErrTarget              = &Refusal{"kubeconfig requires exact TLS target and one embedded authentication method"}
	ErrMultipleAuth        = &Refusal{"kubeconfig has multiple authentication methods"}
	ErrPreferences         = &Refusal{"kubeconfig preferences unsupported"}
	ErrUnadmitted          = &Refusal{"kubeconfig was not admitted"}
)

// Stage identifies the boundary that refused admission.
type Stage string

const (
	StageOpen    Stage = "open"
	StageRead    Stage = "read"
	StageProfile Stage = "profile"
)

// AdmissionError preserves the failed stage and its cause for caller-specific
// error mapping. Error reports only the original cause.
type AdmissionError struct {
	Stage Stage
	Err   error
}

func (e *AdmissionError) Error() string { return e.Err.Error() }
func (e *AdmissionError) Unwrap() error { return e.Err }

// Admission holds the exact pinned file and bytes that passed the static
// profile. Only Admit populates its private state. The caller must Close it.
type Admission struct {
	file *heldfile.File
	raw  []byte
}

// Bytes returns a defensive copy of the admitted bytes.
func (a *Admission) Bytes() []byte {
	if a == nil {
		return nil
	}
	return bytes.Clone(a.raw)
}

// Close releases the held file. It is safe to call more than once or on nil.
func (a *Admission) Close() error {
	if a == nil {
		return nil
	}
	return a.file.Close()
}

// Admit opens an owner-only regular file whose final path component is not a
// symlink, enforces MaxBytes and an exact digest pin, then reads and checks
// those held bytes for context want. No admission is returned unless every
// stage succeeds.
func Admit(ctx context.Context, path, digest, want string) (*Admission, error) {
	f, err := open(ctx, path, digest)
	if err != nil {
		return nil, &AdmissionError{Stage: StageOpen, Err: err}
	}
	return admitHeld(ctx, f, want)
}

// admitHeld takes ownership of f, including on failure.
func admitHeld(ctx context.Context, f *heldfile.File, want string) (*Admission, error) {
	raw, err := read(ctx, f)
	if err != nil {
		_ = f.Close()
		return nil, &AdmissionError{Stage: StageRead, Err: err}
	}
	if err := check(raw, want); err != nil {
		_ = f.Close()
		return nil, &AdmissionError{Stage: StageProfile, Err: err}
	}
	return &Admission{file: f, raw: raw}, nil
}

func open(ctx context.Context, path, digest string) (*heldfile.File, error) {
	if !canonical.IsDigest(digest) {
		return nil, ErrUnpinned
	}
	return openPrivate(ctx, path, digest)
}

func read(ctx context.Context, f *heldfile.File) ([]byte, error) {
	return f.ReadAllContext(ctx, MaxBytes)
}

// check is structural only: embedded data is not decoded. Admission bounds and
// authenticates the bytes before reaching this private step.
func check(raw []byte, want string) error {
	return decode(raw, want)
}

type document struct {
	APIVersion  string          `json:"apiVersion"`
	Kind        string          `json:"kind"`
	Current     string          `json:"current-context"`
	Preferences json.RawMessage `json:"preferences"`
	Clusters    []struct {
		Name    string `json:"name"`
		Cluster struct {
			Server  string `json:"server"`
			CA      string `json:"certificate-authority-data"`
			TLSName string `json:"tls-server-name"`
		} `json:"cluster"`
	} `json:"clusters"`
	Users []struct {
		Name string `json:"name"`
		User struct {
			Token       string `json:"token"`
			Certificate string `json:"client-certificate-data"`
			Key         string `json:"client-key-data"`
		} `json:"user"`
	} `json:"users"`
	Contexts []struct {
		Name    string `json:"name"`
		Context struct {
			Cluster   string `json:"cluster"`
			User      string `json:"user"`
			Namespace string `json:"namespace"`
		} `json:"context"`
	} `json:"contexts"`
}

// Connection is the transport data projected from an admitted kubeconfig.
type Connection struct {
	Server, CA, TLSName, Token, Certificate, Key string
}

// Connection projects only the bytes retained by a successful admission.
func (a *Admission) Connection() (Connection, error) {
	if a == nil || a.file == nil || len(a.raw) == 0 {
		return Connection{}, ErrUnadmitted
	}
	var config document
	if err := yaml.UnmarshalStrict(a.raw, &config); err != nil {
		return Connection{}, err
	}
	if len(config.Clusters) != 1 || len(config.Users) != 1 {
		return Connection{}, ErrContext
	}
	c, u := config.Clusters[0].Cluster, config.Users[0].User
	return Connection{Server: c.Server, CA: c.CA, TLSName: c.TLSName, Token: u.Token, Certificate: u.Certificate, Key: u.Key}, nil
}

// Kubeconfig syntax is owned by the established sigs.k8s.io/yaml decoder.
// This deliberately narrow profile admits only self-contained static
// credentials; client-go owns connection semantics.
func decode(raw []byte, want string) error {
	var config document
	doc, err := yaml.YAMLToJSONStrict(raw)
	if err != nil {
		return ErrInvalidYAML
	}
	if err = canonical.ValidateJSONDocument(doc); err != nil {
		return ErrAmbiguous
	}
	d := json.NewDecoder(bytes.NewReader(doc))
	d.DisallowUnknownFields()
	if err = d.Decode(&config); err != nil {
		return ErrExternalReferences
	}
	if config.APIVersion != "v1" || config.Kind != "Config" || config.Current != want || len(config.Clusters) != 1 || len(config.Users) != 1 || len(config.Contexts) != 1 {
		return ErrContext
	}
	c, u, x := config.Clusters[0], config.Users[0], config.Contexts[0]
	if x.Name != want || x.Context.Cluster != c.Name || x.Context.User != u.Name || !strings.HasPrefix(c.Cluster.Server, "https://") || c.Cluster.CA == "" || ((u.User.Token == "") == (u.User.Certificate == "" || u.User.Key == "")) {
		return ErrTarget
	}
	if u.User.Token != "" && (u.User.Certificate != "" || u.User.Key != "") {
		return ErrMultipleAuth
	}
	if len(config.Preferences) > 0 && string(config.Preferences) != "{}" && string(config.Preferences) != "null" {
		return ErrPreferences
	}
	return nil
}
