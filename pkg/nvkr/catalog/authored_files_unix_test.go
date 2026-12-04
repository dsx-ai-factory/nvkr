// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package catalog

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"golang.org/x/sys/unix"
)

func TestAuthoredFilesRefuseSpecialFiles(t *testing.T) {
	for _, kind := range []string{"fifo", "socket"} {
		t.Run(kind, func(t *testing.T) {
			root := authoredCatalogFixture(t)
			name := filepath.Join(root, "recipes/special")
			if kind == "fifo" {
				if err := unix.Mkfifo(name, 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				// Bind a short relative address: Darwin limits Unix socket paths.
				t.Chdir(filepath.Dir(name))
				listener, err := net.Listen("unix", filepath.Base(name))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() {
					if err := listener.Close(); err != nil {
						t.Error(err)
					}
				})
			}
			if _, err := LoadContext(t.Context(), Dir(root)); catalogErrorCode(err) != e.CodeInvalidCatalog {
				t.Fatalf("special file admitted: %v", err)
			}
		})
	}
}

func TestAuthoredFilesRefuseSpecialPermissions(t *testing.T) {
	for _, mode := range []os.FileMode{os.ModeSetuid, os.ModeSetgid, os.ModeSticky} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			root := authoredCatalogFixture(t)
			name := filepath.Join(root, "recipes/values.yaml")
			if err := os.Chown(name, -1, os.Getgid()); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(name, 0644|mode); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(name)
			if err != nil || info.Mode()&mode == 0 {
				t.Fatalf("fixture did not retain special mode: %v %v", info, err)
			}
			if _, err := LoadContext(t.Context(), Dir(root)); catalogErrorCode(err) != e.CodeInvalidCatalog {
				t.Fatalf("special permissions admitted: %v", err)
			}
		})
	}
}
