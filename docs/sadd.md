# NVKR (NVIDIA Kubernetes Recipes) — Software Architecture & Design Document

- **Revision:** 2026-10-07 — current lifecycle, native disk route and evidence boundaries
- **Status:** Draft; ADR-01 through ADR-31 accepted by njhensley on 2026-11-14
- **Review scope:** shared definition architecture, v1 artifact delivery, and the separate qualified release contract

> [!NOTE]
> This document explains the system and the reasons for its boundaries. The [ADRs](adr/) govern design. The accepted ADRs are the engineering
> baseline; this is one maintainer's acceptance, not organizational approval.
> Public lifecycle ownership is defined in [ADR-17](adr/0017-cli-sdk-foundation-and-package-topology.md).
> The current ADRs state the qualified and pipeline-attested contracts directly; [milestones](milestones.md)
> define v1 acceptance. Registration and full v1 release automation remain deferred; deployment topology and cluster qualification are outside NVKR.
> **[INPUT NEEDED]** identifies an unresolved decision or an owner-supplied deployment parameter.

# Introduction {#introduction}

## Purpose and Scope {#purpose-and-scope}

NVKR turns a product Definition into a Run and a Release of immutable artifacts and evidence. Its Go CLI,
`nvkr`, resolves pinned inputs, generates the pipelines that produce artifacts, and connects their bytes to
verifiable evidence. NVKE is the v1 customer: NVIDIA runs the generated pipeline and delivers signed OCI artifacts
that a consumer can verify independently.

This SADD is for implementers, release engineers, and architecture/security reviewers. It explains which parts
of NVKR run where, the objects they exchange, the trust boundaries they enforce, and the behavior required when
work fails. Shared structure comes first; the v1 and qualified contracts are then described separately.
Implementation status is summarized once under Current support boundary.

NVKR defines two evidence contracts. The maintained lifecycle uses `pipeline-attested`; the `qualified`
column records deferred design. They share resolution and identity primitives but require separate acceptance decisions:

| Concern | v1 delivery — `pipeline-attested` | Qualified release — `qualified` |
|---|---|---|
| Producer and consumer | NVIDIA's hosted workflow produces artifacts; consumers verify the published digest | Publisher provides signed expected identities; an operator reproduces and verifies in its own environment |
| Claim | Production by a named workflow with signed SLSA v1 production provenance; ADR-16 §5 targets SLSA Build L2 | Exact-byte reproduction of each named claim subject within a signed builder profile, supported by authenticated execution observations |
| Execution | Generic GitHub-hosted native AMD64/ARM64 producer execution plus ADR-18's explicit native KVM ARC disk route; declared hermetic, wrapped, or acquired source lane | Profile-bounded execution with authenticated runtime and terminal receipts; unsupported providers fail closed |
| Publication | Signed artifact bytes in OCI; planned build/evidence qualification and release manifest | Operator-owned publication of a complete cleared release through the Publication Root protocol |
| Consumer policy | Keyless build identity and issuer; separate qualification identity for the planned M3 gate | Trusted roles, reproduction, compatibility, conformance, evidence, policy, and fresh status |
| Outside the lane | Reproduction, clearance, air gap, cluster-scoped qualification, registration | No relaxation from a v1 signature or a v1 qualification verdict |

A third tier, `static-unqualified`, describes plans and development runs without authenticated producer evidence.
Dry-run signing stays in that tier. Selecting a signing mode or rendering a workflow does not itself prove that
an artifact was signed. `pipeline-attested` never satisfies a gate requiring `qualified` evidence (ADR-16 §5).

ADR-18 also defines the Tekton implementation contract: exact cluster-authenticated execution, isolated
signer roles, digest-bound transport and publication, and independent artifact qualification. It uses
the shared Plan, runner and lifecycle gates with explicit cluster public keys and native per-task runtimes.

ADR-18's ordinary GitLab execution extension projects the same complete Plan onto explicit native Linux runner
routes; ADR-20's optional GitLab publication extension remains proposed.
The root may retain its single include or keep repository jobs outside an exactly enumerated generated child.
The provider API authenticates current jobs and original artifact carriers; shared owners retain producer
execution, exact named-output membership and Run finalization. Optional bounded HTTPS publication checks the
complete returned byte closure under ADR-20. This route stays unsigned and `static-unqualified`, including
after publication; neither provider authentication nor byte integrity supplies signing or qualification authority.
ADR-21 separates the fixed generated include namespace from the operator-owned root pipeline.

The implemented, contract-tested GitLab source sharing selects a deterministic network-fetch owner for each exact repository URL,
commit and tree, and a prepared-closure owner for each additional vendor specification and native platform.
Consumers verify the owners' bounded same-Run artifacts against the Plan and fail closed if they
are unavailable or invalid, while producer identities and Build Digests stay unchanged. Owner needs edges
schedule with `artifacts: false`; NVKR downloads the outcome and carriers through the job-artifacts API.
Missing or mismatched owner artifacts and outcomes fail with `verify-failed` for seed consumers, while transport
timeouts retain `timeout`, without a network-fetch fallback. Ordinary consumers receive metadata-free closures.
Tests use synthetic providers and local Git repositories, not a real GitLab server or Runner.

The GitLab disk route admits native QCOW2 build and observation on protected runners for protected refs.
Route-level KVM checks apply only to required-KVM builds; local VM admission enforces the resolved execution
binding, including KVM enabled by a preferred build's selected class.

ADR-18 §1's **Proposed** completed named-disk consumption contract would add a provider-authenticated read for an
operator-owned job in a generated child's immediate parent, after child finalization succeeds. Lifecycle would join
complete Run membership with factory's exact output and producer checks and the provider's original jobs and bridge
link, then use ADR-36's Run handle to stage and rehash only the selected QCOW2 before atomic no-replace delivery.
The versioned Run record would add original job and carrier facts; today's descriptions do not provide this authority. Failed or
partial Runs, changed attempts, missing or expired artifacts, and sibling substitution must fail closed. This
unsigned `static-unqualified` proposal is unimplemented, separate from PR #960's proposed live runtime owner, and
admits no publication or serialized runtime capability. ADR-18 §1 refuses GitLab disk publication, ADR-20 §2 defers OCI disk publication, and ADR-21
defines the proposed parent seam without changing generated child needs. ADR-19 leaves installer content,
credentials, and downstream acceptance with the media owner. Provider and runner trust and artifact retention
limits remain explicit; a successful read would prove named byte integrity at read time, with no boot or signer
acceptance.

The tool and its catalogs are separate products: the tool owns resolution and verification rules; catalogs
provide reusable component producers and pins, including tool releases and GitHub actions.
Explicit digest-pinned fragments share authored declarations before resolution; each catalog retains its own
complete lock. Snapshot capture includes those fragment bytes and replay remains confined to captured inputs.
File-backed build/vendor argv operands expand to exact bytes during catalog loading and join that captured
closure; their paths do not enter resolved command identities (ADR-22).
Opt-in source-derived argv/path bindings and complete source-bound producer copies retain explicit producer
contracts. Catalog-family maintenance prepares selected pins, overlay predecessors and consumer bundles
before guarded commitment, preserving independently selected cohorts (ADR-21/22). It generates static
authored bundles; runtime source freezing and release authorization remain separate owners.
[ADR-22](adr/0022-catalog-pinning-and-the-lock-contract.md#github-action-dependencies) owns how generated
Runs bind action commits from the catalog lock. Definitions declare named deliverable outputs once.
An optional ordered catalog list supplies complete producer selections for outputs without an override;
missing or multiple matches fail, and order grants no precedence. The singular catalog still owns shared
utility/action pins. Plans bind every candidate snapshot and recheck each output's chosen stack (ADR-11).
NVKR does not operate a registry, provision clusters, or manage fleet lifecycle. External owners provide source
access, registry retention, runtime acceptance and deployment policy. NVKR offers explicit descriptive local
diagnostics under ADR-16 §6; these do not qualify a cluster. Downstream systems consume accepted artifact
references and own deployment descriptions and acceptance decisions (ADR-19/20).
A separately authored nightly CI workflow freezes one NVKE main commit, builds
fresh local products on a disposable GitHub-hosted AMD64 runner and invokes the
existing native Go site/tenant workload and DNS tests. Natural tenant deletion and
VM/backend/network cleanup must join before success. Product bytes and raw
deployment captures stay private on that runner; no products are published or
uploaded. The ARM64 dispatch-and-consume nightly is retired. A second,
dispatch-only workflow, the NVKE hardware E2E, runs NVKE's hardware site-controller suite on real
hardware, for a dispatched NVKE commit and version, against a committed NVKR validation plan that names a Release and
one target for each leg (refused when a release component names another version, or when its tests come from another commit), with the Release's
NVKR-built outputs pulled by digest; its credentials live in a protected
environment and its run summary asserts `qualificationAuthority: "none"`. These
trusted-code integration results remain outside product lifecycle and v1
qualification acceptance (ADR-16/18).

[ADR-24](adr/0024-imported-validator-catalog.md) separates imported-validator discovery from upstream
test ownership: registered container commands select named outputs of a completed Run and execute in one
admitted TestEnvironment through a single executor with fixed isolation.
Existing CLI and legacy validation diagnostics retain their separate admission and result contracts;
catalog registration grants no qualification authority.

[ADR-26](adr/0026-definition-composition.md) designs composite Definitions, which release the outputs of
several digest-pinned member Definitions through one Plan, Run and Release. Its
[merge rules](adr/0026-definition-composition.md#3-merge-rules-exact-union-never-precedence) own membership,
and [member Release reuse](adr/0026-definition-composition.md#6-reusing-already-published-member-releases-only-through-authenticated-acceptance-a-planned-follow-up)
and [evidence lanes](adr/0026-definition-composition.md#7-evidence-lanes-no-stronger-than-the-weakest-contribution)
own what a composite inherits. Admission, merge, composite Plans, generation including named development
bundles, Run and publication records, consumer expectations and hosted complete-composite qualification
are implemented with contract tests. Qualification binds the full composition through artifact checks, smoke
evidence and the production manifest; explicit policies select production/development pairs and bundle-archive
applicability without deployment claims. Member Release reuse and local composite qualification rehearsal remain
deferred and refused.
Production and floating-source nightly use a 76-output release composite that adds publication-bound
inventories, management NKTP, seed PostgreSQL and the architecture-neutral `seed-provisioned` and
`site-capnico` bundles to the 62 existing member payloads. The management member supplies the native
in-Run AICR runtime. Development retains the 62-output composite;
ADR-26 records this explicit exception to the shared-composite rule. Ordinary composite-owned outputs select a catalog
inventory component without member attribution. Its materials bind exact named chart/image packages;
the graph orders authenticated sibling packaging before inventory production and consuming builds.
[ADR-34](adr/0034-management-cluster-bundle-inputs.md) owns this producer contract. Current authoring
rejects the former derived syntax; historical records retain their original interpretation.
The explicit ADR-26 U10 maintainer cutover supersedes the former retirement prerequisites; it does not
establish independent consumer acceptance or change member Build identities.

[ADR-27](adr/0027-pinned-tool-producers.md) designs pinned-tool producers: catalog components that run
one released, digest-pinned executable in the `wrapped-build` lane. AICR bundles are the first use. ADR-27 owns
their [logical identity](adr/0027-pinned-tool-producers.md#2-logical-identity-covers-the-tool-its-arguments-and-its-inputs),
[execution](adr/0027-pinned-tool-producers.md#3-execution-offline-isolated-fixed),
[inputs](adr/0027-pinned-tool-producers.md#4-declared-inputs-are-captured-files-and-typed-material-bindings) and
[outputs](adr/0027-pinned-tool-producers.md#5-outputs-one-file-or-a-producer-written-oci-layout).
The file form and one layout root with an explicit regular-file material closure are implemented. The AICR
path uses a fixed post-render integrity gate before packaging.

[ADR-28](adr/0028-multi-platform-executable-indexes.md) designs multi-platform executables. ADR-28 owns
when [one tool source covers several platforms](adr/0028-multi-platform-executable-indexes.md#1-one-tool-source-declares-every-platform),
how an [executable output declares a platform set](adr/0028-multi-platform-executable-indexes.md#4-an-executable-output-may-declare-a-platform-set),
its [aggregate identity](adr/0028-multi-platform-executable-indexes.md#5-aggregate-identity) and its
[image-index publication](adr/0028-multi-platform-executable-indexes.md#6-publication-a-standard-image-index-over-minimal-per-platform-images).
Native tool selection, executable platform-set admission, compilation, publication, consumption and hosted
qualification are implemented. Local diagnostic and validation consumers that select a native executable
remain deferred. Maintained NVKE CLI and operator-tool outputs use indexes; other migrations,
local qualification rehearsal and Tekton index execution remain deferred. Hosted acceptance is unexercised.

[ADR-29](adr/0029-cluster-observation-and-artifact-attribution.md) separates collected cluster
facts from their optional comparison with selected artifacts. Its [design](cluster-observation-and-artifact-attribution.md)
defines the `observation` owner and shared NVKR OCI identity rules; further AICR Go API integration remains
proposed. Snapshot import and bounded live reads are implemented as unsigned descriptive diagnostics with
explicit access and coverage limits. The `nvkr observe` operator command is implemented and contract-tested;
the comparison and command extension was accepted by njhensley (2026-12-09), and no real-cluster
acceptance is recorded. It adds no test execution, signed runtime report or qualification capability.
The command admits local inputs and the destination before Release authentication and retains the live
target through collection. The release CLI may link client-go `rest`, with oauth2 only through client-go;
the cloud SDK remains outside it. The final stdout write is synchronous and cannot be interrupted by
the timeout if the reader stops reading.
The implemented comparison library consumes a lifecycle-authenticated Release baseline and freezes
requirements before collection. It evaluates coverage per requirement and distinguishes artifact identity,
installation attribution and runtime measurement. The implemented `nvkr observe` operator command produces
private descriptive text or JSON; neither it nor the comparison is a release gate.
Imported snapshots without recorded capture scope retain unknown required coverage and cannot establish
absence. All imports remain unverified for target identity and cannot establish an overall match, even
with caller-supplied scope, UID or live metadata. Only the live collector issues in-process provenance;
serialization does not preserve it. Confirmed artifact mismatches remain visible. Placement counts use
distinct Pod UIDs rather than container rows. A complete live capture with only non-applicable outputs
and no expected UID reports explicitly non-applicable overall.
An import scope input remains a proposed ADR-29 follow-up.

## Assumptions {#assumptions}

These assumptions are subject to the current ADRs and milestone acceptance criteria.

- Source owners provide retrievable pinned commits, trees, toolchains, and acquired artifact digests. A pin
  establishes an expected identity; the fetch boundary must still check the bytes (ADR-22).
- v1 has a networked hosted runner, reachable OCI registry, source mirror, and identity/transparency services.
  Public NVKE inputs are fetched anonymously with vendored dependencies (ADR-18 §8).
- Workflow ownership, branch protection, and protected publication environments are security controls in v1.
  The consumer trusts the named producer and qualification identities under an explicit issuer policy.
  ADR-20 proposes that GitHub platform-token publication accept inherited access and package-admin workflow authority for
  private/internal publishing repositories, including deletion/restoration risk. NVKR authenticates package
  identity and visibility: for `private` packages, a successful job-token read is treated as grant evidence
  under the assumed `GITHUB_TOKEN` grant isolation (proving "granted to this repository", not "owned by it"),
  while `internal` packages remain admitted on the
  enterprise-wide-read basis with no grant claim, absent or `null` links stay admitted across seeding and later
  runs, and present non-private links are refused on private/internal publishing repositories. Public-visibility
  destinations and public publishing repositories still verify exact
  repository linkage. Seeding retains the publishing repository's initial ID through confirmation and final
  admission. Only existing destinations can use the explicit public opt-in;
  new seeds require private/internal visibility. Public repositories retain operator-managed package setup.
- Qualified reproduction assumes inputs can be normalized and the execution environment admitted against a
  signed profile. Operators provide the independent conformance evidence and trust policy (ADR-07/08/16).
- Qualified offline operation requires the retained input/evidence closure and pinned trust material; it is a
  separate deployment contract, not a property inherited by the networked v1 workflow (ADR-15).

## Constraints {#constraints}

The following invariants apply across the architecture unless the lane comparison explicitly narrows them.
Detailed receipt protocols and schemas remain in their owning ADRs.

| Invariant | Architectural consequence | Authority |
|---|---|---|
| Structured identity is canonical and typed | Use the canonical codec and frozen digest families. Build identity excludes transport, observation times, and host-specific values | ADR-01/02 |
| Inputs and generated execution are immutable | Pin source and tool bytes; regenerate workflows from the same inputs and reject drift before execution | ADR-21/22 |
| Descriptions are not authority | A parsed document, path, digest string, or boolean must be authenticated by the owning module before it can authorize work | ADR-05/16/17 |
| Capabilities precede work | Unsupported platforms, engines, tools, and lanes return coded errors before the affected input/output work | ADR-03/17/18 |
| Artifact graphs are closed | Every executable boundary validates declared inputs, outputs, and dependencies; downstream nodes consume the intended producer results | ADR-18/21 |
| Observation and verification have distinct purposes | A run record describes produced bytes; verification authenticates the relevant subject and policy independently | ADR-04/07/09 |
| Credentials are transport configuration | Secrets are referenced, never embedded in definitions or artifacts; build phases cannot inherit publication credentials | ADR-20/18 |
| Evidence cannot be strengthened by relabeling | Source lane, evidence tier, and signer role retain their meanings at every consumer boundary | ADR-09/16 |
| Blocking work has an owner | Context, bounded I/O, cancellation, and child-process stop/join belong to the invoking module | ADR-17 |

Qualified-only constraints include signed builder-profile admission, exact-byte reproduction, independent release
gates, authenticated status freshness, and durable authority commits. The qualified flow below describes where
those obligations enter; a v1 run cannot satisfy them by sharing the same package implementation.

## Dependencies {#dependencies}

| Owner | Dependency supplied | Impact if absent |
|---|---|---|
| Source/build owner | Pinned buildable source, vendored inputs where required, toolchain and build entrypoint | The affected component cannot be produced |
| CI/release engineering | Hosted runner configuration, workflow ownership, fetch access, protected environment | The intended production workflow cannot be admitted or accepted |
| Registry owner | OCI storage, access policy, retention, immutable-tag enforcement for planned releases | Publication or subsequent verification cannot complete |
| Identity services and product security | Keyless identity issuance, transparency service, disclosure approval | No live keyless acceptance; approval precedes the first signed run containing NVKE bytes |
| Consumer/operator | Trusted identities, issuer policy, retained references; qualified-lane policies and conformance | Evidence cannot be interpreted as authorization |
| Downstream teams | Provisioning projection and proposed qualification/registration handoffs | Those integrations remain capability-gated |

Service owners and concrete limits are **[INPUT NEEDED]** where listed under Future Work. NVKR consumes these
services; their availability is not supplied by the CLI.

## Definitions, Acronyms, Abbreviations {#definitions}

The [domain vocabulary](../CONTEXT.md) defines six high-level public objects:

| Object | Meaning |
|---|---|
| Definition | Authored product intent: named outputs, direct producer selections and target platforms and packaging |
| Environment | Separately selected runner routes and execution classes, destinations, credential references, and signing settings |
| Run | One attempt against frozen requirements, with progress, observed artifacts, evidence, and failures |
| Artifact | Immutable executable, image, chart, or packaged bytes |
| Release | Immutable selected artifacts and evidence accessible through one pinned reference |
| Verification Policy | Consumer requirements for acceptable identities, evidence, and lifecycle state |

A binary bundle or generic OCI bundle is an Artifact format. Generic bundles either wrap one pinned
producer's gzip tar archive or import one admitted producer layout while preserving its manifest, config
and layer. Layout import separately binds the original index and explicit regular-file material subjects;
both paths receive bounded delivered-file inventories. AICR renderers use these paths without new
profile or lifecycle objects; native Helm charts retain their own media contract. See
[ADR-25](adr/0025-generic-oci-bundles-and-aicr-producers.md) for integrity and evidence boundaries.
Deployment topology and node placement are downstream concerns,
without another NVKR authored object or generated realization.

The implemented internal records explain the supported workflow: plans describe admitted execution and
publication roots carry the transport closure. These remain typed and inspectable. Normal callers do not
construct and connect them manually. Qualified Inventory, ReleaseSet, ValidationVector and clearance records
remain deferred design; their implementations and command routes are retired.

Source lane describes how bytes were obtained: `hermetic-build`, `wrapped-build`, or `acquired`. Evidence tier
describes the claim attached to those bytes. Neither is a synonym for artifact format or release status.
Evidence is subject-scoped: an independently reproduced component, an exact digest-verified acquisition, and a
content-validated aggregate may coexist in one build graph without collapsing into one verdict. Stronger input
evidence remains visible but never upgrades the aggregate that consumed it.

## References {#references}

| Reference | Use |
|---|---|
| [ADR set](adr/) | Design decisions |
| [v1 milestones](milestones.md) and [epic specification](epics-v1-spec.md) | M1–M4 product acceptance |
| [Domain vocabulary](../CONTEXT.md) and [ADR-17](adr/0017-cli-sdk-foundation-and-package-topology.md) | Public object meanings and lifecycle contracts |
| [Contribution guide](../CONTRIBUTING.md) and [development guide](../DEVELOPMENT.md) | Repository verification and engineering workflow |

# Architectural Details {#architectural-details}

## High-level architecture

NVKR has a compilation phase and an execution phase. Compilation closes a product definition over exact build
and tool inputs, constructs an artifact dependency graph, and renders it for an admitted execution environment.
Execution materializes those inputs, produces packages and evidence, and publishes according to the selected
lane. Verification connects an observed or retrieved subject to its expected identity and trust policy.

### System context

```mermaid
flowchart LR
  Author["Catalog and definition author"] -->|"reviewed definitions and pins"| NVKR["NVKR compiler and execution modules"]
  Sources["Source and tool owners"] -->|"pinned inputs"| NVKR
  CI["Hosted CI platform"] -->|"job execution and workflow identity"| NVKR
  NVKR -->|"artifacts and evidence"| Registry["Operator-owned OCI registry"]
  Trust["Identity and transparency services"] -->|"keyless signing services"| NVKR
  Registry -->|"digest-addressed bytes and evidence"| Consumer["Independent consumer verifier"]
  Policy["Consumer trust policy"] --> Consumer
  Consumer -->|"accepted inputs"| Downstream["Downstream deployment system"]
```

This view shows v1 delivery. In the qualified lane, the publisher supplies signed expected identities and the
operator independently reproduces before release authorization. In both cases the downstream deployment system
owns provisioning and fleet behavior.

### Execution and deployment

```mermaid
flowchart TB
  subgraph Generation["Generation: developer workspace or regeneration job"]
    Inputs["Definition, catalog pins, Environment"] --> Compiler["NVKR compiler"]
    Compiler --> Bundle["Plan, graph, generated workflow, manifest"]
  end
  Bundle --> Repository["Reviewed repository revision"]
  Repository --> Gate["Regeneration and admission checks"]
  subgraph Execution["Execution: hosted CI jobs"]
    Gate --> Helper["Pinned helper in runner environment"]
    Helper --> Runtime["Container runtime"]
    Runtime --> Build["Pinned build container"]
    Build --> Workspace["Produced bytes and run records"]
    Workspace --> Transport["Declared inter-job artifact transport"]
    Transport --> Package["Package and evidence jobs"]
    Package --> Publish["Publication and signing steps"]
    PullBack["Pull-back verification step"]
  end
  Publish --> OCI["Persistent OCI registry"]
  Identity["CI identity / Fulcio / Rekor"] --> Publish
  OCI --> PullBack
  OCI --> Consumer["Independent consumer verifier"]
```

The graph describes logical dependencies; it does not require one job per logical node in every lane. Ordinary
factory nodes exchange declared artifacts through provider transport. The native ARC disk group keeps the
original producer and held disk open through disk-evidence packaging. Declared carriers then transport the
package and evidence to one generic hosted release job per output, where attestation, publication, signing
and verification run as steps, each with its own step-scoped credential (ADR-18/20). On GitHub a job is one
authority class on one runner: producer operations never share a job with release authority.
An explicit per-platform utility-container map keeps output observation, SBOM generation and packaging
on the native producer platform. Catalog tools can pin both architectures under one name; the compiler
selects and authenticates the matching scanner acquisition. Release operations retain the default
utility platform. This changes Environment/catalog/Plan identity and the scanner digest in ARM64 SBOMs,
without changing logical producer Build identity.
Fused large-output wrapped publication and verification remain deferred (ADR-10).

| Boundary | Data and responsibility | Trust or persistence rule |
|---|---|---|
| Repository → compiler | Definition, catalog selection, pins, Environment | Validate the complete input model; secrets remain references |
| Compiler → committed bundle | Canonical plan, graph, provider files and manifest | Same inputs regenerate the owned files exactly; an editable workflow is not the source of truth |
| Runner helper → build container | Declared sources, pinned toolchain and allowed environment | Runtime performs isolation; build code receives only the capabilities permitted by its source lane |
| Job → next job | Exact declared artifact edges and run records | Provider storage transports bytes; presence in storage is not verification |
| Publisher → registry | OCI content followed by signatures and attestations | Remote writes can be visible before the whole run succeeds |
| Registry → verifier | Digest-selected manifest and associated evidence | Recompute identity and enforce signer/issuer policy |

Runner workspaces and provider job artifacts are execution storage, not the release authority. Retention of
published bytes and evidence belongs to the registry owner. The local factory runner executes the same logical
graph for development, with local workspaces and optional publication; it cannot establish hosted-workflow identity.

### Object relationships and identity

```mermaid
flowchart TB
  Catalog["Catalog components: pinned producer instructions"] --> Definition["Definition: named outputs and producer inputs"]
  Definition --> Prepare["Resolve and freeze required outputs"]
  Environment["Environment: execution and publication settings"] --> Prepare
  Prepare --> Run["Run: one attempt, observations and evidence"]
  Run --> Complete["Authenticate observations and check completeness"]
  Complete --> Release["Release: immutable artifacts and evidence"]
  Release --> Verify["Authenticate selected closure"]
  Policy["Verification Policy"] --> Verify
  Verify --> Consumer["Accepted artifacts and evidence"]
```

The arrows are admission and verification boundaries. A failed or incomplete Run cannot create a usable Release.
A signing dry-run creates no authenticated production claim. Release consumption requires an explicit policy;
its pinned reference locates bytes and grants no authority by itself.

Verification Policy also states the acceptance scope. Authenticity verifies signed release membership,
root/output signatures and production provenance, and required SBOM bundles without retrieving artifact
payload layers. Artifact-publication verification additionally checks the selected payload bytes. Full v1 release acceptance adds the
separate qualification verdicts, identity, membership, and revocation requirements. Qualified acceptance retains
its own authorization and lifecycle checks. An unavailable scope fails explicitly; it never falls back to
weaker verification. The returned capability applies only to its exact reference and policy. Authenticity
returns a distinct capability that records unchecked payload integrity and cannot authorize payload export
or exact-input receipts.

Each named output supplies its selection and format once. One compiler accepts admitted Definition and
Environment values and returns a complete Plan, including the original input identities. It derives standard package envelopes,
publication routes, and required output slots, then joins independently observed bytes into those slots.
Required membership exists before execution, so omitting a failed output cannot make a partial run complete.
Specialized byte-changing transformations remain explicit product intent.

ADR-19 additionally defines internal tool artifacts: ordinary pinned catalog results required for a
Run's execution and evidence, excluded from the named delivery-output set. Their full dependency graph
and consumer uses must be frozen in the Plan, with authenticated producer bytes and exact Run receipts.
Failure of a required internal tool prevents Run completion; success cannot add a Release member.
Build-time tools bind logical consumer Build identity, while observation-only helpers retain ADR-13's
separate observation identity. Each native disk job builds its Packer runtime through rootless BuildKit,
loads the computed image into the job daemon and retains the original image owner through all consumers.
Standalone Debian scanning may use an in-Run runtime through its bounded package profile.
Cross-job restoration of live tool capabilities remains unavailable.

A proposed composite Definition (ADR-26) would enter this flow before the compiler: admission loads each
digest-pinned member, rejects drift and structural conflicts, and derives one effective Definition that the same
compiler consumes; once catalogs are resolved, the compiler rejects any cross-member producer divergence that the
composite does not declare as a variant. Composition changes Definition, Plan, Run and Release identities and
records every member digest, declared variant and output attribution; it never changes an output's Build Digest.

A proposed pinned-tool producer (ADR-27) is an ordinary selected component inside this flow. ADR-27 owns its
[execution](adr/0027-pinned-tool-producers.md#3-execution-offline-isolated-fixed), its
[admitted output forms](adr/0027-pinned-tool-producers.md#5-outputs-one-file-or-a-producer-written-oci-layout)
and the [authority of tool-side signing](adr/0027-pinned-tool-producers.md#6-tool-evidence-companions-and-tool-side-signing).
Single files feed declared materials; OCI layout handoff preserves the producer manifest and separately binds
the observed index, material subjects and packaged layer. AICR post-render verification is a fixed validation
boundary, not an authored producer step or a generic directory-input capability.

A multi-platform executable output (ADR-28) compiles like an OCI aggregate. ADR-28 owns its
[native per-platform identity](adr/0028-multi-platform-executable-indexes.md#3-native-producer-identity-is-unchanged),
[aggregate identity](adr/0028-multi-platform-executable-indexes.md#5-aggregate-identity) and
[index publication](adr/0028-multi-platform-executable-indexes.md#6-publication-a-standard-image-index-over-minimal-per-platform-images).
The compiler freezes each native closure and joins its results and evidence in one index package operation.

The compiler derives each ordinary output's graph from its exact selected components and concrete
target. `nvkr.build` identifies the logical projection of that validated graph. Output names, packaging and execution settings remain bound by their owning records. Equal Build
Digests do not merge producer jobs, restore results, observations or evidence across named outputs.

ADR-19/20 admit a source-less release-derived inventory bundle. Its explicit package dependencies precede
in-process inventory projection, wrapping and publication. The derivation authenticates each selected sibling
package and combines its observed facts with the namespace fixed at compilation; it performs no registry or
Release readback. Its tagged logical identity binds encoding, namespace and named sibling Build identities.
The qualifier re-projects final signed membership and compares the inventory document and canonical tar envelope from the held verified archive.

The designed management-bundle extension (ADR-34) adds catalog-local file manifests and authenticated
regular-file staging inside declared directories. The complete Plan orders chart/image packages before
inventory production, then recipe and bundle builds, private layout snapshot import, fixed AICR verification
and byte-preserving packaging. Inventory publication binding propagates to consuming builds. The management
recipe and bundle producers and fixed AICR verification step consume toolchains built inside the same Run.
Each tool invocation uses its selected native Linux platform, AMD64 or ARM64; acceptance covers both routes.
The in-process inventory producer invokes no tool and requires no toolchain. Prebuilt toolchain selection
and emulation do not satisfy the management tool-execution contract.
Image references name one architecture-neutral index retaining both native children and evidence.
ADR-34 permits three exact Temporal 0.74.0 image tags as a temporary, explicit exception;
those references do not bind deployed image bytes. Every other image retains the index contract.

Planning checks inventory/binding names and kinds, not AICR component coverage. A selected Helm component
with no binding can pass the name check and must still fail AICR resolution. Product owners author recipes
and configs in the producer catalog; AICR owns their semantics. Reference bundles carry neither charts nor
images. AICR's offline sandbox gets no credentials; Run input reads and publication use separate credentials.
Secret references are permitted, secret values excluded. Install-time chart archive verification, values
validation and cluster acceptance stay downstream. NVKE's seed PostgreSQL chart 0.1.2 requires a
separate component and inventory entry from the site's Bitnami chart. Authored file capture,
manifest identity and staging are implemented; only executable bits enter file-mode identity. Native runtime binding, acquired image indexes and inventory production are implemented. Exact two-platform inventory admission remains a design requirement. No external hosted acceptance follows from these contracts. Other
inventory schemas, fully rendered catalog and installer derivations remain unadmitted and fail closed.

Raw Debian outputs select one ordinary `host-package` producer. Existing sessions, result authentication,
held files and lifecycle staging own execution and archive retention; OS consumers use the existing material
handoff. No separate Debian scheduler, target-profile resolver or receipt hierarchy is introduced.
[ADR-10](adr/0010-pluggable-builder-types.md#raw-debian-output) defines the local evidence limits;
[the NVSentinel catalog](../inputs/catalogs/nvsentinel/README.md) owns its four output families and commands.

A `disk-image` named output explicitly selects one root producer with validated disk-image metadata and every
component in that root's transitive material closure. Resolution rejects a missing or second disk root, an
incomplete closure, or unrelated selected components. Its output format is checked directly; no deployment
classification is required. The catalog's `vm-image` builder capability binds the disk metadata, the root producer form, its
exact source-owned command or Packer project, build name, and variable bindings, the artifact path, and a complete
generic build-runner request with resources, eligible host platform, KVM policy, and timeout. Required KVM needs
an eligible host with the resolved guest architecture; VM toolchain pins require an exact entry for the eligible
host platform, whose selection is part of Build identity. A Packer producer may bind a source-owned material-manifest
schema and one producer-visible kind for every declared input. That exact projection is part of Build identity and
cannot alter the authenticated material bytes, component, architecture, digest or deterministic staged path. The
NVKE OS producer owns its embedded contents. IR/Plan lowering binds the exact source and material producers and
projects the root QCOW2 without binary-bundle packaging. A process-local held-QCOW2 observer has contract coverage
for exact delivery bytes and producer/Plan bindings; it grants no execution authority or qualified reproduction
verdict. Production VM execution and held-result population use the separately admitted native ARC route;
direct producer selection does not introduce independently built OS layers. ADR-13's
guest-inventory mode runs pinned offline Syft after guest provisioning, downloads
the report and removes scanner/report files before shutdown. It binds the inventory
to the final plain or public-bootstrap FDE QCOW2. Consumer policy can require this
mode or accept the build-provenance fallback. The former out-of-band modes and
appliance are retired. Guest inventory does not establish independent final-filesystem
inspection, material correspondence or NVKE-owned runtime correctness.
It also does not establish disk reproduction. The exact QCOW2 digest names the delivered artifact; matching
material identities and inspected contents establish a controlled, content-validated rebuild. Only an
independent exact comparison of ADR-14's qualified canonical disk subject may establish `Reproduced`.

NVKE pin-set extraction reads omitted local chart versions from the pinned chart metadata and admits
chart renames through explicit catalog mappings (ADR-22). Packaging versions remain producer inputs.

The Run Plan embeds the admitted authored inputs and each output’s executable graph. Producer scheduling
records carry exact output/node references; container, network, platform and execution-class settings live
only in the referenced instruction. Rendering and local execution resolve those references through the same
operation. Lifecycle owns attempts and persistence without constructing another compiler-input document or
completing a returned Plan.

Factory and lifecycle also project typed operation and named-output updates into
bounded descriptive progress snapshots. The terminal presenter never parses log
strings into completion or blocks producers on rendering. Final command reporting
uses the returned Run/error pair; a retained complete Run can coexist with cleanup
or reporting failure. Read-only Run inspection validates bounded canonical metadata
and describes attempt markers without opening payloads or restoring authority.
Public command result browsers also consume typed projections after their owning
operations return and release receipts. Maintenance transactions and verifier
scope remain with their existing owners; closing a view neither repeats nor
reverses an operation. The registry release browser also displays provisional loading entries during metadata acquisition; final
closure and composition checks gate its completed view. These presentation records are outside artifact/Plan/Run identity.

A named Artifact keeps its payload digest across Run and Release views. The enclosing publication root has a
separate identity. Release content binds the exact named payload membership, and the outer publication carries
that content with its output and evidence bindings. Using the outer root as one of its own
content members would create a circular identity and is forbidden.

Release navigation validates the bounded metadata and evidence closure and projects derived output references,
declared config platforms, component subjects and evidence memberships into readable or diagram views. It
downloads no artifact payload layers and accepts complete or metadata-only local layouts without reading
payload bytes. Locators derive from the supplied root namespace; the detached description makes no
registry-availability claim. Selecting an output changes the presentation only after all metadata is checked.
These views explicitly label metadata inspection, leave payloads, signatures and consumer policy unverified,
and cannot restore a live verification capability. Artifact-publication verification retains its full payload
and policy checks; authenticity applies signature/evidence policy to the metadata closure. Acquisition uses
at most 16 member workers and an expendable root-digest-keyed cache that re-verifies blob hashes, sizes and
closure before reuse. Cache contents never restore policy or signature acceptance.
Standalone inventories carry their preserved file digest in the JSON manifest. Metadata inspection checks
that binding against the producer subject; full payload inspection recomputes it from the exact archive.
Missing bindings fail metadata-only admission, so public CI controls never need the archive bytes.
[Release navigation](release-navigation.md) documents the registry and local entry points and
their validation scope.

Release export and JSON browsing share the versioned `nvkr.dev/release-description/v1` read model.
The immutable publication reference supplies every artifact and evidence record; a cached layout may
provide the same exact metadata closure. Export retains all named outputs and platforms, including aggregate
image-index identity and child membership. Checked config metadata supplies native platforms and chart
versions; output-bound source SBOM properties describe each source repository/commit without inventing a
Git tag or a release-wide source pin. Publisher-declared qualification remains separate from metadata
inspection scope and the explicit checks not performed. No Plan, mapping, platform selection, producer
workspace, new identity or serialized verification capability is introduced. Consumers own role mapping,
source compatibility, installation formats and offline completeness. Unpublished packages remain Run
artifacts; this interface describes publications and does not assemble a release from a local workspace.

Diagnostic output pulling reuses that complete metadata/evidence validation, then retrieves and checks only
one exact named output's complete payload closure into a new caller-selected directory. Executables retain
their recorded filenames and modes, disks and charts retain their exact payload bytes (including declared
LUKS2 disk ciphertext without decryption), OCI layouts retain native OCI/Docker image bytes and every declared
aggregate platform, and APT outputs retain repository trees.
Delivery owns admission, metadata and payload checks, safe file membership, preserved permission modes,
destination publication and temporary cleanup; lifecycle supplies the overall deadline. Existing destinations
are rejected, and malformed or unsupported format metadata fails with a coded error before payload or
destination work. Pulling executes or installs nothing and grants no signature or policy acceptance. The
explicit Release verifier remains the authenticated consumer boundary.

Delivery owns a held runnable OCI index capability. [ADR-11](adr/0011-composition-and-resolution-semantics.md#2-generated-closure-and-identity)
owns how one image output expands into native per-platform uses and its aggregate logical Build identity;
[ADR-20](adr/0020-artifact-publication-and-target-configuration.md#runnable-image-indexes--pipeline-attested-lifecycle-integration)
owns index assembly, child membership, publication and Helm binding. Contract tests cover these joins; they do not establish native dual-architecture
hosted execution, registry services, signing or operational release acceptance (ADR-11/12/16/20).

The separate executable-index contract implements platform-set admission, native compilation, held packaging,
publication, consumption and hosted qualification (ADR-28). Local diagnostic and validation consumers that
select a native executable remain deferred. Qualification authenticates the index and every
child, then requires native smoke coverage for every selected tool on every platform. Hosted acceptance
remains unexercised; local qualification rehearsal and Tekton index execution remain deferred. It specifies
OCI identity and binary
annotations on standard image packaging, with a singular binary path only for children containing one
executable. Annotations are excluded from logical Build identity and require authentication before use as
claims. Packaging omits only the source annotation for the independent-credential GHCR profile to preserve
ADR-20's repository-linkage policy.

| Identity or record | Owner and purpose | Boundary |
|---|---|---|
| Definition | Product author → definition admission → compiler | Named output intent; the single product-authoring input |
| Generated build graph | Compiler → executor | Full validated graph retains transport and execution settings; its logical projection supplies Build Digest |
| Environment | Environment owner → compiler/executor | Runner routes, execution-class inventory, transport, and signing settings; changes may alter prepared execution |
| Execution plan and graph | Compiler → renderer/executor | Closed inputs, required outputs, dependencies, and generator identity |
| Generated execution bundle | Renderer → CI | Exact executable files and commit manifest, distinct from build identity |
| Run observations | Executor → completeness/evidence owners | Exact observed bytes and attempt state; serialized records remain descriptions |
| Artifact | Producer/packager → consumer | Exact blob or OCI bytes, separate from logical build identity |
| Release content and evidence | Release/transport owners → verifier | Noncircular exact content subject and typed proof closure |
| External test outputs | External producer → descriptive consumer | `testresults` owns bounded descriptions/serialization only; no execution, authentication or qualification authority |
| Run and Release provenance description | `factory` → `lifecycle` | For local Runs, the SBOM writer and v1 description share producer facts. Lifecycle checks the local test input record on replay. Binding the description to the signed Release root remains [proposed](adr/0036-run-and-release-provenance-description.md). Neither description grants access to payloads. |
| Diagnostic validation selection | User → `validation` → completed Run | Registered suites bound to exact Run outputs in one TestEnvironment (ADR-24); the legacy `test --validation-config` route keeps separate check-instance/suite/harness selection; `lifecycle` authenticates product and tool publications and exports exact executable members; diagnostic execution cannot issue qualification authority |
| Authenticated receipts | Owning verifier → authorized operation | Bound to exact subjects, roles, and policy; cannot be recreated by parsing |

All structured identities use ADR-01's canonical codec and named digest families. The codec uses its specified
integer-only numeric profile; an arbitrary JSON serialization is not an identity implementation. Raw SHA-256
remains appropriate for exact blob integrity. These distinctions explain why one build can produce different
run evidence without changing Build Digest. `nvkr.recipe` is reserved and never minted;
historical `nkd.recipe` identities remain unsupported and unchanged. Definition v5, catalog v3, IR v4 and Run plan/artifact graph v5 readers reject old shapes; signed bytes are not converted.
Compiler-handoff and execution-settings digest families remain reserved after removal. Production SLSA
build-type `/v2` parameters bind the original Definition and Environment identities directly.

## Module topology

The module boundary follows ownership of invariants. Commands present inputs and errors; the SDK delegates to
the lifecycle owner and the same domain modules. A facade alone does not discharge existing command-layer orchestration debt.

| Responsibility | Owning modules under `pkg/nvkr` | Boundary |
|---|---|---|
| Canonical identity and resolution | `canonical`, `ir`, `target`, `catalog`, `buildgraph` | Authenticate and normalize inputs into deterministic logical identities; catalog owns source/artifact pin maintenance and its lock transaction |
| Execution requirements | `execution` | Own reusable per-step runner request shape; grant no runner capability |
| In-Run runtime images | `buildgraph`, `pipeline`, `factory` | Bind internal runtime Builds to consumers, authenticate the produced OCI closure and admit its computed config digest on classic Docker stores or original manifest digest on containerd stores; no prepublished native-image pin |
| Authored input admission | `definition` | Strictly decode and validate Definition/Environment, own their canonical identity and independent copies |
| Public lifecycle | `lifecycle` | Freeze attempts from complete plans, persist outcomes, expose Run and Release views; delegate authority |
| Compilation and execution | `factory` | Compile authored inputs into complete plans; render and execute the same operations with one producer instruction; observe typed payloads against exact planned producers |
| Hosted execution graph | `internal/runir` | Validate job dependencies, scheduling conditions, partition membership and reported outcomes |
| Diagnostic checks | `validation`, `conformance`, `testresults` | Explicit selection and profile dispatch, local suite/harness capture and descriptive outputs; no qualification authority (ADR-16 §6) |
| Plan inspection | `planview` | Validate through factory, retain immutable descriptive snapshots, render linked graphs and compare named Plan fields without granting execution or evidence authority |
| Producer execution | `pipeline` | Shared producer launcher, source snapshots, runtime observations, artifact-byte verification and provider transport |
| Trust and signing | `trust`, `sign` | Authenticate documents, tools and signer policies |
| Evidence | `sbom`, `provenance`, `vuln` | Validate evidence shape and subject binding |
| Packaging and transport | `assemble`, `delivery` | Artifact representation and OCI publication/closure |
| Public adaptation | `errors`; `client/v1` and `cmd/nvkr` outside this tree | Stable error mapping, read surfaces, experimental SDK and CLI |

The purity guard lives in `internal/architecture` as a repository test, not a domain module.

The factory stack and the ADR-18 authoritative single-build emitter are separate adapters. ADR-18 permits the
factory's v1 production claim without a qualified provider execution receipt (ADR-18 §8). It does not unfreeze the
single-build emitter or grant that adapter authority by analogy.

## ADR index & traceability

This index locates design responsibility.

| ADR | Design responsibility | Main view in this SADD |
|---|---|---|
| 01 | Canonical serialization and typed identities | Object relationships and identity |
| 02 | IR purity | Constraints; worked example |
| 03 | Coded errors | Error Handling |
| 04 | Signing and verification | Lane comparison; Security Design |
| 05 | Authenticated trust objects | Qualified flow |
| 06 | Immutable publication and fresh status | State Machine; recovery |
| 07 | Reproduction identity and builder profile | Qualified flow |
| 08 | Reproducibility and bake-off | Test Automation |
| 09 | Reproduction and production provenance | Data Flow |
| 10 | Builder types | Qualified flow |
| 11 | Direct producer selection and build graph derivation | Object relationships |
| 12 | Target platforms | Configuration Data |
| 13 | Subject-bound supply-chain evidence | Data Flow; SBOM output |
| 14 | Canonical disk and derived delivery | Qualified flow |
| 15 | Air-gap closure and activation | Recovery; availability |
| 16 | Release gates and digest-first selection | Qualified flow; State Machine |
| 17 | Public lifecycle, module boundaries and bounded I/O | Module topology; quality scenarios |
| 18 | Execution graph and CI adapters | Deployment; module topology |
| 19 | Artifact membership and downstream deployment ownership | Object relationships; qualified flow |
| 20 | Environment, publication and deferred registration | Interfaces; recovery |
| 21 | Definition selection and generated-bundle maintenance | Compilation and drift |
| 22 | Pins, lock contract, explicit derived pin sets | Configuration Data; worked example |

### Architecture drivers and validation

The table maps the main review concerns to mechanisms and acceptance activities. It is an architectural
coverage map, not a claim that every architectural capability is implemented. M1–M4 acceptance remains in the
milestone specification.

| Driver | Mechanism and view | Validation needed |
|---|---|---|
| Stable, reviewable definitions | Canonical identities, locked inputs, generated bundle | Golden identities; differential pin/destination tests; byte-exact regeneration |
| M1 source-built delivery | Build → package → publish → sign → verify | Hosted NVKE CLI run and independent cosign verification |
| NVKE artifact breadth | Multiple build targets, acquired inputs, compositions, proposed wrapped job | Each scoped artifact/variant delivered; large-output execution exercise |
| M3 build/evidence qualification | Separate signer and subject-bound verdicts | Positive gate plus tamper, missing evidence, and wrong-pin negatives |
| M4 release cadence | Immutable manifest and channel discovery | Re-run, concurrent-run and interrupted-publication exercises |
| Qualified reproduction and authorization | Profile, independent evidence, clearance, status | Two-environment reproduction; exact receipt and complete-release negatives |
| Integrity under interruption | Owned I/O, explicit durable commit boundaries | Cancellation and recovery scenarios below |
| Custom-formatted release metadata output (decision proposed) | Consumer-owned pinned YAML templates produce schema-checked YAML or JSON files from a verified Release. Offline previews read an unverified Release description and produce unverified output. YAML/JSON file rendering, JSON/YAML schema validation, previews, catalog pinning, Plan capture and replay, canonical statements, hosted signing/push jobs and local/OCI verification are implemented and contract-tested. JSON preserves template key order and the schema-validated typed values, with two-space indentation, one trailing newline, no HTML escaping and no YAML comments. Signed filenames, retained paths and OCI media types follow the selected format. Push defaults on for supported GitHub keyless production publication to GHCR or registry.gitlab.com. The platform-token profile separates signing from push; push-only retries reuse the signer-selected artifact. Scoped production and anonymous profiles push after upload in the signing job. Development and build-only GitHub Plans retain captures without export jobs. Export artifacts have seven-day retention | Hosted keyless signing and push have no recorded external acceptance Run. NVKE's InstallManifest remains proposed in lia-campbell/nvke PR #4. Its install-seed and install-site bundles are not NVKR Release outputs, so a real maintained NVKE Release cannot fill the file. See [ADR-33](adr/0033-release-export.md) for evidence and acceptance requirements |

## Current support boundary

ADR-18's source preparation authenticates the parent commit/tree and complete declared gitlink/descriptor set,
then independently fetches and verifies every locked child. Ordered catalog patches repair upstream files before
closure hashing. Fetch/build identities and receipts bind the complete preparation; restored-source inspection
re-hashes restored Git objects and reconstructs the pinned trees and patches before accepting their closure.
Prepared sources require complete child declarations; ordinary sources admit only absent or empty gitlink
paths, omit them from the closure, and record and warn about those omissions. Absolute, escaping and dangling
symlinks are preserved as exact link text without following them; source copying and archive restore refuse traversal
through symlinked directories.
Local Git contracts do not establish hosted NICo build or installation acceptance.

ADR-20 specifies required object-store copying of complete existing signed publications, with S3 as the
first byte provider. It reuses original artifacts, provenance and SBOMs, complete Plan verification and ordinary
generated publication/finalization. External provider, workflow and downstream boot/install acceptance remain
separate evidence; the transport adds no deployment or qualification claim.

The [selective contract](adr/0020-artifact-publication-and-target-configuration.md#selective-boot-asset-publication-and-machineimage-binding)
copies named QCOW2/EFI bytes and proofs while preserving complete OCI membership. Payload copy/readback precedes rendering;
aggregate authentication precedes proof and final inventory publication/readback.
Environment v3 and Plan v7 describe the opt-in selection and two bounded phases. Core lifecycle APIs issue
limited selected-artifact receipts after original authentication and cleanup. Generated GitHub execution runs
both phases as separate provider jobs that Run finalization requires; production rendering and external
provider/client acceptance remain separate work. The NVKE catalog owns a standalone Go module/template candidate checked against the CRD from pinned NVKE source. NVKR's root Go module has no MachineImage renderer; no producer or workflow enables the candidate.

Host-native local execution narrows work under the full Plan's identity and required outputs.
[ADR-18 §8](adr/0018-pipeline-ir-and-ci-adapter-emission.md#8-pipeline-attested-generation-and-credential-admission)
owns selection, admission and acceptance limits; [ADR-17 §6](adr/0017-cli-sdk-foundation-and-package-topology.md#6-one-run-is-one-immutable-attempt)
owns the successful `partial` record, which grants no complete-Run authority.

Local immutable attempts,
Plan/graph inspection, GitHub generation, metadata-only release navigation and the scoped
`pipeline-attested` consumers for `authenticity` and `artifact-publication` are implemented. Authenticity
does not check artifact payload integrity or grant qualification; its contract tests establish no external
registry or signing-service acceptance. Local unencrypted direct-Packer
execution retains exact QCOW2 bytes; local disk publication remains closed. ADR-10 also admits an explicit
public-bootstrap FDE diagnostic producer. ADR-18's native build-only workflow retains raw disk bytes and
a static-unqualified Run without publication, signing or inspection. It makes no deployed confidentiality claim.
The maintained NVKE Definition also selects public-bootstrap FDE outputs for both native architectures with
`guest-inventory-v1` publication, with `build-provenance-v1` available as an explicit fallback.
Exact encryption metadata and payload identity are bound through delivery and signed release metadata;
independent FDE filesystem inspection and qualified reproduction remain unavailable. The recorded
AMD64 diagnostic bake does not establish FDE publication or ARM64 FDE operational acceptance.

The [recorded NVKE candidate](https://github.com/dsx-ai-factory/nvkr/blob/a187d6b702cbc1a70452760c606c2c4de1ed6618/docs/evidence/2026-10-06-team-demo-pipeline.md) completed generated hosted delivery,
signing, verification and finalization for all 34 outputs, including AMD64 and ARM64 disks. It used the
explicit native ARC route, a validation-branch signing exception and `build-provenance-v1` disk evidence
that records deferred inspection. This establishes candidate delivery for those exact inputs, not
main-only execution, independent full-payload disk consumption, strict inventory/reconciliation,
organizational approval or complete M1–M4 acceptance.

ADR-18 §8 specifies a [local publication profile](adr/0018-pipeline-ir-and-ci-adapter-emission.md#local-publication-profile)
for real local publication, signing and verification against literal-loopback services. Environment admission,
generation refusal for every engine and the `unqualified-local-execution` Plan tier are implemented. A publishing
Linux local Run signs with the ephemeral-key signer, consumer verification in its lane admits only that key, and
full-mirror copies, per-output publication and selective boot phases run locally; the other signers still fail closed.
The experimental amd64 and arm64 qcow-imager producers emit imager boot bindings
([#516](https://github.com/dsx-ai-factory/nvkr/issues/516)). There is no ordinary local disk-to-boot path yet:
release builds refuse local disk packaging, which needs the deferred grouped executor and a KVM host.
The local boot proof still uses a test-only mock disk producer and an imager boot binding synthesized from
the Environment's boot selection, neither of which release builds contain (ADR-20 §6).

Full v1 release qualification/tag automation, qualified release authorization and air-gap execution
remain unavailable. Guest inventory describes packages in the running guest before shutdown and binds
them to the final QCOW2 through the original producer. The strict and installed-package out-of-band
inspection modes are retired. Passing tests or historical operational success cannot be transferred to another source,
schema, policy or output.

# Design Details {#design-details}

## Design Alternatives {#design-alternatives}

| Choice | Reason for selection | Cost or limit | ADR |
|---|---|---|---|
| Six public objects with generated internal relationships | Removes repeated authoring and caller-built receipt graphs while retaining typed trust boundaries | Requires compiler/verifier ownership | 17 |
| Compile definitions into a graph rather than maintain hand-written CI | One reviewed model controls dependency and transport validation; regeneration makes changes inspectable | Compiler and provider adapters become security-sensitive infrastructure | 18/21 |
| Separate payload identity from environment and publication | A destination change preserves ordinary payload identity; explicit release-derived outputs bind the destination | Plan, bundle, artifact and evidence identities must remain distinct | 01/02/20 |
| Name the v1 evidence tier explicitly | Hosted production can ship without claiming reproduction | Trust shifts to workflow ownership and the hosted platform | 16 |
| Run pinned source entrypoints for wrapped builds | Commit, tree and toolchain remain explicit inputs | External build behavior and declared privilege remain producer risks; fused execution needs its own implementation | 10 |
| Keyless cosign for v1 | Consumer acceptance uses standard signature and attestation verification against a workflow identity | Online identity/transparency dependencies and permanent disclosure; no qualified clearance | 04 |
| Independent qualified verification and gates | A build defect cannot supply all of its own release authorization | Separate roles, policies, evidence and operational services are required | 04/16 |
| Content-addressed OCI publication | Consumers select immutable bytes through standard transport | Multi-object publication is not a single atomic remote transaction | 06/20 |
| Per-component builder types and canonical RAW disks | Preserve a defined reproduction boundary across toolchains and delivery envelopes | Qualified Nix and several disk-production adapters remain unavailable | 10/14 |

## Static Design {#static-design}

### Configuration Data {#configuration-data}

The component catalog separates authored source declarations from machine-resolved lock entries. A lock binds
tag, commit, tree hash, source date epoch and acquired artifact pins; it feeds build identity. `tagPrefix`
selects independently tagged modules in a monorepo. Outputs select exact components and supported target
platforms. Artifact kinds and producer metadata govern format admission directly (ADR-11/12/22).

A Definition selects producers and output-affecting settings directly on named outputs. An Environment supplies
runtime settings (Docker by default, with explicit Podman support), runner routes and execution classes, required publication transports and namespace,
credential references, and signing identity/issuer policy. An explicit local publication profile selects literal-loopback
destinations and one fixed local signer for local execution only. Local execution and starter validation may resolve a versioned
build-only default; compiler capture retains its exact policy bytes, the Plan records its digest and the Run
binds both identities. It supplies no signing, publication or VM execution classes. Image access declares private and
anonymous roots independently of publication, with one reader for private roots. Every GitHub image consumer
is inventoried before renderer grouping; unclassified images or unsupported private routes fail generation
before output. Exact source/location bindings preserve logical Build identity. Measured local images and
native bundle digests are separate sources, never registry references. The compiler derives
routine packaging and routes. Runtime image admission shares a local-first owner across utility,
ordinary producer and held image checks. Its process-local receipt binds the exact subject, platform,
local image ID and observed runtime identity. Classic Docker stores use config IDs;
containerd stores use manifest IDs. Only an explicit anonymous route can materialize a
missing image; private consumers require separately scoped preparation and never retry anonymously.
Factory consumers recheck local bytes before launch and prohibit implicit pulls.
Declared-access GitHub Plans schedule bounded manifest/config reader probes after final runtime Plan
delivery, separately per selected runner placement, and gate producer fan-out on success. The probe
owner records sorted Plan/subject/route/time observations without downloading layers. These describe
point-in-time availability, not release authority; per-job materialization and exact runtime checks
remain required. Regeneration records the exact
Definition and Environment input paths.
Changing an Environment can change prepared execution and generated bytes without changing a resolved build graph;
output-affecting build inputs remain bound to the identity they affect (ADR-17 §1).
The current publication input owner admits omitted or explicit OCI selection and rejects APT-only or
combined APT/OCI selection before catalog, generation or execution work. Required selections never fall back
to another transport; a direct APT publisher and its service/signing contract remain deferred (ADR-20 §2).

Environment v2 adds required object-store destinations. Existing original publication identities and
whole-Plan verification remain authoritative. Immutable conditional writes and complete pinned readback precede
a small transport inventory written last. Independent consumers restore the original closure and authenticate
all original proof subjects, SBOMs and exact aggregate/local output descriptors under their own policy without
registry discovery. No new signed delivery root, native schema, namespace state or supervisor is required.
A failed or uncertain copy cannot yield successful Run completion; remote immutable bytes are not rolled back.

The qualified lane additionally consumes signed builder profiles, immutable promotion and evidence policies,
and an operator trust store. It generates the exact Inventory compatibility form only after authenticated
binding of the requirements frozen before execution. Trust precedence is explicit: CLI policy overrides operator
store, while catalog identities remain advisory. External utilities are subprocess capabilities rather than
linked build engines; qualified tools require the corresponding pinned execution contract (ADR-04/05/07/17).

ADR-22 §7 implements explicit derived pin sets for source and acquired members. Loading re-derives member
versions from bounded YAML/JSON in the pinned upstream tree; provenance annotations alone cannot establish
agreement. Re-pinning updates the declared set atomically. Unknown or missing records in selected collections
fail closed. The NVKE deploy adapter adds explicit deploy-item accounting and exact Helm package pins from
HTTPS or anonymous OCI repositories; installation stays with NVKE. Catalogs with pin sets require access
to pinned Git objects when loaded. A `helm-oci` output can wrap an acquired `raw` chart without changing
its compressed bytes or pinned layer digest. The wrapper has its own manifest digest; image binding
remains source-only (ADR-20). Definitions map named chart image slots to image outputs; catalog producers own the digest value paths.
Pin sets and values bindings share strict document traversal. Packaging writes verified image digests to
values without rewriting templates. Deployment values supply repositories, keeping chart bytes independent
of Environment publication namespaces. Helm digest overrides remain possible; deployment enforcement is separate.

`curatedBy` graph binding and aggregate SBOM curation edges remain deferred. ADR-10's optional `embeds`
metadata check compares authored membership with the complete selected map in the pinned upstream manifest.
Omission is `not-applicable`; any authored declaration must pass the strict check. It reads raw upstream
metadata without applying patches, configuration or material substitutions, so it establishes neither effective
customized composition nor observed image contents. Build/evidence checks retain those exact input bindings.
Disk guest inventory follows the separate producer handoff contract in ADR-13;
runtime correctness remains with NVKE. Any deferred registration transport must consume accepted artifact
references without adding a topology model.

### External Interface and Specification {#external-interface-and-specification}

| Interface | Producer → consumer | Contract and failure boundary |
|---|---|---|
| Git/source transport | Upstream or mirror → source fetch or pin-set revalidation step | Retrieve pinned Git trees and check commit/tree; repository-scoped credentials limited to source retrieval and pin-set revalidation |
| Container runtime | Helper → pinned toolchain container | Apply declared platform/network/privilege; qualified execution additionally requires runtime receipts |
| CI artifact transport | Producer job → dependent job | Carry declared artifact edges; graph admission and identity checks remain NVKR responsibilities |
| OCI distribution | Packager/publisher ↔ registry | Content selected by digest; layout/manifest integrity checked; remote failure cannot imply successful publication |
| Keyless signing | Signing module ↔ cosign/Fulcio/Rekor | Exact pinned executable and subject, explicit identity/issuer; registry credentials in private `DOCKER_CONFIG` |
| Consumer verification | Registry → independent verifier | Signature and production attestation against the digest and published identity policy; planned qualification uses a distinct identity |
| Qualified evidence/status | External evidence producers → authorization modules | Authenticate role, subject, policy, completeness and fresh status before clearance |
| qemu, Nix | NVKR adapter → external utility | Pinned subprocess interface; reject absent capabilities; qualified Nix remains disabled |
| Downstream deployment | Accepted artifact references → deployment owner | External systems own topology, placement and provisioning; NVKR has no provisioning adapter |

Exact schema and lifecycle contracts belong in [ADR-17](adr/0017-cli-sdk-foundation-and-package-topology.md) and the owning
ADRs; [the lifecycle guide](lifecycle.md) documents current commands. This interface view identifies architectural responsibility; it does not claim every listed adapter is enabled.
ADR-17 requires a two-minor-release window for renamed visible commands, flags, authored-file forms and SDK
names. ADR-01 requires authored inputs to converge on `apiVersion` plus `kind` and one current version,
without rewriting generated or signed records. Individual interface and decoder migrations remain staged work.

### Dependencies {#dependencies-1}

The deployment owner must connect the interfaces above with explicit policies. In v1 this includes source mirror
access, a fixed workflow identity, protected publishing, OCI retention, and identity-service availability. In the
qualified lane it additionally includes independent evidence producers, status/time authorities, and offline trust
material where applicable. These dependencies cannot be replaced by caller-supplied success flags.

## Dynamic Design {#dynamic-design}

### Functionality and Behavior {#functionality-and-behavior}

Compilation resolves the selected Definition, Environment, and component catalogs into a plan, validates the
complete artifact graph, and renders only admitted engines and lanes. The committed bundle is regenerated from
the same inputs and engine; missing, extra or changed owned files cause drift failure (ADR-21).
An explicit multi-repository runtime policy freezes each allowed main ref once in the
first trusted bootstrap. Its Plan captures the exact source metadata and authored input
closure, retaining complete composite attribution and independent material pins. Same-Run
workers and retries restore that Plan; finalization and qualification replay exact commits
without consulting current main. Missing retained inputs fail closed. The isolated GPU-site
nightly candidate uses this route; hosted execution and provider configuration remain
separate acceptance work (ADR-18/26).
GitHub keeps named jobs, prerequisite closure and conditions visible, and every job retains its runner,
permissions and time bounds. [ADR-21](adr/0021-generated-pipeline-maintenance-and-lifecycle.md#1-the-emitted-pipeline-is-a-generated-artifact-not-an-owned-scaffold)
owns which bundle workflow carries each job, including the fallback partition workers described below. Manifest-owned composite actions expose fixed interfaces
for node/source execution, preparation, output collection and transport. Grouped jobs reuse the node interface; optional slots and
individual transfer calls preserve arbitrary admitted output counts without new action variants. Transient invocation data holds parameters with named operation roles and is neither committed nor
transported as a separate file. The runtime descriptor operation
recomputes selected values from the admitted Plan; templates contain fixed commands and pinned actions,
with no executable script inputs. Controlled transport
wrappers contain one upload/download and retain their
provider controls on the caller. Native preflight and checkout stay explicit in each execution job.
Before checkout or input transfer, disk producers reject missing, symlink or non-character KVM devices.
If the runner cannot open the fixed device read/write, one bounded noninteractive permission bootstrap
sets mode 0666 and requires a successful open afterward. Failed mutation or access remains a capability
rejection. Each shell read/write-open has a five-second timeout and five-second kill grace; failures
name the ARC runner pod as a runner-capability fault. The early check proves access only.
Full helper-owned capacity and held KVM API admission remain required before work. ARC admission
failures identify the pod and phase; unavailable KVM retains its failed open path and OS error.
[ADR-18 §8](adr/0018-pipeline-ir-and-ci-adapter-emission.md#8-pipeline-attested-generation-and-credential-admission)
owns which jobs, including finalization and the final Run upload used by the closing summary, stay in the
entry workflow under fallback partitioning; shared recovery precedes finalization. Static Plan/manifest references and source scheduling by target/consumer cohort
reduce routine pin churn without changing executable Plan/IR identities. Workflow bytes remain stable only
while topology, labels/interfaces, visible policy and required inline action pins stay unchanged; every input change still requires
complete bundle regeneration and checking. Static validation expands templates with their invocation data and checks their exact generated
bytes, preserving credential scope and per-job finalizer results. Edit locality preserves ordinary jobs when
an independent output is added; shared source selection and image publication batches can change membership.
On GitHub a job is one authority class on one runner, normally for one Build target or publication route
(ADR-18 §8). Eligible non-owner source fetches without a credential, build, acquisition,
terminal observation, SBOM and packaging may share a producer job. Shared source owners always run in
source-only jobs before producer work. SBOM attestation, publication, signing,
publication verification and release assembly share a release job with step-scoped credentials. An
operation joins a job only when it has the same class, runner label and native platform and adds no
prerequisite, except the image batches and same-target source-fetch groups described below.
The job preserves each operation, and failure of any operation marks the whole provider
job unsuccessful for finalization. A shared pinned tool acquired by an independent root operation may be
an additional prerequisite; the job waits for acquisition and restores the tool first, and a failed
acquisition prevents that job. The root tool acquisition never gains members. A source fetch that holds
a source credential and an object publication keep their own jobs; the explicit ARC
disk group preserves its live owner. Ordinary producer membership does not follow global adjacency.
The maintained native NVKE disk recipes use a 359-minute VM deadline under the unchanged 360-minute
class ceiling. Boot, identity, sysconfig, image inputs and the AMD64 patched installer each declare
a 1,800-second allowance. Timed ARC builds bind to a platform-matched execution class; the local Run
owner enforces the same declared limit. The AMD64 helper requires 1,349 minutes and the development
job 1,410 minutes, including all 61 minutes of provider, cleanup, diagnostic and destination staging
reserves. ARM64 retains the patched-installer hour: its helper/job totals are 1,379/1,440 minutes.
In the AMD64 FDE disk job of [main pipeline run 49368701676](https://github.com/dsx-ai-factory/nvkr/actions/runs/49368701676) (2026-12-14), builds and acquires took about 11 minutes,
and source fetches plus the internal runtime about 8 more: 19 minutes total, with no non-VM step over 189 seconds.
The VM producer took 1,474 seconds. The run predates boot and identity, so measured only sysconfig (33 seconds),
image inputs (78 seconds) and the patched installer (90 seconds) of the five declared producers. This supports the
allowance choice (ADR-18 §3). The one-minute VM deadline reduction applies to the same recipes in local native
selections; beyond the run cited above, these declarations are not operational evidence that bakes fit the bound.
Single-platform OCI image publication operations may share a job across routes with equal runner,
platform and publication credential reference, within the original operation and duration ceilings and
at most two output routes per job.
Same-target source-fetch groups may combine acyclic dependencies on different source owners; the job
waits for all those owners and shares their failure coupling.
The projection refuses cyclic dependencies; bounded cross-output waiting and failure coupling are explicit.
Each output retains its own evidence, signing and verification operations. Source acquisition is shared
within the Run by exact repository URL, commit and tree; prepared closures additionally require the same
vendor specification and native platform. Consumers independently authenticate restored source and their native vendor
runtime before writing. Shared source owners finish before producer work, and differing vendor
specifications reconstruct pristine pinned source before their own vendoring. Consumers still depend on
the selected owner's vendor success and transport its complete closure. These transport choices
do not change Plan or Build identity or reuse producer results.
Aggregate accounting and summaries change with the complete required set, and finalization still requires
every job. The current Plan determines scheduling without previous-generated-state input.
Identical complete host step sequences
can share descriptive YAML anchors for native preflight, credential-free checkout, current-job preparation
and one or two uncontrolled node calls. Expansion restores independent nodes before substituting each
job's parameters; an earlier new anchor owner may change presentation while preserving expanded jobs.
The carrier and credential rules below describe the implementation pending the
[accepted destination-staging migration](adr/0018-pipeline-ir-and-ci-adapter-emission.md).
Private carriers use Go-owned, digest-verified chunks, by default in an unlinked private/internal GHCR package.
The opt-in `githubCarrier: platform-token-v1` instead requires a private/internal
publishing repository and a private/internal carrier readable by the job token, with job-token access scoped to
transfer steps and package permissions at job scope. For a `private` package, a successful job-token read
is treated as grant evidence under the assumed `GITHUB_TOKEN` grant isolation (proving "granted to this
repository", not "owned by it", because a private package granted to several repositories is readable from
each); `internal` packages remain admitted on ADR-20's
enterprise-wide-read basis with no grant claim, absent or `null` links stay admitted, and present non-private
links fail closed. Uploads seed missing carriers with fixed metadata
alone and confirm package identity, private/internal visibility, and link policy before payload access. Downloads never seed. This profile
retains integrity checks and is not yet proven on hosted runners. Actions
retain their JSON locators plus separately admitted metadata records. The factory validates exact schemas
and inventories before exporting metadata; control layouts exclude output payload blobs. Same-Run provider
digests and downstream artifact authentication remain required. Metadata-only transfers use workflow
identity without package API calls. Dedicated read/write credentials do not elevate repository-token permissions.
Interrupted private reads have at most three extraction attempts under one deadline. Typed HTTP/2 peer
resets admitted by ADR-18 restart from byte zero after response closure and checked staging cleanup;
every attempt repeats complete chunk and archive verification. Independent failures cannot authorize a
retry, and publication and signing remain outside this recovery boundary.
Production and development partial retries admit earlier source attempts only within the same Run and preserve original
transport bindings through restoration. Bounded same-name candidates all authenticate before selection
of the newest source attempt; ties within an attempt fail closed. Explicit cross-Run transfers remain exact-attempt;
release and qualification owners retain their separate invocation/evidence checks. Release finalizers use
a bounded two-hour budget for setup, transport, authentication and final record uploads.
Carrier and GHCR publication admission use the automatic repository token for source metadata, separately
from package operations. The dedicated carrier uses an independent package credential; the opted-in
carrier uses the job token for both. Producers receive no token through these admission paths.
Admission bounds expanded YAML parsing events as well as file bytes. The default flat projection adds no
global cross-output barrier; the admitted source and image groups retain their explicit dependencies.
Redundant dependency edges are removed only with the full
prerequisite closure preserved; authored setup, runtime variables, images or services that mention the
direct dependency context retain the original lists.
Large finalizers receive exact original job results through fixed, bounded collectors. A collector must
succeed and report its complete Plan-derived membership before recovery; its aggregate status never replaces
individual producer outcomes. Execution partitioning, a fallback the Environment permits and the generator
engages only when the flat workflow exceeds a provider size limit, moves jobs into same-commit callable workers
within one complete Plan, finalizer, Run and Release.
GitHub stores the complete Plan as a per-bundle index into shared frozen records and byte-exact
command files. [ADR-21](adr/0021-generated-pipeline-maintenance-and-lifecycle.md#1-the-emitted-pipeline-is-a-generated-artifact-not-an-owned-scaffold)
owns storage and admission. Loading reconstructs the same canonical Plan before execution;
Plan and Build identity are unchanged. ADR-21's storage contract replaces stored whole-Plan
summaries and per-file checksums with path/mode ownership, recomputed Plan identity and byte-exact
generation on the required merge-group tree. Legacy formats retain their checksum checks, except when
all owners of a stable shared record are selected and at least one is v2: that record uses path/mode
ownership, including in a mixed v1/v2 selected set. Replacement bytes must still agree across all owners.
Navigation is descriptive, reconstructed on demand and retained as a merge-gate artifact. The committed
navigation index is removed; producer Run attachment remains deferred. ADR-21 records implementation
status and rollout.
Environment bindings are stored separately in each bundle's targets record. Shared-record updates require
coordinated regeneration of all owners. Runtime carriers and Tekton intern repeated build catalogs
in a compact envelope. Helpers expand it to the unchanged canonical Plan before validation and identity
calculation, then let the generation owner reconstruct the GitHub bundle. Expanded bytes remain bounded.
[ADR-18 §8](adr/0018-pipeline-ir-and-ci-adapter-emission.md#8-pipeline-attested-generation-and-credential-admission)
owns the grouping, the jobs that stay in the entry workflow, result forwarding and the proposed signer
migration; [ADR-21](adr/0021-generated-pipeline-maintenance-and-lifecycle.md#1-the-emitted-pipeline-is-a-generated-artifact-not-an-owned-scaffold)
owns the worker files under the bundle's ownership manifest. The provider-independent execution graph in `internal/runir` owns operation membership,
success/completion conditions, recovery prerequisites, partition validation and exact outcome accounting;
GitHub renders the typed model rather than deriving scheduling semantics from YAML. Local equivalence contracts cover
failure and cancellation; full-product provider recovery and qualification remain unproven (ADR-18 §8).
Producer matrices remain deferred; ADR-21 separately
admits the fixed native qualification worker and its selected-platform matrix.

An explicit GitHub development Environment selects a separate fixed bundle. It shares the
compiler, helper and complete output checks with production, while keeping its Plan, workflow and
ownership manifest separate. Branch testing therefore does not replace the maintained publication bundle.
Signed development retains the full publication and admitted disk graph, using separate credentials,
signer policy and run-attempt registry destinations. Its runtime transport projection preserves Plan and
Build identity; a default-branch cleanup owner expires only eligible disposable packages (ADR-20).
`catalogmaintenance` composes atomic source/pin-set updates with that generator for disposable review
candidates. Explicit schedules and optional complete local diagnostic execution do not change the public
lifecycle or grant release acceptance. The maintenance policy names the dependent generated bundles (a
development Run, a qualification pair and additional named Runs); each is checked, regenerated by its own owner and transported on an
exact allowlist, and a committed bundle it does not name is refused before any pin change. Lock and bundle
writes retain separate failure/recovery boundaries; a failed refresh never produces a publishable candidate.
Optional producer-copy maintenance checks the existing overlays before pin resolution, regenerates complete
producer replacements and ordered predecessor bindings before Run generation, and transports only their
explicit destinations. Source metadata bindings remain attached to each producer's own pin and enter its
Build identity as environment values. Lock, overlay-set and bundle writes remain separate transactions;
deterministic regeneration and checks are required after interruption (ADR-21/22).

Execution consumes this closed plan through shared producer operations and the same launcher for local and
hosted Runs. Local scheduling retains a source session; hosted jobs use the Plan dispatcher. Component
producers create bytes and run records; utility operations add packaging and evidence dependencies. Ordinary
local non-disk terminal observation uses the host's collection filesystem view; it executes no producer code
or signature verifier and grants no qualification (ADR-18 §8). Producer instructions are read from the embedded
IR, never reconstructed from duplicated scheduler fields. Publication is followed by signature/attestation and pull-back
verification in v1. The qualified path performs its independent gates before constructing a cleared publication.
The following flows describe intended contracts; the support table identifies what has been implemented.

### Control Flow {#control-flow}

#### v1 artifact delivery

```mermaid
flowchart TB
  Fetch["Fetch pinned inputs"] --> Produce["Build or acquire"]
  Produce --> Observe["Re-hash and record"]
  Observe --> SBOM["Per-artifact SBOM and index"]
  Observe --> Package["Package or compose; inventory final Helm package"]
  SBOM --> Package
  Package --> Publish["Publish OCI bytes"]
  Publish --> Sign["Sign and attest"]
  Sign --> Verify["Pull back and verify"]
  Verify -.-> Qualify["M3 qualification: proposed"]
  Qualify -.-> Release["M4 release manifest: contract-tested"]
```

Each component declares one source lane. A hermetic build uses pinned source/toolchain inputs with build network
disabled. Acquisition fetches pinned upstream bytes and makes no upstream build or signature-verification claim;
its evidence is `none` unless an upstream evidence reference is declared. Wrapped execution records an external
build's declared network and privilege (ADR-10).

A consumer can select a source-built internal OCI toolchain instead of a registry image.
Its Build identity binds the runtime producer's Build Digest and native platform. Local
execution and generic GitHub generation retain the original runtime receipt through
all consumers in one process; recorded image IDs cannot restore it. Pinned-tool
consumers still acquire their executable separately and run offline without credentials.
The [runtime execution evidence](https://github.com/dsx-ai-factory/nvkr/pull/651) distinguishes local ARM64 evidence
from unexercised hosted and AMD64 runtime execution.

A direct-Packer VM producer may explicitly request `buildNetwork: default`; the exact Environment must separately
authorize producer-declared build networking. The permission applies to the full Packer build container and its
QEMU guest, not only to guest NAT. The runtime default bridge also exposes its host gateway and other containers
on that bridge; this permission is not an outbound-only firewall. The resulting producer remains wrapped and
cannot enter the qualified lane.

The proposed wrapped job fuses build, re-hash, run record, publish, sign and verify so a multi-gigabyte artifact
need not traverse job storage repeatedly. Fetching precedes the build; publication/OIDC credentials enter only
after the build exits and the run record is written. The mechanism enforcing this phase separation is part of
wrapped-job acceptance, not implied by putting steps in sequence.

M3 authenticates the complete selected set against its producing Run, original attempts, commit and inputs. It
checks schemas, applicable pins and sources, build signatures/provenance and delivered-tool smoke. The
implemented M3-A diagnostic takes an exact Run attempt URL and independently selected policy through
`run check-artifacts --run <URL> --qualification-policy <path>`. The provider discovers the commit and authenticates the
successful attempt against the approved repository, workflow and actual default branch. The real-signing
producer generates a bounded handoff containing original Plan bytes, compiler-read authored inputs and
original publication predicates. Replay preserves logical paths and recompiles from captured files without a
checkout fallback; catalog-owned pinned Git authentication still runs, so this is not offline replay.
Downloaded records cannot select consumer policy or replace missing evidence. The successful source attempt
anchors completion; authenticated production output publications and aggregate roots may come from earlier
attempts of the same producer run under ADR-20's ordering and exact-input checks. Original evidence is retained, and an
earlier attempt's unrelated job failure does not invalidate its successfully authenticated outputs.

Hosted artifact checking retains explicitly marked bounded derived-inventory layers for comparison. It
verifies every output's complete payload sequentially and releases other non-executable
scratch after each output. The lifecycle owner issues an opaque check receipt retaining verified control
documents, evidence, exact executable bundle bytes and the frozen Plan. The narrower owner cannot export discarded
payloads; ordinary full-publication verification retains its complete export capability.
Closing it revokes copies, cancels and joins registered operations, then releases held bytes and any owned
source receipt. The receipt grants neither smoke-execution nor signing authority. Fixed native smoke workers
consume its held executable members in nonroot network-disabled containers and compare versions with the
frozen producer inputs. Their distinct signatures bind exact member observations, full policy and each
worker's original qualifier invocation. The final owner selects the latest job per native platform in the
same qualification run, requires success, authenticates its signature and original certificate invocation,
and recomputes complete native coverage before issuing a B receipt for the current invocation. Earlier
successful workers require unchanged source checks, commit and policy; a later failed worker blocks reuse.
Development qualifier retries preserve the original worker branch and private-carrier attempt as well;
development publications remain bound to their exact source attempt and namespace.
For mixed executable bundles, independent policy may name an exact runtime-assets archive member.
Shared admission requires its source-built tarball producer, a non-executable delivered mode and
complete sibling tool coverage. The archive stays in A's authenticated artifact set; the rule does
not assert that its internal contents contain no tools.
The independently configured `run qualify --qualification-policy <path>` derives its source from the authenticated hosted
event, consumes live A/B/invocation receipts and signs for every selected subject. The generator owns the
same-commit worker pair and its secret/permission routing. These implementation contracts and local native
execution do not establish hosted acceptance.
Any failed verdict prevents all attestations; later signing/attachment failure marks qualification unsuccessful
even if earlier attachments remain. Smoke execution has no qualification credentials.

ADR-16 specifies a local NVKE qualification rehearsal using independently
selected local signing keys and exact local Run/payload authentication. It must exercise the complete
artifact, smoke, evidence-publication and consumer flow while retaining the local unqualified lane.
Local origins and receipts cannot impersonate hosted workflows or authorize the hosted publisher.
Execution-scope admission is shared, local preparation can retain compiler-read inputs, and a
separate local-key signing adapter has real Linux interoperability coverage. The independent local policy
binds exact input identities, native execution pins and three distinct normalized public keys; its
validation supplies no receipt. `run qualify-local` now delegates the complete retained-attempt check,
three-role signing, native smoke and registry read-back sequence to lifecycle and emits canonical local
results. An explicitly configured demo requires that command to succeed on the built attempt before
returning deployment inputs. The `qualifyLocal` option owns preparation, setup and bounded registry
shutdown around this flow; cleanup failure blocks handoff, and private evidence/data remain retained.
An explicit setup command automates fresh local keys, a policy bound to a
prepared Plan and fixed complete demo scope, pinned cosign, scratch and a disk-backed loopback registry.
It rechecks the prepared inputs and signing roles before registry startup; generated descriptions confer
no authority. An ownership-checked stop retains data and evidence. Real-signature integration fixtures use simulated smoke.
The demo handoff has process-fixture coverage; downstream cluster deployment is a separate scope.

Maintained disks select ADR-13's `guest-inventory-v1`: producer evidence collected in the guest
before shutdown and bound to the final qcow2 digest, including LUKS2 outputs. Hosted acceptance
for both architectures remains pending. Qualification reports retain the authenticated disk evidence scope;
package inventory does not establish file integrity or material reconciliation. Embedded declarations are optional; omission is not applicable,
while authored declarations must match their referenced pinned upstream metadata. This supplies no effective
customized or installed composition claim and does not replace exact build-input/material evidence.
External suites outside scope are explicitly not evaluated. Future required suites must supply authenticated
subject-bound results; an unsigned report or pass boolean cannot satisfy the gate. This supplies no runtime
conformance or cluster qualification. M4 issues a canonical release manifest listing every artifact only after
its exact passing qualification evidence is authenticated on every member, and attests it to the publication root
under the qualification identity. The generated production qualifier invokes issuance in the same process
through `run qualify --issue-manifest`, retaining live receipts and the exact canonical evidence. The same
independently loaded qualification policy selects the expected signer and policy digest. Development stays
qualification-only. The production qualifier also writes an unsigned qualification outcome with `--out` for
each attempt it qualifies and uploads it, failed and errored attempts included; it points at the
evidence and manifest by digest and grants no authority. A separate helper, `nvkr-results-publish`, selects and
publishes outcomes to the ADR-31 TestGrid results index from a generated job of the release qualify workflow. Issuance has contract coverage only; hosted acceptance remains unproved. A failing,
incomplete or wrong-signer verdict prevents issuance. The immutable definition/commit tag remains proposed, and the mutable channel tag is
deferred beyond the MVP.

#### Qualified reproduction and release

This is a deferred architecture, not a second maintained lifecycle. The qualified commands and their attest,
release, status and profile implementations are retired.

The publisher creates a signed ValidationVector of expected identities. The operator admits the signed builder
profile, materializes exact inputs, executes through authenticated runtime boundaries, and independently compares
outputs. Reproduction provenance is deterministic and remains separate from v1 production provenance.
The comparison is per exact subject. A reproduced package remains useful evidence when consumed by a wrapped
disk build, but it cannot reproduce the disk by transitivity. A disk rebuilt from the same authenticated closure
with a matching package/file inventory is content-validated, not evidence of exact-byte reproduction.

```mermaid
flowchart TB
  Profile["Admit profile and inputs"] --> Build["Execute and observe"]
  Build --> Reproduce["Independent reproduction check"]
  Vector["Signed expected identities"] --> Reproduce
  Reproduce --> Gates["Release authorization"]
  Evidence["Compatibility, conformance, evidence, policy, status"] --> Gates
  Gates --> Clearance["Clearance and publication manifest"]
  Clearance --> Root["Qualified Publication Root"]
  Root --> Consumer["Authenticate complete closure"]
```

Release authorization covers a complete ReleaseSet against its Inventory. Independent reproduction,
compatibility, conformance, evidence, policy and status requirements must all hold (ADR-16). The Publication Root
binds the manifest, exact artifacts/evidence and clearance without circular signing; the consumer authenticates
that closure before treating it as a cleared release (ADR-20).

For disk artifacts, exact qcow2 bytes define delivery integrity and the CycloneDX subject, while decoded RAW
logical bytes define qualified-reproduction identity. These digests are separate and never substituted for one
another; authenticated evidence binds the delivery envelope to its decoded representation. Encryption creates a
distinct identity outside pre-encryption reproduction (ADR-14). Variance classification cannot currently
authorize release. Nix is a selected qualified builder design, but its execution capability is unavailable.
Installer-generated filesystem state and network-resolved inputs keep an Ubuntu aggregate in the
pipeline-attested lane unless a recorded bake-off proves the canonical RAW comparison. Hermetic inputs alone do
not prove deterministic output.

Accepted artifact references can be consumed by a downstream deployer. NVKR does not generate a cluster
realization or define a cluster qualification protocol. Deployment descriptions and runtime acceptance belong
to that consumer; the explicit local diagnostic route records descriptive observations without owning acceptance. Proposed registration transport is separate from the v1 manifest and build/evidence gate.

### Data Flow {#data-flow}

#### Worked example: a CLI and an acquired utility

This is an illustrative plan, not a recorded release. One Definition output directly selects a source-built
CLI and a digest-pinned acquired utility, declares its concrete target platform, and requests a binary bundle.

1. Resolution closes the CLI's commit/tree/toolchain and the utility's blob pin into the build graph. The
   resulting Build Digest says what was selected; it does not prove either producer ran.
2. The lifecycle compiler freezes required output slots, then derives producer, observation, SBOM, packaging,
   root, and routing nodes from the named output and Environment. The plan records the exact input selection.
3. Execution checks the inputs, builds the CLI and acquires the utility. Each producer records the observed
   component bytes. Terminal observation gates the per-build SBOM node, which binds per-artifact CycloneDX
   documents to observed digests and emits an aggregate index (ADR-13 §6).
4. Packaging binds file names, modes, sizes and hashes into a Binary Bundle config and deterministic layer.
   The package's OCI identity is distinct from either component hash and from the Build Digest. The outer
   release metadata references each deliverable in its own sibling repository and includes validated, stage-bound CycloneDX
   documents. Its single metadata config owns outputs and evidence; build indexes stay internal.
5. Publication produces a digest reference. Signing re-derives the routed layout identity and requires it to
   agree with the publication subject. The production predicate records plan and input identities; cosign binds
   it to the published subject. Pull-back verification checks the served manifest identity and signing policy.
6. An independent consumer verifies the published digest and evidence. Proposed M3/M4 processing adds a
   qualification verdict and a release-manifest entry; neither is implied by the artifact already being in OCI.

The acquired component retains its acquisition-only claim. SBOM generation asserts composition; it neither
verifies upstream signatures nor upgrades evidence. The release metadata references each required document once in its owning artifact repository
as a subject-bound CycloneDX attestation bundle. Attestations are created and verified before deriving
the final release index, so its signature covers each exact bundle and document digest. Helm source-archive and final bound-package
inventories are separate claims. Selected source tarball assets in executable outputs use the separate
`archive-content/v1` method to record exact member hashes; this is file composition, not discovered
package dependencies. For nested qcow-imager executables with `sbomTool`, `mkosi-manifest/v1`
binds the image's in-build dpkg inventory to the observed EFI digest. Only the open local Run
that launched the producer holds that report, so hosted generation refuses these outputs. It excludes
build-host and tools-tree packages and does not scan the compressed EFI.
Exact file producers use `syft-file-payload/v1` when a catalog scanner is selected;
each document binds the named producer's observed file digest and scanner pin. A successful scan may discover
zero packages, including for an executable file, without asserting that no dependencies exist. Publication
requires this file method and pin; archive evidence cannot substitute for it. Non-file bundle materials keep
composition-only evidence when no scanner is selected and refuse unsupported scanner selection.
Run completion is not signed. See the [registry graph](publication-architecture.md). Build-only and dry-run outputs gain no signature.

For the NVKE GitHub Environment, each output is published, signed and fully verified separately. Release
assembly and finalization authenticate only bounded metadata and signed evidence from that same Plan and
workflow run attempt. This avoids gathering all payloads on one runner while preserving one signed release
entry point and exact output completeness. Failed provider jobs, mismatched attempt bindings or rejected
signatures prevent completion. Independent artifact-publication consumption still verifies the complete
payload closure; authenticity checks only metadata and signed evidence under consumer policy (ADR-04/20).
Neither adds qualified reproduction or cross-run publication reuse.

Independent artifact consumption uses a signature and subject-bound production attestation on each deliverable
manifest in its own repository. The release signature remains the authority for membership and SBOM coverage;
standalone artifact verification does not establish those release-wide claims (ADR-04/20). The pinned cosign 3.1.6
adapter publishes signatures, production provenance and SBOMs as standard Sigstore bundles. It downloads only
required bundles, verifies their exact bytes and predicate/subject bindings, and reads identity from the verified
embedded certificate. Legacy attachment reports and artifact-copy verification are not supported.

| Change to the example | Identity effect |
|---|---|
| CLI source pin changes | Build Digest and enclosing plan change; new execution is needed to learn output identities |
| Only registry destination changes | ordinary payload Build identity is unchanged; release-derived inventory identity and bytes change; Environment/plan/bundle can change |
| Only signing policy changes | build identity is unchanged; Environment and production evidence change |
| Same inputs run again | build identity stays fixed; production metadata can differ; v1 makes no reproduction guarantee |
| SBOM structure becomes a new plan output | Plan bytes and identity change; existing attestations retain their original meaning |

### Error Handling {#error-handling}

User-visible failures carry stable codes through the CLI/SDK and CI boundaries (ADR-03). Invalid definitions,
unsupported capabilities, drift and failed verification stop the affected operation. Transient failures can be
classified as retryable, but retry classification is not a resume protocol and does not authorize reuse of an
unchecked output. The owning modules preserve context cancellation and bounded child-process cleanup (ADR-17).

#### v1 interruption and recovery boundaries

Publication, signing and verification are separate effects. OCI bytes or even a signature may remain visible
when a later operation fails. Absence of a successful run record does not prove that no remote write occurred.
The following scenarios separate established refusal rules from recovery decisions still needed for M4.

| Interruption or failure | Possible durable state | Required disposition and remaining decision |
|---|---|---|
| Definition or graph admission fails | Existing committed inputs; no newly admitted execution | Fail before output for the unsupported operation; correct inputs and regenerate |
| Build or packaging fails | Partial workspace/job artifacts | No successful downstream result; cleanup follows owned execution. No general checkpoint/resume guarantee is claimed |
| Hosted producer job or artifact restore fails | Some usable artifacts may remain | Finalization must reject completion even when selected payloads exist; job success and successful restore are separate from exact-byte validation |
| Bootstrap or the finalizer cannot run | Provider job state may exist without a Run record | Consult provider state; absence of a Run record proves neither success nor absence of remote effects |
| OCI push succeeds, signing fails | Artifact visible; signature or attestation may be absent or partial | Run fails; presence alone is insufficient for verification. Retry deduplication and retention of partial publications need a deployment protocol |
| Signing succeeds, verification fails | Artifact and signed evidence may be visible | Fail the run; do not issue a successful verification result. Consumer verification remains independent |
| Remote write succeeds but local record is interrupted | Remote state may be ahead of the run's local record | Re-observation is needed to resolve uncertainty; exact cross-run reconciliation/resume behavior is not yet specified |
| Proposed qualification fails | Earlier artifacts/evidence can remain in OCI | ADR-16 §5 forbids issuing the release manifest for a failing verdict |
| Proposed release tag already exists on re-run | Existing immutable manifest | ADR-06 §6 specifies success with “already released” and the existing digest; tag collision validation and interrupted-create handling need implementation |
| Two release runs overlap | Competing attempts to create tags or advance a channel | Immutable tags must not move. Serialization/CAS and the channel winner rule are open decisions, not established by content addressing |

v1 has no atomic multi-object commit spanning artifact upload, signatures and a release tag. Its proposed release
manifest is the aggregate completion record; direct digest consumers still apply their own verification policy.
Publication visibility, successful verification and release membership must therefore be represented separately.

Qualified durability uses a different contract: authenticated capabilities, kernel-released locks, byte-CAS or
no-replace commits, commit markers and directory fsync at specified boundaries. Mirror activation and publication
closure recovery follow ADR-15/20. Those mechanisms do not automatically confer
transactional recovery on the v1 remote workflow.

### Logging and Debugging {#logging-and-debugging}

Diagnostics go to stderr; machine-readable results go to stdout or declared output files. Logs must not contain
credentials or key material. A useful failure report names the operation/node, coded error, expected subject and
observed identity when available. Production predicates and run records provide the run/plan context; the
qualified EvidenceBundle is diagnostic and cannot stand in for an authenticated receipt (ADR-03/05/17).

Generated GitHub operations include safe compiled node/component/output context, declared inputs and expected
outputs, with elapsed time, primary exit status and exact failed phase in job logs.
The host helper owns logging, Plan-bound utility launch and exact carrier preparation/recovery; generated
steps retain node selectors, provider actions, permissions and credential scope. Transfer steps batch exact
carrier selections while retaining every mandatory restore and independent upload.
Finalization logs each carrier's producer/restore outcome even after returned recovery failures. Generated
workflows emit at most two optional summaries per attempt: a brief bootstrap opening and a finalizer closing
with required-job counts and the finalization outcome. The closing step needs no helper or checkout; provider
interruption or a pending environment can still prevent it. Summary availability cannot alter execution status,
authorize a result or replace authenticated Run finalization; see the
[CI log guide](ci-step-and-log-readability.md).

Operational retention must preserve enough run, plan and subject information to investigate a partial publication.
The retention duration and responsible store are open deployment parameters; transient CI logs alone are not a
release record.

### State Machine {#state-machine}

ADR-17's Run contract separates frozen preparation from a recorded execution attempt. Admission precedes
reservation of attempt storage. Each execution uses a distinct attempt identifier; completed and failed
observations remain attached to that attempt. A retry produces another attempt rather than replacing its
predecessor. Failed execution retains its required outputs and coded failure, and cannot be interpreted as a
complete Release. No general resume protocol is inferred from a saved Run description.

The v1 states below are logical conditions, not a claim that an implemented durable workflow engine persists
these transitions. “Release recorded” requires the proposed M3/M4 path.

```mermaid
stateDiagram-v2
  [*] --> Planned
  Planned --> Produced: inputs admitted and bytes observed
  Planned --> Failed: admission fails
  Produced --> Published: OCI push succeeds
  Published --> Signed: signature and attestation created
  Signed --> Verified: pull-back checks pass
  Verified --> QualificationPassed: proposed M3 gate
  QualificationPassed --> ReleaseRecorded: proposed M4 manifest
  Produced --> Failed: packaging or publication fails
  Published --> Failed: signing fails
  Signed --> Failed: verification fails
  Verified --> Failed: qualification fails
  ReleaseRecorded --> Revoked: proposed signed revocation
```

Failed runs can leave remote artifacts. The state diagram does not imply rollback or permission to resume from
an old workspace. Revocation is proposed: a signed marker from the qualification identity, removal of the mutable
channel reference, and consumer rejection while immutable release evidence remains (ADR-06 §6). It has none of
ADR-06's trusted-time or anti-rollback guarantees.

The proposed qualified lifecycle advances through reproduced, attested, authorized and published conditions. Later signed
status declarations mark a publication superseded, deprecated or withdrawn without mutating its identity.
Consumers authenticate checkpoint completeness, freshness and monotonicity; a valid old signature alone does not
establish current release status (ADR-06/16).

## Security Design {#security-design}

The protected assets are pinned definitions, produced bytes, signing identities, subject-bound evidence and
release authorization. The principal trust boundaries are the source fetch, runner/container, job transport,
publication/signing, registry retrieval and external evidence handoff boundaries shown above.

In v1 the producing workflow self-attests. Compromise of its protected ref or signing execution compromises that
claim; branch protection and code ownership are part of the trust model. Qualified release adds independent
reproduction and evidence authorities. Cryptographic validity in either lane does not eliminate compromise of an
authorized producer or signer.

| Threat | Control | Scope / residual risk |
|---|---|---|
| Catalog substitutes an input | Complete catalog admission, exact selection and pinned-input checks | Both lanes; source review still matters |
| Job transport or registry substitutes bytes | Re-derive exact subjects and verify immutable references | Both lanes; storage presence never authorizes use |
| Build code receives a credential | Fetch-only read credential; publish/OIDC capability introduced after build | v1 contract; wrapped phase isolation requires acceptance testing |
| Workflow identity is spoofed | Explicit identity/ref and issuer policy; reject PR identities for signing | v1; protects identity selection, not a compromised authorized workflow |
| Default branch or helper is compromised | Protected branch/environment and code ownership over generator, helper and signing code | Accepted v1 residual risk; no reproduction claim |
| Evidence is relabeled across lanes or roles | Typed tier and predicate validation; distinct build/qualification identities | v1 qualification remains proposed |
| A build defect supplies its own release proof | Independent reproduction, conformance and other authenticated gates | Qualified lane |
| Registry omits fresh withdrawal status | Authenticated checkpoints, trusted time and anti-rollback state | Qualified lane; v1 revocation does not provide freshness |
| Offline trust root is substituted | Pinned trust snapshot and offline inclusion proof | Qualified air-gap contract |
| Mutable tag selects different bytes | Digest-first consumption; proposed immutable release tags and restricted channel update | v1 tag concurrency/registry policy requires acceptance |
| Secrets escape through tools or logs | Referenced credentials, private signer config and bounded process environment | Both lanes under their admitted adapters |

ADR-18 §8's event policy is the admission contract for production rendering:

| Event | Permitted work | Credentials |
|---|---|---|
| Fork pull request | Regeneration/schema checks | None |
| In-repository pull request | Build and package | Read-only credential on fetch steps; no publish or OIDC access |
| Default-branch push / manual dispatch on default ref | Publish, sign, attest and verify in a protected environment | Phase-scoped registry and OIDC access |
| Explicitly allowed branch manual dispatch | Full publication after branch-policy admission | Same scoped credentials; exact workflow identity |
| Development Environment branch manual dispatch | Unsigned build-only, or full signed development including admitted native disks | Separate development environments, phase-scoped dev registry credentials and development workflow identity; OIDC only for signing/attestation |
| Git tag | No v1 signing trigger | No signing authorization from the tag |

Generated Run workflows are manual-only. Production admits the default branch and optional exact branch
exceptions in `Environment.githubDispatchBranches`; publication also requires deployment-environment and
signing-identity policies that admit the selected workflow ref. Other production branches and tag/PR refs remain closed.
Development admits branch dispatch and supports the same native ARC route only with its explicit signed
publication contract. Generic hosted runners retain bootstrap, source retrieval, publication, signing and
finalization. The development account must lack production-package write/admin access; namespace names
cannot enforce provider ACLs. Unsigned development cancels superseded Runs and retains transfers for one day.
Signed development and production remain non-canceling with seven-day transfers; final Run records retain
seven days and disk diagnostics one day. The dispatch-frozen multi-source candidate instead retains every
generated upload for 14 days, including frozen inputs, helpers, carriers, Run records, handoffs, qualification
outcomes and diagnostics. Development registry packages are isolated per run attempt and
become cleanup candidates only with internal visibility, after completion and 24 hours of inactivity.
A default-branch-only owner rechecks authenticated provider metadata before whole-package deletion;
it never executes branch artifacts.
Expired transfers or a development retry require a complete attempt; cancellation can prevent finalization.
These are contract-tested behaviors pending external execution, access-policy and deletion evidence.
Repository Merge Gate checks both producer bundles and the qualification pair for PR drift.

A renderer unable to express the required guards must reject the affected lane. This table states the contract;
it is not proof that an unexercised workflow or the proposed fused job already enforces it in production.

Public transparency logs permanently disclose organization, repository, workflow identity and artifact digests.
Product-security sign-off is required before the first signed run containing NVKE bytes. Qualification evidence
uses a separate identity; consumers must enforce the appropriate role as well as cryptographic validity.

## Test Automation {#test-automation}

Validation is organized around architectural boundaries rather than package counts. The table states the acceptance strategy, including uncompleted exercises.

| Boundary | Contract checks | External acceptance |
|---|---|---|
| Definition → identity | Canonical corpus, direct-selection, retired-topology and exact output-membership negatives, differential identity tests | Independent-language canonical corpus |
| Plan → generated execution | Graph validation, unsupported-lane errors, byte-exact drift checks; opt-in named production runtime Plans preserve the complete reviewed workflow/action and Environment contract | Exact frozen invocation bundle executed by the target provider |
| Producer → artifact | Observed subject binding, substitution and malformed-record negatives | Pinned source build on the intended runtime |
| Artifact → SBOM | Subject/index binding and deterministic documents | Inspect generated evidence for the scoped real artifacts |
| Publication → verification | Subject mismatch, mode/policy mismatch, missing evidence | Live keyless round trip and independent cosign-only verification |
| v1 qualification/release | Planned verdict, signer separation, immutable-tag and re-run tests | M3 negatives and M4 interrupted/concurrent-run exercises |
| Qualified authority | Profile/receipt substitution, status rollback, incomplete closure | Two-machine reproduction, live/offline trust, registry and air-gap exercises |
| Execution lifecycle | Context cancellation and resource-bound negatives | Stop/join and cleanup on real Linux runners |

Repository changes use the proportionate completion gate and the full release-blocking checks before claiming
repository-wide completion: format, unit and race tests, vet, lint, shellcheck and diff checks. Linux authority
paths require Linux evidence. A green contract suite does not establish service interoperability or milestone
acceptance; the dated execution records remain separate.

## Other Design Considerations {#other-design-considerations}

### Resource Limits {#resource-limits}

Compilation is dominated by catalog size and graph cardinality. Execution is dominated by producer working sets,
package construction and artifact transport. Reads and subprocesses must be bounded, but a bounded reader alone
does not establish that a large-image workflow fits a hosted runner.

For the live disk group, capacity planning must include materialized sources, toolchains, build scratch, produced
image, package representation and bounded guest-report transport that coexist. Keeping packaging with
the producer preserves live ownership; it does not remove these storage requirements. Separate hosted jobs must
also budget retained carriers, extracted inputs and publication or verification temporaries. Restoration
hashes extraction and rechecks the same held carrier before publishing, avoiding a full tar snapshot.
Evidence attestation consumes the private preparation and moves unchanged payload blobs into the final layout
after preparing the signed evidence. Thus restoration retains a carrier plus extracted payload, and outgoing
packing retains the final payload plus its carrier; attestation introduces no extra unchanged payload copy.
Failure after attestation claims the preparation requires restore/build retry (ADR-20 §6). These local
lifetimes do not bound provider ZIP handling, other coexisting files or later registry-fetched verification
snapshots, and no measured hosted capacity or duration target is claimed.

Runner requirements are modeled with a generic per-step request, not as builder-specific metadata. Minimum CPU,
memory and ephemeral storage, eligible host platforms, typed host capabilities, and an executor wall-time budget
form the reusable shape. Host platform is distinct from target/toolchain platform, and build network remains an
existing IR semantic. The currently admitted authoring path is a producer-authored from-source build: its request
is bound catalog → build IR → Plan but excluded from build identity. Other node kinds reject the field until
their compiler projections exist. A present empty request is invalid; zero leaves an individual resource or
timeout unconstrained.

An Environment can declare a canonical inventory of named execution classes. Each class owns one unique route,
host platform, resource capacity, exposed capabilities, and timeout ceiling. Compilation filters every hard
request, prefers classes that expose requested preferred capabilities, breaks remaining ties by canonical class
name, and records the complete selected binding in the full IR and Plan. Plan validation recomputes that result
from the exact Environment inventory, so a substituted class, capability resolution, or route is pipeline drift.
These planning declarations affect Environment and Plan identity but remain outside build identity.

Execution classes are not runtime evidence. The Linux diagnostic helper observes host platform,
cgroup-capped CPU/memory, workspace capacity and KVM without authorizing execution. Separate local
VM admission binds the exact Plan/node/request/class to current observations, retains workspace and
selected KVM handles for one deadline-scoped callback, re-observes capacity before work and closes all
handles. CPU is capped by affinity and cgroup ancestry; memory by availability and cgroup headroom.
These are current-availability checks, not resource reservations or provider allocation proof.

The direct-Packer driver for plain or explicitly public-bootstrap disks consumes that capability. Its run-owned resolver binds source,
Plan, runtime/daemon and already-local pinned native toolchain before mutation. It transports an
authenticated input archive into private named volumes, mounts consumer inputs read-only, fixes the
execution environment, validates one exact Packer selector and returns one held QCOW2. It performs no
image pull or plugin initialization during production. Preparation/validation remain offline; build
networking requires separate Environment authorization. Default bridge networking exposes the host
gateway and peers as well as outbound access, so it is not an egress-only firewall.

A narrow root extraction stage authenticates input bytes and assigns volume ownership with only the
required ownership/filesystem capabilities. Consumer execution uses the invoking host UID/GID. The local
adapter does not supply subordinate identities or user-namespace remapping; an escaped consumer would
retain that user's host access. Qualified execution therefore needs a stronger authenticated boundary.
The native ARC policy instead explicitly trusts the operator's ephemeral runner/daemon, enforces current
native capacity/KVM admission and bounds the complete group. Its fixed access bootstrap may change a
host-backed/shared KVM device's permissions beyond the job; an ephemeral runner alone does not establish
exclusive ownership of that device. The operator accepts this behavior for the native route. It does not
establish SLSA Build L3 isolation or qualified execution, and producer identity and the selected evidence
lane remain unchanged. The separately authored OS-validation preflight remains read-only.
Source, registry-write and OIDC credentials
remain outside producer jobs. Internal toolchain pulls use a separate read-only preparation step whose
temporary credential configuration is removed before source/producer execution.

The retained KVM descriptor proves availability during the callback, not consumption by QEMU. Docker's
fixed device projection additionally checks kernel boot identity and device numbers. Command/Make,
secret-valued encrypted-disk, general hosted and qualified VM adapters remain closed. Public-bootstrap FDE
admits raw retention and native build-provenance or guest-inventory publication; independent encrypted inspection and qualified publication remain
unavailable. Arbitrary devices, nested
virtualization, NUMA, accelerators and additional provider-specific lowering are deferred. In-process
cleanup owns success, failure and cancellation; authenticated orphan recovery after hard process/host
failure is also deferred. ADR-10/18 own the detailed admission and driver contracts.

Produced-artifact size remains an artifact and transport budget.

### High Availability {#high-availability}

NVKR is a batch tool, so it does not need an always-running control plane. Successful production still depends on
retrievable inputs, CI capacity, registry writes/reads and identity services. Already published artifacts depend
on registry/evidence retention for later verification. An unavailable dependency causes a failed or bounded-out
operation; it cannot turn verification into an optional step.

Any future qualified offline lifecycle would require a retained authenticated closure (ADR-15); no air-gap
implementation is retained. The networked v1 lane has no offline availability claim. Partial remote writes and recovery are covered above.

### Scalability {#scalability}

Graph dependencies expose independent work for scheduling, but realized parallelism depends on the executor and
provider quotas. Job-per-component transport trades scheduling flexibility for storage and transfer cost. The
proposed wrapped job makes the opposite tradeoff for large artifacts. A composed release references member
identities rather than rebuilding those members merely to describe the composition.

Incremental equality identifies candidates for reuse. Required named outputs remain independent even when their
Build Digests match; no cross-output execution or evidence reuse is authorized by digest equality. Qualified
reuse requires prior authenticated evidence rebound to the current policy and member; unused incremental and
rollback helpers are removed and those workflows remain deferred (ADR-16). ADR-30 designs
pipeline-attested cross-Run reuse of complete named outputs: a Plan-derived key binding output, build inputs,
toolchain profile, platform, evidence set, lane, origin and signer policy; untrusted discovery; owner-issued
acceptance; and a `reused` Run origin that retains original provenance instead of claiming current execution.
One frozen decision set serves every execution partition. It is not implemented. v1 production acceptance retains its AMD64 floor. Additional ARM64 candidate outputs remain mandatory
when selected by the Definition. Maintained NVKE inputs select guest inventory for both native architectures,
including FDE. This producer report does not establish final-filesystem equality or material correspondence
(ADR-13 §6). Hosted acceptance for the current implementation and organizational ratification remain separate.

### Quality-attribute scenarios

These scenarios make the design evaluable. Acceptance methods and unresolved parameters below are review targets,
not claims of measured service levels or newly approved requirements.

| Scenario | Expected response / acceptance measure | Parameter or decision still needed |
|---|---|---|
| Regenerate an unchanged definition | Zero missing, extra or divergent owned files | None for the invariant; fixture coverage follows the selected engine |
| Change only a registry destination | Same Build Digest; Environment and plan changes are explicit | Test the chosen Definition/Environment pair |
| Substitute artifact bytes before signing | Coded refusal and no successful signing result for the substituted subject | Real workflow negative beyond injected adapters |
| Cancel while external work blocks | Child/container work stops and is joined within the selected cleanup bound | Release engineering: deadline and Linux measurement |
| Build/package the largest scoped OS image | Peak disk/memory and transfer volume remain within the admitted runner budget | NVKE/build owner: representative size and scratch demand; CI owner: budget/headroom |
| Registry or signing service is unavailable | Finite failure; no successful verification or release claim | Service owner: timeout, retry budget and recovery procedure |
| Two runs attempt release publication | Immutable references remain stable; channel update has a defined winner | Release engineering: serialization/CAS, ordering and collision protocol |
| Investigate a partial publication after CI expiry | Recover the relevant plan/run/subject and remote-state evidence | Registry/CI owners: retention period and durable record location |

### Future Work {#future-work}

Open decisions are grouped by what they block. Owners below identify responsibilities to assign, not approvals
already obtained.

| Decision or acceptance gap | Responsible role | Blocks |
|---|---|---|
| Organizational ratification of the ADR set | Architecture owners (unassigned) | Organizational acceptance of the engineering baseline |
| Default-branch production/PR trigger exercises, source access and protected-environment policy | CI/release engineering and NVKE source owners | Remaining M1 acceptance beyond recorded manual candidate runs |
| Transparency disclosure approval, Fulcio/Rekor operations and deletion protection | Product security and service owners | Organizational approval and sustainable consumer verification |
| Native route approval, measured capacity envelope and independent full-payload disk consumption | NVKE build owner and CI engineering | NVKE acceptance beyond the scoped candidate delivery |
| `curatedBy` and aggregate SBOM curation edges | Catalog/build owners | Deferred curated composition binding beyond optional upstream metadata checks |
| M3 role policy and qualification implementation | Qualification owner | Build/evidence verdicts |
| M4 concurrency, partial-write reconciliation, tag and retention protocol | Release engineering and registry owner | Reliable repeated and interrupted release publication |
| Qualified provider observation, Nix, authority/discovery adapters and operational exercises | Qualified-lane module owners | Qualified production acceptance |
| Qualified helper-image admission | Execution/trust owners | Exact executable/runtime receipt protocol; image pin alone is insufficient |
| Deferred release registration transport | Registry/integration owners | Optional downstream discovery |
| Hosted acceptance of ADR-26 composite qualification; local rehearsal and member Release reuse | Release-engineering, catalog, qualification and result-reuse owners | Governed composite cutover and optional member Release reuse |
| ADR-27 pinned-tool producers, then AICR layout output (NVIDIA/aicr#3534) and layout import | Catalog, execution, evidence and release-engineering owners | Outputs rendered by released tools, starting with AICR bundles, without rebuilding the tool from source |
| ADR-28 multi-platform executables, then the AICR migration and the per-platform retrofits | Catalog, release-engineering, delivery and evidence owners | One tool source per release where [ADR-28 §1](adr/0028-multi-platform-executable-indexes.md#1-one-tool-source-declares-every-platform) admits it, and one image-index output per executable, consumable by standard OCI clients |
| ADR-29 observation owner, bounded access/log/field controls, host/package provider, downstream installation/boot records, and AICR import exception for inventory and collection | NVKR observation, AICR and downstream deployment owners, with operational owners unassigned | Standalone descriptive collection and supported exact chart/disk/package comparisons |

Qualified helper-image use remains unavailable until it satisfies ADR-07/18's executable/runtime admission.
Source bootstrap records only the identities that actually participated; delivery by image cannot imply
reproduction of helper bytes.

# Documentation Control {#documentation-control}

| Item | Description |
| :---- | :---- |
| Title | NVKR (NVIDIA Kubernetes Recipes) — Software Architecture and Design Document |
| Status | Draft |
| Revision | 2026-10-07 |
| Related ADRs | ADR-01…ADR-31 (`docs/adr/`) |
| Related acceptance documents | `docs/milestones.md` summarizes the roadmap; `docs/epics-v1-spec.md` owns product acceptance; ADRs own engineering contracts |
| Related surface | `docs/lifecycle.md` |
