// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync/atomic"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/catalog"
	authored "github.com/dsx-ai-factory/nvkr/pkg/nvkr/definition"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/delivery"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/pipeline"
)

func TestNativePartialUsesOriginalFactoryOwner(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("native execution requires linux/amd64 or linux/arm64")
	}
	// The runtime fixture executes utility operations in a child test process,
	// without a container. Acquisition, scheduling, the original factory owner,
	// observation and record writing use production code; this tests their
	// connection, not container isolation or a source build.
	t.Chdir(t.TempDir())
	foreign := "amd64"
	if runtime.GOARCH == foreign {
		foreign = "arm64"
	}
	payload := []byte("#!/bin/sh\nprintf 'native " + runtime.GOARCH + " fixture\n'\n")
	foreignPayload := []byte("#!/bin/sh\nprintf 'foreign " + foreign + " fixture\n'\n")
	var nativeRequests, foreignRequests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+runtime.GOARCH {
			nativeRequests.Add(1)
			_, _ = w.Write(payload)
			return
		}
		foreignRequests.Add(1)
		http.Error(w, "foreign acquisition must be skipped", http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	// Trust only the fixture certificate for this serial test's real downloads.
	transport := server.Client().Transport.(*http.Transport).Clone()
	originalTransport := http.DefaultTransport
	http.DefaultTransport = transport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
		transport.CloseIdleConnections()
	})
	digest := pipeline.FileDigest(payload)
	stack, err := catalog.ApplyStack(&catalog.Catalog{Components: map[string]catalog.Component{
		"agent": {Platforms: []string{"linux/amd64", "linux/arm64"}, OutputType: "raw", Tag: "v1.0.0",
			ArtifactPath: "agent",
			Prebuilt: &catalog.Prebuilt{URL: server.URL + "/{{.Arch}}",
				Digests: map[string]string{runtime.GOARCH: digest, foreign: pipeline.FileDigest(foreignPayload)}, Evidence: &catalog.ExternalEvidence{None: true}}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	d := authored.Definition{APIVersion: DefinitionAPIVersion, Kind: DefinitionKind,
		Metadata: Metadata{Name: "native-owner"}, Catalog: Catalog{Base: "catalog"},
		Outputs: []DefinitionOutput{
			{Name: "amd64", Platform: "linux/amd64", Format: OutputExecutable, Components: []string{"agent"}},
			{Name: "arm64", Platform: "linux/arm64", Format: OutputExecutable, Components: []string{"agent"}},
		}}
	env := testEnvironment()
	env.Publication = nil
	env.UtilityPlatform = "linux/" + runtime.GOARCH
	env.UtilityContainers = map[string]string{"linux/amd64": env.UtilityContainer, "linux/arm64": env.UtilityContainer}
	plan, err := factory.Compile(t.Context(), d, env, stack, "test ("+repeat("a", 40)+")")
	if err != nil {
		t.Fatal(err)
	}
	run, err := PrepareRun(d, env, plan, "factory")
	if err != nil {
		t.Fatal(err)
	}
	prepared := &PreparedRun{plan: plan, run: run}
	tools := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("NVKR_OWNER_TEST_BINARY", executable)
	runtimeScript := fmt.Sprintf(`#!/bin/sh
case "$1" in
version) echo '{}'; exit 0;;
info) echo '{"ID":"fixture","OSType":"linux","Architecture":"%s"}'; exit 0;;
image) echo '{"Id":"sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb","Os":"linux","Architecture":"%s","RepoDigests":["%s"]}'; exit 0;;
rm) exit 0;;
run)
  while [ $# -gt 0 ]; do
    if [ "$1" = --node ]; then
      export NVKR_OWNER_UTILITY=1
      exec "$NVKR_OWNER_TEST_BINARY" -test.run '^TestNativeOwnerUtilityProcess$' -- "$2"
    fi
    shift
  done;;
esac
exit 91
`, runtime.GOARCH, runtime.GOARCH, env.UtilityContainer)
	for name, body := range map[string]string{
		"go.mod": "module fixture\n",
		"docker": runtimeScript,
		"go":     "#!/bin/sh\nwhile [ $# -gt 0 ]; do\n  if [ \"$1\" = -o ]; then\n    printf '#!/bin/sh\\nexit 92\\n' > \"$2\"\n    exit 0\n  fi\n  shift\ndone\nexit 93\n",
	} {
		if err := os.WriteFile(filepath.Join(tools, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// This fixture chooses the helper's compiled mount location as its public
	// attempt directory. ExecuteLocal owns admission, workspace creation,
	// factory execution and observation; no files are copied between workspaces.
	result, err := ExecuteLocal(t.Context(), prepared, LocalOptions{
		NativeOnly: true, AttemptsRoot: ".nvkr", RunnerSource: tools,
		Runtime: filepath.Join(tools, "docker"), Go: filepath.Join(tools, "go"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != RunPartial || result.ContentSubject != "" || !reflect.DeepEqual(result.Expected, run.Expected) || result.PlanDigest != run.PlanDigest {
		t.Fatalf("original owner changed full Run requirements: %+v", result)
	}
	if len(result.Observed) != 1 || result.Observed[0].Name != runtime.GOARCH || result.Observed[0].Digest == "" {
		t.Fatalf("native payload not observed exactly: %+v", result.Observed)
	}
	if nativeRequests.Load() == 0 || foreignRequests.Load() != 0 {
		t.Fatalf("acquisitions native=%d foreign=%d", nativeRequests.Load(), foreignRequests.Load())
	}
	directory := LocalAttemptDirectory(".nvkr", run.Attempt)
	foreignMember := ""
	for _, required := range run.Expected {
		if required.Name == foreign {
			foreignMember = required.MemberArtifactID
		}
	}
	if foreignMember == "" {
		t.Fatal("fixture has no foreign required output")
	}
	checkedForeign := 0
	for _, artifact := range plan.Graph.Artifacts {
		if artifact.ID == foreignMember && artifact.Path != "" {
			checkedForeign++
			path, err := lifecycleArtifactPath(artifact.Path, directory)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("foreign artifact %s retained: %v", artifact.ID, err)
			}
		}
	}
	if checkedForeign == 0 {
		t.Fatal("fixture checked no foreign artifact paths")
	}
	expectedPayload := filepath.Join(t.TempDir(), "agent")
	if err := os.WriteFile(expectedPayload, payload, 0o755); err != nil {
		t.Fatal(err)
	}
	expected, err := delivery.BuildBinaryBundle(t.Context(), filepath.Join(t.TempDir(), "bundle"), delivery.BinaryBundleRequest{
		OS: "linux", Arch: runtime.GOARCH, Purpose: runtime.GOARCH,
		Files: []delivery.BinaryFileInput{{Name: "agent", Path: expectedPayload, InstallPath: "/usr/local/bin/agent", Mode: 0o755}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Lifecycle observes the payload manifest, not the containing layout index.
	expectedPayloadDescriptor, err := delivery.PayloadDescriptor(t.Context(), expected.LayoutPath)
	if err != nil {
		t.Fatal(err)
	}
	observed := result.Observed[0]
	if observed.Digest != expectedPayloadDescriptor.Digest || observed.Kind != OutputExecutable || !reflect.DeepEqual(observed.Components, []string{"agent"}) {
		t.Fatalf("observed package does not contain the native fixture: %+v; expected %s", observed, expectedPayloadDescriptor.Digest)
	}
	view, err := InspectRun(t.Context(), filepath.Join(directory, "lifecycle.json"))
	if err != nil || view.Status != RunPartial || !view.RecordAvailable {
		t.Fatalf("persisted partial inspection: %+v, %v", view, err)
	}
	raw, err := os.ReadFile(filepath.Join(directory, "lifecycle.json"))
	if err != nil {
		t.Fatal(err)
	}
	var persisted Run
	if err := canonical.UnmarshalExact(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.ContentSubject != "" || !reflect.DeepEqual(persisted.Expected, run.Expected) ||
		!reflect.DeepEqual(persisted.Observed, result.Observed) || persisted.PlanDigest != run.PlanDigest {
		t.Fatal("persisted record changed requirements, observations or identity")
	}
}

func TestNativeOwnerUtilityProcess(t *testing.T) {
	if os.Getenv("NVKR_OWNER_UTILITY") != "1" {
		return
	}
	plan, err := factory.LoadPlanContext(t.Context(), ".nvkr/factory/.runner/plan.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := factory.ExecuteNode(t.Context(), plan, os.Args[len(os.Args)-1], os.Stdout, os.Stderr); err != nil {
		t.Fatal(err)
	}
}
