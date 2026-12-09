// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux || darwin

package main

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"golang.org/x/sys/unix"
)

func TestObserveOutputNeverChangesPipeFlags(t *testing.T) {
	for _, nonblocking := range []bool{false, true} {
		for _, mode := range []string{"success", "canceled", "closed reader"} {
			t.Run(map[bool]string{false: "blocking", true: "nonblocking"}[nonblocking]+" "+mode, func(t *testing.T) {
				reader, writer, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				defer reader.Close()
				defer writer.Close()
				raw, err := writer.SyscallConn()
				if err != nil {
					t.Fatal(err)
				}
				if err := raw.Control(func(fd uintptr) { err = unix.SetNonblock(int(fd), nonblocking) }); err != nil {
					t.Fatal(err)
				}
				if err != nil {
					t.Fatal(err)
				}
				flags := func() int {
					t.Helper()
					var value int
					var flagErr error
					if err := raw.Control(func(fd uintptr) { value, flagErr = unix.FcntlInt(fd, unix.F_GETFL, 0) }); err != nil {
						t.Fatal(err)
					}
					if flagErr != nil {
						t.Fatal(flagErr)
					}
					return value & unix.O_NONBLOCK
				}
				before := flags()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				output, release, err := observeOutputWriter(ctx, writer)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					if release != nil {
						_ = release()
					}
				}()
				// Check while the duplicate is alive, so restoring on cleanup
				// cannot hide the hard-kill hazard.
				if flags() != before {
					t.Fatal("preparation changed shared pipe flags")
				}
				switch mode {
				case "canceled":
					cancel()
				case "closed reader":
					if err := reader.Close(); err != nil {
						t.Fatal(err)
					}
				}
				n, err := output.Write([]byte("private diagnostic"))
				if after := flags(); after != before {
					t.Fatalf("write changed shared pipe flags: before=%x after=%x", before, after)
				}
				if mode == "success" {
					if err != nil || n != len("private diagnostic") {
						t.Fatalf("write: %d %v", n, err)
					}
					buf := make([]byte, n)
					if _, err := io.ReadFull(reader, buf); err != nil || string(buf) != "private diagnostic" {
						t.Fatalf("read: %q %v", buf, err)
					}
				} else if err == nil {
					t.Fatal("failed output succeeded")
				}
				if err := release(); err != nil {
					t.Fatal(err)
				}
				release = nil
				if flags() != before {
					t.Fatal("cleanup changed shared pipe flags")
				}
			})
		}
	}
}

func TestObserveBlockingPipeBackpressure(t *testing.T) {
	for _, nonblocking := range []bool{false, true} {
		t.Run(map[bool]string{false: "blocking", true: "nonblocking"}[nonblocking], func(t *testing.T) {
			reader, writer, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			defer writer.Close()
			raw, err := writer.SyscallConn()
			if err != nil {
				t.Fatal(err)
			}
			if err := raw.Control(func(fd uintptr) { err = unix.SetNonblock(int(fd), nonblocking) }); err != nil {
				t.Fatal(err)
			}
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
			defer cancel()
			start := time.Now()
			if err := writeObserveOutput(ctx, writer, make([]byte, 2<<20)); cliErrorCode(err) != e.CodeTimeout || time.Since(start) > time.Second {
				t.Fatalf("backpressure: %v", err)
			}
		})
	}
}
