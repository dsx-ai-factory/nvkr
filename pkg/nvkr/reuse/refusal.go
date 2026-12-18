// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package reuse contains untrusted discovery descriptions, not reuse authority.
// How malformed candidates and transport failures map to refusals, including
// when different candidates fail differently, is not yet decided (ADR-30 §4).
package reuse

type refusalReason string

const (
	refusalDisabled     refusalReason = "disabled"
	refusalNotFound     refusalReason = "not-found"
	refusalStale        refusalReason = "stale"
	refusalIncomplete   refusalReason = "incomplete"
	refusalCorrupt      refusalReason = "corrupt"
	refusalIncompatible refusalReason = "incompatible"
	refusalConflict     refusalReason = "conflict"
	refusalBounded      refusalReason = "bounded"
)

// refusal is a diagnostic description, not evidence or authorization.
type refusal struct {
	reason refusalReason
	step   string
	check  string
}
