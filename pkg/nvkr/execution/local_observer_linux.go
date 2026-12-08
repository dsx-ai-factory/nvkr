// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package execution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"golang.org/x/sys/unix"
)

const (
	kvmDevicePath      = "/dev/kvm"
	kvmGetAPIVersion   = uint(0xAE00) // _IO(KVMIO, 0x00), from linux/kvm.h.
	kvmExpectedVersion = 12
)

type systemLocalObserver struct{}

type linuxLocalObservation struct {
	skipKVM     bool
	workspaceFD int
	kvmFD       int
	access      localAccessCheck
	kvm         localKVMOperations
	observed    atomic.Bool
}

func (observation *linuxLocalObservation) holdWorkspace() (*os.File, error) {
	return holdLocalFD(observation.workspaceFD, "local VM workspace")
}

func (observation *linuxLocalObservation) holdKVM() (*os.File, error) {
	if observation.kvmFD < 0 {
		return nil, e.New(e.CodeEngineCapability,
			"local VM admission has no held KVM device")
	}
	return holdLocalFD(observation.kvmFD, "local KVM device")
}

func (systemLocalObserver) Open(ctx context.Context, workspace *os.File) (localObservationLease, error) {
	return openLinuxLocalObservation(ctx, workspace, unix.Faccessat, systemKVMOperations)
}

type localAccessCheck func(int, string, uint32, int) error

type localKVMOperations struct {
	open  func(string, int, uint32) (int, error)
	fstat func(int, *unix.Stat_t) error
	ioctl func(int, uint) (int, error)
	close func(int) error
}

var systemKVMOperations = localKVMOperations{
	open: unix.Open, fstat: unix.Fstat, ioctl: unix.IoctlRetInt, close: unix.Close,
}

func openLinuxLocalObservation(
	ctx context.Context,
	workspace *os.File,
	checkAccess localAccessCheck,
	kvm localKVMOperations,
) (localObservationLease, error) {
	if err := localObservationContextError(ctx, "opening local Linux observation"); err != nil {
		return nil, err
	}
	if workspace == nil {
		return nil, e.New(e.CodeUsage, "opening local Linux observation requires a held workspace directory")
	}
	workspaceFD, err := duplicateWorkspaceDirectory(workspace, func(fd uintptr) (int, error) {
		return unix.FcntlInt(fd, unix.F_DUPFD_CLOEXEC, 0)
	})
	if err != nil {
		return nil, err
	}
	var stat unix.Stat_t
	if err := unix.Fstat(workspaceFD, &stat); err != nil {
		_ = unix.Close(workspaceFD)
		return nil, e.Wrap(e.CodeEngineCapability, err, "inspecting the held local workspace directory")
	}
	if stat.Mode&unix.S_IFMT != unix.S_IFDIR {
		_ = unix.Close(workspaceFD)
		return nil, e.New(e.CodeEngineCapability, "held local workspace capability is not a directory")
	}
	if checkAccess == nil {
		_ = unix.Close(workspaceFD)
		return nil, e.New(e.CodeInternal, "local workspace access checker is absent")
	}
	if kvm.open == nil || kvm.fstat == nil || kvm.ioctl == nil || kvm.close == nil {
		_ = unix.Close(workspaceFD)
		return nil, e.New(e.CodeInternal, "local KVM observer is incomplete")
	}
	observation := &linuxLocalObservation{
		workspaceFD: workspaceFD, kvmFD: -1, access: checkAccess, kvm: kvm,
	}
	if err := observation.requireWorkspaceAccess(); err != nil {
		_ = unix.Close(workspaceFD)
		return nil, err
	}
	return observation, nil
}

func (observation *linuxLocalObservation) Observe(ctx context.Context) (ObservedHostFacts, error) {
	if !observation.observed.CompareAndSwap(false, true) {
		return ObservedHostFacts{}, e.New(e.CodeInternal,
			"local Linux observation lease has already been used")
	}
	return observation.observeCurrent(ctx)
}

func (observation *linuxLocalObservation) reobserve(ctx context.Context) (ObservedHostFacts, error) {
	if !observation.observed.Load() {
		return ObservedHostFacts{}, e.New(e.CodeInternal,
			"local Linux observation lease has not completed initial observation")
	}
	return observation.observeCurrent(ctx)
}

func (observation *linuxLocalObservation) observeCurrent(ctx context.Context) (ObservedHostFacts, error) {
	if err := localObservationContextError(ctx, "observing local Linux execution host"); err != nil {
		return ObservedHostFacts{}, err
	}
	if err := observation.requireWorkspaceAccess(); err != nil {
		return ObservedHostFacts{}, err
	}
	platform, err := localLinuxPlatform()
	if err != nil {
		return ObservedHostFacts{}, err
	}
	cpuMillis, err := availableCPUMillis()
	if err != nil {
		return ObservedHostFacts{}, err
	}
	memoryMiB, err := availableMemoryMiB()
	if err != nil {
		return ObservedHostFacts{}, err
	}
	scratchMiB, err := availableScratchMiB(observation.workspaceFD)
	if err != nil {
		return ObservedHostFacts{}, err
	}
	kvm := false
	if !observation.skipKVM {
		kvm, err = observation.observeKVM()
	}
	if err != nil && !unavailableKVMOpen(err) {
		return ObservedHostFacts{}, err
	}
	if err := localObservationContextError(ctx, "observing local Linux execution host"); err != nil {
		return ObservedHostFacts{}, err
	}

	facts := ObservedHostFacts{
		Platform: platform,
		Resources: ResourceCapacity{
			CPUMillis: cpuMillis, MemoryMiB: memoryMiB, EphemeralStorageMiB: scratchMiB,
		},
	}
	if kvm {
		facts.Capabilities = []CapabilityName{CapabilityKVM}
	} else if err != nil {
		facts.capabilityErrors = map[CapabilityName]error{CapabilityKVM: err}
	}
	return facts, nil
}

func (observation *linuxLocalObservation) requireWorkspaceAccess() error {
	if observation.workspaceFD < 0 {
		return e.New(e.CodeInternal, "local workspace directory handle is closed")
	}
	if observation.access == nil {
		return e.New(e.CodeInternal, "local workspace access checker is absent")
	}
	if err := observation.access(observation.workspaceFD, ".", unix.W_OK|unix.X_OK, unix.AT_EACCESS); err != nil {
		return e.Wrap(e.CodeEngineCapability, err,
			"checking write and traversal access to the held local workspace directory")
	}
	return nil
}

func (observation *linuxLocalObservation) Close() error {
	var closeErrors []error
	if observation.workspaceFD >= 0 {
		if err := unix.Close(observation.workspaceFD); err != nil {
			closeErrors = append(closeErrors, fmt.Errorf("closing workspace directory: %w", err))
		}
		observation.workspaceFD = -1
	}
	if observation.kvmFD >= 0 {
		if err := observation.kvm.close(observation.kvmFD); err != nil {
			closeErrors = append(closeErrors, fmt.Errorf("closing KVM device: %w", err))
		}
		observation.kvmFD = -1
	}
	return errors.Join(closeErrors...)
}

func localLinuxPlatform() (HostPlatform, error) {
	var name unix.Utsname
	if err := unix.Uname(&name); err != nil {
		return "", e.Wrap(e.CodeEngineCapability, err, "reading local Linux host architecture")
	}
	return hostPlatformForMachine(strings.TrimRight(string(name.Machine[:]), "\x00"))
}

func hostPlatformForMachine(machine string) (HostPlatform, error) {
	switch machine {
	case "x86_64", "amd64":
		return HostPlatformLinuxAMD64, nil
	case "aarch64", "arm64":
		return HostPlatformLinuxARM64, nil
	default:
		return "", e.New(e.CodeEngineCapability,
			"local host observation does not support Linux host architecture %q", machine)
	}
}

// availableCPUMillis returns the smaller of the process CPU affinity and every
// CPU quota in its cgroup-v2 ancestry. It observes current local capacity but
// neither reserves that capacity nor grants provider allocation authority.
func availableCPUMillis() (uint64, error) {
	var affinity unix.CPUSet
	if err := unix.SchedGetaffinity(0, &affinity); err != nil {
		return 0, e.Wrap(e.CodeEngineCapability, err, "reading local CPU affinity")
	}
	count := affinity.Count()
	if count <= 0 {
		return 0, e.New(e.CodeEngineCapability, "local CPU affinity exposes no processors")
	}
	affinityMillis := uint64(count) * 1000
	cgroupDir, cgroupRoot, err := currentCgroupV2Location()
	if err != nil {
		return 0, err
	}
	return effectiveCgroupCPUMillis(cgroupDir, cgroupRoot, affinityMillis)
}

// availableMemoryMiB returns the smaller of host-available memory and effective
// headroom across the process's complete cgroup-v2 ancestry. It reserves neither.
func availableMemoryMiB() (uint64, error) {
	hostAvailable, err := readHostAvailableMemoryMiB()
	if err != nil {
		return 0, err
	}
	cgroupDir, cgroupRoot, err := currentCgroupV2Location()
	if err != nil {
		return 0, err
	}
	return effectiveCgroupMemoryMiB(cgroupDir, cgroupRoot, hostAvailable)
}

func (observation *linuxLocalObservation) observeKVM() (bool, error) {
	if observation.kvmFD < 0 {
		// KVM_GET_API_VERSION alone works with a read-only observation on some
		// kernels, but runtime admission retains this exact descriptor as a VM
		// capability. Open read-write so an enabled resolution never authenticates
		// a descriptor that could not create a VM.
		fd, err := observation.kvm.open(kvmDevicePath,
			unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if err != nil {
			return false, e.Wrap(e.CodeEngineCapability,
				&os.PathError{Op: "open", Path: kvmDevicePath, Err: err}, "opening local KVM device read/write")
		}
		var stat unix.Stat_t
		if err := observation.kvm.fstat(fd, &stat); err != nil {
			_ = observation.kvm.close(fd)
			return false, e.Wrap(e.CodeEngineCapability, err, "inspecting local KVM device")
		}
		if stat.Mode&unix.S_IFMT != unix.S_IFCHR {
			_ = observation.kvm.close(fd)
			return false, e.New(e.CodeEngineCapability, "%s is not a character device", kvmDevicePath)
		}
		observation.kvmFD = fd
	}
	version, err := observation.kvm.ioctl(observation.kvmFD, kvmGetAPIVersion)
	if err != nil {
		return false, e.Wrap(e.CodeEngineCapability, err, "querying local KVM API version")
	}
	if version != kvmExpectedVersion {
		return false, e.New(e.CodeEngineCapability,
			"local KVM API version is %d, want %d", version, kvmExpectedVersion)
	}
	return true, nil
}

func unavailableKVMOpen(err error) bool {
	var pathErr *os.PathError
	return errors.As(err, &pathErr) && pathErr.Op == "open" && pathErr.Path == kvmDevicePath &&
		(errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENODEV) ||
			errors.Is(err, unix.ENXIO) || errors.Is(err, unix.EACCES) || errors.Is(err, unix.EPERM))
}

// VM admission selects required devices before the initial observation.
// Standalone diagnostic discovery continues to observe all host capabilities.
func (observation *linuxLocalObservation) selectVMKVM(required bool) { observation.skipKVM = !required }
