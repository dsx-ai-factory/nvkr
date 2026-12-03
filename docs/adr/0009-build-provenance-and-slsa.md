# ADR-09 — Build provenance & SLSA

- **Decision status:** Accepted (2026-11-14); the revised `nix` provenance text (§3 and the `nix` rules in §5)
  proposed for maintainer review.
- **Implementation maturity:** Tracked separately in `reconciliation/README.md`; implementation and test evidence do not
  constitute governance ratification.
- **Acceptance-test maturity:** Tracked separately in `reconciliation/README.md`; green unit tests alone do not
  establish end-to-end conformance.
- **Deciders:** njhensley
- **Index:** ADR-09 in the consolidated NVKR ADR set.
- **Relates to:** ADR-02 (tier boundary), ADR-05 (evidence bundle / ValidationVector), ADR-07 (observed engine
  class), ADR-13 (external evidence for prebuilt), ADR-01 (canonical codec / serialization profile).

- **Scope:** Sections 1–4 retain the deferred reproduction/acquisition evidence design; qualified report
  issuance is retired. Section 5 defines the supported production predicate.

## Context

NVKR emits machine-readable SLSA provenance per artifact, and that provenance folds into the trust/evidence model.
Determinism is in tension with it: a build attestation naturally records *when* and *where* a build ran, but a
per-build value cannot belong to the **reproducible** evidence a verifier recomputes and compares. This ADR
resolves that tension.

SLSA Provenance v1 makes `runDetails.metadata.startedOn` / `finishedOn` **optional**; the required fields are
`buildDefinition.buildType`, `buildDefinition.externalParameters`, and `runDetails.builder.id`. Omitting build
times from the deterministic provenance is therefore spec-valid.

## Decision

### 1. Deterministic SLSA provenance, per built artifact

Emit one **in-toto v1 statement** carrying an `https://slsa.dev/provenance/v1` predicate per **built** artifact:

- `subject` = the artifact digest;
- `runDetails.builder.id` = the **builder-profile identity** (`profileDigest`) — the reproducible "who built it,"
  not a host;
- `buildDefinition.buildType` = a stable NVKR build-type URI;
- `buildDefinition.resolvedDependencies` = the pinned sources + toolchains (for `nix`, see §3);
- **build-time fields omitted** for determinism.

Serialize through the canonical codec (ADR-01). The statement's digest is a **stable expected evidence digest** in
the ValidationVector (ADR-05), so verify recomputes and compares it.

The NVKR reproduction build-type URIs use `/v2` (`oci-hermetic`, `nix`, `prebuilt-acquire`) and bind
`externalParameters.buildDigest`. The surrounding standard in-toto Statement/v1 and SLSA provenance/v1 formats
remain unchanged. The owning provenance index uses `nvkr.dev/provenance-index/v2`; legacy Recipe fields and
build-type versions cannot be relabeled as this graph identity.

### 2. Reproducible provenance and deferred signed observations

"Signed" and "part of the reproducibility identity" are **independent** properties. The qualified-lane design
separates deterministic provenance from per-attempt observations:

- **Deterministic SLSA provenance** (§1) — reproducible, digest-addressed, a covered expected-evidence digest.
- **Signed build-observations attestation (deferred)** — actual build times, observed host facts, and observed
  `engineClass` (ADR-07), authenticated separately from reproducible evidence. A future publisher must bind
  those observations to the exact attempt and artifact; they cannot enter reproducible identity or expected
  evidence digests.

No supported operation produces, signs, or consumes a separate build-observations attestation today. The unused
descriptive schema is removed until such an operation exists. Current pipeline-attested production provenance
records invocation times under §5; it does not establish observed host facts or qualified execution authority.
ADR-02's T3 still permits a detached observation record to be independently signed without affecting
reproducible identity.

### 3. `nix` provenance is builder-agnostic

A `nix`-built component emits the **same** SLSA statement: `subject` = artifact digest (the closure-manifest
digest, ADR-10 §6), `builder.id` = `profileDigest`, and `externalParameters` additionally carry the attribute, system and derivation path.
`resolvedDependencies` lists the catalog flake's locked inputs (each with its NAR hash, and its
revision when the input type has one; a tarball input is locked by URL and NAR hash alone) and the
fixed-output derivations in the build closure (each source with its declared hash). These are the build's
external inputs: they decide the recipe of everything else in the closure, and the derivation path identifies
that recipe. There is no separate Nix provenance format; this is consistent with builder-agnostic verify.

The recipe does not depend on where dependencies came from; the bytes do. A substituted dependency has the
store path its recipe names and the bytes its signer published, and a target built against different
dependency bytes can differ. The substituter list and trusted keys therefore stay out of the reproducible
statement, which identifies recipes, but every Run records the **realized build-time input closure**: for each
input store path, its NAR hash, whether it was substituted, built locally or copied in as a source during
evaluation, and for a substituted path the key
that signed it, or that it is content-addressed and was verified by its hash (ADR-10 §9). Production provenance (§5) carries that record, and identical input closures yield
identical path and NAR-hash entries. The trust it rests on is visible there rather than folded into identity.

### 4. `prebuilt` provenance

A no-compile component emits **no from-source build claim**. NVKR may emit a profile-free `prebuilt-acquire/v2`
statement binding the exact acquired bytes, build, and resolved transport inputs; that statement proves
acquisition, not upstream construction. The artifact also records a **verified reference** to the upstream's
external provenance where one exists, else an explicit `evidence: none` — never silently absent. The
external-reference schema lives in ADR-13.

### 5. Production provenance for pipeline-attested artifacts

Production provenance is a separate SLSA v1 predicate. It records how one Run produced bytes; it is excluded from
reproducible identity and cannot replace §1's reproduction predicate.

| Field | Production contract |
|---|---|
| `buildType` | NVKR `/v2` URI identifying `hermetic-build`, `wrapped-build`, or `acquired`; any wrapped/network-enabled build makes the complete plan `wrapped-build`, regardless of build order |
| `builder.id` | Committed workflow path and ref; a local Run uses a distinct local builder URI |
| Invocation metadata | Exact Run identity with start and finish times |
| `externalParameters` | Exactly `definitionDigest`, `environmentDigest`, `catalogDigest`, `planDigest`, and the descriptive `runPlanReference` |
| `internalParameters` | Exactly generator version and signing mode; an authenticated helper-execution identity remains a distinct qualified-lane requirement |
| `resolvedDependencies` | Source commits/trees, toolchains, plan, and declared embedded components; for `nix`, the §3 dependencies and the realized build-time input closure (§3). Substituter URLs and keys are configuration, not consumed artifacts: `environmentDigest` binds the Environment's, and each substituted path's signer is in the input closure |

The plan-level `buildType` is deliberately the weakest applicable production lane: one wrapped producer form or
network-enabled `KindBuild` node keeps the complete plan `wrapped-build`. Network transport used only by
`KindPull` acquisition nodes is not a network-enabled build; a pull-only plan remains `acquired`. A `nix`
`KindBuild` node is the one defined exception: it stays `hermetic-build` when ADR-10 §8's admission passed,
sandbox probe included, because its network use is limited to three checked kinds — fixed-output fetches
checked against their declared hashes, flake inputs fetched during evaluation and checked against `flake.lock`'s
NAR hashes, and substitution checked by signature and recorded per path (§3). Any other network use by a `nix`
node is nonconforming. Stronger
evidence for an exact component may remain independently inspectable, but it cannot promote the aggregate
production predicate. Likewise, a list of matching resolved dependencies records what the producer consumed;
it does not assert exact-byte reproduction of the produced subject.

The Definition and Environment parameters identify the admitted authored inputs directly. Run plan v5 carries
those exact values and revalidates their identities before execution or attestation. The retired compile-spec
and execution-settings objects are not provenance dependencies. Their replacement changes the NVKR build-type
URI major; a `/v1` production predicate cannot be interpreted with `/v2` parameter meanings. Reproduction
build types retain their separate semantics and validators.

Cosign wraps the predicate in an in-toto statement whose subjects are the independently re-derived published
digests. Production start/finish timestamps use UTC with 0, 3, 6 or 9 fractional digits,
matching Cosign's protobuf JSON serialization without losing nanoseconds. This prevents the signer
from changing the saved predicate's timestamp strings; exact-predicate verification remains strict.
Local invocation identifiers retain their existing rendering. Signing mode remains inside the predicate
so dry-run evidence cannot lose its meaning when copied.
ADR-20's pipeline-attested partial-retry admission preserves each exact signed predicate and its original
attempt identity. A later attempt of the same GitHub run may consume it only after authenticating the
unchanged Plan, workflow, subject and evidence; release assembly records its own current invocation and
the source publication/preparation/signing identities separately. Attempt reuse does not permit evidence
from another run or relabel an earlier artifact as rebuilt by the current attempt.
Production and reproduction validators reject each other's shapes; coercion is forbidden. Hosted finalization
reconstructs expected production semantics from the admitted plan and checks dependencies, build metadata,
workflow identity, and exact subject rather than accepting any well-formed predicate.

Acquired provenance is NVKR's acquisition record (upstream reference, lock pin, fetch time); it makes no upstream
build or signature-verification claim. Without declared digest-pinned upstream evidence it remains
`evidence: none` under ADR-13. Live producer signing and consumer acceptance remain separate operational tests.

In the pipeline-attested lane, an acquired image with a retained parent records two dependencies:
the authored transport URI with the exact parent digest, and the normalized native digest URI with
the selected native manifest digest. A tag URI is a descriptive origin locator, not a claim that
the mutable tag was dereferenced at execution; acquisition consumes the immutable repository/parent
reference authenticated under ADR-22. The pair records the parent selection constraint separately
from the native artifact subject. The deferred qualified-lane contract binds only the native prebuilt
dependency; its emitter is retired, and parent-bound qualified acquisition provenance is unsupported.

In the pipeline-attested lane, for a selected release executable the transport URL dependency binds the archive's exact digest, never
the extracted executable digest. A separate `nvkr:prebuilt/<component>` URI with `archive` and `member` query
parameters records the selected member's exact executable digest. This logical dependency distinguishes
members and architecture-specific archive URLs without claiming that fetching the archive URL returns the
selected member bytes. Raw executable assets retain the ordinary URL/executable digest pair.
The deferred qualified-lane contract uses a bare prebuilt URI; its emitter is retired. Release archive/member
binding in that lane remains unsupported and must not be inferred from the pipeline-attested acquisition contract.

## Consequences

**Positive**
- Provenance stays reproducible and verifiable with times omitted. Production provenance records invocation
  times; independently authenticated host observations remain a future capability.
- One provenance format across builder types.
- Prebuilt components are honestly marked: a verified reference or `evidence: none`.

**Negative / costs**
- A future qualified observations publisher would produce and store a separate attestation.
- The build-type URI and the omit-times profile must be documented as part of the serialization profile (ADR-01).

**Neutral**
- Reuses the canonical codec, the signing seam, and the evidence bundle.

## Alternatives considered

- **Include build times in the SLSA statement.** Rejected for the *reproducible* provenance — it makes the
  statement non-reproducible. Production provenance keeps invocation times separately; qualified observations
  remain deferred.
- **Drop build times entirely.** Rejected — production provenance preserves their audit value without adding
  them to reproducible evidence.
- **A bespoke, non-SLSA provenance format.** Rejected — downstream tooling expects SLSA/in-toto.

## Follow-ups

- **ADR-02:** T3 wording updated to "not part of the identity, may be independently signed."
- **ADR-05:** the deterministic provenance digest is an expected evidence digest in the ValidationVector; a
  future signed observations attestation must be attached per build, not included as a covered digest.
- **ADR-13:** external-provenance references for prebuilt artifacts.

## Acceptance evidence

Current contract evidence in `pkg/nvkr/provenance/provenance_test.go` covers the supported in-toto Statement/v1 +
SLSA provenance/v1 profile, exact single-artifact subjects, build/input/builder binding, pinned dependencies,
stable ordering, and rejection of mutable or type-confused inputs. It does not prove producer signing or
cross-process observation provenance.

`pkg/nvkr/provenance/production_test.go` pins exact `/v2` production predicate bytes, verifies the original
Definition/Environment parameter set, and rejects retired build types and compiler-handoff parameters. The
compiler/signing tests bind the same exact values from a completed Plan. These tests do not establish a new
hosted signing or independent-consumer result.

End-to-end acceptance requires a qualified producer to sign and publish deterministic provenance plus the
separate non-identity observation, then an independent verifier to rehash the artifact and reject subject,
builder, dependency, policy, or signer substitution.
