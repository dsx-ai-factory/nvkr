// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Go overlays this test onto the pinned NVKE publisher without editing its
// checkout. Publish's stream selection also requires Calico and kubeadm. Enter
// at its repository boundary instead, with only the OVN component populated.
package publish

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/dsx-ai-factory/nvke/os-image/internal/aptrepo"
	"github.com/dsx-ai-factory/nvke/os-image/internal/catalog"
	"github.com/dsx-ai-factory/nvke/os-image/internal/runner"
)

func TestOVNImport(t *testing.T) {
	ctx := t.Context()
	run := runner.Exec{}
	suite := aptrepo.Suite{
		Codename:      SuiteName(os.Getenv("NVKR_SOURCE_TAG")),
		Architectures: []string{runtime.GOARCH},
		Components:    []string{mainComponent, catalog.Component},
	}
	t.Logf("consume suite=%s component=%s arch=%s", suite.Codename, catalog.Component, runtime.GOARCH)
	if catalog.Component != "kubernetes" {
		t.Fatalf("the pinned publisher imports into %q, not the documented kubernetes component", catalog.Component)
	}
	deps := Deps{
		Run: run,
		NewEngine: func(root string, suite aptrepo.Suite) (aptrepo.Engine, error) {
			return aptrepo.NewReprepro(run, root, suite)
		},
		NewSigner: func(ctx context.Context) (aptrepo.Signer, error) {
			return aptrepo.NewGPG(ctx, run)
		},
	}
	debs, err := readDebs(ctx, run, "/inputs/debs")
	if err != nil || len(debs) != 2 {
		t.Fatalf("read OVN pair: %v (got %d)", err, len(debs))
	}
	dpkg := func(args ...string) string {
		out, err := run.Run(ctx, runner.Cmd{Name: "dpkg-deb", Args: args})
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	for _, d := range debs {
		control := dpkg("--field", d.Path, "Package", "Version", "Architecture", "Section", "Priority")
		t.Logf("control %s: %s", filepath.Base(d.Path), strings.Join(strings.Fields(control), " "))
		if filepath.Base(d.Path) != d.Package+"_"+d.Version+"_"+d.Architecture+".deb" {
			t.Fatal("package control does not match its archive member")
		}
	}

	// Repack only the charts member, changing just Section. An unrelated
	// dpkg, signing, export or runtime failure must not satisfy this check.
	if !strings.HasPrefix(debs[0].Package, "nvke-cni-ovn-charts-") {
		t.Fatalf("expected charts first, got %q", debs[0].Package)
	}
	stage, negative := t.TempDir(), t.TempDir()
	dpkg("--raw-extract", debs[0].Path, stage)
	controlPath := filepath.Join(stage, "DEBIAN/control")
	control, err := os.ReadFile(controlPath)
	if err != nil {
		t.Fatal(err)
	}
	stripped := strings.Replace(string(control), "Section: admin\n", "", 1)
	if stripped == string(control) || strings.Contains(stripped, "Section:") {
		t.Fatal("expected to remove the single Section: admin field from the charts package")
	}
	if err := os.WriteFile(controlPath, []byte(stripped), 0o644); err != nil {
		t.Fatal(err)
	}
	dpkg("--root-owner-group", "--build", stage, filepath.Join(negative, "no-section.deb"))
	bad, err := readDebs(ctx, run, negative)
	if err != nil {
		t.Fatal(err)
	}
	err = build(ctx, deps, t.TempDir(), suite, map[string][]aptrepo.Deb{catalog.Component: bad})
	var exit *exec.ExitError
	if !errors.Is(err, aptrepo.ErrInvalidInput) || !errors.As(err, &exit) || !exit.Exited() ||
		!strings.Contains(err.Error(), "No section given") {
		t.Fatalf("expected reprepro to refuse missing Section, got %.512v", err)
	}
	t.Logf("consume no-section exit=%d diagnostic=%.512q", exit.ExitCode(), err.Error())

	root := t.TempDir()
	if err := build(ctx, deps, root, suite, map[string][]aptrepo.Deb{catalog.Component: debs}); err != nil {
		if errors.As(err, &exit) {
			t.Logf("consume exit=%d", exit.ExitCode())
		}
		t.Fatalf("consume diagnostic=%.512v", err)
	}
	t.Log("consume exit=0")
	index, err := os.ReadFile(filepath.Join(root, "dists", suite.Codename, catalog.Component, "binary-"+runtime.GOARCH, "Packages"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("/reports/Packages", index, 0o600); err != nil {
		t.Fatal(err)
	}
}
