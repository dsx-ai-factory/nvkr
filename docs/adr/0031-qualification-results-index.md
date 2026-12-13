# ADR-31 — Qualification results index

- **Decision status:** Proposed revision (pending njhensley)
- **Implementation maturity:** The qualification outcome writer (`qualificationoutcome`) and the standalone
  publisher (`pkg/nvkr/resultspublish`, `cmd/nvkr-results-publish`) exist and are contract-tested. Signed OCI
  evidence bundles and the verify-then-publish workflow do not exist yet, and nothing has published.
- **Acceptance-test maturity:** None.
- **Deciders:** njhensley
- **Index:** ADR-31 in the consolidated NVKR ADR set. It is tracked in #279.
- **Relates to:** ADR-01 (canonical codec), ADR-03 (coded errors and exit codes), ADR-04 §5 (keyless signing),
  ADR-16 §5 (the qualification evidence and release manifest an outcome points at), ADR-17 §4 (package
  ownership), ADR-18 (generated jobs), ADR-20 §6 (pipeline-attested publication, which this is not), ADR-21
  (regeneration).
- **Scope:** Production qualification by the generated release qualifier. Development qualification,
  Definitions without a release qualifier, back-filling earlier Runs and a cross-Definition matrix are excluded.

## Context

Release qualification leaves signed per-output attestations and a signed release manifest (ADR-16 §5), but it
leaves no record across Runs and no trace of failed runs. A failed release build leaves nothing behind, and a
Definition's qualification history can only be read one Run log at a time.

Publishing those results to a TestGrid dashboard solves the visibility problem, but writing unsigned workflow
files straight into a shared bucket gives the dashboard no cryptographic tie to an authenticated qualifier Run.
AICR, a sibling NVIDIA project, publishes TestGrid views only from signed, digest-pinned OCI evidence bundles
through a verify-then-publish pipeline. NVKR adopts that model so every dashboard entry comes from verified
proof while still recording failures and errored runs.

## Decision

### 1. Signed OCI qualification evidence bundle

Each recorded qualification attempt produces a digest-pinned OCI evidence bundle pushed to the OCI registry and
signed keyless with the workflow's OIDC identity, matching other NVKR evidence (ADR-04 §5).

The bundle contains:

- the canonical qualification outcome (`qualificationoutcome`),
- the typed check results (never opaque diagnostics for dashboard rows), and
- digest-pinned references to the per-output attestations and the signed release manifest (ADR-16 §5) when the
  attempt produced them.

Failures and errored runs are still recorded:

- When checks or manifest assembly fail, the qualify job still packages, pushes, and signs the bundle.
- When a producer Run fails, times out, or fails to start, or when the qualify job fails without writing a
  bundle, a signing step without bucket credentials builds an errored outcome from the triggering event or job
  result, packages it into an OCI bundle, and signs it keyless. A producer-failure outcome is marked as
  unauthenticated and carries no attestation or manifest references.
- A canceled or skipped qualify job, and canceled, skipped, or other non-failure producer conclusions, publish
  nothing.
- The bundle of a passed attempt, or of an attempt that reports writing one, is a required record. If its
  digest cannot be found, publishing fails closed; nothing is fabricated in its place.

The bundle aligns with AICR's evidence bundle format where practical so one verifier and publisher can handle
both projects. Several format details remain open and must be settled before implementation:

- the exact OCI artifact media type and layer media types,
- the exact file and directory layout inside the bundle,
- the OCI repository path convention and retention policy for qualification bundles, and
- how an errored bundle without per-output attestations represents absent references in the shared schema.

### 2. Verify-then-publish pipeline

Publishing splits into two separate jobs with disjoint credentials:

1. **Verify job (no bucket credentials):** accepts the digest-pinned OCI bundle reference, pulls the bundle,
   verifies its keyless signature against a checked-in signer trust policy, and validates the outcome against
   the triggering Run, producer attempt, commit, and qualifier attempt.
2. **Publish job (bucket-write credentials only):** runs only after the verify job passes on the canonical
   repository (never a fork), pulls the same immutable digest-pinned bundle, and writes the derived TestGrid
   files using short-lived OIDC credentials scoped to create-only writes on the target prefix.

Neither job holds the registry push credential used by the producer or qualifier. Every outcome of the Run is
published in ascending attempt order so a partly published earlier attempt completes. An invalid bundle, a
signature or signer-policy mismatch, a foreign Run, attempt, or commit, or a stage contradicted by the
producer's conclusion fails closed. A publish failure never changes the qualification verdict.

### 3. Reuse AICR's TestGrid publisher (recommended)

The recommended deployment reuses AICR's TestGrid publisher, its public bucket (`gs://nv-aicr-testgrid`), and
its checked-in signer trust policy rather than operating a separate NVKR bucket and publisher. NVKR's verify
job checks the bundle and dispatches AICR's TestGrid publish workflow with the digest-pinned bundle reference.
AICR's pipeline verifies the bundle against its trust policy and writes the derived TestGrid build under the
`groups/` prefix of `gs://nv-aicr-testgrid`.

Adopting AICR's publisher requires AICR's owners to grant four things:

1. Admit NVKR's keyless signer identity (workflow repository, OIDC issuer, and ref constraints) in AICR's
   checked-in signer trust policy.
2. Admit NVKR's TestGrid path prefix (`groups/nvkr/<group>/<definition>/`) and dashboard configuration.
3. Permit NVKR's workflow to dispatch AICR's TestGrid publish workflow with a digest-pinned bundle reference,
   and agree on the dispatch credential mechanism.
4. Confirm bundle schema compatibility (media types, layout, and typed-check mapping to JUnit and TestGrid
   headers) between AICR's publisher and NVKR's bundle.

**Alternative — keep NVKR's own publisher:** If AICR's owners cannot admit NVKR or the bundle layouts cannot be
aligned, NVKR operates its own bucket, checked-in signer trust policy, and verify-then-publish jobs using
`pkg/nvkr/resultspublish` and `cmd/nvkr-results-publish`. That option gives NVKR unilateral control over the
bucket and a `results/` mirror, at the cost of owning and operating duplicate GCP identity, bucket, and
TestGrid infrastructure.

### 4. The dashboard is only a view, never authority

The TestGrid dashboard, its build files, and any mirrored `outcome.json` records are read-only views for human
inspection. They grant no qualification, manifest, release, or clearance authority, and nothing in NVKR reads
them back as input.

The signed OCI bundle proves what a qualification attempt observed, and a failed attempt may have attached
per-output attestations to no member or to only some. Any consumer enforcing release policy verifies the signed
per-output attestations and signed release manifest (ADR-16 §5), never the dashboard.

### 5. Results layout, naming, and create-only writes

The existing layout, naming, and write rules remain in force:

- **Group and definition naming:** `<group>` is the Definition's top-level directory under
  `inputs/definitions/`, and `<definition>` is its name. Each must be a valid Definition path segment
  (lowercase letters, digits, `.`, `_`, and `-`, alphanumeric at both ends) of at most 128 characters.
- **TestGrid build layout:** Each build lives under `groups/nvkr/<group>/<definition>/<build>/` and holds
  `started.json`, `artifacts/junit.xml`, and `finished.json`. Build rows come from the outcome's typed checks,
  never from opaque diagnostics.
- **Canonical record layout:** Under the recommended AICR-publisher path, the signed OCI bundle in the registry
  is the durable record and only `groups/` is written to `gs://nv-aicr-testgrid`. Under the standalone NVKR
  alternative, the canonical outcome record is also mirrored at
  `results/<group>/<definition>/<source run>-<attempt>/<qualifier run>-<attempt>/outcome.json`.
- **Build naming and times:** TestGrid reads builds in lexical name order and skips names below the newest it
  has read, so `<build>` starts with the outcome's finish time in zero-padded nanoseconds. `started.json` uses
  the outcome's start time in seconds, and every header value in `finished.json` is a string. Publishing
  observes no host clock; times come from the qualifier's clock or the triggering event's Run times. An errored
  outcome built after a qualify crash uses the builder's clock so it sorts after builds already read.
- **Create-only and resumable writes:** Every object is derived deterministically from the verified bundle and
  encoded canonically. Writes are create-only. An existing object must read back byte-equal within the size
  bound or publishing fails with `CodeImmutableViolation`; a second or resumed pass writes only what is
  missing. An object larger than the read-back bound is refused before any write. Fixed write order (the
  optional `results/` record, then `started.json`, `artifacts/junit.xml`, and `finished.json`) ensures a
  TestGrid build is complete only when `finished.json` exists. Publishing stops at the first error.

### 6. SDK boundary and error codes

`qualificationoutcome` and `pkg/nvkr/resultspublish` stay SDK-free and hold no credentials. Any cloud
object-store SDK stays isolated in `cmd/nvkr-results-publish`, never linked into `cmd/nvkr`. A dependency
boundary test keeps the SDK, its client libraries, and gRPC out of `cmd/nvkr` and both packages.

ADR-29 permits client-go `rest` in the release CLI for bounded observation reads. The cloud SDK
remains excluded. `golang.org/x/oauth2` is allowed only through client-go and its own internal imports;
other release dependencies must not import it directly.

Errors identify nothing internal. Bucket names and identity pools come from workflow or Environment
configuration and never appear in error text. Store client error messages are never wrapped; failed token
exchanges are classified by HTTP status rather than response text. Every error is coded, names at most a
relative object path or digest reference, and ends by saying the qualification verdict is unaffected.

| Condition | Code (exit status) |
|---|---|
| Missing or refused credentials, a bucket that does not exist, a missing trust policy, or an event from outside the admitted producer | `CodeTrustPolicyMissing` (25) |
| A disallowed signer | `CodeUntrustedSigner` (24) |
| An existing object differs or exceeds the read-back bound | `CodeImmutableViolation` (47) |
| A 408, 429, or 5xx response, or none, from the store, registry, or token exchange after four attempts; any other store failure | `CodeUnavailable` (30) |
| Deadline or cancellation | `CodeTimeout` (31) |
| Failed signature verification | `CodeSignatureInvalid` (19) |
| Invalid bundle, invalid, foreign, or lost outcome, or a projected object too large to read back | `CodeVerifyFailed` (22) |
| No job environment or event | `CodeProvenanceMissing` (45) |
| Invalid invocation, including an unset bucket or non-digest bundle reference | `CodeUsage` (2) |
| Writing a local file failed | `CodeInternal` (1) |

### 7. Impact on existing code and the open publish-job PR

- **`qualificationoutcome` (reused and extended):** Kept as the canonical outcome schema, attempt selector, and
  errored-run builder. Extended to emit the outcome into the OCI evidence bundle alongside digest-pinned
  attestation and manifest references.
- **`pkg/nvkr/resultspublish` (reused as reference or fallback):** Its group and definition rules, TestGrid
  projection, canonical encoding, build naming, create-only protocol, and error classification remain valid.
  Under the standalone alternative, its input adapter reads a verified OCI bundle instead of an unsigned local
  artifact directory. Under the recommended AICR-publisher path, its projection rules serve as the alignment
  contract with AICR's publisher, and the package stays only while a standalone fallback is needed.
- **`cmd/nvkr-results-publish` (replaced under recommended path):** Replaced by AICR's TestGrid publisher once
  NVKR is onboarded, at which point the helper and its cloud SDK dependencies can be removed. Under the
  standalone alternative, it stays as the credentialed writer, updated to pull the verified digest-pinned OCI
  bundle instead of reading workflow artifacts.
- **Draft publish job in the open PR (replaced):** Its single-job write from unsigned `outcome.json` artifacts
  is replaced by the verify-then-publish split (verify job with no bucket credentials, then credentialed
  publish job or AICR dispatch). Its Environment declaration outside `publication` (ADR-20), trigger admission
  rules, and guarantee that a publish failure never changes the qualification verdict are reused.

## Comparison with AICR

| Dimension | NVKR (this decision) | AICR |
|---|---|---|
| Proof artifact | Signed, digest-pinned OCI qualification evidence bundle | Signed, digest-pinned OCI evidence bundle |
| Signing | Keyless OIDC (ADR-04 §5) | Keyless OIDC |
| Verification | Uncredentialed verify job checks signature and checked-in signer policy | Uncredentialed verify job checks signature and checked-in signer policy |
| Credential boundary | Verify job has no bucket credentials; publish job gets create-only bucket access | Verify job has no bucket credentials; publish job gets create-only access on `groups/` |
| Failures and errored runs | Recorded as signed bundles (qualify failures, qualify crashes, failed producers) | Ingests signed bundles from first-party and allowlisted runs |
| Publisher and bucket | Recommended: AICR publisher and `gs://nv-aicr-testgrid` (fallback: NVKR helper and bucket) | AICR TestGrid publisher and `gs://nv-aicr-testgrid` |
| Dashboard authority | View only, never authority | View only, never authority |

## Onboarding

A Definition is indexed once it has a generated release qualifier and its Environment declares the results
target. A new group also needs the TestGrid and bucket owners (AICR's owners under the recommended path) to
admit its path prefix, dashboard configuration, and signer policy entry. To add one, or to report a problem
with the index, open an issue in this repository.

## Known gaps

- A build without `finished.json` shows as running for 24 hours, then freezes as failed. Re-running the failed
  jobs within 24 hours completes a partial publish.
- A build published after TestGrid has read a newer one can stay hidden.
- A Definition with no qualification for longer than the dashboard's tab age drops off the dashboard until its
  next Run; its signed OCI bundles remain in the registry.
- Re-running only failed jobs cannot recover a lost qualify bundle, because a successful qualify job is not
  re-run; publishing fails closed until the qualify job itself runs again.
- An errored bundle built after a qualify crash covers only the qualify job's latest attempt. An earlier failed
  attempt that wrote no bundle is not indexed.
- Under the standalone fallback, the object-store SDK reopens a read whose response body breaks off without
  backoff inside one store attempt; only that attempt's timeout bounds it.
- Nothing alerts on a publish that never runs; the dashboard's staleness marker is the only signal.

## Consequences

- A Definition's qualification history, failures and errored runs included, is visible without reading Run logs.
- Nothing enters the TestGrid bucket without passing signature and signer-policy verification in a job that
  holds no bucket credentials.
- Reusing AICR's publisher and `gs://nv-aicr-testgrid` avoids duplicate GCP identity, bucket, and TestGrid
  operations, at the cost of coordinating trust policy and bundle schema changes with AICR's owners.
- Removing `cmd/nvkr-results-publish` after AICR adoption removes cloud SDK dependencies from the root module
  graph; keeping the standalone fallback retains them in CI bootstrap while keeping `cmd/nvkr` clean.
- The group and definition naming and TestGrid header keys are a public contract: renaming a group, a
  Definition, or its input directory moves its index.
- Re-running failed jobs recovers from transient publish failures.

## Alternatives considered

- **Keep NVKR's own publisher and bucket.** Gives NVKR unilateral control over a `results/` mirror and release
  cadence, but duplicates AICR's publisher, cloud identity setup, bucket, and TestGrid configuration. Kept as
  the fallback if AICR onboarding is blocked.
- **Publish unsigned `outcome.json` files straight from workflow artifacts.** Leaves no cryptographic proof
  tying dashboard entries to an authenticated qualifier Run and places artifact validation inside the
  credentialed publish job. Rejected.
- **A hidden `nvkr` subcommand for bucket writes.** Cloud SDKs require gRPC, which the release CLI excludes.
  Rejected.
- **Calling the object-store JSON API directly.** Avoids the SDK but reimplements retries and credential
  handling. Not chosen.
- **Publishing from the qualify job.** That job holds the registry push credential. Rejected.
- **Passing outcomes through job outputs.** Job outputs are capped at 1 MB, and a real outcome is about
  435 KiB. Rejected.
- **Fabricating an outcome when a bundle is invalid or lost.** Publishes a permanent wrong result. Rejected.
- **Declaring the target in the qualification policy or in `publication`.** The first changes the policy digest;
  the second is artifact delivery configuration (ADR-20). Rejected.

## Follow-ups

- Finalize the OCI evidence bundle media types, layout, and repository convention with AICR's owners.
- Request AICR onboarding: signer trust policy admission, `groups/nvkr/` prefix and dashboard configuration,
  and workflow dispatch permissions.
- Implement OCI bundle packaging and keyless signing in the qualify job and in the errored-run builder.
- Implement the verify-then-publish generated workflow jobs and Environment declaration (#279).
- Retire `cmd/nvkr-results-publish` once AICR publishing is live, or update it to consume verified OCI bundles
  if the standalone fallback is chosen.
- Add a monitor for publishes that never run and evaluate a cross-Definition qualification matrix.
