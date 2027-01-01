# ADR-08 — Reproducibility discipline & two-machine bake-off

- **Decision status:** Accepted (2026-11-14); the revised Nix comparison in §2 and §4–§5, its validation
  spikes and the ADR-10 follow-up are proposed for maintainer review.
- **Implementation maturity:** Implementation and test evidence do not
  constitute governance ratification.
- **Acceptance-test maturity:** Green unit tests alone do not
  establish end-to-end conformance.
- **Deciders:** njhensley
- **Index:** ADR-08 in the consolidated NVKR ADR set.
- **Relates to:** ADR-07 (reproduction identity & builder profile), ADR-10 (pluggable builder types), ADR-05
  (trust objects / evidence bundle), ADR-04 (signing).

- **Scope:** This retains the deferred qualified reproduction discipline. The lane and bake-off command
  are retired. V1 production scope is explicit in §6.

## Context

Qualified reproducibility is an NVKR load-bearing claim, so it must be **demonstrated, not asserted** for each
subject that receives it. The SRD calls for a
two-environment bit-identity gate. This ADR settles *whose* gate that is and *what it proves*, defines the
protocol, specifies how empirical evidence graduates a builder-profile attribute from advisory to fail-closed
(the hook ADR-07 depends on), and confirms the discipline is builder-agnostic — it covers `nix` as well as
`oci-hermetic`.

## Decision

### 1. Role: publisher qualification, plus operator verification as the second environment

The standalone **two-machine bake-off is a publisher qualification-time gate**: before qualified expectations are published, the
publisher proves it reproduces bit-identically across two deliberately-different environments. The **operator’s
gate is a single verify** against the published expected digests, and their independent rebuild supplies the
second environment in aggregate. The “two-environment reproducibility” guarantee is therefore
**publisher-qualified plus operator-verified**, not a mandatory per-operator bake-off. This keeps operator cost
low without weakening the guarantee.

### 2. Protocol: emit / compare, isolated, deterministic

- **Emit / compare split.** For publisher qualification, each environment independently produces
  an expected-digests record. The comparison **names the first divergent component** with per-block
  and per-path granularity from the evidence bundle. The compared subject set is explicit. Reproducing a subset
  does not reproduce an aggregate or an omitted output that consumes that subset.
- **Environment isolation.** Per-build environment settings are scoped to that build. Nothing mutates the process
  environment globally during a bake-off, so parallel builds cannot interfere and the varied host facts are the
  only intended difference.
- **Deterministic.** The compare is a pure digest comparison. Identical inputs across two environments yield an
  identical result, and any difference is fatal and diagnosable.


### 3. Evidence-gated graduation of profile attributes

A **host-environment** attribute (kernel, libc, microarchitecture) graduates from *advisory* to *fail-closed*
(ADR-07 §2) only when a bake-off **demonstrates** it changes output:

- The bake-off runs across two deliberately-different environments; on divergence the divergent block or path is
  identified from the evidence bundle.
- The **coarsest controllable attribute** responsible is graduated to fail-closed, **citing the bake-off report**
  as the demonstration; a follow-up spike may narrow it to a finer attribute.
- Graduation **always requires a cited report** — never a guess. Attribution is intrinsically hard, because
  varying several host facts at once obscures which one caused a divergence; the coarse-then-narrow rule is the
  pragmatic answer.

Builder-identity attributes are *not* subject to this. They are fail-closed by definition (ADR-07 §2) and need no
demonstration.

### 4. Builder-agnostic

Publisher qualification requires an independent comparison of the full artifact for every builder class.
For Nix, each machine must independently build the selected target under the same authenticated
builder profile (ADR-07), then produce its own closure manifest and artifact bytes (ADR-10 §6).
A store miss alone is insufficient. Another job can populate the target before Nix starts the build.
If either machine reuses that result, the comparison cannot qualify the release.

The separate `--rebuild` diagnostic checks the selected outputs and cannot qualify a release.
Use the same pinned Nix version, execution mode and settings in both environments. The first builds the
target and exports its closure. The second realizes and measures its build inputs **before** importing
that closure. Otherwise the import could supply the very libraries the comparison is meant to check.
Require matching input records (§5), then use `nix build --rebuild --keep-failed` against the verified
reference (ADR-10 §9). Success establishes target byte equality for those inputs. Reading the second store
afterward measures the imported reference again.

### 5. Input-tree byte-identity and normalization discipline

Reproducibility across environments requires the *inputs* to be byte-identical, not just the sources:

- **Pre-realized inputs must be byte-stable.** Vendored dependency trees (for `oci-hermetic`) must hash
  identically across environments; for `nix`, both environments must agree on the derivation and selected outputs.
  Each realized input path must have the same NAR hash. Compare the complete input records (ADR-10 §9).
  Report any differing dependency first. Only matching inputs support attributing a difference to the
  target. Incomplete records cannot establish reproducibility.
- **Normalization inputs are pinned.** The source-date value derived from the pinned commit, locale and timezone
  normalization, and the build-flag discipline that strips non-reproducible metadata are all pinned as part of
  the build identity. They apply uniformly to every build and cannot be overridden by a catalog.
  For Nix, fix the catalog flake timestamp at evaluation (ADR-22 §9). Package recipes should omit
  wall-clock timestamps or use the pinned source date, and omit random build IDs or derive stable
  identifiers from pinned inputs. Generate instance-specific UUIDs at deployment or first use.

### 6. Pipeline-attested scope

The v1 lane makes no byte-identity claim and does not require a two-machine bake-off. In particular, wrapped
builds use the ADR-10 production contract without this emit/compare gate. The absence of a bake-off can never
be presented as a qualified result or as evidence for graduating profile attributes.

For an installer-built OS image, authenticating the same inputs and reconciling a read-only disk inspection with
those inputs is a **content-validated rebuild**. It remains pipeline-attested unless the exact qualified disk
subject defined by ADR-14 independently passes this bake-off. Content equivalence, package-set equality, SBOM
agreement, boot success, and dependency identity are not alternate reproduction verdicts.

## Consequences

**Positive**
- The reproducibility claim is empirical and diagnosable; a divergence names the first divergent component and
  narrows to a block or path.
- Operators bear a single verify, not a two-machine bake-off, and the cross-environment proof still holds.
- The gate is builder-agnostic — new builder types need no new bake-off machinery.

**Negative / costs**
- Attribution of a host-caused divergence to a specific attribute is imperfect; graduation may be coarse until a
  narrowing spike runs.
- Publisher qualification requires provisioning two deliberately-different environments.
- Byte-stable pre-realized input trees (vendored trees, Nix input closures) are fiddly and must be proven per builder.

**Neutral**
- The bake-off consumes the same expected-digests and evidence-bundle artifacts as normal verify; it adds a
  compare, not a new trust surface.

## Alternatives considered

- **Mandatory per-operator two-machine bake-off.** Rejected — expensive and redundant, since the operator’s own
  verify already supplies an independent second environment.
- **Trust a builder’s reproducibility (e.g. Nix) without a bake-off.** Rejected — the guarantee is
  verification-based; a builder raises the odds but does not remove the need to verify.
- **Graduate attributes to fail-closed by judgement.** Rejected for host-environment attributes — graduation must
  cite a demonstration to avoid over- or under-tightening the reproducible set.

## De-risking spikes

1. **Two-machine comparison.** Compare CGO artifacts across distinct environments. For Nix, exercise
   the target check in §4, including a deliberately varying output. Investigate divergence under §3.
2. **Input stability.** Compare vendored trees across environments. Exercise the Nix input comparison
   with locally built and substituted dependencies, including a differing NAR hash at the same path.

## Follow-ups

- **ADR-07:** consumes §3 to graduate host-environment profile attributes.
- **ADR-10:** spike 2 compares substituted and locally built dependencies. Spike 1 tests the target rebuild.

## Acceptance evidence

The retired comparison and profile tests are available in Git history.

Acceptance requires a recorded publisher qualification across two deliberately different machines for every
release builder class, including identical authenticated input-closure receipts and artifact bytes. Any proposed
profile-field graduation must cite that run and a controlled variation demonstrating causality.
