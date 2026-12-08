// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package heldfile

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"

	"github.com/dsx-ai-factory/nvkr/internal/ownedcmd"
	"golang.org/x/sys/unix"
)

func requireReadOnlyDescriptor(source *os.File, label, displayPath string) error {
	flags, err := unix.FcntlInt(source.Fd(), unix.F_GETFL, 0)
	runtime.KeepAlive(source)
	if err != nil {
		return fmt.Errorf("inspect leased %s (%s) access mode: %w (%w)", label, displayPath, err, ErrVerifyFailed)
	}
	if flags&unix.O_ACCMODE != unix.O_RDONLY {
		return fmt.Errorf("leased %s (%s) must be opened read-only: %w", label, displayPath, ErrVerifyFailed)
	}
	return nil
}

func configureCommandCancellation(cmd *exec.Cmd, grace time.Duration) {
	// The platform build constraint admits the shared process-group primitive.
	_ = ownedcmd.ConfigureCancellation(cmd, grace)
}

// killCommandGroup reaps descendants which outlive the direct child after a
// cancellation. exec.Cmd's WaitDelay escalation kills only cmd.Process.
func killCommandGroup(cmd *exec.Cmd) error {
	return ownedcmd.KillDescendants(cmd)
}
