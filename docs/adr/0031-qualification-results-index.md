# ADR-31: Validation proof index and dashboard

- **Decision status:** Proposed revision (pending njhensley). On acceptance it replaces the ADR-31 text accepted
  on 2026-11-14. Until then, the accepted text stays the contract for the code it describes.
- **Implementation maturity:** Not implemented. The proof format, the `nvkr validation` commands, the proof list,
  the verify job and the Pages site do not exist. The superseded outcome writer (`qualificationoutcome`) and
  TestGrid publisher (`pkg/nvkr/resultspublish`, `cmd/nvkr-results-publish`) exist and are contract-tested.
- **Acceptance-test maturity:** None. See [Acceptance evidence](#acceptance-evidence).
- **Deciders:** njhensley
- **Index:** ADR-31 in the consolidated NVKR ADR set. It is tracked in #279.
- **Relates to:** ADR-01 (canonical codec), ADR-03 (coded errors), ADR-04 §5 (keyless signing), ADR-16 §5
  (qualification evidence and release manifest, which keep all release authority), ADR-17 §4 (package
  ownership), ADR-20 (publication root), ADR-24 and ADR-32 (validator suites and plans), ADR-33 (release export
  referrers).
- **Scope:** Validation proofs that name an NVKR release root, a target and a suite, from any producer whose
  signer is allowlisted. Release qualification, clearance and the AICR site at validation.aicr.run are out of
  scope.

## Context

NVKR publishes signed release roots (ADR-20), but there is no shared place to see which releases were validated,
on which targets, by which suites, and with what result. The accepted ADR-31 publishes unsigned qualification
outcomes to a TestGrid bucket. Its own text calls those outcomes unsigned descriptions, so nothing on the
dashboard is tied to an authenticated run.

AICR already signs validation evidence: an OCI bundle with per-phase CTRF reports, an inventory and an in-toto
statement whose signature is attached as an OCI referrer. AICR renders validation.aicr.run from it. That site is
being kept NVIDIA-agnostic for the CNCF donation, so NVKR must not change it or depend on it. AICR's generator is
also built around recipe coordinates (service, accelerator, OS, intent), not releases, targets and suites.

The architect's direction is to build NVKR's own dashboard, share AICR's validation output format where it helps
portability, push proofs to OCI and link them to the release root.

## Decision

### 1. One signed NVKR proof per validation attempt

NVKR defines its own proof format. A proof is one OCI artifact, signed as a whole, that states what one attempt
observed about one release root, on one target, with one suite. It holds:

- **`proof.json`**, encoded with the canonical codec (ADR-01). It carries the schema version; the release root
  as `repository@sha256:<index digest>`; the target identity; the suite identity and the digest of its input
  set; the run provenance (repository, workflow ref, run ID, run attempt and source commit); the result (status,
  failure stage if any, and pass, fail and skip counts); and the list of parts.
- **Parts**, each listed in `proof.json` with name, kind, media type, size, digest and source artifact metadata
  (artifact ID, artifact name and run attempt). Kinds are:
  - `aicr-bundle`: an AICR evidence bundle, embedded unchanged, including its statement and signature bytes.
  - `ctrf`: a CTRF report from any producer, such as an NVKR validator suite.
  - `junit`: a JUnit report from any producer.

AICR evidence is optional. A proof from an NVKR suite can carry only CTRF or JUnit. A proof for an attempt that
produced no report carries an `errored` status, its failure stage and no parts, written by that final recorder
job.

Every proof is signed keyless (ADR-04 §5) by one dedicated reusable proof-recorder workflow in the NVKR
repository. A validation workflow calls it from a final job that runs even when earlier jobs fail or time out
(`if: always()`), in the same run and run attempt. Only allowlisted validation workflows may call the recorder.
The signer allowlist file therefore lists two things: the recorder workflow identity (path and ref), and the
approved caller workflows (repository and workflow file path, with the allowed refs, for example the default
branch or release tags). The recorder takes its report parts only from workflow artifacts uploaded by earlier
jobs of the same run and the same run attempt, and it does not accept report bytes from inputs. It selects
artifacts by the attempt, for example using an artifact name that includes the run attempt, and checks each
artifact's own creation metadata against the current attempt. An artifact from another attempt is never used.
For each part, the recorder records the artifact ID, name and run attempt alongside its digest in `proof.json`.
If the current attempt uploaded no report, the recorder writes an `errored` proof with no parts. The signing
certificate's identity is the recorder workflow's path and ref (Fulcio's Build Signer URI for a reusable
workflow), which no other job of the calling workflow can present. The signature is an in-toto statement whose
subject is the proof's own manifest digest, under an NVKR-owned predicate type. It is attached as a Sigstore
bundle referrer of the proof, as AICR does for its own bundles.

The proof manifest names the release root index as its OCI `subject`, so the root's referrers lead to its proofs
without changing the root's bytes. `delivery.PushDocumentArtifactWithSubject` admits only image-manifest subjects
today, not an index. This decision needs a small extension that admits the publication root index as a subject.
A referrer is a discovery hint only; it proves nothing until the proof is verified. The exact predicate type
name, media types and part paths are fixed by the implementing change and listed here before acceptance.

### 2. Lane: signed observation, no authority

A proof is signed evidence of an observation. It is not unsigned, and it is not pipeline-attested publication
under ADR-20 §6. Its signature proves who produced the bytes and which attempt they came from. It grants no
qualification, release, manifest or clearance authority.

The signature proves exactly this: that the allowlisted recorder, called by an allowlisted validation workflow
at the recorded commit, in the recorded run and attempt, packaged these exact bytes. Trust in the reported
results is trust in that approved workflow at that commit; the signature does not independently prove the tests
ran correctly.

Release authority stays with ADR-16 §5: signed per-output attestations and a signed release manifest on the
root. Nothing in NVKR reads a proof, the proof list or the dashboard as input to a release decision. A proof
with a passing result does not mean the release is qualified.

### 3. The proof list is the source of truth

A checked-in proof list in the NVKR repository holds one entry per admitted proof:

- the proof's OCI reference and manifest digest,
- the release root it claims,
- the target and suite it claims.

Entries are sorted and never edited in place. Git history is the audit trail. There is no bucket, database or
server. The OCI registry holds the proof bytes; the list holds the admitted pointers.

### 4. Submit, verify, merge

Anyone can submit a proof by pull request. `nvkr validation submit <ref>@<digest>` resolves the proof, reads its
signed release, target and suite, and writes a sorted entry into the proof list. It does not sign or push.

CI runs `nvkr validation verify` on every new or changed entry. The verify job holds no write credentials and
reads the registry only. It checks, and fails closed on the first error:

1. **Signature and signer.** The Sigstore bundle verifies against the proof's manifest digest, and the
   certificate identity and issuer match an entry in the checked-in signer allowlist.
2. **Certificate to attempt binding.** The certificate identity must equal the allowlisted recorder workflow
   path and ref, or verification fails with `CodeUntrustedSigner`. The certificate's caller claims for the
   source repository and the calling workflow (Fulcio's Source Repository URI and Build Config URI) must match
   an approved caller entry, and the ref must be one the entry allows; otherwise verification fails with
   `CodeUntrustedSigner`. A proof from a workflow that is not allowlisted is rejected even though the recorder
   signed it. The certificate's caller claims (repository, calling workflow ref, run invocation URI giving run
   ID and attempt, and source commit) must equal the run provenance in `proof.json`. A signature from any other
   job, workflow, run or attempt is rejected. Only the recorder can sign, and only for its own run and attempt.
3. **Proof integrity.** Every part listed in `proof.json` exists with the stated size and digest, its recorded
   artifact run attempt equals the proof's run attempt, and no unlisted part is present.
4. **Status and parts agree.** A proof with status `passed` or `failed` must carry at least one `ctrf`, `junit`
   or `aicr-bundle` part. A proof with status `errored` must carry a failure stage and no parts. A proof with
   no parts must have status `errored` and a failure stage.
5. **Embedded AICR integrity.** For each `aicr-bundle` part, the bundle's inventory digest and per-phase CTRF
   digests match its own signed statement. When the part carries AICR's signature, that signature verifies
   against the AICR statement. A failed AICR check fails the whole proof.
6. **Report shape.** Each CTRF part parses as CTRF, and each JUnit part parses as JUnit, within size bounds.
7. **Result consistency.** For a proof with status `passed` or `failed`, the verifier recomputes pass, fail and
   skip counts and the overall status from the attached reports: CTRF and JUnit parts directly, and the embedded
   CTRF reports of each `aicr-bundle` part. When a proof carries more than one report part, counts are summed
   across all attached report parts, and the overall status is `failed` if any report records a failure and
   `passed` otherwise. The recomputed counts and status must equal the result in `proof.json`. Any mismatch
   fails with `CodeVerifyFailed`.
8. **Release root binding.** The release root in `proof.json` resolves to an OCI index with that digest, the
   proof's OCI subject names the same index, and the list entry's release, target and suite equal the signed
   values.

A proof that records failed checks is valid and admitted. Its failures show on the dashboard. Only invalid
proofs are rejected.

Merging the pull request admits the proof. There is no other admission path.

### 5. Render and publish

On merge to `main` of the canonical repository, a workflow runs `nvkr validation verify` over the whole list,
then `nvkr validation dashboard`. The dashboard command renders a static site and status badges from verified
proofs only. Output is sorted and byte-for-byte deterministic for the same list and proof bytes. A separate
deploy job holds the GitHub Pages write permission; the render job does not.

The generator is NVKR code under NVKR ownership. It is not a copy of, derived from, or pinned to AICR's
corroborate. Its coordinates are release, target and suite. validation.aicr.run is not touched.

The site and badges are a view. They carry no authority (§2).

### 6. Accepted AICR evidence versions

AICR is pinned like every other NVKR dependency: through the normal catalog pin and lock, and bumped through
regular dependency maintenance. There is no special case. The verifier accepts the AICR evidence versions that
the pinned AICR reads. For example, AICR v1.4.0 emits recipe-evidence v3, and AICR `main` emits v4, which
readers older than v4 reject. Evidence that the pinned AICR cannot read fails closed with `CodeVerifyFailed`.

### 7. AICR-only courtesy subcommand

`nvkr validation aicr verify` and `nvkr validation aicr export` work on an embedded `aicr-bundle` part alone.
`verify` checks that bundle with AICR's own rules, using the pinned AICR. `export` writes the bundle out
byte-for-byte unchanged, so the same evidence can be submitted to AICR's own evidence pipeline.

This exists only as a courtesy to AICR. It is secondary to the NVKR flow, and NVKR never depends on it: the
proof list, `nvkr validation verify` and the dashboard do not call it or read its output.

### 8. Module ownership and errors

A new deep module under `pkg/nvkr` owns the proof schema, the verifier and the renderer input. `cmd/nvkr` maps
the `nvkr validation` commands' flags and errors. The verifier issues an opaque receipt bound to the proof digest; the
renderer accepts only receipts.

| Condition | Code (exit status) |
|---|---|
| Missing or unreadable signer allowlist | `CodeTrustPolicyMissing` (25) |
| Signer not in the allowlist | `CodeUntrustedSigner` (24) |
| Signature, or embedded AICR signature, does not verify | `CodeSignatureInvalid` (19) |
| Certificate claims missing from the certificate | `CodeProvenanceMissing` (45) |
| Certificate claims differ from the proof's run provenance; a digest, part, report, root or entry mismatch | `CodeVerifyFailed` (22) |
| Registry unavailable after bounded retries | `CodeUnavailable` (30) |
| Deadline or cancellation | `CodeTimeout` (31) |
| Invalid invocation, including a reference without a digest | `CodeUsage` (2) |

Errors name at most a list entry and a digest reference.

The module and `cmd/nvkr` need no cloud SDK and hold no cloud credentials. ADR-29 permits client-go `rest` in the
release CLI for bounded observation reads; `golang.org/x/oauth2` is allowed only through client-go and its own
internal imports, and other release dependencies must not import it directly. The existing dependency boundary
test keeps enforcing this.

## Open decisions

1. **Who maintains the signer allowlist.** The allowlist covers both the recorder identity and the approved
   caller workflows. Options: (a) NVKR maintainers through CODEOWNERS on the allowlist file; (b) each producing
   team owns its own entries, with NVKR maintainer approval; (c) a named release owner.
2. **How proofs are produced.** `nvkr observe`, the ADR-24 imported suites, the ADR-32 plans and the validator
   work in #828 (proposed ADR-35) do not produce proofs. Options: (a) each uploads its own report artifacts for
   the current attempt and calls the recorder in a final job; (b) they keep their current descriptive outputs, a shared NVKR step in the producer job only packages
   them as report artifacts for the current attempt, and the allowlisted reusable recorder signs the proof in the
   final job of the same run and attempt, called only by allowlisted validation workflows; (c)
   post-management-cluster suites move behind `aicr validate`, and NVKR wraps its bundle as an `aicr-bundle`
   part. Install-time checks that run before a cluster exists need (a) or (b).

## Acceptance evidence

Not implemented. These contract tests must exist and pass before acceptance:

- A proof round-trips through the canonical codec to the same bytes, and parts are sorted.
- Verify rejects each case with its coded error: unknown signer, bad signature, certificate run, attempt, commit
  or workflow that differs from `proof.json`, missing part, extra part, digest mismatch, entry that differs from
  the signed release, target or suite, and a root digest that is not an OCI index.
- Verify rejects a proof signed by any identity other than the recorder workflow, including another job of the
  same run with identical repository, ref, run ID, attempt and commit.
- Verify rejects a proof signed by the recorder but called from a workflow or ref that is not on the approved
  caller list, and a proof whose report part digest does not match an artifact of the same run as recorded.
- A rerun that produces no report yields an `errored` proof with no parts, and verify rejects a proof whose
  part came from an earlier attempt's artifact.
- Verify rejects a `passed` or `failed` proof with no report part, and an `errored` proof that carries report
  parts.
- Verify rejects a proof claiming `passed` while its CTRF report records a failed test, and any proof whose
  status or counts disagree with its attached reports.
- Verify rejects an embedded AICR bundle whose inventory or CTRF digest does not match its statement.
- Verify admits a valid proof that records failed checks, and an errored proof with no parts.
- `nvkr validation aicr export` writes an embedded AICR bundle whose bytes equal the embedded part, and
  `nvkr validation aicr verify` rejects a tampered bundle. The main verify path does not import or call either.
- Verify rejects AICR evidence of a version the pinned AICR cannot read.
- The publication root admits a proof as an index-subject referrer, and the existing image-manifest rule still
  holds for every other document.
- The dashboard renders the same bytes twice from the same list and proofs, and refuses input without a receipt.
- The verify job holds no write credentials, and only the deploy job holds Pages write.

No hosted run, registry push or Pages deployment is claimed by this ADR.

## Consequences

- Release, target and suite results become visible in one public view, failures included, each tied to a
  signed attempt.
- Anyone can contribute a proof, but only allowlisted signers are admitted, and merging is the admission.
- No bucket, cloud identity or cloud SDK is needed for results. The record is the registry plus Git history.
- Proof retention depends on the registry. A deleted proof fails the next full verify, and the dashboard build
  fails until its entry is removed by pull request.
- A run cancelled or lost before the recorder job runs produces no proof. The contract is at most one proof per
  attempt, not one for every attempt. A missing proof is visible only as an absent entry; it is never backfilled
  by another run.
- **Superseded:** the `qualificationoutcome` to `resultspublish` TestGrid path, `cmd/nvkr-results-publish`, the
  `results/` and `groups/nvkr/` layouts, and the open bucket publish-job PR #815. They are retired after this
  decision is accepted and the new path is implemented. The proposed TestGrid route in #828 (ADR-35) must be
  reconciled with this decision instead of publishing to a bucket.

### Required updates

Made in the same change as acceptance, or tracked as required follow-ups before implementation lands:

- ADR-16 §5 (the passage on "an unsigned outcome"): point to signed proofs and restate that proofs carry no
  authority.
- ADR-17 §4 (lane **none (descriptive)**): record the new module, its lane (signed observation, no authority)
  and the retired packages.
- ADR-20: replace "unsigned descriptions ... never artifact bytes" for this index, and add the index-subject
  extension to document attachment.
- ADR-24, ADR-32 and proposed ADR-35: say how their results reach a proof (open decision 2).
- `CONTEXT.md`, `docs/sadd.md`, `AGENTS.md` and the `qualificationoutcome` package doc, where they describe
  ADR-31 as unsigned and descriptive.
- ADR-31 reconciliation status: current support, disabled paths and the superseded publisher.

## Alternatives considered

- **Reuse AICR's TestGrid publisher and bucket (previous revision).** Needs code changes in AICR for non-recipe
  paths, signer admission and the trusted registry, and ties NVKR to AICR's infrastructure. Rejected.
- **Compile or fork AICR's corroborate.** Its coordinates are recipe-specific, and the CNCF donation argues for a
  separate tool. Rejected.
- **An AICR bundle plus a separate signed NVKR side document.** Two signed objects must be found and joined, and
  non-AICR producers would still need another format. Rejected in favor of one NVKR proof that embeds AICR.
- **An NVKR-owned results bucket, or unsigned outcomes as in the accepted text.** A bucket adds cloud identity
  and a second store without adding trust; unsigned outcomes tie no entry to an authenticated run. Rejected.
- **Discover proofs by scanning the registry.** No authoritative listing exists, and admission would have no
  review. Rejected in favor of the reviewed proof list.
