// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/lifecycle"
)

func TestLocalPreviewHelpDisclosesPreparation(t *testing.T) {
	var out bytes.Buffer
	app := localPresentationTestApp(lifecycle.ExecuteLocal, &out, defaultRunPresentationServices())
	if err := app.RunContext(t.Context(), []string{"nvkr", "run", "local", "--help"}); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--dry-run", "--native-only"} {
		found := false
		for _, line := range strings.Split(out.String(), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), flag+" ") {
				found = strings.Contains(line, "input preparation may fetch sources and create temporary Git stores")
			}
		}
		if !found {
			t.Fatalf("%s help omits source preparation: %s", flag, out.String())
		}
	}
}

func TestLocalDryRunAttemptsPinSetAcquisitionBeforePreview(t *testing.T) {
	lifecycleCommandRepo(t)
	catalogPath, err := filepath.Abs("inputs/catalogs/nvke")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		native bool
	}{
		{"full preview", false},
		{"native preview", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.native && (runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64")) {
				t.Skip("native-only preview requires linux/amd64 or linux/arm64")
			}
			root := t.TempDir()
			definition := fmt.Sprintf(`apiVersion: nvkr.dev/definition/v5
kind: Definition
metadata: {name: preview-preparation}
catalog: {base: %q}
outputs:
- {name: cli, platform: linux/%s, format: executable, components: [nvkectl]}
`, catalogPath, runtime.GOARCH)
			definitionPath := filepath.Join(root, "definition.yaml")
			if err := os.WriteFile(definitionPath, []byte(definition), 0o600); err != nil {
				t.Fatal(err)
			}
			environment := fmt.Sprintf(`apiVersion: nvkr.dev/environment/v1
kind: Environment
metadata: {name: preview-preparation}
utilityPlatform: linux/%s
utilityContainer: golang@sha256:%s
toolchainAccess:
  publicRoots: [docker.io/library/golang]
`, runtime.GOARCH, strings.Repeat("1", 64))
			environmentPath := filepath.Join(root, "environment.yaml")
			if err := os.WriteFile(environmentPath, []byte(environment), 0o600); err != nil {
				t.Fatal(err)
			}
			log := filepath.Join(root, "git.log")
			t.Setenv("NVKR_TEST_GIT_LOG", log)
			t.Setenv("PATH", root)
			// Observe acquisition, then fail before any network access. No producer
			// execution or attempt storage may precede pin-set authentication.
			wrapper := `#!/bin/sh
repo=
while [ "$#" -gt 0 ]; do
  case "$1" in
    -C) repo="$2"; shift ;;
    init|fetch)
      [ -d "$repo" ] || exit 2
      printf '%s %s\n' "$1" "$repo" >> "$NVKR_TEST_GIT_LOG"
      [ "$1" = init ] && exit 0
      echo 'synthetic pin-set acquisition refusal' >&2
      exit 1 ;;
  esac
  shift
done
exit 2
`
			if err := os.WriteFile(filepath.Join(root, "git"), []byte(wrapper), 0o700); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			execute := func(context.Context, *lifecycle.PreparedRun, lifecycle.LocalOptions) (*lifecycle.Run, error) {
				t.Fatal("failed pin-set preparation reached execution")
				return nil, nil
			}
			app := localPresentationTestApp(execute, &out, defaultRunPresentationServices())
			attempts := filepath.Join(root, "attempts")
			args := []string{"nvkr", "run", "local", "--definition", definitionPath,
				"--environment", environmentPath, "--attempt", "preview", "--attempts-root", attempts, "--dry-run", "--ui=plain"}
			if tc.native {
				args = append(args, "--native-only")
			}
			err := app.RunContext(t.Context(), args)
			assertLifecycleCommandCode(t, err, e.CodeFetchFailed)
			if !strings.Contains(err.Error(), "synthetic pin-set acquisition refusal") || out.Len() != 0 {
				t.Fatalf("wrong preparation refusal: %v, output %q", err, out.String())
			}
			raw, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
			if len(lines) != 2 || !strings.HasPrefix(lines[0], "init ") || !strings.HasPrefix(lines[1], "fetch ") {
				t.Fatalf("expected temporary Git initialization followed by acquisition: %s", raw)
			}
			store := strings.TrimPrefix(lines[0], "init ")
			if lines[1] != "fetch "+store || !strings.HasPrefix(filepath.Base(store), "nvkr-pin-tree-") {
				t.Fatalf("acquisition did not use the temporary pin store: %s", raw)
			}
			for _, path := range []string{store, attempts} {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("failed preparation retained %s: %v", path, err)
				}
			}
		})
	}
}
