// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"errors"
	"os"
	"os/exec"
	"testing"
)

func TestOwnedCommandResult(t *testing.T) {
	exit := &exec.ExitError{}
	cleanup := errors.New("kill failed")
	for _, tt := range []struct {
		name       string
		err        error
		cleanupErr error
		wantErr    bool
		wantClean  bool
		wantJoin   bool
	}{
		{"error only", exit, nil, true, false, false},
		{"cleanup only", nil, cleanup, false, true, false},
		{"both", exit, cleanup, true, true, true},
		{"process done ignored", exit, os.ErrProcessDone, true, false, false},
		{"process done alone ignored", nil, os.ErrProcessDone, false, false, false},
		{"neither", nil, nil, false, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := ownedCommandResult(tt.err, tt.cleanupErr)
			if errors.Is(got, exit) != tt.wantErr || errors.Is(got, cleanup) != tt.wantClean {
				t.Fatalf("result = %v, want exit %t and cleanup %t", got, tt.wantErr, tt.wantClean)
			}
			if !tt.wantErr && !tt.wantClean && got != nil {
				t.Fatalf("result = %v, want nil", got)
			}
			if tt.wantErr {
				var found *exec.ExitError
				if !errors.As(got, &found) || found != exit {
					t.Fatalf("exit error not preserved: %v", got)
				}
			}
			if tt.wantJoin {
				joined, ok := got.(interface{ Unwrap() []error })
				if !ok || len(joined.Unwrap()) != 2 {
					t.Fatalf("result = %v, want two joined errors", got)
				}
			}
		})
	}
}
