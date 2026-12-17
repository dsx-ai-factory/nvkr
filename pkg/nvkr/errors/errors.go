// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package errors defines nvkr's coded, structured errors. ExitCode maps each
// stable machine-readable Code to its registered integer. The CLI normally uses
// that mapping; owner-issued step errors instead preserve child process statuses
// under ADR-03, so a CLI status alone does not always identify an NVKR failure.
//
// The exit-code contract is governed by ADR-03 (Coded-error & exit-code contract):
// it is a PUBLIC, FROZEN, BANDED contract. A downstream gate (a CI job, or a
// consumer such as NVKE) can branch on the registered integer for NVKR-classified
// failures. Codes never change meaning and have reserved gaps for new allocations.
// The POSIX/signal ranges (126–165) are avoided for NVKR allocations; 1 is reserved
// for the semantic "internal" status. Preserved child statuses can overlap these
// integers and require the child command's exit contract for interpretation.
//
//	Band   Purpose                                     Integers
//	0–3    Semantic (non-error)                        success 0, internal 1, usage 2, diff 3
//	10–19  Resolve / input / preflight / crypto        10–19
//	20–29  Build / verify / trust-policy / disk        20–29
//	30–31  Retryable / transient (32–39 reserved)      30–31
//	40–56  Release / lifecycle                         40–56
//	57–59  Observation read failures                   57–59
package errors

import (
	"errors"
	"fmt"
	"strings"
)

// Code is a stable, documented error identifier. Codes never change meaning so
// downstream automation (and the verify node) can branch on them.
type Code string

const (
	// Band 0–3 — semantic (non-error) statuses. Success (exit 0) has no Code.
	CodeInternal Code = "NVKR-E-INTERNAL" // an unexpected internal failure (e.g. serialization of derived data)
	CodeUsage    Code = "NVKR-E-USAGE"    // invalid CLI usage / argument parse failure
	CodeDiff     Code = "NVKR-E-DIFF"     // differences present (a non-error diff/verify-compare outcome)

	// Band 10–19 — resolve / input / preflight / crypto. The signature/trust gate
	// (signature-invalid) runs BEFORE the digest comparison (ADR-04).
	CodeNoMatch            Code = "NVKR-E-NO-MATCH"             // active selection error: no match
	CodeAmbiguous          Code = "NVKR-E-AMBIGUOUS"            // active selection error: ambiguous match
	CodeUnsupported        Code = "NVKR-E-UNSUPPORTED"          // active axis value outside its v1 domain
	CodeUnpinnedSource     Code = "NVKR-E-UNPINNED-SOURCE"      // component lacks a full commit SHA / tree hash
	CodeTagToolchain       Code = "NVKR-E-TOOLCHAIN-TAG"        // toolchain image referenced by tag, not digest
	CodeInvalidCatalog     Code = "NVKR-E-INVALID-CATALOG"      // catalog failed schema/consistency validation
	CodePreflightFailed    Code = "NVKR-E-PREFLIGHT-FAILED"     // host diverges from the selected builder profile on a fail-closed field
	CodeBuilderNotProvided Code = "NVKR-E-BUILDER-NOT-PROVIDED" // reserved: deferred builder profile lacks a required builder
	CodeSignatureInvalid   Code = "NVKR-E-SIGNATURE-INVALID"    // a signature failed to verify (crypto gate, before digest compare)

	// Band 20–29 — build / verify / trust-policy / disk.
	CodeFetchFailed        Code = "NVKR-E-FETCH-FAILED"         // source fetch failed or pin verification failed
	CodeBuildFailed        Code = "NVKR-E-BUILD-FAILED"         // a build node exited non-zero
	CodeVerifyFailed       Code = "NVKR-E-VERIFY-FAILED"        // an expected artifact was missing or its digest diverged
	CodeUntrustedSigner    Code = "NVKR-E-UNTRUSTED-SIGNER"     // a verified signer matches none of the trusted set
	CodeTrustPolicyMissing Code = "NVKR-E-TRUST-POLICY-MISSING" // signature required but no trust anchor resolvable
	CodeUntrustedProfile   Code = "NVKR-E-UNTRUSTED-PROFILE"    // the builder profile is unsigned/untrusted/mismatched
	CodeEncryptedArtifact  Code = "NVKR-E-ENCRYPTED-ARTIFACT"   // asked to assert byte-identity on encrypted (post-FDE) bytes
	CodeEnvelopeDecode     Code = "NVKR-E-ENVELOPE-DECODE"      // a disk envelope could not be decoded to its logical stream
	CodeEngineCapability   Code = "NVKR-E-ENGINE-CAPABILITY"    // target engine cannot enforce a required isolation/transport capability

	// Band 30–31 — retryable / transient (32–39 reserved).
	CodeUnavailable Code = "NVKR-E-UNAVAILABLE" // a transient availability failure (network 5xx / dial / EOF)
	CodeTimeout     Code = "NVKR-E-TIMEOUT"     // a deadline or cancellation elapsed

	// Band 40–56 — release / lifecycle.
	CodeReleaseIncomplete  Code = "NVKR-E-RELEASE-INCOMPLETE"   // a required member/artifact/evidence is missing (not promotable)
	CodeGateUnmet          Code = "NVKR-E-GATE-UNMET"           // an independent gate (e.g. conformance) has no matching passing result
	CodeUnverifiedRef      Code = "NVKR-E-UNVERIFIED-REF"       // a resolved digest/signature did not verify
	CodeProvenanceMissing  Code = "NVKR-E-PROVENANCE-MISSING"   // required provenance/evidence is absent
	CodeInventoryUnpinned  Code = "NVKR-E-INVENTORY-UNPINNED"   // reserved: deferred inventory ref is not pinned by digest
	CodeImmutableViolation Code = "NVKR-E-IMMUTABLE-VIOLATION"  // an attempt to mutate an immutable publication
	CodeWithdrawn          Code = "NVKR-E-WITHDRAWN"            // reserved: deferred signed withdrawal applies
	CodeUnpinnedInput      Code = "NVKR-E-UNPINNED-INPUT"       // a non-content-addressable input under air-gap/mirror
	CodePipelineDrift      Code = "NVKR-E-PIPELINE-DRIFT"       // a committed pipeline diverges from its IR (ADR-21)
	CodeStatusCheckpoint   Code = "NVKR-E-STATUS-CHECKPOINT"    // reserved: deferred lifecycle checkpoint is missing, stale, or rolled back
	CodePinSetMismatch     Code = "NVKR-E-PIN-SET-MISMATCH"     // derived member disagrees with its pinned umbrella
	CodeRegistryAuthFailed Code = "NVKR-E-REGISTRY-AUTH-FAILED" // registry authentication or authorization was refused
	CodeRegistryRejected   Code = "NVKR-E-REGISTRY-REJECTED"    // registry permanently rejected a publication request
	CodeWriteConflict      Code = "NVKR-E-WRITE-CONFLICT"       // optimistic compare-and-swap lost to a concurrent writer

	// Band 57–59 — observation read failures (ADR-29).
	CodeObservationDenied         Code = "NVKR-E-OBSERVATION-DENIED"
	CodeObservationNotFound       Code = "NVKR-E-OBSERVATION-NOT-FOUND"
	CodeObservationBudgetExceeded Code = "NVKR-E-OBSERVATION-BUDGET-EXCEEDED"
)

// Exit statuses 12, 40, 44 and 50 are retired and remain unassigned.

// exitCodes maps each Code to a distinct small process exit status. The allocation
// is banded (ADR-03) and frozen. Anything not found here (including nil) resolves
// via ExitCode's fallbacks. Every declared Code above MUST appear here, and every
// integer MUST be distinct — both are enforced by TestExitCodeContract.
var exitCodes = map[Code]int{
	// Band 0–3 — semantic.
	CodeInternal: 1,
	CodeUsage:    2,
	CodeDiff:     3,

	// Band 10–19 — resolve / input / preflight / crypto.
	CodeNoMatch:            10,
	CodeAmbiguous:          11,
	CodeUnsupported:        13,
	CodeUnpinnedSource:     14,
	CodeTagToolchain:       15,
	CodeInvalidCatalog:     16,
	CodePreflightFailed:    17,
	CodeBuilderNotProvided: 18,
	CodeSignatureInvalid:   19,

	// Band 20–29 — build / verify / trust-policy / disk.
	CodeFetchFailed:        20,
	CodeBuildFailed:        21,
	CodeVerifyFailed:       22,
	CodeUntrustedSigner:    24,
	CodeTrustPolicyMissing: 25,
	CodeUntrustedProfile:   26,
	CodeEncryptedArtifact:  27,
	CodeEnvelopeDecode:     28,
	CodeEngineCapability:   29,

	// Band 30–31 — retryable / transient.
	CodeUnavailable: 30,
	CodeTimeout:     31,

	// Band 40–56 — release / lifecycle.
	CodeReleaseIncomplete:         41,
	CodeGateUnmet:                 42,
	CodeUnverifiedRef:             43,
	CodeProvenanceMissing:         45,
	CodeInventoryUnpinned:         46,
	CodeImmutableViolation:        47,
	CodeWithdrawn:                 48,
	CodeUnpinnedInput:             49,
	CodePipelineDrift:             51,
	CodeStatusCheckpoint:          52,
	CodeWriteConflict:             53,
	CodePinSetMismatch:            54,
	CodeRegistryAuthFailed:        55,
	CodeRegistryRejected:          56,
	CodeObservationDenied:         57,
	CodeObservationNotFound:       58,
	CodeObservationBudgetExceeded: 59,
}

// AllCodes is the canonical list of every declared Code, kept in exit-code order.
// It is the enumeration the contract test walks (Go has no reflection over the
// package's const block), so a new Code MUST be added here as well as to exitCodes.
var AllCodes = []Code{
	CodeInternal, CodeUsage, CodeDiff,
	CodeNoMatch, CodeAmbiguous, CodeUnsupported, CodeUnpinnedSource,
	CodeTagToolchain, CodeInvalidCatalog, CodePreflightFailed, CodeBuilderNotProvided, CodeSignatureInvalid,
	CodeFetchFailed, CodeBuildFailed, CodeVerifyFailed, CodeUntrustedSigner,
	CodeTrustPolicyMissing, CodeUntrustedProfile, CodeEncryptedArtifact, CodeEnvelopeDecode, CodeEngineCapability,
	CodeUnavailable, CodeTimeout,
	CodeReleaseIncomplete, CodeGateUnmet, CodeUnverifiedRef,
	CodeProvenanceMissing, CodeInventoryUnpinned, CodeImmutableViolation, CodeWithdrawn, CodeUnpinnedInput,
	CodePipelineDrift, CodeStatusCheckpoint, CodeWriteConflict, CodePinSetMismatch,
	CodeRegistryAuthFailed, CodeRegistryRejected,
	CodeObservationDenied, CodeObservationNotFound, CodeObservationBudgetExceeded,
}

// Error is a coded, wrappable error.
type Error struct {
	Code Code
	Msg  string
	Err  error // optional wrapped cause
}

func (e *Error) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("[%s] %s: %v", e.Code, e.Msg, e.Err)
	}
	return fmt.Sprintf("[%s] %s", e.Code, e.Msg)
}

func (e *Error) Unwrap() error { return e.Err }

// New builds a coded error with a formatted message.
func New(code Code, format string, args ...any) *Error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// Wrap builds a coded error carrying an underlying cause.
func Wrap(code Code, cause error, format string, args ...any) *Error {
	return &Error{Code: code, Msg: fmt.Sprintf(format, args...), Err: cause}
}

// Reason is err's text without the code marker of any coded error in its
// chain, for a record that states why a rule refused without being that
// refusal. Only a coded error's own marker is removed: every cause, and any
// marker-like text a message or an uncoded cause carries, stays as written. A
// wrapper whose text cannot be split into its own part and its causes' is kept
// whole, markers included, rather than guessed at.
func Reason(err error) string {
	switch typed := err.(type) {
	case nil:
		return ""
	case *Error:
		if typed.Err == nil {
			return typed.Msg
		}
		return typed.Msg + ": " + Reason(typed.Err)
	case interface{ Unwrap() []error }:
		// errors.Join's text, one cause per line; other multi-cause wrappers
		// are kept whole, since their text need not be built from their causes.
		var causes, texts []string
		for _, cause := range typed.Unwrap() {
			if cause != nil {
				causes, texts = append(causes, Reason(cause)), append(texts, cause.Error())
			}
		}
		if err.Error() != strings.Join(texts, "\n") {
			return err.Error()
		}
		return strings.Join(causes, "\n")
	case interface{ Unwrap() error }:
		// A wrapper such as fmt.Errorf("...: %w") ends with its cause's text;
		// only that suffix is rewritten. When the cause's text also appears
		// elsewhere, the suffix need not be the wrapped copy, so the wrapper is
		// kept whole.
		text, cause := err.Error(), typed.Unwrap()
		if cause == nil || !strings.HasSuffix(text, cause.Error()) || strings.Count(text, cause.Error()) != 1 {
			return text
		}
		return strings.TrimSuffix(text, cause.Error()) + Reason(cause)
	default:
		return err.Error()
	}
}

// ExitCode returns the process exit status for err: the mapped status for a coded
// *Error, 1 for any other non-nil error, and 0 for nil.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var e *Error
	if errors.As(err, &e) {
		if code, ok := exitCodes[e.Code]; ok {
			return code
		}
	}
	return 1
}

// retryable is the registered retryable band (ADR-03 §2).
var retryable = map[Code]bool{
	CodeUnavailable: true,
	CodeTimeout:     true,
}

// Retryable uses the first *Error matched by errors.As and reports whether its
// code is CodeUnavailable or CodeTimeout. It returns false for every other code
// and when no *Error matches. A hosted child status can map to this band without
// proving a transient failure; gates must consult the child's exit contract or
// independent evidence before retrying owner-issued step errors (ADR-03 §2).
func Retryable(err error) bool {
	if err == nil {
		return false
	}
	var e *Error
	if errors.As(err, &e) {
		return retryable[e.Code]
	}
	return false
}
