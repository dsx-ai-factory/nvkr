// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package sbom

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/bundlearchive"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/internal/heldfile"
)

func TestHelperSBOMTruncateReadOnly(t *testing.T) {
	target := os.Getenv("NVKR_TEST_TRUNCATE_RDONLY_PATH")
	if target == "" {
		return
	}
	fd, err := syscall.Open(target, syscall.O_RDONLY|syscall.O_TRUNC|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		t.Fatalf("open O_RDONLY|O_TRUNC %q: %v", target, err)
	}
	_ = syscall.Close(fd)
}

func TestInspectionBound(t *testing.T) {
	for _, tc := range []struct {
		kind string
		want int64
	}{
		{"oci-image", 8 << 30},
		{"bundle-archive", bundlearchive.MaxArchiveBytes},
		{"host-package", 2 << 30},
		{"tarball", 2 << 30},
		{"file-archive", 2 << 30},
		{"unknown", 2 << 30},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			if got := inspectionBound(tc.kind); got != tc.want {
				t.Fatalf("inspectionBound(%q) = %d, want %d", tc.kind, got, tc.want)
			}
		})
	}
}

func TestAdmitSBOMScratch(t *testing.T) {
	dir := t.TempDir()
	const subjectBytes int64 = 10 << 20
	const wantRequired uint64 = 6 * uint64(subjectBytes) // literal 6 pins the 6x multiplier

	for _, tc := range []struct {
		name      string
		available uint64
		obsErr    error
		wantCode  e.Code
		wantParts []string
	}{
		{"exact 6x passes", wantRequired, nil, "", nil},
		{"one byte short fails closed", wantRequired - 1, nil, e.CodeEngineCapability, []string{dir, "TMPDIR", fmt.Sprintf("%d", wantRequired-1), fmt.Sprintf("%d", wantRequired)}},
		{"observer error fails closed", 0, errors.New("memory-backed tmpfs"), e.CodeEngineCapability, []string{dir, "TMPDIR", fmt.Sprintf("%d", wantRequired), "memory-backed tmpfs"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			restoreSBOMSeams(t)
			observeSBOMScratch = func(context.Context, *os.File) (uint64, error) {
				return tc.available, tc.obsErr
			}
			err := admitSBOMScratch(t.Context(), dir, subjectBytes)
			if tc.wantCode == "" {
				if err != nil {
					t.Fatalf("admitSBOMScratch failed: %v", err)
				}
				return
			}
			assertDependencyCode(t, err, tc.wantCode)
			for _, part := range tc.wantParts {
				if !strings.Contains(err.Error(), part) {
					t.Fatalf("diagnostic %q missing %q", err.Error(), part)
				}
			}
		})
	}
}

func makeFakeSyftScanner(t *testing.T, dir, body string) Scanner {
	t.Helper()
	const inventory = `{"bomFormat":"CycloneDX","specVersion":"1.5","components":[{"type":"library","name":"dependency","version":"1.0.0","purl":"pkg:generic/dependency@1.0.0"}]}`
	script := []byte("#!/bin/sh\n" + body + "\nprintf '%s' '" + inventory + "'\n")
	scannerPath := filepath.Join(dir, "fake-syft")
	if err := os.WriteFile(scannerPath, script, 0o755); err != nil {
		t.Fatal(err)
	}
	return Scanner{
		Path:   scannerPath,
		Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(script)),
	}
}

func restoreSBOMSeams(t *testing.T) {
	t.Helper()
	prevBudget := sbomMemfdBudget
	prevObserve := observeSBOMScratch
	t.Cleanup(func() {
		sbomMemfdBudget = prevBudget
		observeSBOMScratch = prevObserve
	})
}

// requireLeaseSupport probes whether dir supports Linux read leases. It skips
// only on ErrUnsupported so production regressions that stop using the lease
// path fail tests instead of silently skipping.
func requireLeaseSupport(t *testing.T, dir string) {
	t.Helper()
	probe := filepath.Join(dir, "lease-probe")
	if err := os.WriteFile(probe, []byte("probe"), 0o600); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Remove(probe) }()
	f, err := heldfile.NewBudget(0).OpenContext(t.Context(), probe, heldfile.LeaseOptions{
		Options: heldfile.Options{Label: "lease-probe", MaxBytes: 64},
	})
	if err != nil {
		if errors.Is(err, heldfile.ErrUnsupported) {
			t.Skipf("filesystem does not support Linux read leases: %v", err)
		}
		t.Fatalf("probing lease support: %v", err)
	}
	kind := f.Kind()
	_ = f.Close()
	if kind != heldfile.HoldKindLease {
		t.Fatalf("probe hold kind = %s, want lease", kind)
	}
}

func TestInspectDependenciesOCILeaseScratchAndRehash(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("held scanner execution and Linux read leases are Linux-only")
	}

	assertLeasedScratchGate := func(t *testing.T, subjectSize int64, markerPath string, run func() (DependencyInventory, error)) {
		t.Helper()
		const wantRequired uint64 = 6 * uint64(4096)
		if uint64(subjectSize)*6 != wantRequired {
			t.Fatalf("unexpected subject size %d", subjectSize)
		}

		scratchChecked := false
		observeSBOMScratch = func(context.Context, *os.File) (uint64, error) {
			scratchChecked = true
			return wantRequired - 1, nil
		}
		_, err := run()
		if !scratchChecked {
			t.Fatal("leased scratch admission did not run (subject was not held by lease)")
		}
		assertDependencyCode(t, err, e.CodeEngineCapability)
		if _, statErr := os.Stat(markerPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("scanner started despite scratch admission refusal: stat=%v", statErr)
		}

		scratchChecked = false
		observeSBOMScratch = func(context.Context, *os.File) (uint64, error) {
			scratchChecked = true
			return wantRequired, nil
		}
		inv, err := run()
		if err != nil {
			t.Fatalf("leased OCI scan with exact 6x scratch failed: %v", err)
		}
		if !scratchChecked {
			t.Fatal("leased scratch admission did not run on accepted scan")
		}
		if len(inv.Components) != 1 {
			t.Fatalf("components = %+v, want 1", inv.Components)
		}
		if _, statErr := os.Stat(markerPath); statErr != nil {
			t.Fatalf("scanner marker missing after accepted scan: %v", statErr)
		}
	}

	t.Run("InspectDependencies leases OCI subjects above budget and admits 6x scratch", func(t *testing.T) {
		restoreSBOMSeams(t)
		dir := t.TempDir()
		requireLeaseSupport(t, dir)

		payload := bytes.Repeat([]byte{0x5a}, 4096)
		subjectPath := filepath.Join(dir, "image.tar")
		if err := os.WriteFile(subjectPath, payload, 0o600); err != nil {
			t.Fatal(err)
		}
		digest := fmt.Sprintf("sha256:%x", sha256.Sum256(payload))
		markerPath := filepath.Join(dir, "scanner-ran")
		scanner := makeFakeSyftScanner(t, dir, fmt.Sprintf("printf ran > %q", markerPath))
		sbomMemfdBudget = 1024

		assertLeasedScratchGate(t, int64(len(payload)), markerPath, func() (DependencyInventory, error) {
			return InspectDependencies(t.Context(), subjectPath, digest, "oci-image", scanner)
		})
	})

	t.Run("non-leased memfd subject is not newly scratch-admitted", func(t *testing.T) {
		restoreSBOMSeams(t)
		dir := t.TempDir()
		payload := []byte("small-oci-archive")
		subjectPath := filepath.Join(dir, "small.tar")
		if err := os.WriteFile(subjectPath, payload, 0o600); err != nil {
			t.Fatal(err)
		}
		digest := fmt.Sprintf("sha256:%x", sha256.Sum256(payload))
		scanner := makeFakeSyftScanner(t, dir, "")

		called := false
		observeSBOMScratch = func(context.Context, *os.File) (uint64, error) {
			called = true
			return 0, errors.New("should not be called for memfd")
		}
		inv, err := InspectDependencies(t.Context(), subjectPath, digest, "oci-image", scanner)
		if err != nil {
			t.Fatalf("small memfd OCI scan failed: %v", err)
		}
		if called {
			t.Fatal("scratch admission was unexpectedly invoked for non-leased memfd subject")
		}
		if len(inv.Components) != 1 {
			t.Fatalf("components = %+v, want 1", inv.Components)
		}
	})

	t.Run("InspectHeldDependencies admits 6x scratch for leased subjects", func(t *testing.T) {
		restoreSBOMSeams(t)
		dir := t.TempDir()
		requireLeaseSupport(t, dir)

		payload := bytes.Repeat([]byte{0x3c}, 4096)
		subjectPath := filepath.Join(dir, "held.tar")
		if err := os.WriteFile(subjectPath, payload, 0o600); err != nil {
			t.Fatal(err)
		}
		markerPath := filepath.Join(dir, "held-scanner-ran")
		scanner := makeFakeSyftScanner(t, dir, fmt.Sprintf("printf ran > %q", markerPath))

		subject, err := heldfile.NewBudget(0).OpenContext(t.Context(), subjectPath, heldfile.LeaseOptions{
			Options: heldfile.Options{Label: "held-oci-test", MaxBytes: maxOCIInspectionBytes},
		})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = subject.Close() }()

		assertLeasedScratchGate(t, int64(len(payload)), markerPath, func() (DependencyInventory, error) {
			receipt, err := InspectHeldDependencies(t.Context(), subject, "oci-image", scanner)
			if err != nil {
				return DependencyInventory{}, err
			}
			return receipt.Inventory(), nil
		})
	})

	t.Run("mid-scan O_RDONLY|O_TRUNC truncation fails closed without stalling", func(t *testing.T) {
		restoreSBOMSeams(t)
		dir := t.TempDir()
		requireLeaseSupport(t, dir)

		payload := bytes.Repeat([]byte{0x71}, 4096)
		subjectPath := filepath.Join(dir, "trunc.tar")
		if err := os.WriteFile(subjectPath, payload, 0o600); err != nil {
			t.Fatal(err)
		}
		digest := fmt.Sprintf("sha256:%x", sha256.Sum256(payload))

		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		scanner := makeFakeSyftScanner(t, dir, fmt.Sprintf(
			"NVKR_TEST_TRUNCATE_RDONLY_PATH=%q %q -test.run='^TestHelperSBOMTruncateReadOnly$' >/dev/null || exit 1",
			subjectPath, exe,
		))

		sbomMemfdBudget = 1024
		scratchChecked := false
		observeSBOMScratch = func(context.Context, *os.File) (uint64, error) {
			scratchChecked = true
			return 6 * uint64(len(payload)), nil
		}

		start := time.Now()
		_, err = InspectDependencies(t.Context(), subjectPath, digest, "oci-image", scanner)
		if elapsed := time.Since(start); elapsed > 10*time.Second {
			t.Fatalf("mid-scan truncation stalled for %s (>10s)", elapsed)
		}
		if !scratchChecked {
			t.Fatal("leased scratch admission did not run (subject was not held by lease)")
		}
		assertDependencyCode(t, err, e.CodeVerifyFailed)
	})
}

func TestInspectDependenciesSizeBounds(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("held scanner execution is Linux-only")
	}

	dir := t.TempDir()
	scanner := makeFakeSyftScanner(t, dir, "")
	dummyDigest := "sha256:" + strings.Repeat("a", 64)

	createSparse := func(name string, size int64) string {
		p := filepath.Join(dir, name)
		f, err := os.Create(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.Truncate(size); err != nil {
			_ = f.Close()
			t.Fatal(err)
		}
		_ = f.Close()
		return p
	}

	t.Run("non-oci-image over 2 GiB refused immediately", func(t *testing.T) {
		p := createSparse("host-over-2g.bin", maxInspectionBytes+1)
		_, err := InspectDependencies(t.Context(), p, dummyDigest, "host-package", scanner)
		assertDependencyCode(t, err, e.CodeVerifyFailed)
	})

	t.Run("oci-image over 8 GiB refused immediately", func(t *testing.T) {
		p := createSparse("oci-over-8g.tar", maxOCIInspectionBytes+1)
		_, err := InspectDependencies(t.Context(), p, dummyDigest, "oci-image", scanner)
		assertDependencyCode(t, err, e.CodeVerifyFailed)
	})

	t.Run("sparse 2.5 GiB oci-image accepted by both InspectDependencies and InspectHeldDependencies", func(t *testing.T) {
		if os.Getenv("NVKR_TEST_EXTENDED") != "1" {
			t.Skip("set NVKR_TEST_EXTENDED=1 to hash a 2.5 GiB sparse subject")
		}
		requireLeaseSupport(t, dir)
		restoreSBOMSeams(t)

		const sparseSize int64 = (2 << 30) + (512 << 20) // 2.5 GiB
		p := createSparse("oci-sparse-25g.tar", sparseSize)

		h := sha256.New()
		zeroBuf := make([]byte, 1<<20)
		for rem := sparseSize; rem > 0; {
			n := min(rem, int64(len(zeroBuf)))
			_, _ = h.Write(zeroBuf[:n])
			rem -= n
		}
		digest := fmt.Sprintf("sha256:%x", h.Sum(nil))

		observeSBOMScratch = func(context.Context, *os.File) (uint64, error) {
			return 6 * uint64(sparseSize), nil
		}

		inv, err := InspectDependencies(t.Context(), p, digest, "oci-image", scanner)
		if err != nil {
			t.Fatalf("InspectDependencies on sparse 2.5 GiB oci-image failed: %v", err)
		}
		if len(inv.Components) != 1 {
			t.Fatalf("InspectDependencies components = %+v, want 1", inv.Components)
		}

		// Also verify InspectHeldDependencies shares the 8 GiB OCI bound.
		subject, err := heldfile.NewBudget(heldfile.DefaultMemfdBudget).OpenContext(t.Context(), p, heldfile.LeaseOptions{
			Options:          heldfile.Options{Label: "held-sparse-25g", MaxBytes: maxOCIInspectionBytes, ExpectedDigest: digest},
			FallbackMaxBytes: maxInspectionBytes,
		})
		if err != nil {
			t.Fatalf("opening sparse 2.5 GiB leased subject: %v", err)
		}
		defer func() { _ = subject.Close() }()
		if subject.Kind() != heldfile.HoldKindLease {
			t.Fatalf("sparse 2.5 GiB subject kind = %s, want lease", subject.Kind())
		}
		receipt, err := InspectHeldDependencies(t.Context(), subject, "oci-image", scanner)
		if err != nil {
			t.Fatalf("InspectHeldDependencies on sparse 2.5 GiB oci-image failed: %v", err)
		}
		if len(receipt.Inventory().Components) != 1 {
			t.Fatalf("InspectHeldDependencies components = %+v, want 1", receipt.Inventory().Components)
		}
	})
}
