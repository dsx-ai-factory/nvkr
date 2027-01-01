// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package reuse contains untrusted discovery descriptions, not reuse authority.
// ADR-30 §3 permits untrusted discovery input to cause only refusal or execution.
// This slice refuses the whole list for a malformed locator as corrupt (§4).
// The broader policy of dropping a malformed entry versus refusing its list,
// the transport-failure refusal reason, and combining differing candidate
// failures remain open.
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
