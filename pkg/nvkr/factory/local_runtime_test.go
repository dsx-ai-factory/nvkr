// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Scripted process boundaries exercise orchestration and argument/environment
// contracts; these tests do not claim a real Go build or container execution.
func TestPrepareLocalRunnersBindsPlatformAndExactPlan(t *testing.T) {
	plan := githubTestPlan(t)
	root := t.TempDir()
	t.Chdir(root)
	compiler := filepath.Join(root, "compiler")
	script := `#!/bin/sh
[ "$1" = build ] && [ "$2" = -trimpath ] && [ "$3" = -ldflags ] && [ "$5" = -o ] && [ "$7" = ./cmd/nvkr ] || exit 91
[ "$GOOS" = linux ] && [ "$CGO_ENABLED" = 0 ] || exit 92
printf '%s/%s/%s\n' "$GOOS" "$GOARCH" "$CGO_ENABLED" > "$6"
`
	if err := os.WriteFile(compiler, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	options := withLocalDefaults(LocalRunOptions{Workspace: ".nvkr/test", RunnerSource: root, Go: compiler})
	runners, err := prepareLocalRunners(t.Context(), plan, options, []string{"linux/amd64", "linux/arm64"})
	if err != nil {
		t.Fatal(err)
	}
	for platform, path := range runners {
		raw, err := os.ReadFile(path)
		if err != nil || string(raw) != platform+"/0\n" {
			t.Fatalf("runner %s = %q, %v", platform, raw, err)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o555 {
			t.Fatalf("runner protection: %v, %v", info, err)
		}
	}
	if len(runners) != 2 {
		t.Fatalf("runners = %v", runners)
	}
	raw, err := os.ReadFile(filepath.Join(options.Workspace, localPlanPath))
	if err != nil {
		t.Fatal(err)
	}
	want, err := canonical.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	_, expanded, err := DecodePackedPlanContext(t.Context(), raw)
	if err != nil || !bytes.Equal(expanded, want) ||
		!bytes.Contains(raw, []byte(`"storage":"nvkr-plan-packed-v1"`)) {
		t.Fatal("runner carrier differs from exact compiled Plan", err)
	}
	entries, err := os.ReadDir(filepath.Join(options.Workspace, ".runner"))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("staging files leaked: %v", entries)
	}
}

func TestLocalFactoryContainerArgumentsAndCleanup(t *testing.T) {
	plan := githubTestPlan(t)
	node := planNode(plan, "package/worker")
	root := t.TempDir()
	runtime := filepath.Join(root, "docker")
	log := filepath.Join(root, "calls")
	t.Setenv("NVKR_TEST_RUNTIME_LOG", log)
	if err := os.WriteFile(runtime, []byte("#!/bin/sh\nprintf '%s\\n' \"CALL\" \"$@\" >> \"$NVKR_TEST_RUNTIME_LOG\"\n"+preparedUtilityRuntimeProtocol(node, "docker")), 0o755); err != nil {
		t.Fatal(err)
	}
	options := withLocalDefaults(LocalRunOptions{Workspace: filepath.Join(root, "workspace"), Runtime: runtime})
	err := executeLocalFactoryNode(t.Context(), plan, node, options, nil)
	assertFactoryErrorCode(t, err, e.CodeEngineCapability)
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Fatal("missing runner launched runtime")
	}
	if err := executeLocalFactoryNode(t.Context(), plan, node, options, map[string]string{"linux/amd64": "runner"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"CALL\nrun\n--pull=never\n--rm\n--name\n", "--network\nnone\n--platform\nlinux/amd64\n", "-v\n" + options.Workspace + ":/workspace/.nvkr/factory\n", "-w\n/workspace\n", node.Container + "\n", "/workspace/.nvkr/factory/.runner/nvkr-exec-amd64\nfactory\nexecute-node\n", "--plan\n/workspace/.nvkr/factory/.runner/plan.json\n--node\n" + node.ID + "\n", "CALL\nrm\n-f\nnvkr-factory-"} {
		if !strings.Contains(string(raw), expected) {
			t.Fatalf("missing runtime contract %q in %s", expected, raw)
		}
	}
}

func TestLocalRunnerAdmissionRejectsUnavailableCapabilities(t *testing.T) {
	plan := githubTestPlan(t)
	root := t.TempDir()
	runtimePath := filepath.Join(root, "runtime")
	if err := os.WriteFile(runtimePath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	compilePlatform := "linux/amd64"
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		compilePlatform = "linux/arm64"
	}
	for _, tc := range []struct{ name, runtime, compiler, source string }{
		{"missing runtime", filepath.Join(root, "missing"), runtimePath, root},
		{"missing compiler", runtimePath, filepath.Join(root, "missing"), root},
		{"missing source", runtimePath, runtimePath, root},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := withLocalDefaults(LocalRunOptions{Runtime: tc.runtime, Go: tc.compiler, RunnerSource: tc.source})
			assertFactoryErrorCode(t, admitLocalRunners(context.Background(), plan, options, []string{compilePlatform}), e.CodeEngineCapability)
		})
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module fixture\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := admitLocalRunners(t.Context(), plan, withLocalDefaults(LocalRunOptions{Runtime: runtimePath, Go: runtimePath, RunnerSource: root}), []string{compilePlatform}); err != nil {
		t.Fatal(err)
	}
}

func TestSamePlatformEmbeddedRunnerRequiresGoSource(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("same-platform Linux admission is Linux-only")
	}
	plan := githubTestPlan(t)
	root := t.TempDir()
	runtimePath := filepath.Join(root, "runtime")
	if err := os.WriteFile(runtimePath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	options := withLocalDefaults(LocalRunOptions{
		Workspace: filepath.Join(root, "workspace"), Runtime: runtimePath,
		Go: filepath.Join(root, "missing-go"), RunnerSource: filepath.Join(root, "missing-source"),
	})
	platform := "linux/" + runtime.GOARCH
	if err := admitLocalRunners(t.Context(), plan, options, []string{platform}); factoryErrorCode(err) != e.CodeEngineCapability {
		t.Fatalf("embedded same-platform admission error = %v, want %s", err, e.CodeEngineCapability)
	}
}

func TestIsNVKRRunnerBuild(t *testing.T) {
	tests := []struct {
		name string
		info *debug.BuildInfo
		ok   bool
		want bool
	}{
		{name: "static nvkr", info: &debug.BuildInfo{Path: nvkrRunnerPackage,
			Settings: []debug.BuildSetting{{Key: "CGO_ENABLED", Value: "0"}}}, ok: true, want: true},
		{name: "cgo nvkr", info: &debug.BuildInfo{Path: nvkrRunnerPackage,
			Settings: []debug.BuildSetting{{Key: "CGO_ENABLED", Value: "1"}}}, ok: true},
		{name: "nvkr without cgo metadata", info: &debug.BuildInfo{Path: nvkrRunnerPackage}, ok: true},
		{name: "embedded host", info: &debug.BuildInfo{Path: "example.invalid/host"}, ok: true},
		{name: "missing metadata", info: &debug.BuildInfo{Path: nvkrRunnerPackage}},
		{name: "nil metadata", ok: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := isNVKRRunnerBuild(test.info, test.ok)
			if got != test.want {
				t.Fatalf("is NVKR runner = %v, want %v", got, test.want)
			}
		})
	}
}
