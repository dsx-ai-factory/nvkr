// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestQualificationResultsRejectsGenerationBeforeDefinitionAccess(t *testing.T) {
	for _, engine := range []string{"gitlab", "tekton"} {
		t.Run(engine, func(t *testing.T) {
			root := t.TempDir()
			environment := filepath.Join(root, "environment.yaml")
			raw := "apiVersion: nvkr.dev/environment/v1\nkind: Environment\nmetadata: {name: results}\nutilityPlatform: linux/amd64\nutilityContainer: busybox@sha256:" + strings.Repeat("a", 64) + "\nqualificationResults:\n  githubEnvironment: nvkr-results\n  bucketRef: github:BUCKET\n  workloadIdentityProviderRef: github:PROVIDER\n  serviceAccountRef: github:ACCOUNT\n"
			if err := os.WriteFile(environment, []byte(raw), 0600); err != nil {
				t.Fatal(err)
			}
			output := filepath.Join(root, "output")
			_, err := GenerateFiles(t.Context(), filepath.Join(root, "missing-definition.yaml"), environment, "test", engine, output, false)
			var coded *e.Error
			if !errors.As(err, &coded) || coded.Code != e.CodeEngineCapability {
				t.Fatalf("got %v, want capability refusal before Definition access", err)
			}
			if _, err := os.Stat(output); !os.IsNotExist(err) {
				t.Fatal("unsupported route created output")
			}
		})
	}
}
