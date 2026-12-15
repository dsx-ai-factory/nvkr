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
	Standard   bool
	Module     *releaseDependencyModule
}

type releaseDependencyModule struct {
	Path string
}

// Exact module paths in the release graph, including platform-specific imports.
// client-go and oauth2 are admitted by ADR-29 §3; the cloud publication SDK and
// diagnostic demo module are deliberately absent.
var allowedReleaseModules = map[string]bool{
	"filippo.io/edwards25519":                                       true,
	"github.com/Masterminds/semver/v3":                              true,
	"github.com/aws/aws-sdk-go-v2":                                  true,
	"github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream":         true,
	"github.com/aws/aws-sdk-go-v2/credentials":                      true,
	"github.com/aws/aws-sdk-go-v2/internal/configsources":           true,
	"github.com/aws/aws-sdk-go-v2/internal/endpoints/v2":            true,
	"github.com/aws/aws-sdk-go-v2/internal/v4a":                     true,
	"github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding": true,
	"github.com/aws/aws-sdk-go-v2/service/internal/checksum":        true,
	"github.com/aws/aws-sdk-go-v2/service/internal/presigned-url":   true,
	"github.com/aws/aws-sdk-go-v2/service/internal/s3shared":        true,
	"github.com/aws/aws-sdk-go-v2/service/s3":                       true,
	"github.com/aws/aws-sdk-go-v2/service/sts":                      true,
	"github.com/aws/smithy-go":                                      true,
	"github.com/cenkalti/backoff/v5":                                true,
	"github.com/cpuguy83/go-md2man/v2":                              true,
	"github.com/davecgh/go-spew":                                    true,
	"github.com/distribution/reference":                             true,
	"github.com/docker/cli":                                         true,
	"github.com/docker/docker-credential-helpers":                   true,
	"github.com/dsx-ai-factory/nvke/release":                        true,
	"github.com/dsx-ai-factory/nvkr":                                true,
	"github.com/fxamacker/cbor/v2":                                  true,
	"github.com/gdamore/encoding":                                   true,
	"github.com/gdamore/tcell/v2":                                   true,
	"github.com/go-logr/logr":                                       true,
	"github.com/google/go-containerregistry":                        true,
	"github.com/json-iterator/go":                                   true,
	"github.com/klauspost/compress":                                 true,
	"github.com/lucasb-eyer/go-colorful":                            true,
	"github.com/moby/sys/mountinfo":                                 true,
	"github.com/modern-go/concurrent":                               true,
	"github.com/modern-go/reflect2":                                 true,
	"github.com/munnerz/goautoneg":                                  true,
	"github.com/opencontainers/go-digest":                           true,
	"github.com/opencontainers/image-spec":                          true,
	"github.com/rivo/tview":                                         true,
	"github.com/rivo/uniseg":                                        true,
	"github.com/russross/blackfriday/v2":                            true,
	"github.com/santhosh-tekuri/jsonschema/v6":                      true,
	"github.com/secure-systems-lab/go-securesystemslib":             true,
	"github.com/sigstore/protobuf-specs":                            true,
	"github.com/sigstore/sigstore":                                  true,
	"github.com/sigstore/sigstore-go":                               true,
	"github.com/sirupsen/logrus":                                    true,
	"github.com/theupdateframework/go-tuf/v2":                       true,
	"github.com/urfave/cli/v2":                                      true,
	"github.com/x448/float16":                                       true,
	"github.com/xrash/smetrics":                                     true,
	"github.com/youmark/pkcs8":                                      true,
	"go.yaml.in/yaml/v2":                                            true,
	"go.yaml.in/yaml/v3":                                            true,
	"golang.org/x/crypto":                                           true,
	"golang.org/x/mod":                                              true,
	"golang.org/x/net":                                              true,
	"golang.org/x/oauth2":                                           true,
	"golang.org/x/sync":                                             true,
	"golang.org/x/sys":                                              true,
	"golang.org/x/term":                                             true,
	"golang.org/x/text":                                             true,
	"golang.org/x/time":                                             true,
	"google.golang.org/genproto/googleapis/api":                     true,
	"google.golang.org/protobuf":                                    true,
	"gopkg.in/inf.v0":                                               true,
	"k8s.io/api":                                                    true,
	"k8s.io/apimachinery":                                           true,
	"k8s.io/client-go":                                              true,
	"k8s.io/klog/v2":                                                true,
	"k8s.io/kube-openapi":                                           true,
	"k8s.io/utils":                                                  true,
	"oras.land/oras-go/v2":                                          true,
	"sigs.k8s.io/json":                                              true,
	"sigs.k8s.io/randfill":                                          true,
	"sigs.k8s.io/structured-merge-diff/v6":                          true,
	"sigs.k8s.io/yaml":                                              true,
}

func validateReleaseDependencies(dependencies []releaseDependency) error {
	for _, dependency := range dependencies {
		if dependency.Standard {
			continue
		}
		if dependency.Module == nil || dependency.Module.Path == "" {
			return fmt.Errorf("release dependency %s has no module identity", dependency.ImportPath)
		}
		if !allowedReleaseModules[dependency.Module.Path] {
			return fmt.Errorf("release dependency %s uses unapproved module %q; review the dependency boundary and add its exact module path to allowedReleaseModules in demo_test.go", dependency.ImportPath, dependency.Module.Path)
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

func TestReleaseDependencyBoundaryImportGraph(t *testing.T) {
	dependency := func(module, path string, imports ...string) releaseDependency {
		return releaseDependency{ImportPath: path, Imports: imports, Module: &releaseDependencyModule{Path: module}}
	}
	allowed := []releaseDependency{
		dependency("github.com/dsx-ai-factory/nvkr", "github.com/dsx-ai-factory/nvkr/cmd/nvkr", "k8s.io/client-go/rest"),
		dependency("k8s.io/client-go", "k8s.io/client-go/rest", "k8s.io/client-go/transport"),
		dependency("k8s.io/client-go", "k8s.io/client-go/transport", "golang.org/x/oauth2"),
		dependency("golang.org/x/oauth2", "golang.org/x/oauth2", "golang.org/x/oauth2/internal"),
		dependency("golang.org/x/oauth2", "golang.org/x/oauth2/internal"),
	}
	for _, tc := range []struct {
		name       string
		additional releaseDependency
		wantError  string
	}{
		{name: "client-go transport and oauth2 internals"},
		{name: "standard library", additional: releaseDependency{ImportPath: "net/http", Standard: true}},
		{name: "missing module identity", additional: releaseDependency{ImportPath: "example.test/helper"}, wantError: "has no module identity"},
		{name: "unknown third-party module", additional: dependency("example.test/helper", "example.test/helper/subpackage"), wantError: `unapproved module "example.test/helper"; review the dependency boundary and add its exact module path to allowedReleaseModules in demo_test.go`},
		{name: "nested module outside allowlist", additional: dependency("k8s.io/client-go/extra", "k8s.io/client-go/extra"), wantError: `unapproved module "k8s.io/client-go/extra"`},
		{name: "direct CLI import", additional: dependency("github.com/dsx-ai-factory/nvkr", "github.com/dsx-ai-factory/nvkr/cmd/nvkr", "golang.org/x/oauth2"), wantError: "outside client-go"},
		{name: "other transitive importer", additional: dependency("golang.org/x/net", "golang.org/x/net/http2", "golang.org/x/oauth2/google"), wantError: "outside client-go"},
		{name: "client-go lookalike", additional: dependency("k8s.io/client-go-extra", "k8s.io/client-go-extra", "golang.org/x/oauth2"), wantError: `unapproved module "k8s.io/client-go-extra"`},
		{name: "oauth2 lookalike", additional: dependency("golang.org/x/oauth2-extra", "golang.org/x/oauth2-extra", "golang.org/x/oauth2/internal"), wantError: `unapproved module "golang.org/x/oauth2-extra"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			graph := append([]releaseDependency{}, allowed...)
			if tc.additional.ImportPath != "" {
				graph = append(graph, tc.additional)
			}
			err := validateReleaseDependencies(graph)
			if tc.wantError == "" && err != nil {
				t.Fatal(err)
			}
			if tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("dependency boundary error=%v, want %q", err, tc.wantError)
			}
		})
	}
	for _, excluded := range []string{"cloud.google.com/go", "google.golang.org/api", "google.golang.org/grpc", "go.opentelemetry.io", "github.com/googleapis", "github.com/google/s2a-go", "github.com/dsx-ai-factory/nvkr/demos/nvke", "github.com/spiffe"} {
		for _, suffix := range []string{"", "/subpackage"} {
			t.Run(excluded+suffix, func(t *testing.T) {
				if err := validateReleaseDependencies([]releaseDependency{dependency(excluded, excluded+suffix)}); err == nil || !strings.Contains(err.Error(), "unapproved module") {
					t.Fatalf("diagnostic or cloud dependency error=%v, want unapproved module", err)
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
