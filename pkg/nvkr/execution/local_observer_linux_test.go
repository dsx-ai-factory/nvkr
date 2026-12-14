// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package execution

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	nvkrerr "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"golang.org/x/sys/unix"
)

func TestHostPlatformForMachine(t *testing.T) {
	for _, test := range []struct {
		machine  string
		want     HostPlatform
		wantCode nvkrerr.Code
	}{
		{machine: "x86_64", want: HostPlatformLinuxAMD64},
		{machine: "amd64", want: HostPlatformLinuxAMD64},
		{machine: "aarch64", want: HostPlatformLinuxARM64},
		{machine: "arm64", want: HostPlatformLinuxARM64},
		{machine: "riscv64", wantCode: nvkrerr.CodeEngineCapability},
	} {
		t.Run(test.machine, func(t *testing.T) {
			got, err := hostPlatformForMachine(test.machine)
			if test.wantCode != "" {
				if code := errorCode(err); code != test.wantCode {
					t.Fatalf("error = %v, want %s", err, test.wantCode)
				}
				return
			}
			if err != nil || got != test.want {
				t.Fatalf("platform = %q, error = %v; want %q", got, err, test.want)
			}
		})
	}
}

func TestLinuxLocalObserverRetainsHeldWorkspaceCapability(t *testing.T) {
	root := t.TempDir()
	workspacePath := filepath.Join(root, "workspace")
	if err := os.Mkdir(workspacePath, 0o700); err != nil {
		t.Fatal(err)
	}
	workspace, err := os.Open(workspacePath)
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.Close()

	movedPath := filepath.Join(root, "admitted-workspace")
	if err := os.Rename(workspacePath, movedPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(workspacePath, 0o700); err != nil {
		t.Fatal(err)
	}

	lease, err := (systemLocalObserver{}).Open(context.Background(), workspace)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	observation, ok := lease.(*linuxLocalObservation)
	if !ok {
		t.Fatalf("lease type = %T, want *linuxLocalObservation", lease)
	}
	var held, moved, replacement unix.Stat_t
	if err := unix.Fstat(observation.workspaceFD, &held); err != nil {
		t.Fatal(err)
	}
	if err := unix.Stat(movedPath, &moved); err != nil {
		t.Fatal(err)
	}
	if err := unix.Stat(workspacePath, &replacement); err != nil {
		t.Fatal(err)
	}
	if held.Dev != moved.Dev || held.Ino != moved.Ino {
		t.Fatal("observer did not retain the caller's held workspace directory")
	}
	if held.Dev == replacement.Dev && held.Ino == replacement.Ino {
		t.Fatal("observer followed the replaceable workspace pathname")
	}
}

func TestLinuxLocalObserverRequiresWriteAndTraversalAccess(t *testing.T) {
	workspace, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.Close()

	var gotMode uint32
	lease, err := openLinuxLocalObservation(context.Background(), workspace,
		func(_ int, path string, mode uint32, flags int) error {
			if path != "." || flags != unix.AT_EACCESS {
				t.Fatalf("access check path = %q, flags = %d", path, flags)
			}
			gotMode = mode
			return unix.EACCES
		}, systemKVMOperations)
	if lease != nil || err == nil {
		t.Fatalf("lease = %#v, error = %v; want access failure", lease, err)
	}
	if gotMode != unix.W_OK|unix.X_OK {
		t.Fatalf("access mode = %d, want W_OK|X_OK (%d)", gotMode, unix.W_OK|unix.X_OK)
	}
}

func TestLinuxLocalObserverRechecksWorkspaceAccess(t *testing.T) {
	workspace, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.Close()

	checks := 0
	lease, err := openLinuxLocalObservation(context.Background(), workspace,
		func(_ int, _ string, _ uint32, _ int) error {
			checks++
			if checks > 1 {
				return unix.EACCES
			}
			return nil
		}, systemKVMOperations)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	if _, err := lease.Observe(context.Background()); err == nil {
		t.Fatal("observation accepted a workspace that lost write/traversal access")
	}
	if checks != 2 {
		t.Fatalf("workspace access checks = %d, want open plus observation", checks)
	}
}

func TestLinuxLocalObservationExercisesSystemProbesOnce(t *testing.T) {
	kvm := systemKVMOperations
	kvm.open = func(string, int, uint32) (int, error) { return -1, unix.ENOENT }
	lease, err := openLinuxLocalObservation(context.Background(), openLocalWorkspace(t), unix.Faccessat, kvm)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := lease.Close(); err != nil {
			t.Error(err)
		}
	})
	facts, err := lease.Observe(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	wantPlatform, err := hostPlatformForMachine(runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	if facts.Platform != wantPlatform {
		t.Fatalf("platform = %q, want %q", facts.Platform, wantPlatform)
	}
	if facts.Resources.CPUMillis == 0 {
		t.Fatalf("Linux CPU probe returned no capacity: %#v", facts.Resources)
	}
	if !errors.Is(facts.capabilityErrors[CapabilityKVM], unix.ENOENT) {
		t.Fatalf("absent KVM lost its open error: %v", facts.capabilityErrors)
	}
	if len(facts.Capabilities) != 0 {
		t.Fatalf("injected absent KVM was exposed: %#v", facts.Capabilities)
	}
	if _, err := lease.Observe(context.Background()); errorCode(err) != nvkrerr.CodeInternal {
		t.Fatalf("second observation error = %v, want %s", err, nvkrerr.CodeInternal)
	}
}

func TestLinuxLocalObservationDuplicatesHeldVMCapabilities(t *testing.T) {
	kvm := systemKVMOperations
	kvm.open = func(string, int, uint32) (int, error) {
		return unix.Open("/dev/null", unix.O_RDWR|unix.O_CLOEXEC, 0)
	}
	kvm.ioctl = func(int, uint) (int, error) { return kvmExpectedVersion, nil }
	lease, err := openLinuxLocalObservation(context.Background(), openLocalWorkspace(t), unix.Faccessat, kvm)
	if err != nil {
		t.Fatal(err)
	}
	observation, ok := lease.(*linuxLocalObservation)
	if !ok {
		t.Fatalf("lease type = %T, want *linuxLocalObservation", lease)
	}
	if available, err := observation.observeKVM(); err != nil || !available {
		t.Fatalf("injected KVM observation = %t, %v; want available", available, err)
	}
	workspace, err := observation.holdWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.Close()
	kvmDevice, err := observation.holdKVM()
	if err != nil {
		t.Fatal(err)
	}
	defer kvmDevice.Close()
	if err := observation.Close(); err != nil {
		t.Fatal(err)
	}
	if info, err := workspace.Stat(); err != nil || !info.IsDir() {
		t.Fatalf("duplicated workspace = %#v, error = %v", info, err)
	}
	if info, err := kvmDevice.Stat(); err != nil || info.Mode()&os.ModeDevice == 0 {
		t.Fatalf("duplicated KVM capability = %#v, error = %v", info, err)
	}
	if _, err := observation.holdWorkspace(); errorCode(err) != nvkrerr.CodeEngineCapability {
		t.Fatalf("closed workspace hold error = %v, want %s", err, nvkrerr.CodeEngineCapability)
	}
	if _, err := observation.holdKVM(); errorCode(err) != nvkrerr.CodeEngineCapability {
		t.Fatalf("closed KVM hold error = %v, want %s", err, nvkrerr.CodeEngineCapability)
	}
}

func TestLinuxLocalObservationFailedAttemptConsumesLease(t *testing.T) {
	observation := linuxLocalObservation{}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := observation.Observe(canceled); errorCode(err) != nvkrerr.CodeTimeout {
		t.Fatalf("first observation error = %v, want %s", err, nvkrerr.CodeTimeout)
	}
	if _, err := observation.Observe(context.Background()); errorCode(err) != nvkrerr.CodeInternal {
		t.Fatalf("second observation error = %v, want %s", err, nvkrerr.CodeInternal)
	}
}

func TestDuplicateWorkspaceDirectoryProtectsDescriptorLifetime(t *testing.T) {
	workspace, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	closed := make(chan struct{})
	type duplicateResult struct {
		fd  int
		err error
	}
	duplicated := make(chan duplicateResult, 1)
	go func() {
		fd, duplicateErr := duplicateWorkspaceDirectory(workspace, func(raw uintptr) (int, error) {
			close(entered)
			<-closed
			var stat unix.Stat_t
			if err := unix.Fstat(int(raw), &stat); err != nil {
				return -1, err
			}
			if stat.Mode&unix.S_IFMT != unix.S_IFDIR {
				return -1, unix.ENOTDIR
			}
			return unix.FcntlInt(raw, unix.F_DUPFD_CLOEXEC, 0)
		})
		duplicated <- duplicateResult{fd: fd, err: duplicateErr}
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("descriptor duplication did not enter SyscallConn.Control")
	}
	if err := workspace.Close(); err != nil {
		t.Fatal(err)
	}
	close(closed)
	result := <-duplicated
	if result.err != nil {
		t.Fatal(result.err)
	}
	defer unix.Close(result.fd)
	var stat unix.Stat_t
	if err := unix.Fstat(result.fd, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFDIR {
		t.Fatalf("duplicated workspace descriptor is not a directory: stat=%#v error=%v", stat, err)
	}
}

func TestDuplicateWorkspaceDirectoryFailuresAreCoded(t *testing.T) {
	workspace, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := duplicateWorkspaceDirectory(workspace, func(uintptr) (int, error) {
		return -1, unix.EMFILE
	}); errorCode(err) != nvkrerr.CodeEngineCapability || !errors.Is(err, unix.EMFILE) {
		t.Fatalf("duplicate failure = %v, want %s wrapping EMFILE", err, nvkrerr.CodeEngineCapability)
	}
	if _, err := duplicateWorkspaceDirectory(workspace, func(uintptr) (int, error) {
		return -1, nil
	}); errorCode(err) != nvkrerr.CodeInternal {
		t.Fatalf("invalid descriptor error = %v, want %s", err, nvkrerr.CodeInternal)
	}
	if err := workspace.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := duplicateWorkspaceDirectory(workspace, func(raw uintptr) (int, error) {
		return unix.FcntlInt(raw, unix.F_DUPFD_CLOEXEC, 0)
	}); errorCode(err) != nvkrerr.CodeEngineCapability {
		t.Fatalf("closed workspace error = %v, want %s", err, nvkrerr.CodeEngineCapability)
	}
}

func TestLinuxObservationCodedProbeFailures(t *testing.T) {
	observation := linuxLocalObservation{workspaceFD: -1}
	if err := observation.requireWorkspaceAccess(); errorCode(err) != nvkrerr.CodeInternal {
		t.Fatalf("closed workspace access error = %v, want %s", err, nvkrerr.CodeInternal)
	}
	if _, err := availableScratchMiB(-1); errorCode(err) != nvkrerr.CodeInternal {
		t.Fatalf("closed workspace capacity error = %v, want %s", err, nvkrerr.CodeInternal)
	}
	if _, err := hostPlatformForMachine("riscv64"); errorCode(err) != nvkrerr.CodeEngineCapability {
		t.Fatalf("unsupported platform error = %v, want %s", err, nvkrerr.CodeEngineCapability)
	}
}

func TestAvailableScratchMiBFailClosed(t *testing.T) {
	readFailure := errors.New("statfs failed")
	for _, test := range []struct {
		name      string
		fd        int
		stat      unix.Statfs_t
		statfsErr error
		nilStatfs bool
		want      uint64
		wantCode  nvkrerr.Code
		wantErr   error
	}{
		{name: "closed handle", fd: -1, wantCode: nvkrerr.CodeInternal},
		{name: "missing observer", fd: 7, nilStatfs: true, wantCode: nvkrerr.CodeInternal},
		{name: "statfs failure", fd: 7, statfsErr: readFailure, wantCode: nvkrerr.CodeEngineCapability, wantErr: readFailure},
		{name: "read only", fd: 7, stat: unix.Statfs_t{Flags: unix.ST_RDONLY}, wantCode: nvkrerr.CodeEngineCapability},
		{name: "zero block size", fd: 7, stat: unix.Statfs_t{}, wantCode: nvkrerr.CodeEngineCapability},
		{name: "negative block size", fd: 7, stat: unix.Statfs_t{Bsize: -1}, wantCode: nvkrerr.CodeEngineCapability},
		{name: "overflow", fd: 7, stat: unix.Statfs_t{Bsize: 2, Bavail: math.MaxUint64}, wantCode: nvkrerr.CodeEngineCapability},
		{name: "capacity", fd: 7, stat: unix.Statfs_t{Bsize: 4096, Bavail: 512}, want: 2},
		{name: "fragment capacity", fd: 7, stat: unix.Statfs_t{Frsize: 1024, Bsize: 4096, Bavail: 1024}, want: 1},
		{name: "memory-backed ephemeral capacity", fd: 7, stat: unix.Statfs_t{Type: unix.TMPFS_MAGIC, Bsize: 4096, Bavail: 512}, want: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			var statfs localStatfs
			if !test.nilStatfs {
				statfs = func(fd int, stat *unix.Statfs_t) error {
					if fd != test.fd {
						t.Fatalf("statfs fd = %d, want %d", fd, test.fd)
					}
					*stat = test.stat
					return test.statfsErr
				}
			}
			got, err := availableScratchMiBWith(test.fd, statfs)
			if got != test.want || errorCode(err) != test.wantCode {
				t.Fatalf("capacity = %d, error = %v; want capacity=%d code=%s",
					got, err, test.want, test.wantCode)
			}
			if test.wantErr != nil && !errors.Is(err, test.wantErr) {
				t.Fatalf("error = %v, want wrapped %v", err, test.wantErr)
			}
		})
	}
}

func TestObserveKVMDetection(t *testing.T) {
	for _, test := range []struct {
		name            string
		openErr         error
		fstatErr        error
		mode            uint32
		version         int
		ioctlErr        error
		wantExposed     bool
		wantUnavailable bool
		wantCode        nvkrerr.Code
		wantClosed      bool
	}{
		{name: "absent", openErr: unix.ENOENT, wantCode: nvkrerr.CodeEngineCapability, wantUnavailable: true},
		{name: "permission denied", openErr: unix.EACCES, wantCode: nvkrerr.CodeEngineCapability, wantUnavailable: true},
		{name: "device unavailable", openErr: unix.ENODEV, wantCode: nvkrerr.CodeEngineCapability, wantUnavailable: true},
		{name: "device disconnected", openErr: unix.ENXIO, wantCode: nvkrerr.CodeEngineCapability, wantUnavailable: true},
		{name: "operation denied", openErr: unix.EPERM, wantCode: nvkrerr.CodeEngineCapability, wantUnavailable: true},
		{name: "unexpected open failure", openErr: unix.EIO, wantCode: nvkrerr.CodeEngineCapability},
		{name: "stat failure", fstatErr: unix.EIO, wantCode: nvkrerr.CodeEngineCapability, wantClosed: true},
		{name: "not character device", mode: unix.S_IFREG, wantCode: nvkrerr.CodeEngineCapability, wantClosed: true},
		{name: "ioctl permission failure", mode: unix.S_IFCHR, ioctlErr: unix.EACCES, wantCode: nvkrerr.CodeEngineCapability},
		{name: "ioctl failure", mode: unix.S_IFCHR, ioctlErr: unix.EIO, wantCode: nvkrerr.CodeEngineCapability},
		{name: "version mismatch", mode: unix.S_IFCHR, version: kvmExpectedVersion - 1, wantCode: nvkrerr.CodeEngineCapability},
		{name: "exposed", mode: unix.S_IFCHR, version: kvmExpectedVersion, wantExposed: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			closed := false
			wantFlags := unix.O_RDWR | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
			observation := linuxLocalObservation{
				workspaceFD: -1, kvmFD: -1,
				kvm: localKVMOperations{
					open: func(path string, flags int, mode uint32) (int, error) {
						if path != kvmDevicePath || flags != wantFlags || mode != 0 {
							t.Fatalf("open path=%q flags=%d mode=%d", path, flags, mode)
						}
						return 41, test.openErr
					},
					fstat: func(_ int, stat *unix.Stat_t) error {
						stat.Mode = test.mode
						return test.fstatErr
					},
					ioctl: func(_ int, request uint) (int, error) {
						if request != kvmGetAPIVersion {
							t.Fatalf("ioctl request = %#x, want %#x", request, kvmGetAPIVersion)
						}
						return test.version, test.ioctlErr
					},
					close: func(int) error { closed = true; return nil },
				},
			}
			exposed, err := observation.observeKVM()
			if errorCode(err) != test.wantCode || exposed != test.wantExposed {
				t.Fatalf("exposed = %t, error = %v; want exposed=%t code=%s",
					exposed, err, test.wantExposed, test.wantCode)
			}
			if unavailableKVMOpen(err) != test.wantUnavailable {
				t.Fatalf("KVM open classification changed: %v", err)
			}
			if test.openErr != nil {
				var pathErr *os.PathError
				if !errors.Is(err, test.openErr) || !errors.As(err, &pathErr) || pathErr.Op != "open" || pathErr.Path != "/dev/kvm" {
					t.Fatalf("open errno or device path lost: %v", err)
				}
			}
			if closed != test.wantClosed {
				t.Fatalf("device closed = %t, want %t", closed, test.wantClosed)
			}
		})
	}
}

func TestVMObservationOnlyOpensRequiredKVM(t *testing.T) {
	for _, required := range []bool{false, true} {
		t.Run(fmt.Sprintf("required=%t", required), func(t *testing.T) {
			opens := 0
			kvm := systemKVMOperations
			kvm.open = func(string, int, uint32) (int, error) { opens++; return -1, unix.ENOENT }
			lease, err := openLinuxLocalObservation(t.Context(), openLocalWorkspace(t), unix.Faccessat, kvm)
			if err != nil {
				t.Fatal(err)
			}
			defer lease.Close()
			observation := lease.(*linuxLocalObservation)
			observation.selectVMKVM(required)
			if _, err := observation.Observe(t.Context()); err != nil {
				t.Fatal(err)
			}
			if _, err := observation.reobserve(t.Context()); err != nil {
				t.Fatal(err)
			}
			want := 0
			if required {
				want = 2
			}
			if opens != want {
				t.Fatalf("KVM opens=%d, want %d", opens, want)
			}
		})
	}
}
