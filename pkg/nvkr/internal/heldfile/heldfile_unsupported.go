// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin

package heldfile

import (
	"context"
	"os"
)

func newMutable(string) (*os.File, error) { return nil, ErrUnsupported }
func freezeMutable(context.Context, *os.File, string, bool, int64) (*os.File, error) {
	return nil, ErrUnsupported
}
func platformChildPath(int) (string, error)       { return "", ErrUnsupported }
func platformOpenSource(string) (*os.File, error) { return nil, ErrUnsupported }
func platformCommand([]string) (string, []string, error) {
	return "", nil, ErrUnsupported
}
func platformSupportsExecutable() bool { return false }

func platformSnapshotKind() HoldKind                           { return HoldKindSnapshot }
func requireReadOnlyDescriptor(*os.File, string, string) error { return ErrUnsupported }
func leaseOpenFile(context.Context, *os.File, string, Options) (*File, error) {
	return nil, ErrUnsupported
}
func verifyLeaseHeld(*os.File, int64, string) error     { return ErrUnsupported }
func openLeasedChildFD(*File) (*os.File, func(), error) { return nil, nil, ErrUnsupported }
