// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import "github.com/dsx-ai-factory/nvkr/pkg/nvkr/factory"

const LocalRunResultSchemaVersion = "nvkr.dev/local-run-result/v1"

// LocalRunResult is a detached, safe presentation record, never an executable
// Run or a substitute for the immutable lifecycle record.
type LocalRunResult struct {
	SchemaVersion     string                              `json:"schemaVersion"`
	Authority         string                              `json:"authority"`
	Attempt           string                              `json:"attempt,omitempty"`
	PlanDigest        string                              `json:"planDigest,omitempty"`
	Lane              string                              `json:"lane,omitempty"`
	Status            string                              `json:"status"`
	FailureCode       string                              `json:"failureCode,omitempty"`
	ExitCode          int                                 `json:"exitCode"`
	RequiredOutputs   []RunResultOutput                   `json:"requiredOutputs"`
	ObservedOutputs   []RunResultOutput                   `json:"observedOutputs"`
	RecordAvailable   bool                                `json:"recordAvailable"`
	CleanupIncomplete bool                                `json:"cleanupIncomplete"`
	NativeSelection   *factory.NativeSelectionDescription `json:"nativeSelection,omitempty"`
}

type RunResultOutput struct {
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Digest string `json:"digest,omitempty"`
}
