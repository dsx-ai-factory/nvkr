// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package observation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/ownedcmd"
)

// Exercise the actual process entry point against the existing bounded TLS API
// helpers, including partial facts and the public process exit statuses.
func TestObserveCommandWithExistingTLSFixtures(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	binary := filepath.Join(t.TempDir(), "nvkr")
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, "./cmd/nvkr")
	build.Dir = "../../.."
	var buildLog bytes.Buffer
	build.Stdout, build.Stderr = &buildLog, &buildLog
	if err := ownedcmd.Run(ctx, build); err != nil {
		t.Fatalf("build CLI: %v %s", err, buildLog.String())
	}
	for _, tc := range []struct {
		name   string
		status int
		budget bool
		exit   int
	}{
		{name: "complete"}, {name: "denied", status: 403, exit: 57}, {name: "missing", status: 404, exit: 58}, {name: "budget", budget: true, exit: 59},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newTestLiveAPI(t, "token", func(w http.ResponseWriter, r *http.Request) bool {
				if tc.status == 0 || r.URL.Path != "/api/v1/namespaces/ns-b/pods" {
					return false
				}
				testJSON(w, tc.status, `{"apiVersion":"v1","kind":"Status","code":`+strconv.Itoa(tc.status)+`,"message":"api-private-sentinel"}`)
				return true
			})
			opts := api.opts
			args := []string{"observe", "--kubeconfig", opts.KubeconfigPath, "--kubeconfig-digest", opts.KubeconfigDigest, "--context", opts.Context, "--namespace", "ns-a", "--namespace", "ns-b", "--format", "json"}
			if tc.budget {
				args = append(args, "--max-requests", "3")
			}
			var stdout, stderr bytes.Buffer
			cmd := exec.CommandContext(ctx, binary, args...)
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := ownedcmd.Run(ctx, cmd)
			exit := 0
			if err != nil {
				var status *exec.ExitError
				if !errors.As(err, &status) {
					t.Fatal(err)
				}
				exit = status.ExitCode()
			}
			if exit != tc.exit {
				t.Fatalf("exit %d want %d: %s", exit, tc.exit, stderr.String())
			}
			var snap Snapshot
			if err := json.Unmarshal(stdout.Bytes(), &snap); err != nil || len(snap.Containers) == 0 {
				t.Fatalf("lost partial facts: %v %s", err, stdout.String())
			}
			if tc.exit != 0 && (snap.Coverage == CoverageComplete || len(snap.Gaps) == 0) {
				t.Fatal("failed collection appeared complete")
			}
			if tc.exit == 0 && stderr.Len() != 0 {
				t.Fatalf("unexpected stderr: %s", stderr.String())
			}
			for _, private := range []string{liveToken, "api-private-sentinel", "annotation-secret", "env-secret", "volume-secret", "unknown-secret"} {
				if strings.Contains(stdout.String()+stderr.String(), private) {
					t.Fatal("private API data escaped")
				}
			}
		})
	}
}
