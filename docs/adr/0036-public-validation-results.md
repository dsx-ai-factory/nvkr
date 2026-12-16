# ADR-36: Public validation results

- **Decision status:** Proposed (2026-12-16).
- **Implementation maturity:** Not implemented. ADR-31's internal publisher primitives and generated publish job are
  implemented and contract-tested (with no hosted publication or TestGrid read recorded), and ADR-35's internal
  validation projection remains unimplemented. None of the signed public predicate, shared packaging, reusable
  recorder, verifier, public bucket writer, public TestGrid config or NVKR Pages renderer exists yet.
- **Acceptance-test maturity:** None. The contract and hosted acceptance cases below are required, not executed.
- **Deciders:** njhensley
- **Index:** ADR-36 in the consolidated NVKR ADR set.
- **Relates to:** ADR-01 (canonical serialization and digest addressing), ADR-03 (coded errors), ADR-04 (signing),
  ADR-16 (release gates and digest-first selection), ADR-17 (package topology), ADR-20 (artifact publication and
  target configuration), ADR-24 (imported validator catalog), ADR-29 (cluster observation and artifact attribution),
  ADR-31 (qualification results index), ADR-32 (validation plan), ADR-35 (validation results index).
- **Scope:** Verified, signed public validation observations bound to a release root, plan target, suite, run and
  attempt; one new NVKR-owned public bucket hosting public TestGrid prefixes and verified `results/`; and a separate
  NVKR-owned GitHub Pages dashboard reading `results/`. The internal unsigned routes (ADR-31 qualification outcomes
  and ADR-35 validation results), qualification authority and release-manifest issuance are unchanged and excluded.

## Context

NVKR publishes results to two audiences. The internal TestGrid route continues unchanged: ADR-31 publishes unsigned
qualification outcomes (implemented), and ADR-35 proposes publishing unsigned validation results. Public validation
needs a separate route that authenticates who recorded an observation for an exact release root, plan target, suite,
run and attempt, while granting no qualification or release authority (ADR-16).

AICR demonstrates a reusable evidence architecture: an OCI artifact holding an inventory and CTRF reports
(`ctrf/<phase>.json`), a Sigstore-signed in-toto statement (`application/vnd.dev.sigstore.bundle.v0.3+json`) attached
as an OCI referrer, digest-pinned pointer submission, isolated verification and projection (`evidence-project`) split
from a credentialed writer (`evidence-ingest` workflow), sibling TestGrid and verified `results/` prefixes in one
bucket, and a deterministic static Pages build (`corroborate` and `evidence-dashboard-publish` workflow).

In AICR's checked-in workflow and tool sources, that bucket layout separates TestGrid prefixes (`config`, `grid/`,
`groups/<group>/<dashboard>/<tab>/<build-id>/{started.json,artifacts/junit.xml,finished.json}`, `queue/`, `summary/`,
`tabs/`) from verified evidence under `results/<group>/<dashboard>/<tab>/<signer-id-hash>/<run-id>/`
(`meta.json` and `ctrf/<phase>.json`). AICR's `evidence-ingest` and `evidence-dashboard-publish` workflows target
`aicr-testgrid-staging`, while another AICR TestGrid workflow names a separate bucket behind an enable flag and AICR
docs mark that board unshipped. This ADR adopts the demonstrated sibling-prefix layout without claiming live
single-bucket verification of AICR's deployment; NVKR's single-public-bucket topology does not depend on it.

AICR's current predicate (`https://aicr.run/recipe-evidence/v4`) cannot carry NVKR's binding. It identifies recipes
and uses an operational `runID` (caller-supplied or derived from attested time), not an NVKR release root, plan
target, suite/input identity or authenticated run and attempt. Existing NVKR producer outputs (ADR-24, ADR-29,
ADR-32, ADR-35) remain descriptive and unauthenticated.

## Decision

### 1. Separate public publication and unchanged release authority

Provision one new NVKR-owned public bucket and one NVKR-owned public TestGrid instance. Verified results live under
`results/` in that same bucket and feed a separate NVKR-owned GitHub Pages dashboard. Neither AICR's bucket nor
AICR's Pages deployment is used as an NVKR destination. Exact bucket, TestGrid and Pages names and domains are
deployment parameters to be fixed by the implementing change.

Mirror AICR's sibling-prefix separation between TestGrid data and verified `results/`. ADR-31 and ADR-35 outputs,
jobs and internal destinations remain unchanged; public ingest never promotes or copies unsigned internal records
into a public prefix.

Public evidence is authenticated observation and provenance only. Signatures, TestGrid cells, Pages views and badges
grant no qualification, release-manifest or clearance authority (ADR-16, ADR-17).

### 2. Reuse AICR evidence packaging; add only the signed NVKR context

Retain the OCI inventory, CTRF reports, in-toto statement and Sigstore OCI-referrer envelope
(`application/vnd.dev.sigstore.bundle.v0.3+json`). Do not invent a bespoke nested proof archive or fabricate AICR
recipe, snapshot or BOM data for non-recipe producers.

Define a thin, versioned NVKR predicate or profile carrying the release root (`repository@sha256:<root-index-digest>`),
selected plan target identity and approved public target projection, suite and immutable input/check-set identity,
source repository/ref/commit, caller workflow/ref/revision, recorder identity/revision, run and attempt, inventory
digest, report sizes and digests, source artifact provenance and signed execution/attestation timestamps. Keep the
release root digest, evidence OCI artifact digest and inventory digest distinct. Every duplicated routing claim on a
pointer must equal its signed value.

Before fixing the predicate URI, evaluate a thin NVKR profile of the in-toto Test Result (`v0.1`) predicate
precedent (used by AICR for release-image checks, without inheriting its run-level attempt reuse). The exact
predicate URI, field spellings, schema versions, bounds and accepted report/status vocabulary (including partial
results) are to be fixed and registered by the implementing change before acceptance.

AICR's recipe verifier accepts only `recipe-evidence` v1 to v4 and ignores unknown JSON fields, so NVKR requires an
NVKR-aware verifier. When native AICR recipe evidence is supplied as a report source, preserve the original bundle
and verify any relied-upon original signature and inventory while binding its exact digest under the NVKR context.

### 3. Shared packaging and one trusted same-attempt recorder

Existing producers (`nvkr observe`, ADR-24 suites, ADR-32 plans and the proposed validator) keep their current
outputs. A shared NVKR packaging step normalizes admitted descriptive results into public CTRF report artifacts for
the current attempt, and an allowlisted reusable recorder workflow signs and publishes them in the final job of that
same run and attempt.

Normalization must remain truthful: retain suite-level versus per-test provenance and input digests, treat plans as
context rather than test execution, never turn an `nvkr observe` zero exit code into a passing test, and never
upgrade an ADR-24 suite without a semantic interpreter or an ADR-35 no-report internal success into detailed public
test proof.

Apply a separate public field projection before hashing and signing. Exclude private cluster observations and raw log
payloads from projected reports and errors while preserving authenticated digests of the public bytes.

The recorder runs one signing job, selects artifacts strictly for the current run and attempt using verified artifact
IDs, names and authoritative run/job/creation metadata, records transport-artifact digests and extracted report-file
digests under the signature, accepts no caller-supplied raw report-byte replacement, and never reuses an earlier
attempt's report for an empty rerun.

Final-job `always()` scheduling handles prior job failure when the recorder runs, but cancellation, loss or signing
failure can leave an attempt unrecorded. An empty attempt produces a dedicated signed no-report execution-error
variant (carrying a failure stage and zero reports) only if that attempt's recorder runs; no later run may backfill
or impersonate it.

### 4. Signer and caller policy and certificate-to-attempt equality

A checked-in allowlist file owned by NVKR maintainers via CODEOWNERS governs both the called recorder identity and
approved caller workflows. Unlike AICR's allowlist, which admits unlisted verified signers as reported-only with zero
corroboration weight, NVKR rejects any non-allowlisted recorder or non-allowlisted caller.

Verification reads claims only from the Sigstore-authenticated Fulcio X.509 certificate extensions (DER UTF8String
under `1.3.6.1.4.1.57264.1`) using a maintained parser, never text regexes or untrusted predicate strings. Claims
that generic Fulcio treats as optional are fatal if missing under this contract:

- Issuer (`.8`): matches recorder policy.
- SAN and Build Signer URI (`.9`) plus Build Signer Digest (`.10`): match the allowlisted called recorder path, ref
  and reviewed revision.
- Source Repository URI (`.12`), Digest (`.13`) and Ref (`.14`): equal signed source context and allowed policy.
- Build Config URI (`.18`) and Digest (`.19`): equal the approved top-level caller workflow, ref and revision.
- Run Invocation URI (`.21`, `https://github.com/<repository>/actions/runs/<run_id>/attempts/<run_attempt>`): equals
  both signed run ID and signed attempt.

AICR's verifier currently exposes only signer identity, issuer and Rekor index; NVKR verification must extract and
compare all claims above against policy and the signed predicate. Exact trust-root and caller-ref pin rules are to be
fixed by the implementing change.

Fulcio's GitHub mapping authenticates the called reusable workflow and run/attempt invocation, not an individual job
inside a workflow. Isolating one signing job in the reviewed recorder and rejecting ordinary caller jobs enforces
that boundary. Because GitHub's documented artifact response exposes ID, name, digest, creation time, run ID and
source SHA but no `run_attempt` field, certificate equality authenticates the recorder's invocation while the
recorder's tested artifact-to-attempt metadata join authenticates report origin; that concrete join is to be fixed
and tested by the implementing change.

### 5. Pointer submission, isolated verification and bounded admission

Accept digest-pinned OCI bundle references through checked-in pointer PRs or authorized `workflow_call(bundle_ref)`.
Pointers are discovery and submission metadata; every duplicated release root, target, suite or signer claim must
equal the authenticated predicate. Both submission paths enter one verify-and-project boundary.

PR checks run trusted base code and policy with no bucket, signing or write credentials (read-only repository and
package tokens only) and never execute pointer-submitted code. Post-merge or authorized-call verification
authenticates the immutable bundle before handing only its verified projection tree to a separate writer job.

AICR's `evidence-project` unpacks an OCI artifact to a directory and verifies the directory without retaining the
pulled OCI digest for statement-subject comparison. NVKR must preserve pinned and pulled OCI provenance through
verification and explicitly require the authenticated statement subject to equal that artifact digest before
projection.

Reject unsigned or pending evidence, key-only or transparency-bypass modes, unpinned or disallowed registry refs,
signature/chain/subject errors, missing or mismatched certificate claims, policy failures, unknown schemas/versions,
root or pointer mismatches, inventory/report digest or size mismatches, duplicate or unsafe paths, and deadline or
resource exhaustion. Admit validly signed failed tests and validly shaped no-report execution errors; recompute
outcomes and counts from normalized reports so empty, all-skipped, pending, other or double-counted reports cannot
pass as green. Concrete file-size, file-count and deadline limits are to be fixed by the implementing change.

Reuse ADR-03 error codes and exit statuses: `CodeUsage` (2) for invalid invocation, `CodeSignatureInvalid` (19) for
missing or invalid signatures and subject mismatches, `CodeVerifyFailed` (22) for data, binding, report, root or
claim mismatches, `CodeUntrustedSigner` (24) for untrusted recorder or caller, `CodeTrustPolicyMissing` (25) for
missing or malformed policy or registry refusal, `CodeUnavailable` (30) for unavailable registries after bounded
retries, `CodeTimeout` (31) for timeout or cancellation, and `CodeProvenanceMissing` (45) for missing authenticated
certificate claims. Error output exposes only bounded public references, never transport diagnostics.

### 6. Public bucket projection and public TestGrid

Project two views into the NVKR public bucket only after admission succeeds:

- TestGrid builds:
  `groups/nvkr/<target-route>/<suite-route>/<build-id>/{started.json,artifacts/junit.xml,finished.json}`,
  alongside the TestGrid-owned `config`, `grid/`, `queue/`, `summary/` and `tabs/` prefixes.
- Verified Pages source: `results/<release-root-key>/<target-key>/<suite-key>/<signer-key>/<run-id>/<attempt>/`
  holding `meta.json` and `ctrf/` report files.

These paths are logical layouts; exact collision-safe path encoding and TestGrid dashboard/tab config are to be fixed
and tested by the implementing change. Full immutable identities (exact release root, repository, target, suite,
evidence OCI digest and inventory digest) remain in `meta.json`.

Configure public TestGrid test groups to read `groups/nvkr/...` build prefixes and feed dashboard tabs. CTRF is the
verified report format and converts to `artifacts/junit.xml` for TestGrid. Preserve raw CTRF states and counts
(`passed`, `failed`, `skipped`, `pending`, `other`) in `results/` metadata even when JUnit combines skipped and
pending or maps other to error.

Factor ADR-31's SDK-free canonical encoding, sorting, create-only/readback and completion-last (`finished.json` last)
primitives in `pkg/nvkr/resultspublish` to accept verified validation input without synthesizing qualification
outcomes or injecting the qualification-specific `release-manifest/issue` JUnit row. Keep AICR's `testgrid-publish`
converter as a status-mapping precedent, not a credentialed verifier dependency.

Per-run/attempt leaves are immutable: byte-equal retries succeed, conflicting replays fail, timestamps come from
signed data rather than projection time, and late historical submissions have tested ordering semantics.

### 7. NVKR Pages generator and deployment

Build the NVKR Pages site from a read-only sync of the same public bucket's verified `results/` tree using a
read-only identity. Render release-root, target and suite navigation with per-run and per-attempt history,
signer/caller provenance and immutable evidence references.

Reuse AICR `corroborate`'s deterministic traversal, sorting, escaping, templates and history patterns, but own the
NVKR coordinate, model and UI adapter. Do not inherit AICR's recipe coordinates, five-axis facets, fixed deployment,
performance and conformance phases, branding or cross-version recipe corroboration. Never combine observations across
different release roots or different suite/input identities.

Generate the site twice from the identical verified tree and policy, recursively diff both outputs, and upload only
byte-identical output. A separate deploy job restricted to canonical `main` holds Pages write permission alone and
publishes to NVKR's own Pages destination.

Treat bucket projections and the static site as rebuildable projections, not signature authorities. Record schema and
policy identity in projected metadata, separate ingest completion from downstream Pages freshness, and fix retention,
garbage-collection, rebuild and allowlist-change revalidation rules in the implementing change.

### 8. Link results to the release root

NVKR's publication root is an OCI image index (`application/vnd.nvkr.publication-root.v4`) selected by
`repository@sha256:<root-index-digest>` (ADR-20), distinct from the signed release-manifest attestation (ADR-16).

Retain digest-pinned pointer submission and signed root binding in the predicate. For root-to-result discovery, the
recommended design sets the evidence OCI artifact's `subject` to the root-index descriptor before computing its
digest and signing, while keeping the Sigstore referrer's subject as the evidence artifact:
`root index <- evidence artifact <- Sigstore bundle`. Verification requires the signed root, root descriptor and
referrer subject to agree.

Because OCI Distribution referrers are scoped to one repository (`/v2/<name>/referrers/<digest>`), publish the root,
evidence artifact and signature in the same OCI repository for direct referrer discovery. An artifact in another
repository does not appear in the root repository's referrers; linking an external bundle from the root repository
would require its own explicit contract.

`delivery.PushDocumentArtifactWithSubject` currently accepts only OCI image-manifest subjects and wraps single
documents. Supporting root-index subjects requires an explicit typed extension in ADR-20 or the evidence OCI
transport that admits only the approved publication-root index subject (with verified type, digest and size) while
preserving existing image-manifest rules and never altering root bytes or root child closure.

Alternative boundary: signed predicate plus pointer alone authenticates evidence-to-root linkage without transport
changes, but provides no root-referrer discovery. Under either option, OCI referrers remain untrusted discovery
candidates that never bypass verification.

### 9. Ownership and dependency admission

One deep NVKR public-evidence owner handles schema, verification and projection receipts; adapters and CLI commands
remain thin (ADR-17). Cloud storage SDKs and bucket credentials stay in a separate writer helper and workflow job,
outside `cmd/nvkr` and pure projection code (preserving ADR-31's release-CLI dependency rules).

Adopt AICR's architecture and narrowly adapted source patterns (with license attribution) under NVKR maintenance by
default. AICR's evidence and `corroborate` packages are classified Internal API, and ADR-29's AICR Go-library
exception remains open. Any direct Go import of AICR or another third-party library requires explicit admission in a
governing ADR, pinned direct and transitive closure, and license and security review.

## Maintainer decisions

- **2026-12-14, njhensley (signer and caller policy):** NVKR maintainers own the checked-in signer allowlist via
  CODEOWNERS. The allowlist covers both the reusable recorder identity and approved caller workflows.
- **2026-12-14, njhensley (producer outputs and same-attempt recording):** Existing outputs of `nvkr observe`, ADR-24
  suites, ADR-32 plans and the proposed validator (#828) remain unchanged. A shared NVKR step packages them as report
  artifacts for the current attempt, and the allowlisted reusable recorder signs the evidence in the final job of the
  same run and attempt.

## Acceptance evidence

No acceptance is granted until the contract and hosted cases below pass and record exact candidate and base refs,
reviewer, normal producer -> recorder -> OCI -> verify -> projection -> reader commands and outcomes. Keep local
contract tests distinct from hosted public bucket write, public TestGrid read and Pages deployment evidence.

- **Schema and codec:** registration fixtures, deterministic inventory order, digest round trips, version boundaries,
  and detection of one intentionally broken invariant through the normal entry point.
- **Certificate and policy:** real recorder certificate fixture plus cryptographically valid mismatch fixtures for
  issuer, SAN/Build Signer URI/digest, caller Build Config URI/digest, source repository/ref/commit, Run Invocation
  URI run/attempt, and missing or malformed claims; ordinary caller job rejected; allowlisted recorder with
  disallowed caller or ref rejected; valid signature from another workflow, run or attempt rejected even with
  matching report bytes; missing certificate never passes through generic verifier exit zero.
- **Same-attempt rerun and artifact origin:** attempt 1 passes and attempt 2 reruns without upload; recorder emits
  the signed no-report execution-error variant (or no result if it cannot run) and never reuses attempt 1; other-run,
  old-attempt and forged artifact-origin inputs rejected.
- **Integrity, subject and bounds:** reject missing, extra or duplicate reports, tampered inventory or report size or
  digest, bad OCI pin, unsafe paths or nonregular files, oversized or too-many files, unknown schemas or versions,
  and canceled, timed-out or incomplete verification, producing no writer artifact. Exercise the normal
  materialize -> verify -> project entry point with an otherwise valid signed inventory whose OCI statement subject
  differs from the pulled artifact digest and require rejection; verify transport-artifact digests separately from
  extracted report-file digests.
- **Release-root linkage:** positive root authentication and same-repository referrer discovery; cross-repository
  non-discovery tested; missing, wrong-type or wrong-digest root, wrong signed root, pointer root/target/suite
  mismatch and wrong referrer subject rejected; index-subject extension preserves image-manifest behavior.
- **Result truthfulness and producer preservation:** valid failed tests admitted; no-report error requires failure
  stage and zero reports; `passed` or `failed` without a qualifying report rejected; summary/count disagreement,
  empty, all-skipped, pending or other masquerading as pass, duplicate report counts and concealed partial results
  rejected. Producer fixtures verify `nvkr observe`, ADR-24 suites, ADR-32 plans and proposed validator outputs stay
  unchanged, private or raw fields are excluded from every public output and error mode, and observe exit zero or
  plan-only inputs cannot fabricate a passing test.
- **Public TestGrid and Pages:** verify `started.json`, `artifacts/junit.xml` and `finished.json` schema, status,
  provenance and row semantics, raw pending/other preservation in `results/`, completion-last interruption and
  resume, byte-equal replay and conflict rejection, collision-safe keys, late submissions and unchanged internal
  ADR-31 publisher fixtures. Verify Pages reads only `results/`, preserves release/target/suite/run/attempt history
  without merging separate roots or inputs, escapes hostile labels, passes identical double builds, fails on an
  intentional diff and cannot deploy after failed verification.
- **Workflow permissions and dependencies:** prove no bucket, signing or write credentials in the verifier, scoped
  writer, read-only Pages builder, canonical-main Pages deploy, no publication on untrusted PRs, CODEOWNERS
  protection on the allowlist and no cloud SDK leak into `cmd/nvkr`.
- **Independent final contract review:** trace schemas, registration, producers and consumers, compatibility, partial
  failures, limits and deadlines, and public projection; replay the recorder/rerun boundary through normal entry
  points before recording hosted public bucket write, public TestGrid read and Pages deployment on the exact
  candidate.

## Consequences

- Public validation provenance becomes independently verifiable while internal ADR-31 and ADR-35 dashboards and ADR-16
  release authority keep their current contracts. Authentic failures and execution errors stay visible, and a signed
  pass grants no qualification.
- NVKR takes operational and maintenance ownership of a public bucket, public TestGrid config, Pages site, allowlist
  policy and release-oriented renderer without taking ownership of AICR infrastructure.
- OCI, signature and pointer retention plus projection rebuild and policy-change revalidation require explicit rules.
  Deleted sources, unavailable registries or lost recorder attempts cannot masquerade as verified passes, and
  successful ingest does not prove downstream Pages freshness.
- Static publication exposes approved report fields permanently; public minimization must happen before signing, and
  any retained private source remains outside this public contract.

## Required updates

- Add `docs/adr/0036-public-validation-results.md` and update ADR navigation, `CONTEXT.md`, architecture and
  package-map entries; register versioned public predicate, metadata and report contracts and error behavior with
  Proposed maturity until acceptance evidence is recorded.
- Implement the CODEOWNERS-protected allowlist, shared packaging step, single-job reusable recorder, pointer
  submission and verification, isolated bucket writer, public TestGrid config, read-only Pages build and
  canonical-main Pages deploy; document exact public destinations, pins, limits, retention/rebuild and
  policy-revalidation rules.
- Update ADR-20 subject and transport rules only for the selected root-index referrer design, with typed tests;
  clarify the signed public observation lane in ADR-16, ADR-17 and ADR-20 without rewriting their
  unsigned-internal-index statements.
- Add packaging cross-references in ADR-24, ADR-29, ADR-32 and ADR-35; ADR-35's stale references to an ADR-31
  revision are corrected in this change.
- Document the AICR source revision and adapted patterns (with license attribution) plus explicit admission, pinned
  closure and license/security evidence for any imported library or tool; do not silently inherit ADR-29's open AICR
  exception.