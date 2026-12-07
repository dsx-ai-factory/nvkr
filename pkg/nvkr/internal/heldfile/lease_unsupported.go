// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build !linux && !darwin

package heldfile

import (
	"context"
	"os"
)

func platformSnapshotKind() HoldKind { return HoldKindSnapshot }

func requireReadOnlyDescriptor(*os.File, string, string) error { return ErrUnsupported }

func leaseOpenFile(context.Context, *os.File, string, Options) (*File, error) {
	return nil, ErrUnsupported
}

func verifyLeaseHeld(*os.File, int64, string) error { return ErrUnsupported }

func openLeasedChildFD(*File) (*os.File, func(), error) { return nil, nil, ErrUnsupported }
