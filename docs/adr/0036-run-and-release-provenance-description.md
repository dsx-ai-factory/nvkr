# ADR-36 — Run and Release provenance description

- **Decision status:** Proposed (revised 2026-12-17), pending named-decider ratification.
- **Implementation maturity:** Local Runs share producer facts with the SBOM writer and expose the v1
  description for preview and captured diagnostics. They still store `test-inputs.json`. Validator
  binding of registrations `v1` and `v2` reads the description on existing and build-first local Runs,
  including `v2`'s `versionStamp` and `member` selectors, image inputs and the child of an image index.
  v7 Run records and Release publication remain proposed.
- **Acceptance-test maturity:** Local contract tests only. No hosted Run, Release or suite acceptance claimed.
- **Deciders:** njhensley (proposed).
- **Index:** ADR-36 in the consolidated NVKR ADR set.
- **Relates to:** ADR-01 (canonical serialization), ADR-03 (coded errors), ADR-09 (production provenance),
  ADR-13 (evidence), ADR-16 (release gates), ADR-17 (lifecycle), ADR-20 (publication), ADR-24 (validator
  catalog), ADR-32 (validation plan).
- **Scope:** How consumers find the producers of a named output and obtain the bytes that those producers built.

## Context

Which revision produced an executable, and what version did the build stamp into it? Today the validator
catalog asks factory to interpret the local Run's Plan. Release planning reads the producing revision and
source tag from SBOMs bound by the signed root. Both paths describe the same producer, but a source tag
does not tell a consumer which of several named version stamps the build rendered.

The [local test input record](../artifact-testing.md#test-input-record) adds stamps and executable member
digests. It keeps only facts common to all children of an index. A consumer selecting `linux/arm64` needs
that child's facts even when they differ from `linux/amd64`. Publishing the local record would lose that
distinction and make every Release consumer depend on a test interface.

## Decision

### 1. Build finalization owns the producing revision

For each component NVKR builds from source, `provenance` derives one revision (repository, commit and tree
hash) and its source tag from checked, resolved build inputs for the exact output name and native
platform. The SBOM writer serializes them as `nvkr:repo`, `nvkr:commit`, `nvkr:treeHash` and `nvkr:tag`.
The provenance description uses the same values. The tag is a label and pins nothing, but consumers that
derive a version from it compare it like the revision (ADR-32 §3). Neither validation nor Release
assembly resolves the revision again.

Factory also derives each producer's rendered version stamps from those resolved build inputs, per
output and native platform. The output's observation step records each attributed member's name and
digest from that native child's checked bytes. Lifecycle keys both facts by output name, native platform
and child subject. In per-output publication (ADR-20), each output-local root is itself a v6 root whose
`provenance.json` describes only its own output. The output's route writes it inside the attempt that
prepares that root, before signing, and records that attempt's preparation invocation ID. It omits the root's
own reference and signing invocation ID: the reference depends on the finished document, and signing may
run in a later attempt (ADR-20). Release assembly copies each output's facts only from the output-local
root it authenticated for that output name and never recomputes them.

Compare both representations wherever they coexist, including during migration. Reject disagreement
between evidence stages or with the description, including disagreement about whether NVKR built the
component from source. This rule applies to that producer, not every dependency a scanner finds.
Acquired artifacts retain their acquisition identity. A missing or redacted revision stays unavailable.

### 2. Describe all named outputs once

Lifecycle joins those facts to checked observations by exact output and subject. Equal Build Digests
never allow one output to supply another's bytes or evidence. `provenance.json` is generated canonical
JSON with `schemaVersion: nvkr.dev/provenance-description/v1`. It describes existing lifecycle objects
in lane **none (descriptive)**. It is neither a seventh public object nor an authored input.

| Scope | Facts available to consumers |
|---|---|
| Run or Release | Producing attempt identities, content subject and Plan digest. The digest is an opaque audit link. |
| Output | Name, format, native platform or index, Build Digest and observed output digest. On publication keep the pinned reference and manifest digest distinct from the release-content identity and any raw disk payload digest. In per-output publication, the preparation invocation ID. In the aggregate only, also the digest-pinned output-local root reference and signing invocation ID, taken from the verified output receipt (ADR-20). Reject an output-local document that carries either aggregate-only field and an aggregate entry that lacks any of the three. |
| Native child | Platform and exact child subject. Preserve every child under its index, including its own producers and evidence. |
| Producer | Component, source build or acquisition, revision when known, source tag as a label, rendered version stamps by name, and each attributed member's name and observed digest. |
| Tools and materials | Selected pinned toolchain or Run-built tool and material identities, separate from observed runtime identities. |
| Evidence | References by digest to supporting SBOM documents, their stages and subjects, and the subjects of production attestations where applicable. |

Reference existing evidence rather than copying documents or signing a second set of claims. This
description replaces neither the ADR-09 SLSA predicate nor the reproduction provenance index. Suite IDs,
test-origin roles, execution settings, current permissions, results and verdicts have no place in it.
Sort collections by their identifying keys; a member's key within its producer is its name. Reject
duplicates, unknown fields, fields out of place for the document's scope, unknown versions and
noncanonical bytes. A changed field set or meaning requires a new version.
Limit each description to 20 MiB of canonical JSON, the current local test input read limit.
Writers reject larger documents before publication. Readers check the declared size before allocation
and bound the actual bytes read before decoding, for both local Runs and Releases.

### 3. Open the Run or Release through lifecycle

For local Runs, `PreparedRun.PreviewProvenance()` describes the planned native builds.
`CaptureLocalDiagnosticArtifacts` checks the saved Run and returns a handle with `Provenance()` and
`Output(name, platform)`. The selected output's `Producer(component)` returns detached facts subject
to §4. Existing capture restrictions still apply. The Release handle remains design only. ADR-18 §1 proposes
opening a GitLab Run through the same handle after provider admission.
The caller opens a captured local Run or a digest-pinned Release with a Verification Policy. Lifecycle
returns a handle for that identity. Consumers can inspect its description and select an exact producer.
Existing inspection and export workflows can present these facts. No new command group is needed.

| Operation | What lifecycle checks and permits |
|---|---|
| Build-first admission | Preview planned producers without observations. A preview cannot supply bytes or establish completion. Bind again after a successful build. |
| Local diagnostic capture | Replay captured inputs with a compatible compiler, check completion and output bytes, and recompute the description. This establishes no Release membership. |
| GitLab Run read (proposed) | Admit the immediate parent consumer, bridge and successful child under ADR-18 §1; check complete Run membership and original jobs, then stage only the selected disk bytes. |
| Release planning | Authenticate the signed root under policy and check the [ADR-20 membership](0020-artifact-publication-and-target-configuration.md#proposed-release-provenance-member) and SBOM bindings. Return root-authenticated producer claims only. Read aggregate entries without opening output-local roots. |
| Release execution | Before staging, perform the ADR-16 artifact-publication check under policy, including required signatures, attestations, SBOMs and payloads. For a per-output v6 Release, the check includes re-checking each aggregate entry against its output-local root. Serve only the selected bytes from that same checked publication. |

Planning has a bounded limit. It trusts each aggregate entry as signed and does not compare it with the
output's own `provenance.json`. If assembly copies a wrong fact that passes the aggregate and SBOM
checks, such as a rendered stamp, planning can return that fact and a plan can name it. Release
execution's re-check refuses that Release with `verify-failed` before any selected byte is staged or
streamed, so lifecycle does not stage or stream bytes from that mismatched Release. An executor
that pulls by a plan's digest without opening the Release through lifecycle does not run the re-check
(ADR-32 §3–4). Planning and the re-check both read only the Release's own signed records.
[Issue 958](https://github.com/dsx-ai-factory/nvkr/issues/958) tracks extending the re-check to planning.

The handle streams or stages the selected bytes. Lifecycle holds them through use, owns cancellation and
cleanup, and refuses access after close. A detached description, path or `verified` flag grants no access.
A job in another process must open and verify the same pinned identity for itself. For image staging,
preserve the archive bytes and check their integrity separately from the selected manifest digest.
An import name is only a locator.

[Validation](0024-imported-validator-catalog.md) selects suites, the input whose revision supplies tests
and any required stamp by name. The execution provider admits the toolchain in the current environment.
Validators and [planners](0032-validation-plan.md) never fetch or interpret a build Plan, read a producer
catalog snapshot or accept a caller's provenance file. Before staging or execution, refuse unsupported
formats or platforms (`engine-capability`), ambiguous selectors (`NVKR-E-AMBIGUOUS`), mismatched
subjects (`verify-failed`) and missing required provenance (`provenance-missing`) under ADR-03.

### 4. Preserve saved records

Local Run records v4 (plain), v5 (composite) and v6 (selective boot, plain or composite) retain the
original `nvkr.dev/test-inputs/v1` projection. Replay it with only shared facts for an index and the
historical `toolchainLocal` flag. Check any stored `test-inputs.json` against
those canonical bytes before adapting the result in memory. A difference is `pipeline-drift`. If the
legacy sibling is absent, use the same checked recomputation without backfill. Do not compare old bytes
with the new schema, infer missing child facts or treat historical admission as permission to run today.

Checked replay of a legacy record does not derive child facts on its own. The adapter serves only the
shared facts of the checked projection. A lookup that needs a fact that the projection omits for the selected
child, such as a stamp or revision that differs between children, returns `provenance-missing` before
staging. The remedy is a new v7 Run. No current consumer loses access: the catalog selector refuses an
executable index, and binds an image index's child only from the shared facts the adapter serves.

Once local consumers migrate, all three variants use `nvkr.dev/run/v7` for new local Runs (ADR-01 §5).
Preserve the composition record for composites and the pinned boot inventories for complete selective
boot Runs only. A complete v7 Run writes only `provenance.json` as its descriptive sibling before
`lifecycle.json` commits the attempt. Require the file and compare it with recomputed canonical bytes.
Reject mixed formats and never retry a failed read as legacy. Neither sibling can make an uncaptured
Run replayable or an incomplete attempt complete.

For an admitted older Release, expose only what its signed root and bound SBOMs establish under their
original rules. If a consumer needs an absent stamp, child revision or member binding, refuse that
operation and require a newly published Release. Never substitute a tag, another output or an expiring CI
handoff. Do not rewrite a Run or Release.

## Consequences

Consumers share one lookup without depending on compiler internals. The new Run record and publication
root versions change their respective identities and require readers for older versions. The description
does not change Build, Plan or release-content identity or issue a receipt. Core owns the producer
contract; the repository write team reviews the fixed consumer fixtures.

## Alternatives considered

| Alternative | Reason for rejection |
|---|---|
| Publish the test input record | It loses child-specific facts and ties Release consumers to a test interface. |
| Extend only SBOMs | Named stamps and executable membership describe build outputs. A consumer would have to reconstruct them across inventory stages. |
| Pass or publish the build Plan | Consumers would depend on compiler internals, and a Plan cannot establish which bytes the Run produced. |

## Acceptance and follow-ups

Review and ratify the producer contract, compatibility rules and publication layout before implementation.
Deliver the changes in this order:

1. Local Runs only, in two separate changes:
   - Share producer facts with the SBOM writer and add the lifecycle handle and versioned adapter.
     Test canonical fixtures, legacy replay with and without a sibling, drift, size and schema rejection.
     Replay a saved index whose children differ in stamps or revision: shared facts still resolve, and a
     child-specific lookup returns `provenance-missing`.
   - Move validation binding and image staging to the handle and remove the temporary Plan adapters.
     Exercise both `nvke/nvkectl` suites on existing and build-first Runs. Test native child selection,
     cross-output substitution, staged-byte identity, cancellation and close. Assert the stage and code of
     each refusal. A missing `versionStamp` selector fails registration loading with `usage`. At binding,
     a missing named stamp or member returns `provenance-missing`, and an ambiguous producer or member
     match returns `NVKR-E-AMBIGUOUS`. The preview carries planned producers and their stamps, so a
     build-first Run returns stamp and producer refusals before any build starts. While a Run stores the
     historical record, build-first reads lifecycle's recorded preview, which names the members the Run will
     attribute, so a member it will not attribute is also refused before the build; only the member's digest
     waits for binding. Once Runs record native provenance, member names come from observation, and member
     refusals happen after the build and before any byte is staged. Keep the
     ADR-24 `v1` cases, including the legacy alias and conflicting stamps. The `v1` and `v2` parts,
     including image staging and native child selection for an image index, are done; an executable
     index is still refused as `engine-capability`. In both, a `versionStamp` is required wherever its
     value is read, a named stamp or member the Run will not record is refused before the build, and the
     observed member's digest is still checked against the build subject at binding.
2. Implement Release publication and readers together. Test root binding, conflicting sources, missing
   or substituted members, legacy missing facts and the distinction between planning and payload checks.
   Test matching revisions with different source tags (ADR-32 §3).
   Publish two native children with different stamps and member digests and read both back unchanged.
   Swap two outputs' output-local roots or attempts, including outputs with equal payload digests, and
   require rejection. Also assemble and read back two outputs whose invocation IDs differ between outputs
   and, in at least one output, between preparation and signing: for example, output A prepared in attempt
   1 and signed in attempt 2, and output B prepared in 2 and signed in 3, assembled in attempt 3. Require
   success, with each aggregate entry keeping its own root reference, invocation IDs and local facts. A
   reader that rejects every aggregate, or that transposes the preparation and signing IDs, fails this
   case. Build the three reader rejection cases below with a test signer under a test trust root that
   skips the writer's pre-signing checks, so the root authenticates and only the named reader check can
   refuse it. Each case asserts the refusing check and the field it names, not just the code:
   - Scope: each aggregate-only field in an output-local document, an output-local document without a
     preparation ID, and an aggregate entry missing each of its three bindings in turn. The schema
     check refuses after authentication with `verify-failed`.
   - Preparation ID: an authenticated output-local root whose signed preparation invocation, and so its
     verified receipt, differs from its `provenance.json` preparation ID. The preparation-ID comparison
     refuses with `verify-failed`; the success case above is the matching control.
   - Entry facts: a Release with outputs A and B and every root reference, invocation ID and other
     binding intact, in three variants. B's local record has two named stamps. B's aggregate entry
     changes one stamp's value, omits one stamp, or adds a third. Request only output A. Release
     execution's re-check refuses with `verify-failed`, names B and the differing, omitted or added
     stamp, and stages or streams no byte of A, so a re-check of only the selected output fails this
     case. The control is the success case above run through Release execution, with B carrying the
     same two named stamps in both records. Also run the differing-stamp variant through Release
     planning for B's producer: it returns the aggregate's stamp, reading the signed aggregate and its
     bound SBOMs (§3). Run planning with a cold cache and record every registry request (manifest,
     blob or signature lookup). First assert that the planning trace contains the aggregate and bound
     SBOM reads, so the recorder is on planning's read path. Then assert that no request addresses
     A's or B's output-local root reference. The same recorder, in the Release execution variants
     above, must record a request for B's output-local root. The differing-stamp result and absence of
     output-local root requests record the current limit and change with issue 958.

   Test the writer's signing step separately, with no bypass. The signer is a recording double, and
   the publisher is a recording publisher. Prepare and pin a root in attempt 1. The fixture
   injects the `provenance.json` layer at preparation, since a normal writer would not produce a wrong
   preparation ID. The layer is part of that prepared root, with valid layer descriptors and every other
   binding intact, but carries a preparation ID that differs from the attempt-1 preparation invocation
   recorded in the root's signing metadata. One variant carries the attempt-2 signing ID instead. In
   attempt 2, start a fresh signing step of the normal output-local writer from only the bounded signing
   metadata that ADR-20 has the release owner export, the digest-pinned root reference and the controls
   that signing admits. With the invocation-binding check, that step reads the `provenance.json` layer
   from the pinned root and compares its preparation ID with the preparation invocation in the signing
   metadata, across the handoff and with no preparation-step state. Only the preparation ID differs, so
   no earlier pin or digest check can refuse first. Assert that the comparison refuses with
   `verify-failed` and names the preparation ID field, that the recording signer is never called, and
   that the recording publisher receives no signature or signed-root write. Payloads, evidence and the
   unsigned root that ADR-20 prepares before signing are outside this case. In the control, the layer
   carries the attempt-1 preparation ID. ADR-20 has output-local signing sign and attest each
   deliverable before the root. The recording signer receives one sign-and-attest call for each
   subject derived from the signing metadata, including executable-index child manifests, then
   exactly one sign-and-attest call for the root. The root call's subject is the unchanged attempt-1 root digest,
   and the publisher receives that root signature for that root digest. Other signer calls, such as
   SBOM verification, are outside these counts.

   The required preparation-ID comparison runs during signing-metadata admission, before the signing
   step constructs its signer. In the refusal cases above, the signer double is therefore never
   constructed or called. The production predicate is created by the signing step, not at preparation,
   and must match its signing invocation (ADR-16). Attempt 1 only prepares, so no earlier predicate
   exists here. Every sign-and-attest call in the control receives the same predicate. Assert that it
   names the attempt-2 signing invocation and the root's Plan digest. ADR-20's rule against rewriting
   the original predicate applies when an earlier attempt has already signed, which this case does not
   exercise.
3. Move Release planners and validator Release inputs to the shared lookup. Record external Release
   acceptance separately from contract tests. Hosted Run handoff remains deferred to ADR-24 stage 3.
