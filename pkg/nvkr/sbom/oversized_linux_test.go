// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package sbom

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

const (
	oversizedTargetBytes     int64  = (2 << 30) + (512 << 20) // 2.5 GiB
	maxOversizedSyftRSSBytes uint64 = 1536 << 20              // 1.5 GiB
	maxOversizedShmemBytes   uint64 = 512 << 20               // 512 MiB
)

type builtLayer struct {
	path             string
	compressedSize   int64
	uncompressedSize int64
	blobDigest       string
	diffID           string
}

func TestOversizedOCISBOMScan(t *testing.T) {
	if os.Getenv("NVKR_OVERSIZED_TEST") != "1" {
		t.Skip("set NVKR_OVERSIZED_TEST=1 to run the oversized 2.5 GiB SBOM test")
	}

	workDir := os.Getenv("NVKR_OVERSIZED_WORKDIR")
	if workDir == "" {
		workDir = t.TempDir()
	}
	syftPath := os.Getenv("NVKR_OVERSIZED_SYFT")
	syftDigest := os.Getenv("NVKR_OVERSIZED_SYFT_DIGEST")
	if syftPath == "" || syftDigest == "" {
		t.Fatal("NVKR_OVERSIZED_SYFT and NVKR_OVERSIZED_SYFT_DIGEST are required")
	}

	scratchDir := filepath.Join(workDir, "scratch")
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", scratchDir)

	logDiskHeadroom := func(stage string) {
		avail, err := observeDirAvailableBytes(t.Context(), scratchDir)
		if err != nil {
			t.Fatalf("observing scratch headroom (%s): %v", stage, err)
		}
		t.Logf("disk headroom (%s): workdir=%s available=%d bytes (%.2f GiB)", stage, scratchDir, avail, float64(avail)/(1<<30))
	}
	logDiskHeadroom("start")

	archivePath := filepath.Join(workDir, "oversized-oci-image.tar")
	buildStart := time.Now()
	archiveDigest, archiveSize, uncompressedBytes, err := buildOversizedOCIArchive(workDir, archivePath, oversizedTargetBytes)
	if err != nil {
		t.Fatalf("building oversized OCI archive: %v", err)
	}
	defer func() { _ = os.Remove(archivePath) }()
	t.Logf("built oversized OCI archive: path=%s size=%d bytes (%.2f GiB) uncompressed=%d bytes (%.2f GiB) ratio=%.2fx digest=%s elapsed=%s",
		archivePath, archiveSize, float64(archiveSize)/(1<<30),
		uncompressedBytes, float64(uncompressedBytes)/(1<<30),
		float64(uncompressedBytes)/float64(archiveSize),
		archiveDigest, time.Since(buildStart).Round(time.Millisecond))
	logDiskHeadroom("after fixture build")

	// Negative case: insufficient scratch on small loopback ext4 must fail
	// closed with CodeEngineCapability before opening or starting Syft.
	if smallScratch := os.Getenv("NVKR_OVERSIZED_SMALL_SCRATCH"); smallScratch != "" {
		t.Run("insufficient scratch fails before starting scanner", func(t *testing.T) {
			t.Setenv("TMPDIR", smallScratch)
			_, err := InspectDependencies(t.Context(), archivePath, archiveDigest, "oci-image", Scanner{
				Path:   "/nonexistent-syft-must-not-start",
				Digest: syftDigest,
			})
			assertDependencyCode(t, err, e.CodeEngineCapability)
			if !strings.Contains(err.Error(), "TMPDIR") || !strings.Contains(err.Error(), "available bytes") {
				t.Fatalf("insufficient scratch diagnostic missing expected details: %q", err.Error())
			}
		})
	}

	// Negative case: >2 GiB subject on container overlayfs must fail closed
	// with CodeEngineCapability and no output.
	if overlayDir := os.Getenv("NVKR_OVERSIZED_OVERLAY_DIR"); overlayDir != "" {
		t.Run("overlayfs over 2 GiB fails closed with CodeEngineCapability", func(t *testing.T) {
			overlaySubject := filepath.Join(overlayDir, fmt.Sprintf("oversized-overlay-%d.tar", os.Getpid()))
			f, err := os.Create(overlaySubject)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.Remove(overlaySubject) }()
			if err := f.Truncate(oversizedTargetBytes); err != nil {
				_ = f.Close()
				t.Fatal(err)
			}
			_ = f.Close()

			inv, err := InspectDependencies(t.Context(), overlaySubject, archiveDigest, "oci-image", Scanner{
				Path:   syftPath,
				Digest: syftDigest,
			})
			assertDependencyCode(t, err, e.CodeEngineCapability)
			if len(inv.Components) != 0 {
				t.Fatalf("overlayfs refusal returned %d components", len(inv.Components))
			}
		})
	}

	// Positive case: scan the real ~2.5 GiB OCI archive with catalog-pinned Syft.
	// Because archiveSize > 2 GiB fallback bound, success proves HoldKindLease.
	sampler := startOversizedResourceSampler(t.Context(), scratchDir)
	scanStart := time.Now()
	inv, err := InspectDependencies(t.Context(), archivePath, archiveDigest, "oci-image", Scanner{
		Path:   syftPath,
		Digest: syftDigest,
	})
	scanElapsed := time.Since(scanStart)
	stats := sampler.stop()
	if err != nil {
		t.Fatalf("oversized InspectDependencies failed after %s: %v", scanElapsed.Round(time.Millisecond), err)
	}
	logDiskHeadroom("after SBOM phase")

	foundFixturePkg := false
	for _, comp := range inv.Components {
		if comp.Name == "nvkr-oversized-fixture" && comp.Version == "1.0.0" {
			foundFixturePkg = true
			break
		}
	}
	if !foundFixturePkg {
		t.Fatalf("expected dpkg component nvkr-oversized-fixture@1.0.0 in inventory (%d components): %+v", len(inv.Components), inv.Components)
	}

	var ru syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_CHILDREN, &ru); err != nil {
		t.Fatalf("getrusage(RUSAGE_CHILDREN): %v", err)
	}
	childMaxRSSBytes := uint64(ru.Maxrss) * 1024 // Linux ru_maxrss is in KiB.

	// Require cgroup v2 memory accounting files so G1 cannot pass without memory evidence.
	if !stats.hasCgroupStat {
		t.Fatal("cgroup /sys/fs/cgroup/memory.stat shmem counter was unreadable; cannot verify G1 shmem bound")
	}
	oomKills, err := readCgroupUint("/sys/fs/cgroup/memory.events", "oom_kill")
	if err != nil {
		t.Fatalf("reading cgroup oom_kill counter: %v", err)
	}

	t.Logf("oversized SBOM scan succeeded: elapsed=%s components=%d child_maxrss=%d bytes (%.1f MiB) max_shmem=%d bytes (%.1f MiB) peak_scratch_delta=%d bytes (%.2f GiB) oom_kill=%d",
		scanElapsed.Round(time.Millisecond), len(inv.Components),
		childMaxRSSBytes, float64(childMaxRSSBytes)/(1<<20),
		stats.maxShmemBytes, float64(stats.maxShmemBytes)/(1<<20),
		stats.peakScratchDeltaBytes, float64(stats.peakScratchDeltaBytes)/(1<<30),
		oomKills)

	if oomKills != 0 {
		t.Fatalf("cgroup recorded oom_kill=%d, want 0", oomKills)
	}
	if childMaxRSSBytes > maxOversizedSyftRSSBytes {
		t.Fatalf("Syft ru_maxrss = %d bytes (%.1f MiB) > limit %d bytes (1.5 GiB)",
			childMaxRSSBytes, float64(childMaxRSSBytes)/(1<<20), maxOversizedSyftRSSBytes)
	}
	if stats.maxShmemBytes > maxOversizedShmemBytes {
		t.Fatalf("peak cgroup shmem = %d bytes (%.1f MiB) > limit %d bytes (512 MiB)",
			stats.maxShmemBytes, float64(stats.maxShmemBytes)/(1<<20), maxOversizedShmemBytes)
	}
	scratchLimit := 6 * uint64(archiveSize)
	if stats.peakScratchDeltaBytes > scratchLimit {
		t.Fatalf("peak scratch delta = %d bytes (%.2f GiB) > 6x subject limit %d bytes (%.2f GiB)",
			stats.peakScratchDeltaBytes, float64(stats.peakScratchDeltaBytes)/(1<<30),
			scratchLimit, float64(scratchLimit)/(1<<30))
	}
}

// buildOversizedOCIArchive writes a deterministic OCI image archive of
// approximately targetCompressedBytes (~4.3x gzip BestSpeed compressible) plus
// one small layer containing /var/lib/dpkg/status so Syft extracts a real package.
func buildOversizedOCIArchive(workDir, archivePath string, targetCompressedBytes int64) (string, int64, int64, error) {
	tmpDir, err := os.MkdirTemp(workDir, "fixture-layers-*")
	if err != nil {
		return "", 0, 0, err
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	const payloadLayerCount = 4
	perLayerUncompressed := (targetCompressedBytes * 43) / (10 * payloadLayerCount)
	perLayerUncompressed = ((perLayerUncompressed + (1 << 20) - 1) / (1 << 20)) * (1 << 20)

	statusContent := []byte(fmt.Sprintf(
		"Package: nvkr-oversized-fixture\n"+
			"Status: install ok installed\n"+
			"Priority: optional\n"+
			"Section: misc\n"+
			"Installed-Size: 64\n"+
			"Maintainer: NVKR Test <test@example.invalid>\n"+
			"Architecture: %s\n"+
			"Version: 1.0.0\n"+
			"Description: Synthetic package for oversized OCI SBOM contract test\n\n",
		runtime.GOARCH,
	))
	dpkgLayer, err := writeFixtureLayer(filepath.Join(tmpDir, "dpkg.tar.gz"), "var/lib/dpkg/status", int64(len(statusContent)), func(w io.Writer) error {
		_, err := w.Write(statusContent)
		return err
	})
	if err != nil {
		return "", 0, 0, err
	}

	payloadLayers := make([]builtLayer, payloadLayerCount)
	errs := make([]error, payloadLayerCount)
	// Build two layers concurrently per batch to match --cpus=2 with small memory footprint.
	for batch := 0; batch < payloadLayerCount; batch += 2 {
		var wg sync.WaitGroup
		for idx := batch; idx < min(batch+2, payloadLayerCount); idx++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				payloadLayers[i], errs[i] = writeFixtureLayer(
					filepath.Join(tmpDir, fmt.Sprintf("payload-%d.tar.gz", i)),
					fmt.Sprintf("opt/nvkr-fixture/blob-%d.bin", i),
					perLayerUncompressed,
					func(w io.Writer) error { return writeCompressiblePayload(w, i, perLayerUncompressed) },
				)
			}(idx)
		}
		wg.Wait()
	}
	if err := errors.Join(errs...); err != nil {
		return "", 0, 0, err
	}

	allLayers := append([]builtLayer{dpkgLayer}, payloadLayers...)

	diffIDs := make([]string, 0, len(allLayers))
	layerDescs := make([]map[string]any, 0, len(allLayers))
	var totalUncompressed int64
	for _, layer := range allLayers {
		diffIDs = append(diffIDs, layer.diffID)
		totalUncompressed += layer.uncompressedSize
		layerDescs = append(layerDescs, map[string]any{
			"mediaType": "application/vnd.oci.image.layer.v1.tar+gzip",
			"digest":    layer.blobDigest,
			"size":      layer.compressedSize,
		})
	}

	configBytes, err := json.Marshal(map[string]any{
		"architecture": runtime.GOARCH,
		"os":           "linux",
		"rootfs":       map[string]any{"type": "layers", "diff_ids": diffIDs},
	})
	if err != nil {
		return "", 0, 0, err
	}
	configHex := hexDigest(configBytes)

	manifestBytes, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     "application/vnd.oci.image.manifest.v1+json",
		"config": map[string]any{
			"mediaType": "application/vnd.oci.image.config.v1+json",
			"digest":    "sha256:" + configHex,
			"size":      len(configBytes),
		},
		"layers": layerDescs,
	})
	if err != nil {
		return "", 0, 0, err
	}
	manifestHex := hexDigest(manifestBytes)

	indexBytes, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"manifests": []map[string]any{{
			"mediaType":   "application/vnd.oci.image.manifest.v1+json",
			"digest":      "sha256:" + manifestHex,
			"size":        len(manifestBytes),
			"annotations": map[string]string{"org.opencontainers.image.ref.name": "nvkr-oversized-fixture:latest"},
		}},
	})
	if err != nil {
		return "", 0, 0, err
	}

	outFile, err := os.OpenFile(archivePath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", 0, 0, err
	}
	defer func() { _ = outFile.Close() }()

	archiveHasher := sha256.New()
	cw := &countingHashWriter{w: bufio.NewWriterSize(outFile, 1<<20), h: archiveHasher}
	tw := tar.NewWriter(cw)

	writeMemEntry := func(name string, data []byte) error {
		if err := tw.WriteHeader(&tar.Header{
			Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg, ModTime: time.Unix(0, 0).UTC(),
		}); err != nil {
			return err
		}
		_, err := tw.Write(data)
		return err
	}

	for _, entry := range []struct {
		name string
		data []byte
	}{
		{"oci-layout", []byte(`{"imageLayoutVersion":"1.0.0"}`)},
		{"index.json", indexBytes},
		{"blobs/sha256/" + configHex, configBytes},
		{"blobs/sha256/" + manifestHex, manifestBytes},
	} {
		if err := writeMemEntry(entry.name, entry.data); err != nil {
			return "", 0, 0, err
		}
	}

	copyBuf := make([]byte, 1<<20)
	for _, layer := range allLayers {
		if err := tw.WriteHeader(&tar.Header{
			Name:     "blobs/sha256/" + strings.TrimPrefix(layer.blobDigest, "sha256:"),
			Mode:     0o644,
			Size:     layer.compressedSize,
			Typeflag: tar.TypeReg,
			ModTime:  time.Unix(0, 0).UTC(),
		}); err != nil {
			return "", 0, 0, err
		}
		lf, err := os.Open(layer.path)
		if err != nil {
			return "", 0, 0, err
		}
		_, copyErr := io.CopyBuffer(tw, lf, copyBuf)
		_ = lf.Close()
		_ = os.Remove(layer.path)
		if copyErr != nil {
			return "", 0, 0, copyErr
		}
	}

	if err := tw.Close(); err != nil {
		return "", 0, 0, err
	}
	if err := cw.Flush(); err != nil {
		return "", 0, 0, err
	}
	if err := outFile.Close(); err != nil {
		return "", 0, 0, err
	}
	return "sha256:" + hex.EncodeToString(archiveHasher.Sum(nil)), cw.n, totalUncompressed, nil
}

func hexDigest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func writeFixtureLayer(path, entryName string, entrySize int64, writeBody func(io.Writer) error) (builtLayer, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return builtLayer{}, err
	}
	defer func() { _ = f.Close() }()

	bufSize := 1 << 20
	if entrySize < 64<<10 {
		bufSize = 64 << 10
	}
	blobHasher := sha256.New()
	cw := &countingHashWriter{w: bufio.NewWriterSize(f, bufSize), h: blobHasher}
	gz, err := gzip.NewWriterLevel(cw, gzip.BestSpeed)
	if err != nil {
		return builtLayer{}, err
	}
	diffHasher := sha256.New()
	uncompCounter := &countingHashWriter{w: bufio.NewWriterSize(gz, bufSize), h: diffHasher}
	tw := tar.NewWriter(uncompCounter)

	if err := tw.WriteHeader(&tar.Header{
		Name: entryName, Mode: 0o644, Size: entrySize, Typeflag: tar.TypeReg, ModTime: time.Unix(0, 0).UTC(),
	}); err != nil {
		return builtLayer{}, err
	}
	if err := writeBody(tw); err != nil {
		return builtLayer{}, err
	}
	if err := tw.Close(); err != nil {
		return builtLayer{}, err
	}
	if err := uncompCounter.Flush(); err != nil {
		return builtLayer{}, err
	}
	if err := gz.Close(); err != nil {
		return builtLayer{}, err
	}
	if err := cw.Flush(); err != nil {
		return builtLayer{}, err
	}
	if err := f.Close(); err != nil {
		return builtLayer{}, err
	}
	return builtLayer{
		path:             path,
		compressedSize:   cw.n,
		uncompressedSize: uncompCounter.n,
		blobDigest:       "sha256:" + hex.EncodeToString(blobHasher.Sum(nil)),
		diffID:           "sha256:" + hex.EncodeToString(diffHasher.Sum(nil)),
	}, nil
}

// writeCompressiblePayload streams deterministic ~4.3:1 compressible blocks
// (12 PRNG bytes + 52 zero bytes per 64-byte stride) with a single 1 MiB buffer.
func writeCompressiblePayload(w io.Writer, index int, totalBytes int64) error {
	chunk := make([]byte, 1<<20)
	state := uint64(0x9e3779b97f4a7c15) ^ (uint64(index+1) * 0xbf58476d1ce4e5b9)
	for remaining := totalBytes; remaining > 0; {
		n := min(remaining, int64(len(chunk)))
		clear(chunk[:n])
		for off := int64(0); off+12 <= n; off += 64 {
			state ^= state << 13
			state ^= state >> 7
			state ^= state << 17
			binary.LittleEndian.PutUint64(chunk[off:off+8], state)
			state ^= state << 13
			state ^= state >> 7
			state ^= state << 17
			binary.LittleEndian.PutUint32(chunk[off+8:off+12], uint32(state))
		}
		if _, err := w.Write(chunk[:n]); err != nil {
			return err
		}
		remaining -= n
	}
	return nil
}

type countingHashWriter struct {
	w *bufio.Writer
	h io.Writer
	n int64
}

func (c *countingHashWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if n > 0 {
		_, _ = c.h.Write(p[:n])
		c.n += int64(n)
	}
	return n, err
}

func (c *countingHashWriter) Flush() error { return c.w.Flush() }

type oversizedResourceStats struct {
	hasCgroupStat         bool
	maxShmemBytes         uint64
	peakScratchDeltaBytes uint64
}

type oversizedResourceSampler struct {
	stopCh chan struct{}
	doneCh chan oversizedResourceStats
}

func startOversizedResourceSampler(ctx context.Context, scratchDir string) *oversizedResourceSampler {
	s := &oversizedResourceSampler{
		stopCh: make(chan struct{}),
		doneCh: make(chan oversizedResourceStats, 1),
	}
	baselineAvail, baseErr := observeDirAvailableBytes(ctx, scratchDir)

	go func() {
		var stats oversizedResourceStats
		sample := func() {
			if shmem, err := readCgroupUint("/sys/fs/cgroup/memory.stat", "shmem"); err == nil {
				stats.hasCgroupStat = true
				stats.maxShmemBytes = max(stats.maxShmemBytes, shmem)
			}
			if baseErr == nil {
				if avail, err := observeDirAvailableBytes(ctx, scratchDir); err == nil && baselineAvail > avail {
					stats.peakScratchDeltaBytes = max(stats.peakScratchDeltaBytes, baselineAvail-avail)
				}
			}
		}
		sample()
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-s.stopCh:
				sample()
				s.doneCh <- stats
				return
			case <-ticker.C:
				sample()
			}
		}
	}()
	return s
}

func (s *oversizedResourceSampler) stop() oversizedResourceStats {
	close(s.stopCh)
	return <-s.doneCh
}

func observeDirAvailableBytes(ctx context.Context, dir string) (uint64, error) {
	handle, _, err := securepath.OpenDirectory(dir)
	if err != nil {
		return 0, err
	}
	defer func() { _ = handle.Close() }()
	return securepath.AvailableDiskBackedBytes(ctx, handle)
}

func readCgroupUint(path, key string) (uint64, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	for line := range bytes.SplitSeq(raw, []byte{'\n'}) {
		fields := bytes.Fields(line)
		if len(fields) == 2 && string(fields[0]) == key {
			return strconv.ParseUint(string(fields[1]), 10, 64)
		}
	}
	return 0, fmt.Errorf("key %q not found in %s", key, path)
}
