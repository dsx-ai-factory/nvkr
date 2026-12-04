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
	ErrByteBudget          = &Refusal{"kubeconfig byte budget"}
	ErrUnsupportedPlatform = &Refusal{"private conformance kubeconfig admission requires Linux or macOS"}
	ErrInvalidYAML         = &Refusal{"invalid private kubeconfig YAML"}
	ErrAmbiguous           = &Refusal{"ambiguous private kubeconfig"}
	ErrExternalReferences  = &Refusal{"kubeconfig requires embedded credentials without external files or plugins"}
	ErrContext             = &Refusal{"single exact kubeconfig context required"}
	ErrTarget              = &Refusal{"kubeconfig requires exact TLS target and one embedded authentication method"}
	ErrMultipleAuth        = &Refusal{"kubeconfig has multiple authentication methods"}
	ErrPreferences         = &Refusal{"kubeconfig preferences unsupported"}
)

// Open holds the private kubeconfig at path. The file must be an owner-only
// regular file within MaxBytes and, when digest is nonempty, match it.
func Open(ctx context.Context, path, digest string) (*heldfile.File, error) {
	return openPrivate(ctx, path, digest)
}

// Read returns the held kubeconfig bytes within the profile's byte budget.
// Callers map read errors to their own codes.
func Read(ctx context.Context, f *heldfile.File) ([]byte, error) {
	return f.ReadAllContext(ctx, MaxBytes)
}

// Check validates raw against the profile for context want. It is the
// structural admission: embedded data is not decoded. Open and Read enforce
// MaxBytes; Check assumes its caller has already bounded the input.
func Check(raw []byte, want string) error {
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
