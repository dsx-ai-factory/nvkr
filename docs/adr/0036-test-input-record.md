# ADR-36 — Test input record

- **Decision status:** Proposed (2026-12-15), pending named-decider ratification. Outside the 2026-11-14 acceptance of ADR-01 to ADR-31.
- **Implementation maturity:** Local Run publisher and provider. Catalog binding and build-first admission read the record.
- **Acceptance-test maturity:** Local contract tests only. No hosted Run, Release or suite acceptance claimed.
- **Deciders:** njhensley (proposed), with the validation owners named in `.github/CODEOWNERS` as required approvers.
- **Index:** ADR-36 in the consolidated NVKR ADR set.
- **Relates to:** ADR-01 (canonical serialization), ADR-03 (coded errors), ADR-16 (release gates), ADR-17
  (package topology), ADR-20 (publication), ADR-24 (imported validator catalog), ADR-32 (validation plan).
- **Scope:** What a Run, and later a Release, tells a test about its outputs and their producers, who writes
  it, who may change it and what a test may read besides it. Suite selection, execution and verdicts stay with ADR-24.

## Context

The validator catalog (ADR-24) needs a few facts about each output to bind a suite to a completed Run. Today
lifecycle hands the catalog the whole Plan and the catalog asks factory to interpret it. The factory result
type is the only description of what the two sides exchange. It changes with each validation feature.

Release planning (ADR-32) derives sources from SBOMs and takes the source tag as the version where the catalog
reads a rendered build stamp. A published Release has no Plan. The catalog cannot bind one even though
lifecycle can already stream checked executables from both a local Run and an authenticated Release.

## Decision

### 1. A Run publishes one test input record

The test input record (`nvkr.dev/test-inputs/v1`) describes one Run's outputs and the producers of their
components. A complete local Run writes canonical JSON to `test-inputs.json` beside `lifecycle.json`.
The Run record commits the attempt. A sibling file alone never indicates completion. A record projected
before the build has the same shape without observed digests.

The lane is **none (descriptive)**. The record issues no receipt, supplies no evidence under ADR-13 or
ADR-16 and grants no authority.

### 2. The record carries only what a test reads

The source names the kind, attempt, Plan digest and content subject. Outputs, sorted by name, carry format,
platform or a multi-platform marker, Build Digest, observed digest, an image index's native children with their
platforms, Build Digests and observed manifests, and producers sorted by component. Each
producer identifies its component, whether it supplies one executable member and that member's observed
subject digest, its source revision when built from source, the pinned container toolchain, whether the Run's
Environment admits that image locally and, when it does not, the access rule's reason, and rendered version
stamps by name.

The publisher describes all outputs. It does not require a particular toolchain, source or stamp on behalf
of a suite. An index's producers report only facts common to its native builds; listing an image index's
children attributes no producer fact to one. It does not select a native executable.
Add a field only when a consumer reads it. The [operator reference](../artifact-testing.md#test-input-record)
defines the fields.

### 3. One projection writes it, and lifecycle issues it

`factory.TestInputs` owns the projection from a Plan. `lifecycle` joins it with checked outputs and alone
issues the completed record and the handle to the verified bytes it names. Equal Build Digests do not allow
one named output to supply another's subjects.

| Source | Rule |
|---|---|
| Local Run | Lifecycle replays the captured compiler inputs, checks the outputs and recomputes the record. A stored copy must be byte-equal or opening fails with `pipeline-drift`. If absent, use the recomputed record without modifying the attempt. |
| Hosted Run | Deferred with ADR-24 acceptance stage 3. Use only within the workflow run that produced the record. |
| Published Release | Deferred. A signed root would bind a member read through the ADR-16 artifact check. Changing that layout needs a separate ADR-20 decision. |

No command or SDK call takes a record or its path from a caller. Local replay still requires the validating
binary to reproduce the original Plan. An uncaptured Run does not become replayable by having this file.

### 4. A test consumes the record and the verified bytes

The validator catalog binds, admits and stages inputs through `testinput`, without importing `factory` or
reading a Plan, catalog snapshot or publication description: selection, binding and admission read the record, and
reach `lifecycle` only for the local provider and its output-kind and attempt-path names. The provider changes with the source, not the binding rules. The local provider
streams executables and writes a single-platform OCI image output as a named archive holding the manifest the
record names; an image index is refused.

Release planning keeps reading SBOMs until a Release publishes a record under the deferred decision.

### 5. Core owns the contract, and both sides approve a change

Core maintainers own `testinput`, the factory projection and its contract test. Validation owners own the
fixed golden records. The test compares the schema, field set and exact projected bytes to those records.
Separate `.github/CODEOWNERS` entries route a contract change to both groups for approval.

### 6. Identity is unchanged

The record changes no Build Digest, Plan, Plan digest, Run record or generated workflow. It adds no digest
family or receipt. Local binding is by recomputation, not by trusting a file digest.

### 7. Versioning

A reader dispatches on the exact schema version and refuses unknown fields. Until a Release contains `v1`,
changes to it must be recorded here. After that, a new field or changed meaning requires a new version.

Changes to `v1`:

- `toolchainRefusal`: the reason the Environment does not admit a producer's toolchain locally. The validator
  catalog names it when it refuses the toolchain of a suite's image role. A local Run recorded without it
  and with a refused toolchain fails replay as `pipeline-drift`, and is rebuilt.
- `children`: an image index's native builds, so the validator catalog can bind the child for a suite's platform.
  A local Run recorded without them and with an image index likewise fails replay and is rebuilt.

## Boundaries

| Boundary | Owner | Limitation |
|---|---|---|
| Plan interpretation | `factory` | One projection on behalf of tests |
| Run opening and verified bytes | `lifecycle` | Local capture is diagnostic, not authenticated membership |
| Suite requirements | ADR-24 | A suite decides which facts it needs |
| Release publication | ADR-20, ADR-16 | No Release carries a record pending the separate decision |

## Consequences

Once binding migrates, a new suite needs a core change only if it reads a new fact. The cost is a versioned
schema, a second approval on contract changes and, later, a publication change.

## Alternatives considered

| Alternative | Decision |
|---|---|
| Keep passing the Plan and a factory struct | Reject: no versioned exchange, and a Release has no Plan |
| Put the record in the Plan | Reject: changes Plan digests and generated bundles for a description |
| Reconstruct it from Release SBOMs | Reject: SBOMs omit rendered stamps and executable membership |
| List both groups on one CODEOWNERS line | Reject: GitHub accepts any one listed owner |
| One version per component | Reject: a component can stamp several names |

## Acceptance and follow-ups

1. **Local Runs.** Contract tests cover projection, the checked join, drift refusal, legacy absence and golden
   records. Both shipped `nvke/nvkectl` suites bind through the record, for existing Runs and build-first.
2. **Hosted Runs.** Decide the handoff with ADR-24 acceptance stage 3.
3. **Published Releases.** Decide the publication member and artifact-check reader before the planner and a
   `validators` executor can share the record (ADR-32 follow-ups 3 and 4).
