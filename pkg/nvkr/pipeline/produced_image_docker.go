// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Docker's classic store addresses configs; its containerd store addresses OCI
// manifests. The latter loads the original authenticated OCI archive so that
// its local ID binds the same manifest, config and layers, without a tag lookup.
func (binding ProducedImageBinding) validLocalImageDigest() bool {
	return binding.LocalImageDigest == "" || binding.LocalImageDigest == binding.ConfigDigest || binding.LocalImageDigest == binding.ManifestDigest
}

type producedDockerStore struct {
	Driver       string      `json:"Driver"`
	DriverStatus [][2]string `json:"DriverStatus"`
}

type producedDockerDiagnostic struct {
	store        producedDockerStore
	load         containerPlatformBuffer
	inspectError string
}

// Caller holds the original owner's mutex. Reauthentication failures retain
// the first load output and refresh the store/inspection diagnostics.
func (state *producedImageState) requireLoaded(ctx context.Context, binary string) error {
	err := state.loaded.RequireFor(ctx, binary, state.loaded.subject, state.platform)
	if err == nil || state.loadDiagnostic == nil {
		return err
	}
	diagnostic := state.loadDiagnostic
	_, _ = diagnostic.output(ctx, binary, "info", "--format", "{{json .}}")
	_, _ = diagnostic.output(ctx, binary, "image", "inspect", "--format", "{{json .}}", state.loaded.subject)
	return diagnostic.failure(ctx, binary, err, state.config, state.manifest)
}

func (diagnostic *producedDockerDiagnostic) containerdStore() bool {
	for _, status := range diagnostic.store.DriverStatus {
		if status[0] == "driver-type" && status[1] == "io.containerd.snapshotter.v1" {
			return true
		}
	}
	return false
}

// Keep only storage information and bounded local-command diagnostics. Full
// docker info/inspect documents can contain environment values and are never
// copied into errors. These observations cannot issue an image capability.
func (diagnostic *producedDockerDiagnostic) output(ctx context.Context, binary string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	command := execCmd(RunOptions{Ctx: ctx}, binary, args...)
	var stdout, stderr containerPlatformBuffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err := runOwnedCommand(ctx, command)
	if err != nil {
		if len(args) > 1 && args[0] == "image" && args[1] == "inspect" {
			diagnostic.inspectError = fmt.Sprintf("%v: %s", err, dockerDiagnosticText(stderr.buffer.String()))
		}
		return nil, err
	}
	if stdout.overflow {
		return nil, fmt.Errorf("image observation from Docker exceeds 1 MiB")
	}
	raw := stdout.buffer.Bytes()
	if len(args) > 0 && args[0] == "info" {
		var store producedDockerStore
		if err := json.Unmarshal(raw, &store); err != nil {
			return nil, err
		}
		diagnostic.store = store
	}
	return raw, nil
}

var loadedDockerDigest = regexp.MustCompile(`sha256:[0-9a-f]{64}`)

func (diagnostic *producedDockerDiagnostic) failure(ctx context.Context, binary string, cause error, config, manifest string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	// Load output is diagnostic only. Inspecting an ID mentioned there never
	// admits it; execution can select only our computed config or OCI manifest.
	ids := []string{config, manifest}
	ids = append(ids, loadedDockerDigest.FindAllString(diagnostic.load.buffer.String(), 4)...)
	type imageDescription struct {
		ID          string   `json:"Id"`
		RepoDigests []string `json:"RepoDigests"`
	}
	images := make(map[string]imageDescription)
	for _, id := range ids {
		if _, ok := images[id]; ok || ctx.Err() != nil {
			continue
		}
		images[id] = imageDescription{}
		raw, err := containerPlatformOutput(ctx, binary, "image", "inspect", "--format", "{{json .}}", id)
		if err != nil {
			continue
		}
		var image imageDescription
		if json.Unmarshal(raw, &image) == nil {
			images[id] = image
		}
	}
	store, _ := json.Marshal(diagnostic.store)
	observed, _ := json.Marshal(images)
	return fmt.Errorf("%w (Docker storage=%s; load=%q; loaded images=%s; inspect error=%q)", cause,
		dockerDiagnosticText(string(store)), dockerDiagnosticText(diagnostic.load.buffer.String()),
		dockerDiagnosticText(string(observed)), diagnostic.inspectError)
}

func dockerDiagnosticText(value string) string {
	value = strings.Map(func(r rune) rune {
		if r < ' ' && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, value)
	if len(value) > 4096 {
		return value[:4096] + " [truncated]"
	}
	return value
}
