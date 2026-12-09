// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package demo_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/ownedcmd"
)

func TestExternalModuleAndReleaseDependencyBoundary(t *testing.T) {
	repo, err := filepath.Abs("../../../../..")
	if err != nil {
		t.Fatal(err)
	}
	version, err := os.ReadFile(filepath.Join(repo, ".go-version"))
	if err != nil {
		t.Fatal(err)
	}
	consumer := t.TempDir()
	module := "module example.test/demo-consumer\n\ngo " + strings.TrimSpace(string(version)) + "\n\nrequire github.com/dsx-ai-factory/nvkr v0.0.0\nreplace github.com/dsx-ai-factory/nvkr => " + strconv.Quote(repo) + "\n"
	module += "require github.com/dsx-ai-factory/nvkr/demos/nvke v0.0.0\nreplace github.com/dsx-ai-factory/nvkr/demos/nvke => " + strconv.Quote(filepath.Join(repo, "demos/nvke")) + "\n"
	if err := os.WriteFile(filepath.Join(consumer, "go.mod"), []byte(module), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(consumer, "demo_test.go"), []byte(consumerTest), 0600); err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		name, directory string
		arguments       []string
	}{
		{"external consumer", consumer, []string{"test", "-mod=mod", "-count=1", "."}},
		// Keep the cloud SDK out of the release CLI and outcome packages (only
		// cmd/nvkr-results-publish links it), allowing oauth2 solely through
		// client-go's Kubernetes transport.
		{"release dependencies", repo, []string{"list", "-deps", "-json", "./cmd/nvkr", "./pkg/nvkr/resultspublish", "./pkg/nvkr/qualificationoutcome"}},
	} {
		t.Run(check.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			command := exec.CommandContext(ctx, "go", check.arguments...)
			command.Dir = check.directory
			command.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOENV=off", "GOWORK=off", "GOPROXY=off", "GOSUMDB=off", "GOFLAGS=")
			var output bytes.Buffer
			command.Stdout, command.Stderr = &output, &output
			err := ownedcmd.Run(ctx, command)
			if err != nil {
				if strings.Contains(output.String(), "module lookup disabled by GOPROXY=off") {
					t.Fatalf("%s: offline module cache is incomplete; run `make -C demos/nvke test-deps` from the repository root before direct go test: %v\n%s", check.name, err, output.String())
				}
				t.Fatalf("%s: %v\n%s", check.name, err, output.String())
			}
			if check.name == "release dependencies" {
				var dependencies []releaseDependency
				decoder := json.NewDecoder(&output)
				for {
					var dependency releaseDependency
					if err := decoder.Decode(&dependency); errors.Is(err, io.EOF) {
						break
					} else if err != nil {
						t.Fatalf("decode release dependency graph: %v", err)
					}
					dependencies = append(dependencies, dependency)
				}
				if err := validateReleaseDependencies(dependencies); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

type releaseDependency struct {
	ImportPath string
	Imports    []string
}

func validateReleaseDependencies(dependencies []releaseDependency) error {
	for _, dependency := range dependencies {
		for _, excluded := range []string{"github.com/dsx-ai-factory/nvkr/demos/nvke", "github.com/spiffe", "google.golang.org/grpc", "cloud.google.com/go", "google.golang.org/api", "go.opentelemetry.io", "github.com/googleapis", "github.com/google/s2a-go"} {
			if withinImportPath(dependency.ImportPath, excluded) {
				return fmt.Errorf("release CLI or outcome packages import diagnostic or cloud dependency %s", dependency.ImportPath)
			}
		}
		for _, imported := range dependency.Imports {
			// Internal oauth2 edges are necessary, but every entry from outside
			// oauth2 must come from client-go, even if another allowed path exists.
			if withinImportPath(imported, "golang.org/x/oauth2") && !withinImportPath(dependency.ImportPath, "k8s.io/client-go") && !withinImportPath(dependency.ImportPath, "golang.org/x/oauth2") {
				return fmt.Errorf("release dependency %s imports %s outside client-go", dependency.ImportPath, imported)
			}
		}
	}
	return nil
}

func withinImportPath(path, root string) bool {
	return path == root || strings.HasPrefix(path, root+"/")
}

func TestReleaseDependencyImportGraph(t *testing.T) {
	allowed := []releaseDependency{
		{ImportPath: "github.com/dsx-ai-factory/nvkr/cmd/nvkr", Imports: []string{"k8s.io/client-go/rest"}},
		{ImportPath: "k8s.io/client-go/rest", Imports: []string{"k8s.io/client-go/transport"}},
		{ImportPath: "k8s.io/client-go/transport", Imports: []string{"golang.org/x/oauth2"}},
		{ImportPath: "golang.org/x/oauth2", Imports: []string{"golang.org/x/oauth2/internal"}},
		{ImportPath: "golang.org/x/oauth2/internal"},
	}
	for _, tc := range []struct {
		name       string
		additional releaseDependency
		wantError  bool
	}{
		{name: "client-go transport and oauth2 internals"},
		{name: "direct CLI import", additional: releaseDependency{ImportPath: "github.com/dsx-ai-factory/nvkr/cmd/nvkr", Imports: []string{"golang.org/x/oauth2"}}, wantError: true},
		{name: "other transitive importer", additional: releaseDependency{ImportPath: "example.test/helper", Imports: []string{"golang.org/x/oauth2/google"}}, wantError: true},
		{name: "client-go lookalike", additional: releaseDependency{ImportPath: "k8s.io/client-go-extra", Imports: []string{"golang.org/x/oauth2"}}, wantError: true},
		{name: "oauth2 lookalike", additional: releaseDependency{ImportPath: "golang.org/x/oauth2-extra", Imports: []string{"golang.org/x/oauth2/internal"}}, wantError: true},
		{name: "unrelated module name", additional: releaseDependency{ImportPath: "example.test/helper", Imports: []string{"golang.org/x/oauth2-extra"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			graph := append([]releaseDependency{}, allowed...)
			if tc.additional.ImportPath != "" {
				graph = append(graph, tc.additional)
			}
			if err := validateReleaseDependencies(graph); (err != nil) != tc.wantError {
				t.Fatalf("dependency boundary error=%v, wantError=%t", err, tc.wantError)
			}
		})
	}
	for _, excluded := range []string{"cloud.google.com/go", "google.golang.org/api", "google.golang.org/grpc", "go.opentelemetry.io", "github.com/googleapis", "github.com/google/s2a-go", "github.com/dsx-ai-factory/nvkr/demos/nvke", "github.com/spiffe"} {
		for _, suffix := range []string{"", "/subpackage"} {
			t.Run(excluded+suffix, func(t *testing.T) {
				if err := validateReleaseDependencies([]releaseDependency{{ImportPath: excluded + suffix}}); err == nil {
					t.Fatal("diagnostic or cloud dependency accepted")
				}
			})
		}
	}
}

const consumerTest = `package consumer

import (
	"context"
	"errors"
	"testing"
	"github.com/dsx-ai-factory/nvkr/demos/nvke/pkg/nvkr/demo"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestNoWorkAdmission(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context()); cancel()
	called := false
	use := func(context.Context, *demo.Site) error { called = true; return nil }
	for _, tc := range []struct { name string; call func() error; code e.Code }{
		{"nil context", func() error { return demo.WithSite(nil, demo.Config{}, use) }, e.CodeUsage},
		{"nil callback", func() error { return demo.WithSite(t.Context(), demo.Config{}, nil) }, e.CodeUsage},
		{"canceled", func() error { return demo.WithSite(canceled, demo.Config{}, use) }, e.CodeTimeout},
		{"zero site", func() error { _, err := new(demo.Site).Kubeconfig(t.Context()); return err }, e.CodeUsage},
		{"zero tenant", func() error { return new(demo.Tenant).Delete(t.Context()) }, e.CodeUsage},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != tc.code {
				t.Fatalf("unexpected admission: %v", err)
			}
		})
	}
	if called { t.Fatal("invalid admission reached the deployment callback") }
}
`
