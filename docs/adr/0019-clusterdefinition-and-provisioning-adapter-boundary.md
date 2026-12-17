# ADR-19 — Artifact membership and downstream deployment ownership

- **Decision status:** Accepted (2026-11-14)
- **Scope:** The proposed GitLab same-owner runtime subsection is outside that acceptance and has no
  implementation.
- **Implementation maturity:** Implementation and test evidence do not
  constitute governance ratification.
- **Acceptance-test maturity:** Green unit tests alone do not
  establish end-to-end conformance.
- **Deciders:** njhensley
- **Index:** ADR-19 in the consolidated NVKR ADR set (artifact membership and downstream ownership).
- **Relates to:** ADR-05 (ReleaseSet / Inventory), ADR-12 (targets), ADR-16
  (release gates), ADR-14 (delivery), ADR-18 (build pipeline).

## Context

NVKR produces and verifies artifacts. The maintained NVKE Definitions require exact output membership,
pinned producers, packaging and evidence, but do not require a deployment topology. The former cluster-view
model added node roles, categories, declared Kubernetes/OS context, and generated composition records without
an implemented provisioning consumer or runtime-compatibility proof.

## Decision

### 1. Definition owns required outputs

A Definition selects named outputs, their exact producers, concrete target platforms, artifact formats and
byte-changing packaging relationships, including an explicit inventory describing named sibling outputs. There is no authored cluster view, tenant/operator type, node role,
role affinity, deployment category, cluster context, CNI declaration or cluster validation-requirement list.
Different deliverable sets can use separate Definitions. No replacement grouping object is introduced.
[ADR-26](0026-definition-composition.md) designs a composite Definition, implemented and contract-tested only,
whose Release membership is the exact union of complete member Definitions' named outputs plus explicitly
declared composite-owned outputs. Ordinary component-backed composite outputs are implemented under ADR-34;
current authoring rejects retired release-derived inventory declarations while saved records retain their original identity. Neither form overrides or
deduplicates member outputs.

Each output remains an independent required use even if another output has the same Build Digest. Preparation
freezes the exact required set; execution and hosted finalization join producer results, terminal observations,
artifacts and evidence by output name and build identity. Missing, extra, duplicated or substituted outputs fail
closed. Removing the topology model does not remove these generic completeness checks.

An aggregate image still occupies one required named output. Its exact platform set is authored and frozen;
each native child carries an independent build/result/evidence use. Run observations retain both native
manifest and scanned archive identities. Completeness cannot shrink the platform set to whatever succeeded,
and read-only descriptions return independent copies of those requirements and observations.

### 2. Release owns exact artifact membership

Named artifacts retain their observed payload digests. Canonical release content binds the complete named
artifact set. The enclosing publication root carries the exact output, component/build and evidence bindings,
including sibling repository/digest references. Its transport identity is distinct from content identity and
cannot appear as one of its own content members. Consumers authenticate and recompute the exact membership
before accepting outputs. Diagnostic output pulling separately checks the complete metadata membership and
selected payload integrity without granting signature or policy acceptance (ADR-20). Names inside publication
records cannot select arbitrary destination paths.

A release-derived inventory is a required artifact member. It embeds references and digests of explicitly
selected ordinary chart and image siblings after authenticating their packages, before publication. It never
describes itself, another derived member, the release index or the publication root. The enclosing Release
remains noncircular, and failure to derive, publish or verify the inventory fails completeness.

No cluster composition or realization is emitted or published. Definition v5, Run/Release v4 and publication
root v4 reject earlier topology-bearing fields rather than dropping them during decoding. Retired cluster
identity families remain reserved and cannot mint new identities. Historical signed bytes retain their original
meaning; current readers reject pre-v4 publication roots rather than granting a compatibility alias or authority
to a decoded legacy description.

### Internal tools are required Run artifacts

**Lane and maturity:** This contract applies to ordinary local and pipeline-attested Runs. Native runtime
production and its selected disk or Debian consumers share the same original owner. Cross-job
capability transport remains deferred. This grants
no qualified execution, reproduction or new publication capability.

A Run may require catalog-produced tools that are consumed during execution but are not delivered.
These are ordinary pinned component producers with an internal role, not named product outputs or
another public lifecycle object. The same contract covers a scanner, a released static
tool such as crane or nfpm, and a built VM runtime image. Each uses its existing producer and pin
contracts; its internal role does not excuse dependency, license, SBOM or provenance requirements.

The compiler freezes an explicit internal-tool requirement for every selected use before work. Each
requirement binds the producer, its complete selected input closure, native execution platform, result
form, consumer and purpose. All tool and consumer edges belong to the same validated acyclic Plan.
Missing, ambiguous, unused or cross-platform selections and cycles fail admission. Resolution cannot
invent an unselected producer, and a tool cannot satisfy its own construction or evidence dependency.
Bootstrap inputs remain explicit pinned dependencies; a cached path is not a bootstrap authority.
An internal tool may select a pinned SBOM scanner from its own catalog for its native execution platform;
an omitted selector inherits the Definition scanner from the Definition catalog only when its platform
matches. Conflicting pins for one scanner name fail admission. This evidence selection belongs to the
Plan and does not change the tool producer's logical Build identity.

Internal results occupy a distinct membership set from named delivery outputs. Run completeness requires
both sets: every required internal tool must finish, be observed, and have its exact evidence joined to
every selected use. A failed, canceled, absent, substituted or unverified tool fails Run completion even
when all delivery producers succeeded. Equal Build or payload digests do not satisfy a different required
use. Shared production may avoid duplicate execution only when the owner authenticates each use against
the same admitted producer result; it cannot collapse membership or evidence obligations.

Only the owning execution module may issue a tool-use receipt from authenticated producer bytes and
evidence. The opaque receipt binds the Plan, Run attempt, exact producer requirement, platform, result
digest and size or complete image closure, and consumer purpose. An exported description, path, digest,
serialized result or caller assertion cannot mint that receipt. Cross-job transport must authenticate
the original producer result and its exact bytes before issuing a local consumption capability. Mutable
names and paths cannot select execution bytes. Admission, immutable staging, pre-use verification,
cancellation and cleanup belong to the consuming owner and retain its sandbox restrictions.

Tool production has its own logical Build identity. A tool used to construct consumer bytes is an
explicit logical input of that consumer Build, including its selected producer identity and invocation
binding; PATH and Environment cannot supply that build-semantic choice. An observation-only tool follows
ADR-13 instead: its identity is bound in the Plan, Run and observation receipts without changing the
observed producer's logical Build. Both kinds retain exact observed tool bytes in Run evidence. No
execution observation retroactively rewrites a frozen logical identity.

Release and publication membership remain exactly the named delivery-output set. Internal tools must
not appear as delivered payloads, member repositories, routes or consumer-required artifacts. Their
bindings may appear as provenance inputs or Run evidence without becoming delivery members. Evidence
changes can change enclosing signed/publication identities; unchanged membership does not promise
unchanged manifest bytes. Internal artifacts cannot be promoted to delivery by an executor flag or
omitted from Run completeness because publication excludes them.

There is no separate prepare, exception, staleness or publish lifecycle for these tools. Their
production, evidence and failure are part of the ordinary Run. A future reuse capability must satisfy
the same exact requirements through its authenticated owner; this contract grants no reuse authority.

#### Proposed: GitLab same-owner runtime uses

**Lane and maturity:** Proposed for ordinary unsigned GitLab at `static-unqualified`. It is not accepted,
implemented, or externally exercised. ADR-18 §1 owns generation, complete-closure requirements, and protected disk
placement. Current OCI runtime and disk internal-tool refusals stay in force until this proposal is accepted and
that full owner is implemented and contract-tested.

A native group would keep the original internal runtime producer, its observation and SBOM evidence, and every
receipt-bearing use in one job and one process. Each named requirement, native platform, consumer, and purpose
stays independently required. A disk group owns one named disk's full material closure and selected runtimes; it
cannot borrow an ordinary group's runtime or helper. Equal Build or payload digests cannot merge independent owners
or satisfy a sibling use.

Pipeline alone issues and authenticates the original opaque runtime production capability, with distinct owners
for software runtimes and disk execution images. It binds the concrete native producer and its held bytes,
including the full manifest/config/layer closure. Factory retains that capability and authenticates the Plan,
exact named requirement, original producer result, and completed observation/SBOM evidence before authorizing each
selected use. Together these checks bind the Plan, Run invocation
and attempt, named requirement, producer Build/component/input closure, native platform, archive digest and size,
full image closure, consumer, and purpose. The GitLab adapter delegates to these owners; it cannot issue a parallel
production capability or recreate one from evidence. Pre-use checks refuse consumption if bytes, evidence, or
ownership change; cancellation revokes further uses. Runtime/daemon binding remains with pipeline; disk host
admission remains with the shared VM owner. Neither a tag nor a provider job authenticates either check.

The finalizer would consume bounded outcome and tool-use descriptions bound to original provider jobs, results, and
exact evidence subjects, never serialized receipt authority. It must require complete internal membership, every
use, and named delivery outputs. Missing or failed tools, changed attempts, substitution, or incomplete evidence
prevent success; diagnostic partial records cannot satisfy completion. Finalization never reconstructs a runtime,
and no internal tool becomes a Release payload. Cross-job and cross-Run capability transport and result reuse stay
deferred. Contract tests are required before claiming implementation; separately recorded native GitLab Runs are
required before claiming operational acceptance.

### 3. Downstream systems own deployment

NVKE or another downstream owner decides topology, node placement, deployment timing, installation, Helm
application and reconciliation using accepted artifact references. NVKR has no provisioning-adapter interface or
cluster qualification result. Its `nvkr.dev/release-description/v1` export describes the complete immutable
publication using the same versioned JSON contract as release browsing. Exact output names and membership,
artifact kinds, platform declarations, aggregate children, chart versions and output-bound source/evidence
records are retained without translating component names into deployment roles or selecting one platform.
Multiple repositories and revisions remain distinct facts; a consumer decides which combination it accepts.
No Plan, mapping file or producer workspace is required alongside the pinned publication reference.

Consumers own deployment-role mapping, installer formats, source compatibility and offline dependency
completeness. NVKR admits an explicit named-output selection and the versioned AICR inventory encoding as
a byte-changing packaging relationship. This inventory contains artifact facts, not topology, values or
installation order. Management seed/site bundles are designed under
[ADR-34](0034-management-cluster-bundle-inputs.md), not implemented. Product-owned deployment content lives
as AICR recipes and configs beside its NVKR producer catalog and is captured by content. AICR owns the schema,
selection, binding composition, rendering and layout. NVKR's plan-time reader checks binding names and kinds
only; selected-component coverage remains AICR's responsibility. These concerns do not become an NVKR-owned
installation schema. Secret references may appear in values, but secret values never enter the bundle.
Install-time overrides, credentials, chart archive verification and installation acceptance remain downstream.
Seed PostgreSQL awaits NVKE's chart choice, including whether seed and site need different components.
Other inventory schemas, fully rendered catalog and installer derivations remain unadmitted and fail closed.

The description reports metadata inspection separately from the publisher's declared
qualification and establishes no payload, signature, installation or release-policy acceptance. It owns no
new build or release identity. See [release navigation](../release-navigation.md) for the data contract and
the [NVKE handoff reference](../nvkr-to-nvke-demo.md) for that consumer's separate deployment boundary.
This decision reserves no unused runtime interface or qualification record.

Signer and authenticated-receipt roles remain mandatory security controls. Existing qualified release-policy
compatibility and conformance receipts retain their exact subject, signer, policy and expiry checks. They do
not gain deployment or runtime claims from removing cluster descriptions.

## Consequences

Authors describe the artifacts they need once. The compiler and consumer maintain exact release membership
without a parallel deployment taxonomy. NVKR no longer authenticates a tenant/operator grouping or asserts node
placement intent; downstream consumers that need such descriptions own them explicitly.

## Acceptance evidence

Contract checks must reject removed topology fields before output or subprocess work and preserve required-output
and consumer-substitution negatives. Earlier cluster fixture tests are
not retained as an unused product interface. No external provisioning or runtime qualification is claimed.

Internal-tool acceptance must cover failed and missing producers, wrong architecture, changed helper
bytes, changed runtime images, mutable-path substitution, incorrect consumer binding, graph cycles,
and incomplete cross-job evidence. Tests must show that internal-tool failures prevent Run completion
and that successful internal tools never enlarge Release or publication membership. Runtime consumption
and package scanning must preserve the admitted sandbox, network policy, subject access, scratch bounds,
cancellation and the consuming owner's exact receipts. Native execution evidence is separate from these contract tests.
