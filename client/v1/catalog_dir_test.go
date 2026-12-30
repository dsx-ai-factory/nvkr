// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package client_test

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

	client "github.com/dsx-ai-factory/nvkr/client/v1"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

func TestCatalogDirectoryOptionCompatibility(t *testing.T) {
	for _, platform := range []string{"linux/amd64", "linux/arm64"} {
		t.Run(platform, func(t *testing.T) {
			dir := filepath.Join("..", "..", "testdata", "catalogs", "kubernetes-layered")
			request := client.ResolveRequest{Components: []string{"kubectl"}, Platform: platform}
			current, err := client.New(client.WithCatalogDir(dir)).ResolveBuild(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			old, err := client.New(client.WithData(dir)).ResolveBuild(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			currentBytes, err := current.Graph.CanonicalJSON()
			if err != nil {
				t.Fatal(err)
			}
			oldBytes, err := old.Graph.CanonicalJSON()
			if err != nil {
				t.Fatal(err)
			}
			if current.BuildDigest != old.BuildDigest || !bytes.Equal(currentBytes, oldBytes) {
				t.Fatal("directory option changed graph identity or bytes")
			}
		})
	}
	for _, tc := range []struct {
		name   string
		option client.Option
	}{
		{"current", client.WithCatalogDir("")}, {"deprecated", client.WithData("")},
	} {
		t.Run(tc.name+" empty directory", func(t *testing.T) {
			_, err := client.New(tc.option).ResolveBuild(t.Context(), client.ResolveRequest{Components: []string{"kubectl"}, Platform: "linux/amd64"})
			if errorCode(err) != e.CodeUsage || !strings.Contains(err.Error(), "catalog directory is empty") {
				t.Fatalf("empty directory: %v", err)
			}
		})
	}
}
