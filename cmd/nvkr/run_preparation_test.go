// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

func TestLocalPreparationHelp(t *testing.T) {
	var out bytes.Buffer
	app := localPresentationTestApp(lifecycle.ExecuteLocal, &out, defaultRunPresentationServices())
	if err := app.RunContext(t.Context(), []string{"nvkr", "run", "local", "--help"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"linux/amd64", "linux/arm64", "refuse required source acquisition"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("local help missing %q: %s", want, out.String())
		}
	}
}

func TestLocalDryRunRefusesSourcePreparation(t *testing.T) {
	lifecycleCommandRepo(t)
	source, err := filepath.Abs("inputs/catalogs")
	if err != nil {
		t.Fatal(err)
	}
	for _, route := range []string{"explicit", "captured", "built-in", "composite"} {
		t.Run(route, func(t *testing.T) {
			args := nativePresentationArgs(t, "--dry-run", "--ui=plain")
			if err := os.CopyFS("catalogs", os.DirFS(source)); err != nil {
				t.Fatal(err)
			}
			d, err := lifecycle.LoadDefinition(t.Context(), "definition.yaml")
			if err != nil {
				t.Fatal(err)
			}
			d.Catalog.Base = "catalogs/nvke"
			raw, err := canonical.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile("definition.yaml", raw, 0o600); err != nil {
				t.Fatal(err)
			}
			switch route {
			case "captured":
				args = append(args, "--capture-inputs-root", ".")
			case "built-in":
				for i, arg := range args {
					if arg == "--environment" {
						args = append(args[:i], args[i+2:]...)
						break
					}
				}
			case "composite":
				digest, err := d.Digest()
				if err != nil {
					t.Fatal(err)
				}
				body := fmt.Sprintf("apiVersion: %s\nkind: %s\nmetadata: {name: preview}\nmembers:\n- {name: %s, definition: definition.yaml, digest: %s}\n",
					authored.CompositeAPIVersion, authored.CompositeKind, d.Metadata.Name, digest)
				if err := os.WriteFile("composite.yaml", []byte(body), 0o600); err != nil {
					t.Fatal(err)
				}
				for i, arg := range args {
					if arg == "--definition" {
						args[i+1] = "composite.yaml"
					}
				}
			}
			t.Setenv("PATH", "")
			var out bytes.Buffer
			execute := func(context.Context, *lifecycle.PreparedRun, lifecycle.LocalOptions) (*lifecycle.Run, error) {
				t.Fatal("source-dependent dry-run reached execution")
				return nil, nil
			}
			err = localPresentationTestApp(execute, &out, defaultRunPresentationServices()).RunContext(t.Context(), args)
			assertLifecycleCommandCode(t, err, e.CodeEngineCapability)
			if out.Len() != 0 {
				t.Fatalf("refused preparation emitted a partial preview: %s", out.String())
			}
			if _, err := os.Stat(".nvkr"); !os.IsNotExist(err) {
				t.Fatalf("refused preparation created Run storage: %v", err)
			}
		})
	}
}
