// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/securepath"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/canonical"
	nvkrerr "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
	"golang.org/x/sys/unix"
)

func TestMaterializeSourceAppliesAuthenticatedPatchPrivately(t *testing.T) {
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	// Local Runs use a repository-relative source workspace. Its authenticated
	// snapshot must still be usable by the native Packer directory boundary.
	root, err := filepath.Rel(cwd, filepath.Join(t.TempDir(), "work", "src"))
	if err != nil {
		t.Fatal(err)
	}
	dest := "repo-70d3cc986aa8"
	source := filepath.Join(root, dest)
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "a.txt"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fetch := ir.Node{ID: "fetch-r", Dest: dest, Commit: goodSourceCommit, TreeHash: "tree"}
	vendorDigest, err := fetchVendorSpecDigest(fetch)
	if err != nil {
		t.Fatal(err)
	}
	closure, err := sourceTreeDigestContext(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	receiptPath, err := sourceReceiptPath(root, dest)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeSourceReceiptContext(t.Context(), receiptPath, sourceReceipt{
		Schema: sourceReceiptSchema, Commit: fetch.Commit, TreeHash: fetch.TreeHash,
		VendorSpecDigest: vendorDigest, ClosureDigest: closure,
	}); err != nil {
		t.Fatal(err)
	}

	patch := "diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-old\n+new\n"
	patchDigest := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(patch)))
	build := ir.Node{
		ID: "build-r", Component: "r", SourceDest: dest,
		SourceCommit: fetch.Commit, SourceTreeHash: fetch.TreeHash, VendorSpecDigest: vendorDigest,
		Env:     []ir.EnvVar{{Name: "SOURCE_DATE_EPOCH", Value: "123"}},
		Patches: []ir.PatchRef{{Name: "patches/fix.patch", SHA256: patchDigest, Content: patch}},
	}
	var progress bytes.Buffer
	snapshot, err := materializeSource(build, RunOptions{
		Ctx: t.Context(), SourceRoot: root, progress: &progressSink{w: &progress},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.cleanup()
	_, project, err := openPackerProjectDirectory(snapshot.Dir, ".")
	if err != nil {
		t.Fatalf("authenticated snapshot is unusable by Packer: %v", err)
	}
	if err := project.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(snapshot.Dir, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new\n" || snapshot.InputDigest == "" {
		t.Fatalf("patch was not applied and identified: content=%q inputDigest=%q", got, snapshot.InputDigest)
	}
	original, _ := os.ReadFile(filepath.Join(source, "a.txt"))
	if string(original) != "old\n" {
		t.Fatalf("materialization mutated the fetched source: %q", original)
	}
	for _, phase := range []string{
		"checkout closure re-hash verified in ",
		"private normalized snapshot copied in ",
		"private snapshot re-hash verified in ",
		"final patched-input hash computed in ",
		"source preparation complete in ",
	} {
		if !strings.Contains(progress.String(), phase) {
			t.Errorf("source progress omitted %q: %s", phase, progress.String())
		}
	}
}

func TestMaterializeSourceAppliesAuthenticatedNewFilePatch(t *testing.T) {
	checkAuthenticatedNewFilePatch(t)
}

func checkAuthenticatedNewFilePatch(t *testing.T) string {
	t.Helper()
	repository := t.TempDir()
	if output, err := exec.Command("git", "-C", repository, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("initializing enclosing repository: %v: %s", err, output)
	}
	t.Chdir(repository)
	// Production run snapshots live beneath the nvkr checkout. The patch
	// application must therefore remain rooted at the private snapshot instead of
	// inheriting repository context from an enclosing worktree.
	root := filepath.Join(".nvkr", "work", "src")
	dest := "repo-70d3cc986aa8"
	source := filepath.Join(root, dest)
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "existing.txt"), []byte("pinned\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(source, "existing.txt"), 0o644); err != nil {
		t.Fatal(err)
	}
	fetch := ir.Node{ID: "fetch-r", Dest: dest, Commit: goodSourceCommit, TreeHash: "tree"}
	vendorDigest, err := fetchVendorSpecDigest(fetch)
	if err != nil {
		t.Fatal(err)
	}
	closure, err := sourceTreeDigestContext(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	receiptPath, err := sourceReceiptPath(root, dest)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeSourceReceiptContext(t.Context(), receiptPath, sourceReceipt{
		Schema: sourceReceiptSchema, Commit: fetch.Commit, TreeHash: fetch.TreeHash,
		VendorSpecDigest: vendorDigest, ClosureDigest: closure,
	}); err != nil {
		t.Fatal(err)
	}

	patch := "diff --git a/scripts/generated.sh b/scripts/generated.sh\n" +
		"new file mode 100755\n" +
		"index 0000000..4163036\n" +
		"--- /dev/null\n" +
		"+++ b/scripts/generated.sh\n" +
		"@@ -0,0 +1,2 @@\n" +
		"+#!/bin/sh\n" +
		"+echo generated\n" +
		"diff --git a/scripts/data.txt b/scripts/data.txt\n" +
		"new file mode 100644\n" +
		"--- /dev/null\n+++ b/scripts/data.txt\n@@ -0,0 +1 @@\n+data\n"
	build := ir.Node{
		ID: "build-r", Component: "r", SourceDest: dest,
		SourceCommit: fetch.Commit, SourceTreeHash: fetch.TreeHash, VendorSpecDigest: vendorDigest,
		Patches: []ir.PatchRef{{
			Name: "patches/add-generated-script.patch", SHA256: digestBytes([]byte(patch)), Content: patch,
		}},
	}
	snapshot, err := materializeSource(build, RunOptions{Ctx: t.Context(), SourceRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	defer snapshot.cleanup()
	generated := filepath.Join(snapshot.Dir, "scripts", "generated.sh")
	info, err := os.Stat(generated)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("new patched file mode = %04o, want 0755", info.Mode().Perm())
	}
	for path, mode := range map[string]os.FileMode{"scripts": 0o755, "scripts/data.txt": 0o644} {
		info, err := os.Stat(filepath.Join(snapshot.Dir, path))
		if err != nil || info.Mode().Perm() != mode {
			t.Fatalf("patched member %s: info=%v, err=%v; want mode %04o", path, info, err, mode)
		}
	}
	if _, err := os.Stat(filepath.Join(source, "scripts", "generated.sh")); !os.IsNotExist(err) {
		t.Fatalf("new patched file reached fetched source: %v", err)
	}
	return snapshot.InputDigest
}

func TestAuthenticatedPatchModesIgnoreProcessUmask(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	outputs := t.TempDir()
	var want []byte
	for _, mask := range []string{"002", "022", "077"} {
		t.Run(mask, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			outputPath := filepath.Join(outputs, mask)
			cmd := exec.CommandContext(ctx, executable, "-test.run=^TestAuthenticatedPatchUmaskHelper$", "-test.timeout=20s")
			cmd.Env = append(os.Environ(), "NVKR_PATCH_UMASK="+mask, "NVKR_PATCH_DIGEST="+outputPath)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("isolated mask %s: %v\n%s", mask, err, out)
			}
			got, err := os.ReadFile(outputPath)
			if err != nil {
				t.Fatal(err)
			}
			if want == nil {
				want = got
			} else if !bytes.Equal(want, got) {
				t.Fatal("ambient umask changed the authenticated patched-source digest")
			}
		})
	}
}

func TestAuthenticatedPatchUmaskHelper(t *testing.T) {
	text := os.Getenv("NVKR_PATCH_UMASK")
	if text == "" {
		t.Skip("isolated subprocess helper")
	}
	mask, err := strconv.ParseUint(text, 8, 32)
	if err != nil {
		t.Fatal(err)
	}
	// This is the sole selected test in a dedicated child process.
	previous := unix.Umask(int(mask))
	defer unix.Umask(previous)
	digest := checkAuthenticatedNewFilePatch(t)
	if err := os.WriteFile(os.Getenv("NVKR_PATCH_DIGEST"), []byte(digest), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMaterializeSourceRejectsDriftAfterFetch(t *testing.T) {
	root := filepath.Join(t.TempDir(), "src")
	dest := "repo-70d3cc986aa8"
	source := filepath.Join(root, dest)
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "a.txt"), []byte("pinned\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	fetch := ir.Node{ID: "fetch-r", Dest: dest, Commit: goodSourceCommit, TreeHash: "tree"}
	vendorDigest, _ := fetchVendorSpecDigest(fetch)
	closure, _ := sourceTreeDigestContext(t.Context(), source)
	receiptPath, _ := sourceReceiptPath(root, dest)
	if err := writeSourceReceiptContext(t.Context(), receiptPath, sourceReceipt{
		Schema: sourceReceiptSchema, Commit: fetch.Commit, TreeHash: fetch.TreeHash,
		VendorSpecDigest: vendorDigest, ClosureDigest: closure,
	}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "untracked-input"), []byte("tamper"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := materializeSource(ir.Node{
		Component: "r", SourceDest: dest, SourceCommit: fetch.Commit,
		SourceTreeHash: fetch.TreeHash, VendorSpecDigest: vendorDigest,
	}, RunOptions{Ctx: t.Context(), SourceRoot: root})
	if code(err) != nvkrerr.CodeBuildFailed {
		t.Fatalf("source drift must fail closed, got %v", err)
	}
}

func TestMaterializeSourceWriteDirectoryDoesNotFollowLinks(t *testing.T) {
	for _, scenario := range []struct {
		name, writeDir, target string
		wantError              bool
	}{
		{"new directory", "build/output", "", false},
		{"existing directory", "existing", "", false},
		{"snapshot root", ".", "", false},
		{"absolute parent", "link/output", "absolute", true},
		{"absolute final", "link", "absolute", true},
		{"contained parent", "link/output", "existing", true},
		{"contained final", "link", "existing", true},
		{"dangling parent", "link/output", "missing", true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			root, outside := filepath.Join(t.TempDir(), "src"), t.TempDir()
			const dest = "repo-70d3cc986aa8"
			source := filepath.Join(root, dest)
			if err := os.MkdirAll(filepath.Join(source, "existing"), 0o755); err != nil {
				t.Fatal(err)
			}
			if scenario.target != "" {
				target := scenario.target
				if target == "absolute" {
					target = outside
				}
				if err := os.Symlink(target, filepath.Join(source, "link")); err != nil {
					t.Fatal(err)
				}
			}
			fetch := ir.Node{Dest: dest, Commit: goodSourceCommit, TreeHash: "tree"}
			vendor, err := fetchVendorSpecDigest(fetch)
			if err != nil {
				t.Fatal(err)
			}
			closure, err := sourceTreeDigestContext(t.Context(), source)
			if err != nil {
				t.Fatal(err)
			}
			path, err := sourceReceiptPath(root, dest)
			if err != nil {
				t.Fatal(err)
			}
			if err := writeSourceReceiptContext(t.Context(), path, sourceReceipt{
				Schema: sourceReceiptSchema, Commit: fetch.Commit, TreeHash: fetch.TreeHash,
				VendorSpecDigest: vendor, ClosureDigest: closure,
			}); err != nil {
				t.Fatal(err)
			}
			snapshot, err := materializeSource(ir.Node{
				Component: "r", SourceDest: dest, SourceCommit: fetch.Commit,
				SourceTreeHash: fetch.TreeHash, VendorSpecDigest: vendor,
				SourceReadOnly: true, WriteDir: scenario.writeDir,
			}, RunOptions{Ctx: t.Context(), SourceRoot: root})
			if snapshot != nil {
				defer snapshot.cleanup()
			}
			if scenario.wantError {
				if code(err) != nvkrerr.CodeBuildFailed || snapshot != nil {
					t.Fatalf("symlink mountpoint admitted: snapshot=%v error=%v", snapshot, err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if info, err := os.Lstat(filepath.Join(snapshot.Dir, scenario.writeDir)); err != nil || !info.IsDir() {
					t.Fatalf("missing mountpoint: %v %v", info, err)
				}
			}
			if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
				t.Fatalf("mountpoint creation changed outside directory: %v %v", entries, err)
			}
		})
	}
}

func TestReadSourceReceiptTreatsMissingParentAsFreshCache(t *testing.T) {
	root := filepath.Join(t.TempDir(), "fresh", "src")
	receiptPath, err := sourceReceiptPath(root, "source-"+strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	receipt, exists, err := readSourceReceiptContext(context.Background(), receiptPath)
	if err != nil {
		t.Fatalf("fresh receipt cache returned an error: %v", err)
	}
	if exists || !reflect.DeepEqual(receipt, sourceReceipt{}) {
		t.Fatalf("fresh receipt cache returned material: exists=%t receipt=%+v", exists, receipt)
	}
}

func TestApplyPatchesRejectsForgedContent(t *testing.T) {
	dir := t.TempDir()
	n := ir.Node{Component: "r", Patches: []ir.PatchRef{{
		Name: "fix.patch", SHA256: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", Content: "forged",
	}}}
	if err := applyPatches(n, dir, RunOptions{Ctx: t.Context()}); code(err) != nvkrerr.CodeBuildFailed {
		t.Fatalf("forged in-IR patch content must fail closed, got %v", err)
	}
}

func TestSourceClosurePreservesSymlinkText(t *testing.T) {
	for _, target := range []string{"/etc/systemd/system/forge-scout.service", "../../outside", "missing/target", "../a/../missing", "../未作成/é"} {
		t.Run(target, func(t *testing.T) {
			root, destination := t.TempDir(), t.TempDir()
			if err := os.Symlink(target, filepath.Join(root, "link")); err != nil {
				t.Fatal(err)
			}
			before, err := sourceTreeDigestContext(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			if err := copySourceTreeContext(t.Context(), root, destination, 0); err != nil {
				t.Fatal(err)
			}
			got, err := os.Readlink(filepath.Join(destination, "link"))
			if err != nil || got != target {
				t.Fatalf("link text=%q, want %q: %v", got, target, err)
			}
			after, err := sourceTreeDigestContext(t.Context(), destination)
			if err != nil || after != before {
				t.Fatalf("copied closure=%s, want %s: %v", after, before, err)
			}
		})
	}
}

func TestSourceClosureRejectsInvalidSymlinkText(t *testing.T) {
	for _, target := range []string{"\xff", "../valid/\xff/end"} {
		t.Run(fmt.Sprintf("%x", target), func(t *testing.T) {
			root := t.TempDir()
			if err := os.Symlink(target, filepath.Join(root, "invalid-link")); err != nil {
				t.Fatal(err)
			}
			_, err := sourceTreeDigestContext(t.Context(), root)
			if err == nil || code(err) == nvkrerr.CodeInternal || !strings.Contains(err.Error(), "invalid-link has invalid link text") {
				t.Fatalf("invalid target reached canonical hashing: %v", err)
			}
		})
	}
}

func TestSourceInspectionPreservesDirectorySwappedToHostSymlink(t *testing.T) {
	root := t.TempDir()
	original := filepath.Join(root, "source")
	if err := os.Mkdir(original, 0o755); err != nil {
		t.Fatal(err)
	}
	rootDir, _, err := securepath.OpenDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	defer rootDir.Close()
	names, err := sourceChildNames(rootDir)
	if err != nil || len(names) != 1 || names[0] != "source" {
		t.Fatalf("source enumeration fixture failed: %v %v", names, err)
	}

	// The enumerated entry was a directory. Replace its pathname before inspection
	// with a symlink to an external directory. Descriptor-relative inspection must
	// ignore the stale DirEntry type and must never traverse the replacement.
	if err := os.Rename(original, original+"-old"); err != nil {
		t.Fatal(err)
	}
	external := t.TempDir()
	canary := filepath.Join(external, "host-canary")
	if err := os.WriteFile(canary, []byte("must-not-import"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, original); err != nil {
		t.Fatal(err)
	}
	entry, err := securepath.InspectChild(rootDir, names[0], names[0])
	if err != nil || entry.Kind != "symlink" || entry.Target != external || entry.File != nil {
		t.Fatalf("source inspection must retain link text without opening its target: %+v %v", entry, err)
	}
	destination := t.TempDir()
	if err := copySourceTreeContext(t.Context(), root, destination, 0); err != nil {
		t.Fatal(err)
	}
	if got, err := os.Readlink(filepath.Join(destination, "source")); err != nil || got != external {
		t.Fatalf("snapshot must copy only the symlink: %q %v", got, err)
	}
}

func TestSourceCopyRejectsSymlinkedDestinationDirectory(t *testing.T) {
	for _, targetKind := range []string{"absolute", "relative"} {
		t.Run(targetKind, func(t *testing.T) {
			root, destination, outside := t.TempDir(), t.TempDir(), t.TempDir()
			if err := os.Mkdir(filepath.Join(root, "nested"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(root, "nested", "input"), []byte("source"), 0o644); err != nil {
				t.Fatal(err)
			}
			target := outside
			if targetKind == "relative" {
				var err error
				target, err = filepath.Rel(destination, outside)
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(target, filepath.Join(destination, "nested")); err != nil {
				t.Fatal(err)
			}
			if err := copySourceTreeContext(t.Context(), root, destination, 0); err == nil {
				t.Fatal("copy wrote through a symlinked directory")
			}
			if _, err := os.Lstat(filepath.Join(outside, "input")); !os.IsNotExist(err) {
				t.Fatalf("copy wrote outside destination: %v", err)
			}
		})
	}
}

func TestSourceClosureBindsEmptyDirectoriesAndModes(t *testing.T) {
	root := t.TempDir()
	base, err := sourceTreeDigestContext(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(root, "build-visible-empty")
	if err := os.Mkdir(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	withDirectory, err := sourceTreeDigestContext(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if withDirectory == base {
		t.Fatal("build-visible empty directory was omitted from source closure identity")
	}
	if err := os.Chmod(empty, 0o700); err != nil {
		t.Fatal(err)
	}
	withChangedMode, err := sourceTreeDigestContext(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if withChangedMode == withDirectory {
		t.Fatal("empty-directory permission change was omitted from source closure identity")
	}
	file := filepath.Join(root, "build-visible-file")
	if err := os.WriteFile(file, []byte("input\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o755); err != nil {
		t.Fatal(err)
	}
	withExecutable, err := sourceTreeDigestContext(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0o644); err != nil {
		t.Fatal(err)
	}
	withNonExecutable, err := sourceTreeDigestContext(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if withNonExecutable == withExecutable {
		t.Fatal("file permission change was omitted from source closure identity")
	}
}

func TestSourceClosureUsesVersionedCanonicalTreeManifest(t *testing.T) {
	root := t.TempDir()
	empty := filepath.Join(root, "empty")
	if err := os.Mkdir(empty, 0o710); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(empty, 0o710); err != nil {
		t.Fatal(err)
	}
	payload := filepath.Join(root, "payload")
	payloadBytes := []byte("pinned source bytes\n")
	if err := os.WriteFile(payload, payloadBytes, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(payload, 0o640); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "current")
	if err := os.Symlink("payload", link); err != nil {
		t.Fatal(err)
	}
	linkInfo, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}

	manifest, err := sourceTreeManifestContext(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	payloadDigest := fmt.Sprintf("sha256:%x", sha256.Sum256(payloadBytes))
	want := sourceClosureManifest{
		SchemaVersion: sourceClosureSchema,
		Entries: []sourceClosureEntry{
			{Path: "current", Type: "symlink", Mode: fmt.Sprintf("%04o", linkInfo.Mode().Perm()), Target: "payload"},
			{Path: "empty", Type: "directory", Mode: "0710"},
			{Path: "payload", Type: "file", Mode: "0640", ContentDigest: payloadDigest},
		},
	}
	if !reflect.DeepEqual(manifest, want) {
		t.Fatalf("source closure manifest mismatch:\n got: %#v\nwant: %#v", manifest, want)
	}
	gotDigest, err := sourceTreeDigestContext(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	wantDigest, err := canonical.Digest(canonical.KindSourceClosure, manifest)
	if err != nil {
		t.Fatal(err)
	}
	if gotDigest != wantDigest {
		t.Fatalf("source closure does not use canonical domain digest: got %s want %s", gotDigest, wantDigest)
	}

	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("empty", link); err != nil {
		t.Fatal(err)
	}
	retargeted, err := sourceTreeDigestContext(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if retargeted == gotDigest {
		t.Fatal("symlink target change was omitted from source closure identity")
	}
}

func TestSourceClosureManifestCanonicalGolden(t *testing.T) {
	manifest := sourceClosureManifest{
		SchemaVersion: sourceClosureSchema,
		Entries: []sourceClosureEntry{
			{Path: "bin", Type: "directory", Mode: "0755"},
			{Path: "bin/tool", Type: "file", Mode: "0755", ContentDigest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},
			{Path: "current", Type: "symlink", Mode: "0777", Target: "bin/tool"},
		},
	}
	got, err := canonical.Digest(canonical.KindSourceClosure, manifest)
	if err != nil {
		t.Fatal(err)
	}
	const want = "sha256:9e0f4631116ad6781c5f63ff1ccab9b78a2bd86b712d8f0aa8e51e33acdddf9e"
	if got != want {
		t.Fatalf("source closure canonical golden changed: got %s want %s", got, want)
	}
}

const goodSourceCommit = "70d3cc986aa8221cd1dfb1121852688902d3bf53"
