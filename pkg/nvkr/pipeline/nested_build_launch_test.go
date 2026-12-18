// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/execution"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

func TestNestedBuildLaunchArguments(t *testing.T) {
	for _, scenario := range []string{"ordinary", "nested", "changed daemon before producer"} {
		t.Run(scenario, func(t *testing.T) {
			runtime, image, dir := imageAdmissionRuntimeFixture(t)
			node := nestedBuildNode(image)
			launch := filepath.Join(dir, "producer-argv")
			// The fake records the actual create argv and stops there. It models
			// image authentication and private transport, not an EFI build.
			script := fmt.Sprintf(`#!/bin/sh
case "$1" in
info) cat %q;;
version) printf '%%s\n' '{}';;
image) cat %q;;
run|start|logs|ps) exit 0;;
volume) if [ "$2" = create ]; then for arg do :; done; printf '%%s\n' "$arg"; fi;;
cp) cat >/dev/null;;
wait) printf '0\n';;
rm) case "$*" in *-prepare)
  if [ %q = 'changed daemon before producer' ]; then
    printf '%%s\n' '{"ID":"changed","OSType":"linux","Architecture":"amd64"}' > %q
  fi;; esac;;
create) case "$*" in *-prepare*) exit 0;; esac
  printf '%%s\0' "$@" > %q
  exit 71;;
*) exit 94;;
esac
`, filepath.Join(dir, "daemon"), filepath.Join(dir, "image"), scenario, filepath.Join(dir, "daemon"), launch)
			writeNestedFixture(t, runtime, script, 0o755)
			opts := RunOptions{Ctx: t.Context(), Launch: true, Runtime: runtime, Stdout: io.Discard, Stderr: io.Discard,
				SourceRoot: filepath.Join(t.TempDir(), "src")}
			if scenario == "ordinary" {
				node.BuildKitProfile, node.BuildKitProfileGrant, node.OutputType = "", "", "oci-image"
				opts.ImageAccess = ImageAnonymous
			} else {
				var err error
				opts.NestedBuild, err = AdmitNestedBuild(t.Context(), node, runtime, []string{execution.RootlessNestedBuildProfile}, ImageAnonymous)
				if err != nil {
					t.Fatal(err)
				}
				// No second ImageAccess route: the launch must retain the
				// prepared image from its original admission receipt.
			}
			stageNestedLaunchSource(t, node, opts.SourceRoot)
			_, err := (Local{}).ExecNode(node, opts)
			if code(err) != e.CodeBuildFailed {
				t.Fatalf("did not reach the intended launch boundary: %v", err)
			}
			raw, readErr := os.ReadFile(launch)
			if scenario == "changed daemon before producer" {
				if !os.IsNotExist(readErr) || !strings.Contains(err.Error(), "changed after admission") {
					t.Fatalf("producer launched after daemon changed: read=%v run=%v argv=%q", readErr, err, raw)
				}
				return
			}
			if readErr != nil || !strings.Contains(err.Error(), "exit status 71") {
				t.Fatalf("recording runtime did not observe producer create: read=%v run=%v", readErr, err)
			}
			args := strings.Split(string(bytes.TrimSuffix(raw, []byte{0})), "\x00")
			// Only attempt-owned identities vary. Keep every flag, mount option,
			// empty argument and command argument in the exact comparison.
			container := regexp.MustCompile(`^nvkr-[0-9]+-[0-9]+-build-qcow-imager-amd64$`)
			volume := regexp.MustCompile(`nvkr-buildkit-[0-9a-f]{24}`)
			for i, arg := range args {
				if container.MatchString(arg) {
					args[i] = "BUILD"
				} else {
					args[i] = volume.ReplaceAllString(arg, "VOLUME")
				}
			}
			want := []string{"create", "--pull=never", "--name", "BUILD", "--platform", "linux/amd64", "--network=default"}
			for _, env := range node.Env {
				want = append(want, "-e", env.Name+"="+env.Value)
			}
			flags := "BUILDKITD_FLAGS=--oci-worker-snapshotter=overlayfs"
			if scenario == "nested" {
				flags += " --allow-insecure-entitlement security.insecure"
			}
			want = append(want, "--user", "1000:1000", "--security-opt", "seccomp=unconfined",
				"--security-opt", "apparmor=unconfined", "--security-opt", "systempaths=unconfined",
				"--entrypoint", "", "-e", flags,
				"--mount", "type=volume,source=VOLUME-source,destination=/src,volume-nocopy,readonly",
				"--mount", "type=volume,source=VOLUME-output,destination=/src/out,volume-nocopy",
				"-w", "/src", image)
			want = append(want, node.Command...)
			if !slices.Equal(args, want) {
				t.Fatalf("producer outer arguments changed:\n got %#v\nwant %#v", args, want)
			}
		})
	}
}

// Exercise the real launch, collection and result handoff. Only the Docker
// commands are simulated; neither the transport nor the result is prefilled.
func TestNestedBuildReturnsCollectedInventory(t *testing.T) {
	runtime, image, dir := imageAdmissionRuntimeFixture(t)
	node := nestedBuildNode(image)
	node.ArtifactPath = "out/qcow-imager.efi"
	const report = "checksum\nmkosi report"
	writeNestedFixture(t, filepath.Join(dir, "qcow-imager.efi"), "EFI", 0o644)
	writeNestedFixture(t, filepath.Join(dir, "qcow-imager.efi.manifest"), report, 0o644)
	writeNestedFixture(t, runtime, fmt.Sprintf(`#!/bin/sh
case "$1" in
info) cat %q;;
version) printf '%%s\n' '{}';;
image) cat %q;;
run|start|logs|ps|create|rm) exit 0;;
volume) if [ "$2" = create ]; then for arg do :; done; printf '%%s\n' "$arg"; fi;;
cp) case "$2" in
  -) cat >/dev/null;;
  *:/src/out/qcow-imager.efi|*:/src/out/qcow-imager.efi.manifest) COPYFILE_DISABLE=1 tar -C %q -cf - "${2##*/}";;
  *) exit 93;;
  esac;;
wait) printf '0\n';;
*) exit 94;;
esac
`, filepath.Join(dir, "daemon"), filepath.Join(dir, "image"), dir), 0o755)
	admission, err := AdmitNestedBuild(t.Context(), node, runtime, []string{execution.RootlessNestedBuildProfile}, ImageAnonymous)
	if err != nil {
		t.Fatal(err)
	}
	opts := RunOptions{Ctx: t.Context(), Launch: true, Runtime: runtime, Stdout: io.Discard, Stderr: io.Discard,
		SourceRoot: filepath.Join(t.TempDir(), "src"), NestedBuild: admission, CollectImagerInventory: true}
	stageNestedLaunchSource(t, node, opts.SourceRoot)
	result, err := (Local{}).ExecNode(node, opts)
	if err != nil || result == nil || result.ImagerInventory != report || result.SHA256 != FileDigest([]byte("EFI")) {
		t.Fatalf("missing or changed EFI/report pair: %+v, %v", result, err)
	}
}

func stageNestedLaunchSource(t *testing.T, node ir.Node, root string) {
	t.Helper()
	source := filepath.Join(root, node.SourceDest)
	if err := os.MkdirAll(source, 0o755); err != nil {
		t.Fatal(err)
	}
	writeNestedFixture(t, filepath.Join(source, "Dockerfile"), "FROM scratch\n", 0o644)
	closure, err := sourceTreeDigestContext(t.Context(), source)
	if err != nil {
		t.Fatal(err)
	}
	path, err := sourceReceiptPath(root, node.SourceDest)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeSourceReceiptContext(t.Context(), path, sourceReceipt{
		Schema: sourceReceiptSchema, Commit: node.SourceCommit, TreeHash: node.SourceTreeHash,
		VendorSpecDigest: node.VendorSpecDigest, ClosureDigest: closure,
	}); err != nil {
		t.Fatal(err)
	}
}
