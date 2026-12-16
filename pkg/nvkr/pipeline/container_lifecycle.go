// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/ir"
)

// runContainerRuntime is the only subprocess boundary for runtime-backed build
// operations. It rechecks admitted images before run/create and dispatches through
// the configured runtime pathname.
func runContainerRuntime(opts RunOptions, args ...string) error {
	if opts.RuntimeTool != nil && len(args) > 0 && (args[0] == "run" || args[0] == "create") {
		if _, err := opts.RuntimeTool.BindingContext(opts.ctx()); err != nil {
			return err
		}
	}
	args, err := preparedImageArgs(opts.ctx(), opts.Runtime, opts.preparedImage, args)
	if err != nil {
		return err
	}

	cmd := execCmd(opts, opts.Runtime, args...)
	cmd.Stdout = opts.Stdout
	cmd.Stderr = opts.Stderr
	return runOwnedCommand(opts.ctx(), cmd)
}

func preparedImageArgs(ctx context.Context, runtime string, image *PreparedImage, args []string) ([]string, error) {
	if image == nil || len(args) == 0 || (args[0] != "run" && args[0] != "create") {
		return args, nil
	}
	if err := image.RequireFor(ctx, runtime, image.subject, image.platform); err != nil {
		return nil, err
	}
	return append([]string{args[0], "--pull=never"}, args[1:]...), nil
}

// reaper is the container cleanup registry (ADR-17 §2): every started container is
// registered by name and receives a bounded force-removal attempt on context cancel
// or Run exit. Cleanup never waits indefinitely for an unresponsive daemon.
type reaper struct {
	mu             sync.Mutex
	names          map[string]bool
	docker         string
	cleanupCommand reaperCleanupCommand
	closing        bool
	cleanupTimeout time.Duration
	stop           chan struct{}
	done           chan struct{}
	stopOnce       sync.Once
	// removal records failed removal attempts; read it after close.
	removal error
}

const (
	defaultReaperCleanupTimeout = 2 * time.Second
	reaperTerminationGrace      = 250 * time.Millisecond
)

func newReaper(ctx context.Context, docker string) *reaper {
	return newReaperWithCleanup(ctx, docker, runReaperCleanupCommand)
}

func newReaperWithCleanup(ctx context.Context, docker string, cleanup reaperCleanupCommand) *reaper {
	r := &reaper{
		names: map[string]bool{}, docker: docker,
		cleanupTimeout: defaultReaperCleanupTimeout,
		cleanupCommand: cleanup,
		stop:           make(chan struct{}),
		done:           make(chan struct{}),
	}
	go r.watch(ctx)
	return r
}

func (r *reaper) watch(ctx context.Context) {
	defer close(r.done)
	select {
	case <-ctx.Done():
	case <-r.stop:
	}
	r.cleanup()
}

// add registers a container before its runtime subprocess starts. Once cleanup
// begins no new work may enter the registry: the caller must fail without starting
// its subprocess so the cleanup snapshot remains exhaustive.
func (r *reaper) add(name string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closing {
		return false
	}
	r.names[name] = true
	return true
}

// forget removes a container only after its runtime command succeeded. Failed or
// canceled commands stay registered because the client may have exited while the
// daemon-side container continued running.
func (r *reaper) forget(name string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	delete(r.names, name)
	r.mu.Unlock()
}

func (r *reaper) close() {
	if r == nil {
		return
	}
	r.stopOnce.Do(func() { close(r.stop) })
	<-r.done
}

// removalError reports the registered containers whose removal attempt failed,
// was cut short by the cleanup deadline or could not start. Call it after close.
func (r *reaper) removalError() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.removal
}

// cleanup takes one closed-world snapshot under the registry mutex, then performs
// all subprocess I/O without the mutex. add rejects later registrations, so the
// snapshot cannot miss a container that is allowed to start. One context bounds the
// entire best-effort cleanup rather than multiplying the timeout by container count.
func (r *reaper) cleanup() {
	r.mu.Lock()
	r.closing = true
	names := make([]string, 0, len(r.names))
	for name := range r.names {
		names = append(names, name)
	}
	sort.Strings(names)
	docker := r.docker
	cleanupCommand := r.cleanupCommand
	timeout := r.cleanupTimeout
	r.mu.Unlock()

	if len(names) == 0 {
		return
	}
	if timeout <= 0 {
		timeout = defaultReaperCleanupTimeout
	}
	if cleanupCommand == nil {
		cleanupCommand = runReaperCleanupCommand
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	deadline, _ := ctx.Deadline()
	remaining := time.Until(deadline)
	grace := reaperTerminationGrace
	if grace >= remaining {
		grace = remaining / 2
	}
	if grace <= 0 {
		r.recordRemoval(fmt.Errorf("no time left to remove containers %v", names))
		return
	}
	// Every registered container receives an independent removal attempt under the
	// same overall deadline. One unresponsive client cannot prevent the other names
	// from reaching the daemon.
	commandCtx, commandCancel := context.WithDeadline(ctx, deadline.Add(-grace))
	defer commandCancel()
	var cleanup sync.WaitGroup
	cleanup.Add(len(names))
	for _, name := range names {
		go func() {
			defer cleanup.Done()
			if err := cleanupCommand(commandCtx, grace, docker, []string{name}); err != nil {
				r.recordRemoval(fmt.Errorf("removing container %s: %w", name, err))
			}
		}()
	}
	cleanup.Wait()
}

func (r *reaper) recordRemoval(err error) {
	r.mu.Lock()
	r.removal = errors.Join(r.removal, err)
	r.mu.Unlock()
}

type reaperCleanupCommand func(context.Context, time.Duration, string, []string) error

func runReaperCleanupCommand(ctx context.Context, grace time.Duration, docker string,
	names []string,
) error {
	args := append([]string{"rm", "-f"}, names...)
	cmd := execCmd(RunOptions{Ctx: ctx}, docker, args...)
	cmd.WaitDelay = grace
	return runOwnedCommand(ctx, cmd)
}

func registerContainer(opts RunOptions, name string) error {
	if opts.reap != nil && opts.reap.add(name) {
		return nil
	}
	if opts.ctx().Err() != nil {
		// The cause keeps an isolated command's own timeout distinct from cancellation.
		return e.Wrap(e.CodeTimeout, stopCause(opts.ctx()), "container cleanup began before %q could start", name)
	}
	return e.New(e.CodeInternal, "container cleanup registry closed before %q could start", name)
}

// stopCause is why ctx ended. A caller's own cause is kept together with
// ctx.Err(), so the result still reads as a cancellation or deadline.
func stopCause(ctx context.Context) error {
	cause := context.Cause(ctx)
	if errors.Is(cause, ctx.Err()) {
		return cause
	}
	return fmt.Errorf("%w: %w", ctx.Err(), cause)
}

var containerSequence atomic.Uint64

// Container names are execution-only. Identical producer IDs may execute for
// different outputs concurrently, so neither ID nor PID alone establishes ownership.
func containerName(n ir.Node) string {
	return fmt.Sprintf("nvkr-%d-%d-%s", os.Getpid(), containerSequence.Add(1), sanitizeName(n.ID))
}

func sanitizeName(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			out = append(out, r)
		} else {
			out = append(out, '_')
		}
	}
	return string(out)
}
