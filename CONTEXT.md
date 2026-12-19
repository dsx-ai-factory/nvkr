# NVKR Domain Language

NVKR describes product outputs, records their production, and connects immutable artifacts to verifiable evidence.
The public lifecycle is Definition → Run → Release. Its six public objects are listed below; internal trust
vocabulary preserves the distinctions needed to authenticate them.

## Interface vocabulary

The CLI naming contract is [ADR-17](docs/adr/0017-cli-sdk-foundation-and-package-topology.md#cli-naming-and-compatibility).
`validate` means offline authored-input checks; `test` means suites against artifacts. Top-level `test` retains
`validate` as a deprecated alias for two minor releases. `inspect` describes one validated local object;
`verify` authenticates under consumer policy; `browse` explores Release metadata without payload checks.
`--output` selects an output name, `--out` a written path, `--format` an encoding, and `--output-format`
a Definition packaging format. `catalog list --output-type` instead filters producer emissions
(`host-package`, `oci-image`, `disk-image`, `raw`, or `tarball`). `--view` selects a projection. `--workspace` is scratch; `--run` selects a Run.

Renamed visible commands, flags, authored-file forms and SDK names retain their old forms for two minor
releases after the replacement ships. Hidden interfaces remain outside the naming cleanup. Authored files
converge on `apiVersion` plus `kind` and one current version; generated records retain `schemaVersion` and
their original bytes. These are migration rules; individual renames and decoder changes are staged separately.

## Public objects

**Definition**:
Authored product intent declaring named outputs, their exact catalog producers, target platforms and packaging
intent. An ordinary output directly selects components. Packaging intent may bind catalog-declared Helm image slots to named image outputs; the resulting digest is content, while its
deployment repository remains transport configuration. Catalog-owned digest representation
may retain the full OCI digest or supply SHA-256 hex to a template that owns the algorithm prefix;
this does not change the authenticated image identity or rewrite templates.
A composite Definition is a form of this object, not a seventh lifecycle object (below).
_Avoid_: Factory, FactoryDefinition, cluster definition

**Environment**:
Separately selected execution settings, required publication transports and namespace, credential references,
and signing identity policy. Container execution defaults to Docker; local Runs inherit the Environment
runtime and reject conflicting executable overrides before work. Podman is an explicit alternative.
Local execution may resolve a versioned build-only default instead of an authored Environment; the exact
policy bytes and digest are frozen with the Plan and Run. This grants no signing, publication or VM capability.
Selecting an unavailable transport fails before work; a supported sibling cannot
substitute for it. An explicit OCI representation selects construction before packaging and signing;
it changes Environment and Plan identity, not logical Build identity or existing publication bytes.
The GitHub platform-token publication profile admits private/internal packages by default; an explicit
public-visibility opt-in changes Environment and Plan identity. Private/internal publishing repositories
may initialize missing packages with fixed metadata alone, then authenticate package identity,
private/internal visibility, and link policy with the job token before payload access
(for `private` packages, a successful job-token read is treated as grant evidence under the assumed
`GITHUB_TOKEN` isolation, proving "granted to this repository", not "owned by it"; `internal` packages remain
admitted on ADR-20's enterprise-wide-read basis with no grant claim; absent or `null` links stay admitted
across seeding and later runs, while present non-private links fail closed),
retaining the publishing repository's initial ID
through confirmation and final admission. ADR-20 proposes accepting inherited access and package-admin
workflow authority for those repositories; NVKR does not verify Actions roles or inheritance.
Image access separately declares private and anonymous image roots and
an independent reader; publication namespaces grant no pull access. Unclassified GitHub execution images
fail admission. Exact source/location bindings preserve logical Build identity; measured local images and
native bundles retain separate source semantics. Prepared-image receipts are process-local runtime
observations binding an exact image subject, platform and runtime. Private consumers reauthenticate
prepared local bytes without another pull; a missing image requires scoped preparation again.
Declared-access GitHub Runs observe exact manifest/config availability with that reader after final
Plan validation and before producer fan-out, separately per runner placement. This point-in-time
observation grants no runtime or release authority and does not replace per-job pulls or byte checks.
Native hosted platform routes are explicit execution settings; they do not change logical Build identity
or prove provider allocation. An optional per-platform utility-container map keeps observation, SBOM and
packaging on each output's native platform; release authority remains on the default utility platform.
Tool releases are catalog-owned dependencies selected by purpose in the Definition, with one exact pin
per declared execution platform. Changing the scanner architecture changes its recorded SBOM digest,
not the logical producer Build Digest. GitHub action releases
are also catalog dependencies ([ADR-22](docs/adr/0022-catalog-pinning-and-the-lock-contract.md#github-action-dependencies)).
An explicit GitHub development setting selects branch dispatch. Signed development uses the same admitted
native disk and pipeline-attested stages with separate signer policy, credentials and disposable run-attempt
registry namespaces. Cleanup admits only internal-visibility packages in those namespaces.
Unsigned development remains static-unqualified. Neither setting grants production
acceptance, provider access or qualified evidence.
ADR-20's object-store publication configures required S3 destinations separately from producer identity.
It copies complete existing signed publications and original evidence through a generic byte transport.
An explicit local publication profile selects a literal-loopback registry and object stores and one fixed local
signer for local execution, on Linux except for a dry run; no generated engine accepts it, and its Plans and Runs stay
`unqualified-local-execution`. It grants no hosted, development, qualified or release authority
([ADR-18 §8](docs/adr/0018-pipeline-ir-and-ci-adapter-emission.md#local-publication-profile)).
_Avoid_: Delivery profile, component catalog, build identity

**Run**:
One execution attempt against frozen inputs and required outputs, recording progress, observed artifacts, evidence, and failures.
An opt-in host-native local Run records `partial` when its selected operations succeed. It retains the full
Plan identity and required outputs, records skipped operations, and has no content subject. It is never
`complete`, even if all outputs are observed, and cannot satisfy complete-Run consumers or be joined with
another host's partial Run. A native-only preview stays `pending` and creates no attempt.
Live progress and file-recorded inspection are descriptive views. Producer completion,
activity and terminal presentation do not establish retained output membership,
release verification or runtime health; the owning result and error remain separate.
_Avoid_: Plan, release, proof of qualification

**Artifact**:
Immutable bytes produced or acquired for delivery, such as an executable, image, chart, or packaged collection.
An explicit standard Helm profile preserves chart bytes while keeping NVKR membership and evidence in
separate subject-bound records; omitted representation preserves existing artifact identities.
_Avoid_: Producer, expected output, release

**OCI bundle**:
A generic archive artifact carrying a pinned producer's rendered files, including AICR deployment bundles.
A release-derived inventory bundle may instead be owned by a composite and describe named member outputs
after their packaging. Its declaration and composite attribution are identity-bound.
The OCI manifest identifies the output; the archive and its file inventory retain separate exact byte bindings.
Rendering and file integrity do not establish deployed dependency closure or hardware compatibility.
_Avoid_: Native Helm chart, container image, cluster topology, new lifecycle object

**Release**:
An immutable selection of artifacts and evidence accessible through one pinned reference, with an explicit evidence lane. Acceptance depends on the consumer's Verification Policy.
Metadata inspection can expose checked artifact/evidence membership without establishing payload integrity,
signature or policy acceptance.
Diagnostic output pulling additionally checks one selected output's complete payload closure and byte integrity
without establishing signature or policy acceptance.
A release description is a versioned, detached metadata view derived solely from a pinned publication;
it is not another lifecycle object or a verified Release. It retains every named artifact, platform and
bound source/evidence record, including aggregate image-index children. Source repository/commit belongs
to its exact evidence subject rather than one release-wide revision; a normalized component version is
not a Git tag. Consumers own deployment-role mapping, source compatibility and installation completeness.
Export needs no separate Plan, mapping or producer workspace. Publisher-declared qualification is distinct
from the description's metadata inspection scope, and the description adds no canonical identity.
Acquisition progress is provisional: loading entries and cached bytes cannot assert complete membership
or restore verification authority; the completed description still requires full metadata inspection.
_Avoid_: Bundle, mutable tag, clearance

**Verification Policy**:
Consumer-owned requirements defining the acceptance scope, identities, evidence, and lifecycle state required for a Release. Acceptance of build evidence does not establish full release qualification or clearance.
_Avoid_: Signing configuration, verification result, producer assertion

## Shared vocabulary

Use qualified names when a word has several meanings. The table lists common uses; the entries below define further terms.

| Word | Use | Meaning |
|---|---|---|
| Profile | Builder profile | A deferred signed description of the builder and its execution constraints. |
| Profile | Validation profile | Legacy `test --validation-config` diagnostic configuration; it does not select release acceptance policy. |
| Profile | Local publication profile | Environment settings for the bounded local publication contract. |
| Catalog | Component catalog | Pinned producer declarations selected by a Definition. |
| Catalog | Validator catalog | Suite registrations selected for diagnostic execution. |
| Bundle | Generated execution bundle | Provider files and their manifest carrying a Plan. |
| Bundle | Binary bundle | Executable files and installation metadata for an Artifact. |
| Bundle | OCI bundle | A delivered archive of producer-rendered files. |
| Bundle | Attestation bundle | A signature and its supporting verification material. |

### Output formats and producer output types

A Definition's output format names the delivered representation. A component's output type names what
its producer emits. They are separate choices: a `host-package` producer can supply an `executable` or
`apt-repository` output. `catalog list --output-type` filters producer output types.

| Definition output format | Internal Plan package kind |
|---|---|
| `executable` | `binary-bundle` |
| `oci` | `container-image` |
| `apt-repository` | `apt-repository` |
| `helm-oci` | `helm-oci` |
| `bundle-oci` | `bundle-oci` |
| `disk-image` | `disk-image` |
| `debian-package` | `debian-package` |

Release browsing uses the Definition words. Plan package kinds retain their existing bytes until the
Plan needs a new major version for another reason; vocabulary alone does not trigger a version bump.

### Build network request and admission

A component requests `none` or `default` build networking. The Environment separately admits producer
requests through `offline-only` or `producer-declared`; omission means `offline-only`.
`producer-declared` does not turn on networking for producers that request `none`. Source fetching and
builder-specific network enforcement retain their own contracts.

### Run stages

| Stage | Purpose |
|---|---|
| Plan | Resolve pinned producers and inspect the generated graph and required outputs. |
| Execute | Generate provider files or execute a local attempt. |
| Evidence | Check artifacts and run the admitted qualification workflow. |
| Records | List and inspect recorded attempts. |

These stages organize work within the Run object. They introduce no additional lifecycle objects or
acceptance claims.

## Definition and production relationships

**Composite Definition**:
A Definition form that names complete member Definitions by locator and exact `nvkr.definition` digest and
releases their named outputs through one Plan, Run and Release.
[ADR-26](docs/adr/0026-definition-composition.md) designs it and owns its
[merge rules](docs/adr/0026-definition-composition.md#3-merge-rules-exact-union-never-precedence) and
[member Release reuse](docs/adr/0026-definition-composition.md#6-reusing-already-published-member-releases-only-through-authenticated-acceptance-a-planned-follow-up);
units U1–U8, including complete-composite hosted qualification with independent policies, are implemented
and contract-tested.
The composite supplies all maintained NVKE production, development and floating-source nightly bundles.
The explicit ADR-26 U10 maintainer cutover supersedes the former retirement prerequisites; it does not
establish independent consumer acceptance or change member Build identities.
_Avoid_: Recipe, selection group, parent Release, association file, include

**Effective Definition**:
The derived ordinary Definition that composite admission produces by merging its members, with every output's
catalog locator rebased and its shared ordered catalog candidates preserved. It is an internal record,
recorded by digest in the composite's Plan; it is never authored or selected as input.
_Avoid_: Flattened file, combined candidate, authored Definition

**Declared variant**:
A composite Definition's explicit permission for named members to select different effective producers of
one component. ADR-26 binds it into the composite identity and composition record; any cross-member
producer divergence it does not cover fails compilation.
_Avoid_: Override, pin exception, allowlist

**Named output**:
A Definition's declaration of exact selected producers, concrete target platform or explicit aggregate image
platform set, and the artifact format they must produce. Each named output is an independent required use, even when two outputs share a Build Digest.
_Avoid_: Observed artifact, delivery route

**Release inventory producer**:
An in-process catalog `release-inventory` component that emits a file from authenticated named chart/image
packages in the same Run. Its logical identity binds the schema, publication prefix, inventory names,
exact output names, kinds and Build identities. Runtime package digests enter the payload and provenance.
Ordinary composite-owned outputs select the root and its complete material closure. The standalone
inventory remains a required signed Release member, packaged at `artifacts/inventory.yaml` in gzip tar.
Its JSON manifest binds the preserved file digest for metadata inspection; payload inspection recomputes
that digest from the exact archive. The archive does not enter public metadata carriers.
Saved producer-less records retain their original meaning; current authoring rejects that syntax.
[ADR-34](docs/adr/0034-management-cluster-bundle-inputs.md) also defines implemented catalog-file capture and nested
material staging for consuming tools.
_Avoid_: Release readback, unsigned description, source producer

**Management-cluster bundle**:
A designed reference-only AICR bundle, with product-owned recipes and configs beside the producer catalog.
AICR owns selection and rendering; NVKR's implemented name/kind checks do not prove selected-component coverage.
Its inventory binds the publication namespace; image references name one index covering both native Linux
architectures, except for ADR-34's three explicitly allowed Temporal 0.74.0 image tags.
Those tags do not authenticate deployed image bytes. The toolchain is built inside the Run,
and AICR executes offline without credentials.
The Run's registry reader and publication writer are separate from downstream install credentials. Values
may name Secrets but never contain their values. Chart archive verification and installation are downstream.
File capture, staging, inventory production and name/kind checks are implemented.
The Run-built runtime route has local ARM64 execution evidence. Both production and nightly Release
Plans select `management-seed-provisioned` and `management-site-capnico`. The seed uses NVKE's
PostgreSQL chart 0.1.2 separately from the site's Bitnami chart. Plan selection does not establish
publication or installation.
_Avoid_: Installation schema, vendored dependencies, cluster acceptance, seventh lifecycle object

**Disk-image output**:
A named output containing exactly one disk-producing catalog root plus every explicitly selected component in
that root's material closure. The disk format and encryption metadata describe the delivered bytes independently
of the builder that produces them.
An explicitly public bootstrap FDE disk can be retained diagnostically or published with build-provenance
or guest-inventory evidence. Neither grants independent final-filesystem inspection, reproduction or deployed confidentiality claims.
TPM keyslot enrollment does not rotate the volume key shared by clones of that disk.
_Avoid_: Container image, builder type, running node

**Aggregate OS producer**:
A catalog producer that emits one baked disk containing several stack layers. Embedded components retain
their own material identities and evidence relationships; one disk does not establish independent production
or verification of those layers. Reproduced or digest-verified inputs do not establish exact-byte reproduction
for the aggregate disk. Compiler-only disk lowering grants no execution or evidence capability.
_Avoid_: Independent layer outputs, qualified release evidence

**Required output slot**:
A frozen requirement established from resolved intent before execution and later matched to observed artifact
bytes for the exact named output and target. A successful sibling cannot satisfy it through digest equality.
_Avoid_: Successful output, observed inventory

**Result reuse**:
Satisfying a required output slot with a complete, previously published output of the same name after the owning
module authenticates it under the current policy. Discovery only finds candidates; an acceptance receipt binds
the output into the current Run as reused, with its original origin and provenance.
[ADR-30](docs/adr/0030-authenticated-result-reuse.md) designs the pipeline-attested contract; it is not implemented.
_Avoid_: Cache hit, Build Digest match, skipped job, sibling reuse

**Generated build graph**:
The compiler-derived build or acquisition closure for one output's exact producer selection, target and pins.
It is validated as a complete executable graph before its logical identity is projected.
_Avoid_: Authored selection group, artifact, release

**Build Digest**:
The typed identity of a generated build graph's transport-independent logical content under `nvkr.build`.
Output names and execution settings are bound by their
owning records and excluded from ordinary producer identity. Release-derived outputs use the distinct
tagged derivation projection under the same typed family (ADR-20), including the publication prefix. Equal Build Digests do not merge required output uses or their evidence.
`nvkr.recipe` is reserved and never minted. Historical `nkd.recipe` signed bytes are not renamed or converted.
_Avoid_: Artifact digest, graph-file hash

**Target platform**:
The concrete platform for an output's bytes, currently `linux/amd64` or `linux/arm64`. Catalog support and pin
selection must admit it explicitly, independently of the host on which a producer executes.
_Avoid_: Host platform, query criterion

**Execution plan**:
The complete generated closure of admitted Definition and Environment values, independently required outputs,
packaging, routes and executable dependencies for a Run. Producer operations reference the single executable
build instruction; observations are recorded separately. There is no authored compiler-handoff document.
Readable views, linked graph exports and semantic comparisons describe the validated Plan; they do not replace
its canonical identity bytes or grant execution or evidence authority. GitHub bundle storage splits
the Plan into a per-bundle index and shared frozen records and command files under
[ADR-21's storage contract](docs/adr/0021-generated-pipeline-maintenance-and-lifecycle.md#1-the-emitted-pipeline-is-a-generated-artifact-not-an-owned-scaffold).
The loader reconstructs the same canonical bytes before execution. Shared Plan records use stable names;
environment bindings live in per-bundle targets records. ADR-21's accepted storage contract defines
path/mode ownership, recomputed Plan identity and byte-exact generation on the merge-group tree;
legacy manifests retain checksum checks. Updating a shared record coordinates all its owners.
Descriptive navigation is produced on demand and retained by the merge gate; the committed navigation
index is removed. Navigation grants no execution authority. ADR-21 records implementation status and rollout.
Compact packed carriers intern repeated build catalogs and expand to the unchanged canonical Plan.
Plan and Build identities use those expanded bytes; canonical exports remain unchanged.
An opted-in dispatch-frozen Plan records an explicit repository/main allowlist's exact
commits, trees and source timestamps together with captured authored inputs. Workers,
retries and qualification reuse that selection; independent dependency and toolchain pins
remain fixed. The record is descriptive until authenticated through its producing invocation.
_Avoid_: Authored definition, execution observation

**Source preparation**:
The pinned transformation of an acquired source into a **prepared source**: its tracked tree, explicitly
declared child materials and ordered authenticated source patches. A **gitlink** is the parent Git tree's
reference to an exact child commit. Pinned-submodule preparation acquires each **child material** independently
and verifies its repository, commit and tree against the parent's declaration and gitlink; nested children
repeat this contract. The **preparation identity** binds child paths, commit/tree pins and ordered patch bytes.
Symlink **link text** is the exact stored target string, including absolute or dangling targets; preserving it
grants no permission to follow it. Source preparation is an internal source-input operation, separate from
runtime-image preparation and publication, and introduces no public lifecycle object.
_Avoid_: Recursive submodule update, release preparation, source-path authority

**Generated execution bundle**:
The exact generated files and commit manifest that carry an execution plan to a selected execution engine.
GitHub uses hosted workflow identity; Tekton uses ADR-18's explicit cluster-authenticated execution and
independent signer keys. No separate qualified renderer or authored transport-plan model is retained.
The GitLab ordinary unsigned profile uses explicit native runner policy and authenticates current jobs and
original artifact carriers through its selected provider API. Its complete Plan, required outputs and shared
lifecycle owners remain unchanged; provider authentication grants no signing or stronger evidence lane.
Its generated namespace is fixed and separate from the operator-owned root, which may include the generated file alone
or run it as a self-contained child through one bridge alongside repository jobs.
The profile selects a deterministic network-fetch owner for each exact repository URL, commit and tree,
and a prepared-closure owner for each additional vendor specification and native platform.
Consumers verify the owners' bounded same-Run artifacts against the Plan and fail closed if they are
unavailable or invalid, without changing producer identities or Build Digests.
Its disk route covers native QCOW2 build and observation on protected runners for protected refs.
Route-level KVM checks apply only to required-KVM builds; local VM admission enforces the resolved execution
binding, including KVM enabled by a preferred build's selected class.
ADR-18 §1 proposes an ADR-36 Run handle read for one named disk from a completed Run. It would run in an operator-owned job
in the generated child's immediate parent, after the bridge succeeds. Fresh provider and byte checks would bind the
complete Run and attempt, Plan, output name, original producer result, platform, raw digest, and size. This is
unimplemented and unsigned `static-unqualified`. Existing carriers and Run metadata provide no public handoff
today. ADR-18 §1 refuses disk publication; ADR-20 §2 defers OCI disk publication and keeps `release pull` restricted to publications. ADR-21 owns the
proposed parent seam, and ADR-19 leaves changed media bytes and their acceptance downstream. This read is separate
from the Run-built runtime proposal in PR #960 and transfers no live runtime receipt or release authority.
Maintained native NVKE disk producers declare a 359-minute VM deadline under their unchanged
360-minute execution-class ceiling (ADR-18 §3). Boot, identity, sysconfig, image inputs and the AMD64
patched installer each declare a 1,800-second allowance. Timed ARC builds bind to a platform-matched
execution class; the local Run owner enforces the same declared limit. The AMD64 helper requires
1,349 minutes and the development job 1,410 minutes, including all 61 minutes of staging and other
reserves. ARM64 retains the patched-installer hour: its helper/job totals are 1,379/1,440 minutes.
In the AMD64 FDE disk job of [main pipeline run 49368701676](https://github.com/dsx-ai-factory/nvkr/actions/runs/49368701676) (2026-12-14), builds and acquires took about 11 minutes,
and source fetches plus the internal runtime about 8 more: 19 minutes total, with no non-VM step over 189 seconds.
The VM producer took 1,474 seconds. The run predates boot and identity, so measured only sysconfig (33 seconds),
image inputs (78 seconds) and the patched installer (90 seconds) of the five declared producers. This supports the
allowance choice (ADR-18 §3); beyond the run cited above, it does not establish hosted completion or capacity. The one-minute VM deadline
reduction also affects local selections of those recipes.
The GitHub entry workflow, Plan and shared composite templates share one ownership manifest and
byte-exact drift gate. Actions expose fixed semantic interfaces for Plan operations; grouped work repeats those
interfaces without generating group-size or output-count variants. Named invocation parameters are recomputed
from the admitted Plan at runtime and are not committed or transported as a separate file. Identical admitted step sequences can share descriptive YAML aliases;
expansion preserves independent job parameters, policies and exact result membership. Every job retains its
ID, runner, timeout, permissions and condition. Redundant scheduling edges may be
removed while preserving the prerequisite closure.
Large finalizers collect the exact original per-job results through fixed, bounded diagnostic buckets;
collector success never substitutes for producer success. Neither scripts supplied as data nor separately
authored lifecycle inputs are admitted.
Execution partitioning is a fallback the Environment permits. When the flat workflow exceeds a provider
size limit, it moves original jobs into bounded same-commit worker workflows under the same
manifest; [ADR-18 §8](docs/adr/0018-pipeline-ir-and-ci-adapter-emission.md#8-pipeline-attested-generation-and-credential-admission)
owns which jobs stay in the entry workflow and the proposed signer migration. A partition is generated
scheduling structure, not a Definition, Run or Release, and never follows composite member
boundaries. It forwards original
job results to the single finalizer; it does not authorize artifact acceptance. The complete Plan and required
output set remain shared. The provider-independent execution graph owns membership, dependency conditions,
partition validation and exact outcome accounting; adapters project this internal structure. Qualification and full-product
failure/cancellation recovery remain unproven.
Production and development partial retries may transport retained same-Run artifacts from earlier attempts while preserving
their original source bindings. Same-name candidates are bounded and authenticated before selecting the
newest source attempt, with ties rejected. Transport admission does not replace consumer evidence or completeness checks;
explicit cross-Run transfers remain exact-attempt. Qualification independently checks original source attempts.
The workflow can remain byte-identical across routine pin updates when scheduling, labels/interfaces and
visible policy and required inline action pins stay unchanged. Stable provider scheduling keys do not replace exact executable Plan IDs;
the complete bundle still requires regeneration and checking.
Edit locality preserves ordinary output jobs when an independent output is added; shared source selection
and image publication batches can change membership. A GitHub job is one authority class on one runner,
normally for one Build target or publication route. Eligible non-owner source fetches, build,
observation, SBOM and packaging may share a producer job. Shared source owners always run in source-only
jobs before producer work. Attestation, publication, signing and remote
verification share a release job with step-scoped credentials. An operation joins a job only when it adds
no prerequisite, except bounded single-platform image publication batches and same-target source-fetch groups.
Image batches admit acyclic cross-output dependencies and at most two output routes per batch.
Source-fetch groups may combine acyclic dependencies on different source owners; the job waits for all
those owners and shares their failure coupling. Each image operation retains its timeout, evidence, signing and credential scope.
Same-Run source seeds share exact repository/commit/tree acquisition and matching vendor/platform closures;
every consumer still authenticates its own inputs and waits for the selected owner's vendor operation. Shared source owners finish before producer work.
A shared pinned root tool may be an additional prerequisite for a job,
which waits for its acquisition and restoration first. Required aggregate accounting changes,
and an identical YAML anchor may gain an earlier owner without changing expanded execution. The current Plan determines this projection; previous
generated files do not supply scheduling state.
Until the [accepted destination-staging migration](docs/adr/0018-pipeline-ir-and-ci-adapter-emission.md) replaces these edges,
the implemented payload-carrier and credential rules below apply.
Payload carriers default to an unlinked private/internal GHCR package with separate storage credentials.
The opt-in `githubCarrier: platform-token-v1` uses the job token with a private/internal
publishing repository and a private/internal carrier readable by that job token (for `private` packages, the
read is treated as grant evidence under the assumed `GITHUB_TOKEN` isolation, proving "granted to this
repository", not "owned by it"; `internal` packages remain admitted on ADR-20's
enterprise-wide-read basis with no grant claim, and present non-private links fail closed). Uploads may initialize a missing
carrier with fixed metadata and confirm that policy before payload access; downloads never seed.
It grants job-level package permissions
to every job that uploads or downloads carriers, including bootstrap and producer jobs, retains all identity
and integrity checks, and has no hosted support claim pending proof.
Actions stores their JSON locators and separately validated metadata records with exact schemas and file
inventories. Metadata delivery uses workflow identity, preserves exact bytes and grants no release authority.
Unknown/mixed contents remain private; control layouts cannot carry output payload blobs.
Carrier and GHCR publication admission use the automatic repository token for source metadata separately
from package operations. The dedicated profile uses independent package credentials; the opted-in
carrier uses the same job token for both. Neither admission path adds a token to producer execution.
Native build-only disk bundles can retain raw outputs and a static-unqualified Run without producing a Release.
Development and production use separate fixed bundle layouts selected by their Environment, with the same
compiler and independent ownership manifests. A development bundle is not a release authorization.
_Avoid_: Release, binary bundle, editable workflow scaffold

**Catalog maintenance candidate**:
A review-only lock and regenerated execution-bundle change under explicit source-selection constraints.
Static checks and optional complete local diagnostic execution precede candidate handoff; neither is release
acceptance. Scheduling and source-role alignment are operational policy, not additional lifecycle objects.
An explicit catalog family coordinates named source roles, producer copies and generated consumers within
that policy. Equal repository URLs or commits do not enroll other cohorts; preparation and rollback do not
confer execution or release authority.
_Avoid_: Release, qualified reproduction, automatic promotion

**Runnable OCI image index**:
An Artifact representation: a standard OCI index selecting exact native child image manifests by explicit platform. Its blob digest is
separate from each child's identity and from logical Build identity. Delivery can hold and verify its byte
closure. [ADR-11](docs/adr/0011-composition-and-resolution-semantics.md#2-generated-closure-and-identity) owns
the named output's platform set and aggregate logical Build identity;
[ADR-20](docs/adr/0020-artifact-publication-and-target-configuration.md#runnable-image-indexes--pipeline-attested-lifecycle-integration)
owns its child membership and publication.
_Avoid_: Release publication root, native image manifest, qualification receipt

**Binary bundle**:
An Artifact format containing exact executable files and their installation metadata.
_Avoid_: Release, arbitrary archive

**Executable image index**:
An Artifact format for an executable output that declares a `platforms` set: a standard OCI image index over
minimal per-platform images. Defined in [ADR-28](docs/adr/0028-multi-platform-executable-indexes.md), which
owns its [aggregate identity](docs/adr/0028-multi-platform-executable-indexes.md#5-aggregate-identity) and
[child image contents](docs/adr/0028-multi-platform-executable-indexes.md#6-publication-a-standard-image-index-over-minimal-per-platform-images).
Platform-set admission, compilation, held packaging, publication, consumption and hosted qualification are
implemented and contract-tested; local diagnostic and validation consumers that select a native executable
remain deferred. Hosted acceptance remains unexercised. That contract includes descriptive
OCI identity and binary-type annotations. A child with one executable also names its layer path; a
multi-executable child names none. The signed file record lists every file. Publication binds each child's
sorted selected executable names separately in signed output metadata. Consumers must use that authenticated
selection as their expected description; they cannot infer it from file modes or the OCI bytes.
Annotations change OCI bytes, not the logical Build Digest, and grant no authority before authentication.
_Avoid_: Runnable OCI image index, binary bundle, upstream-published image

**Debian package**:
An Artifact format (`debian-package`) containing one raw Debian archive from an explicitly selected source
producer. The same package bytes can be supplied as an OS build material. Local retention does not establish
installation or runtime acceptance.
_Avoid_: APT repository, installed package, builder type

**Object-store publication**:
A required immutable copy of a complete original signed publication and its artifact/evidence closure.
S3 is the first provider. The transport inventory locates original bytes and proof bundles; consumer policy
and complete verification establish acceptance. It changes neither Build identity nor the original signature
subject and grants no destination authorization, boot, installation or qualification claim.
_Avoid_: New signed release, successful upload flag, mutable channel, atomic bucket transaction

**Selective boot-asset publication**:
Opt-in copy of named QCOW2/EFI bytes and original proofs, with complete OCI Release membership and separate preliminary, completion and selected-artifact receipts. Core APIs and the generated GitHub route are implemented; external acceptance remains deferred. [ADR-20](docs/adr/0020-artifact-publication-and-target-configuration.md#selective-boot-asset-publication-and-machineimage-binding) owns the contract.
_Avoid_: Partial mirror success, new Release, checksum as membership

**MachineImage render artifact**:
Proposed signed CR artifact for declared disk/architecture/destination pairs. The NVKE catalog owns a separate Go module/template candidate validated against the CRD from pinned NVKE source; NVKR's root module stays agnostic. Production rendering remains unavailable pending authenticated integration and boot acceptance. Its own Build includes byte-affecting serving configuration; its eventual aggregate/content/inventory digests are excluded. Downstream NVKE owns deployment; the artifact grants no registration, placement or disk-selection authority.
_Avoid_: Final Release root, selected-verification receipt, installed machine

## Evidence and authority

**External test producer**:
An external implementation or NVKR-supplied diagnostic adapter providing original reports and descriptive
metadata, distinct from a Component producer that builds delivery artifacts. Lane: none (descriptive); [ADR-16 §6](docs/adr/0016-release-gates-and-digest-first-selection.md#6-passive-external-qualification-handoff--deferred-producer-protocol)
owns its execution and authority boundary.
_Avoid_: Component producer, qualified verifier, conformance receipt

**Validation profile**:
The legacy `test --validation-config` diagnostic configuration selecting a product publication or complete local Run
and named check instances with separate suite/harness protocols and configuration. Tools are independently selected exact members
of catalog-produced executable outputs. For published sources, source and tools policy paths reference the existing
qualification-policy format for artifact authentication; the profile does not replace those policies.
Local sources select a Run workspace and do not accept publication references or source-policy paths.
Top-level `test` runs diagnostics, whereas `definition validate` checks static authored-input shape.
Outputs remain descriptive and cannot authorize qualification or promotion.
_Avoid_: Recipe, test dispatcher framework, verification policy

**Validation plan**:
A descriptive list of targets for one published release, produced by `release validation-plan` from the planners an
authored directory lists. The release is read under a policy that authenticates its signed root. Each target names an
executor and the inputs it takes. A plan carries no qualification authority and is distinct from the build Plan.
_Avoid_: Run plan, qualification plan, test verdict

**Target**:
One entry of a validation plan, run as its own workflow job. Its inputs list every component the executor is
given, each resolved to a version, a registry reference (digest-pinned when it comes from the release) or a served URL, and an origin.
_Avoid_: Profile, stream, check

**Planner**:
A compiled, built-in implementation that turns a published release and its own configuration into targets.
It runs nothing and claims no authority. The set is closed and is not a plugin mechanism.
_Avoid_: Adapter, strategy, validator

**Executor**:
The workflow job that runs a target's inputs. It is named by a planners entry and is not NVKR code.
_Avoid_: Planner, harness

**Provenance description**:
A generated account of each output's producers, native children, members and supporting evidence.
Local Runs implement v1 and share producer facts with the SBOM writer.
[ADR-36](docs/adr/0036-run-and-release-provenance-description.md) proposes binding the description
to a signed Release root. Reading a description does not verify the payload.
_Avoid_: SLSA predicate, provenance index, artifact receipt

**Test input record**:
Today every complete local Run writes `test-inputs.json` describing its named outputs and their producers.
The planned form omits observations. Lifecycle checks the completed form against the replayed Plan and
verified bytes. The record grants no access to those bytes and carries no qualification authority.
Lifecycle adapts the record in memory without rewriting older Runs. For an index, only shared producer facts survive.
_Avoid_: Validation plan, test result, artifact receipt

**Validator catalog**:
A directory of validator registrations, organized as `{repository}/{suite-group}/{suite}.yaml`, separate from
the producer catalog. Each registration describes one suite as a container command: its input roles, test
origin, execution image and requirements. [ADR-24](docs/adr/0024-imported-validator-catalog.md) selects
suites by ID or parent path and binds them to outputs of a completed Run; `validators run` executes them.
Existing legacy validation routes retain their separate admission and capture contracts.
_Avoid_: Producer catalog, upstream test implementation, executable plugin, qualification policy

**TestEnvironment**:
Diagnostic execution configuration declaring the provider, capabilities, credential bindings and permitted
network available to one validation invocation; the built-in `local` environment provides Docker. Distinct
from the lifecycle Environment and Build identity ([ADR-24 §5](docs/adr/0024-imported-validator-catalog.md#5-admit-one-testenvironment-per-invocation)).
_Avoid_: Environment, runner, provider credentials

**Suite parameter**:
Implemented; acceptance pending: a run-scoped value a suite reads, declared by name in its own validator
registration with an optional default and supplied per invocation with `--parameters <name>=<value>`. NVKR checks
the name, size and printable text and records the value; the suite owns its meaning. Never a credential
([ADR-24 §3](docs/adr/0024-imported-validator-catalog.md#3-select-suites-and-bind-them-to-a-completed-run)).
_Avoid_: Capability, property, environment variable

**Cluster observation**:
A scoped, time-bounded record of discovered cluster facts, their sources and collection gaps. Raw AICR
Snapshot inputs are distinct from this NVKR observation. Information gathering does not require a build
baseline or test run. Lane none: unsigned and descriptive. Defined in
[ADR-29](docs/adr/0029-cluster-observation-and-artifact-attribution.md). The snapshot reader, bounded live
read client and `nvkr observe` operator command are implemented and contract-tested. The comparison and
command extension was accepted by njhensley (2026-12-09); no real-cluster acceptance is recorded.
Local inputs and the destination are admitted before Release authentication. The live target is retained
through collection. Client-go is allowed in the release CLI, with oauth2 only through client-go;
the cloud SDK stays excluded.
_Avoid_: Artifact comparison, authored lifecycle object, complete host attestation, test verdict

**Artifact comparison**:
An implemented library comparison of a cluster observation with selected NVKR outputs
from a lifecycle-authenticated Release baseline. Requirements and scope are frozen before collection under
a comparison profile distinct from the public Verification Policy. It reports produced/acquired identity,
installation attribution and measured contents separately, with coverage for each requirement. Unsupported
joins remain unverified; observations can still be useful without a comparison. Defined in ADR-29; no
qualification, signing or release authority.
Imported snapshots without recorded capture scope cannot establish required coverage or absence.
Only collector-issued in-process provenance can establish target or overall matches; exported metadata
and serialized projections cannot restore it. Imports retain per-requirement diagnostics and confirmed
artifact mismatches. Placement counts use distinct Pod UIDs, not container rows. A complete live capture
with only non-applicable outputs and no expected UID reports explicitly non-applicable overall.
The comparison library is implemented; the extension was accepted by njhensley (2026-12-09).
_Avoid_: Cluster observation, verified installation from a version label, qualification receipt

**Release authenticity**:
Acceptance of a Release's signed membership, each named output's signatures and production provenance, and required inventories under consumer policy, without checking artifact payload bytes. It establishes neither payload integrity nor release qualification.
_Avoid_: Payload verification, deployment readiness, full release acceptance

**Evidence lane**:
The contract governing an artifact's evidence. Public lanes and factory evidence tiers share the values
`static-unqualified`, `pipeline-attested` and `unqualified-local-execution`. The supported production
lane is `pipeline-attested`; the `qualified` reproduction and release lane is retired. Static or dry-run
output uses `static-unqualified`; local execution uses `unqualified-local-execution`.
Under the contract, locally signed publications under the local publication profile use
`unqualified-local-execution`, limited to artifact-publication and selected-boot scopes and never release.
Ephemeral-key signing, artifact-publication verification and selected-boot consumption in that lane are
implemented; selected boot is proven only with a test-only mock disk and an imager boot binding synthesized from
the Environment's boot selection, and the other local signers are deferred
and fail closed. ADR-16's implemented local qualification rehearsal signs locally in that lane under its own rules.
The internal per-artifact labels `unqualified`, `qualified-execution` and `profile-free-acquisition`
remain separate; current consumers reject `qualified-execution`.
_Avoid_: Build category, signing mode, release status

**Authenticated receipt**:
Proof issued by an owning verifier after authenticating exact bytes, subjects, identities, and policy; a serialized description cannot recreate it.
_Avoid_: Parsed document, caller-set verified flag, digest string

**Reproduction expectations**:
Publisher-owned signed expected artifact identities against which an independent reproduction is compared; the legacy wire record is the ValidationVector.
_Avoid_: Reproduction observation, generic validation result

**Producer evidence scope**:
The evidence-supported statement for one exact producer output. A from-source output may carry independently
demonstrated exact-byte reproduction evidence; a byte-preserving acquisition may be checked against its pinned
digest without making an upstream build claim; and a non-reproducible producer may be rebuilt with authenticated
dependencies and have its resulting contents inspected. The last case is content validation, not a `Reproduced`
verdict. These are claim scopes, not a new public object or caller-selected wire enum.
_Avoid_: Source lane, aggregate release verdict, caller assertion

**Aggregate evidence floor**:
The rule that an aggregate artifact cannot inherit a stronger claim from its inputs. Component evidence remains
individually inspectable, but a wrapped or merely content-validated root keeps the aggregate output in the
pipeline-attested lane. Exact delivery identity, material equality, SBOM agreement, and content validation do
not substitute for an independent exact-byte reproduction of the aggregate claim subject.
_Avoid_: Transitive reproduction, majority evidence, semantic reproduction

**Disk evidence scope**:
The signed statement of how evidence was collected for the exact disk. The fallback
`build-provenance-v1` reports `nvkr:diskInspection: not-performed` and supplies no installed inventory.
Maintained NVKE Environments select `guest-inventory-v1`: pinned offline Syft scans the running
plain or FDE guest before shutdown, and the original producer binds that report to the final QCOW2.
The consumer `guest-inventory-v1` minimum requires this evidence for every selected disk and rejects
producer-only members. The strict and installed-package out-of-band modes are retired.
Guest inventory asserts neither final-filesystem equality nor material/file correspondence.
Embedded-component declarations are optional: omission is not applicable, while any authored declaration must
match its referenced pinned upstream metadata. That comparison does not establish effective customized or
installed composition; exact source, patch, configuration and material bindings remain required.
Historical signed `deferred-m3` documents retain their original bytes and uninspected scope.
_Avoid_: Milestone verdict, declaration-only inventory, inferred inspection

**Build/evidence qualification**:
Checks for the complete selected artifact set against its producing Run, original attempt identities, commit and inputs,
including schema, pin, source, signature/provenance and applicable delivered-tool smoke results. Every output
has a pass or fail verdict. Independent qualification evidence is issued only after all required results pass;
the authenticated check receipt itself grants no signing authority. Artifact checking selects one exact
successful completion attempt of a Run and an independent consumer policy. Production and development outputs may retain authenticated earlier
attempts of that same workflow run when their exact inputs and original evidence remain bound; retrying does
not relabel production. Development publications retain each original attempt namespace within the same source run.
The generated handoff carries original inputs and evidence for
recompilation and verification; it is descriptive transport, not a new authored lifecycle object or trust policy.
Hosted checks verify all payloads sequentially and release non-executable scratch after each output. The check
receipt retains verified controls, evidence, exact executable bundle bytes and the frozen Plan until closure revokes
copies, cancels and joins registered operations, then releases held bytes. It cannot export discarded payloads.
This lifetime grants no smoke-execution authority.
Native workers exercise every selected delivered tool with fixed version checks in isolated containers and
sign exact member observations. The final qualifier authenticates complete native coverage under the same
independent policy before signing. A successful worker from an earlier attempt of that same qualification
run may be reused with its original authenticated invocation, unchanged inputs and policy; a later failed
worker prevents fallback to its earlier success. Worker reports remain generated transport;
they are not caller-authored pass records or release authorization.
An exact runtime-assets archive member may be outside version smoke only when the Plan declares a
source-built tarball and the delivered member is non-executable. Its artifact checks remain required;
the rule does not exempt sibling tools or classify the archive's internal contents.
The local qualification rehearsal specified in ADR-16 exercises the same
build/evidence checks with explicit local origins and distinct local signing roles. Its results retain
the unqualified local lane and cannot replace authenticated hosted acceptance or grant release authority.
`run qualify-local` owns the retained-attempt rehearsal through independent registry read-back; its
canonical result describes that local check only. An explicitly configured demo gates deployment inputs
on successful qualification of its built attempt. The demo’s explicit `qualifyLocal` opt-in owns preparation and registry shutdown around qualification.
Explicit demo setup can also generate disposable local keys
and a Plan-bound policy from the maintained complete demo scope; this is local operator trust, not
independent organizational approval. Setup files grant no verification receipt.
External suites outside the MVP are reported as not evaluated, never passed; a required suite needs authenticated
subject-bound evidence.
_Avoid_: Qualified reproduction, disk-content inspection, cluster conformance, build success

**Release manifest**:
The pipeline-attested document naming one Run's complete qualified artifact set: the Definition and exact
inputs, originating Run, each member's exact digest, source lane and verified build provenance, and the exact
qualification evidence. It is issued only after that evidence is authenticated on every member under the
independently selected qualification identity, and is attested to the publication root under that identity.
A manifest attachment alone is not a published release; tags, channels and revocation are separate.
_Avoid_: Release clearance, ReleaseSet, qualified release, tag

**Qualification outcome**:
An unsigned description of one release qualification attempt: passed, failed in qualification or manifest
issuance, or errored, with the source and qualifier Runs, attempt times, per-output checks and scrubbed error
text. It points at the qualification evidence and release manifest by digest and grants no qualification,
manifest, release or publication authority. An errored outcome's source Run comes from the unauthenticated
triggering event and says so. `run qualify --issue-manifest --out` writes one for each attempt it qualifies.
The qualification results index (ADR-31) publishes outcomes for TestGrid from a generated job of the
release qualify workflow.
_Avoid_: Qualification record, qualification evidence, test result

**Inventory**:
The retired qualified-lane declaration of required component membership, exact artifact identities, and compatibility requirements.
_Avoid_: List of successful outputs, component catalog

**ReleaseSet**:
The retired qualified-lane atomic aggregate of exact release members bound to an Inventory.
_Avoid_: Public Release synonym, output list, binary bundle

**Reproduction, compatibility, and conformance evidence**:
Distinct independently authenticated release claims covering exact reproduction, compatibility requirements, and runtime behavior for their bound subjects.
Qualified release-gate acceptance is deferred; no retained clearance implementation consumes these claims.
_Avoid_: Generic pass result, cluster qualification

**Downstream test coordinator**:
A separately authored repository CI workflow outside the NVKR product lifecycle.
The maintained nightly freezes one NVKE main commit, builds fresh local products
on a disposable GitHub-hosted AMD64 runner, and invokes the existing native Go
site/tenant workload and DNS tests. Natural tenant deletion and VM, backend and
network cleanup must join before success. Product bytes and raw deployment captures
stay private on that runner; no products are published or uploaded. Its unsigned
outcomes are diagnostics, not release qualification or a seventh lifecycle object
(ADR-16/18). The ARM64 dispatch-and-consume nightly is retired. A second, dispatch-only
workflow, the NVKE hardware E2E, runs NVKE's hardware site-controller suite on real hardware, for a subject
the dispatch names by NVKE commit and version, against an NVKR validation plan that the run generates from the Release the dispatch names, with one
target for each leg (refused when a release component names another version, or when its tests come from another commit). Each leg stages the NVKR-built outputs
its target names, pulled by digest; a node image another CI run published is named as not NVKR-built. It holds the hardware site's credentials only in a protected
environment, publishes and gates nothing, and its run summary asserts
`qualificationAuthority: "none"` (ADR-18). It does not publish node images: each is served at the HTTPS location its plan names, and
until NVKR's own boot-asset publication serves it, an operator copies it there by hand.
_Avoid_: Nightly qualification, qualified runtime, product fleet operator

**Clearance**:
Authenticated authorization for one exact qualified ReleaseSet after its required evidence, policy, and lifecycle checks pass.
This is a deferred contract; the unused authorization implementation has been removed.
_Avoid_: Release reference, publication root, approval flag

**Publication root**:
The internal digest-pinned OCI entry point through which a consumer locates release content and its evidence closure.
One release index owns deliverable names/digests and stage-bound SBOM membership. Each document appears once
inside a signed attestation bundle in its owning artifact repository;
per-build indexes remain internal handoffs. The root signature covers these bytes without making SBOMs new
authored lifecycle objects or qualified evidence receipts. Run completion remains a separate claim.
An explicit OCI representation is recorded in the digest-bound root-index annotation; inspecting that
selection does not authorize rewriting a member or infer registry support.
The root's `qualification` field is separate from the public evidence lane. Roots currently carry
`diagnostic`, including roots supporting pipeline-attested verification. That field alone neither grants
nor refuses a public lane. It will adopt the lane vocabulary when the root next needs a major version
for another reason.
_Avoid_: Mutable tag, clearance, separately authored product object

**ReleaseExport** (custom-formatted release metadata output; decision proposed, implementation contract-tested):
A spec the deployer owns and the root Definition refers to by pin, holding a template shaped like a file the
consumer defines and filled with facts from one verified Release. Offline previews instead read an unverified
Release description and produce unverified output. Only `{$from: <path>}` reads a Release fact.
Everything else is copied as written, and `{$literal: <value>}` marks a deliberate constant. NVKR validates the
filled file against the consumer's pinned schema and signs it in CI after publish. The signed file and its bundle
default to registry push by digest only on the supported GitHub keyless production route, to GHCR or
registry.gitlab.com. Other routes default off and refuse an explicit enabled push before fetching export
files; anonymous loopback HTTP is retained for diagnostics. An export can opt out. The consumer owns the spec,
the schema and what each field means. An export isn't a Release output, a Release member or a public
object. The spec and schema are declared in the catalog registry, pinned with their source and captured in the
Plan. The spec and template stay YAML; output selects YAML or JSON. JSON preserves template key order and
schema-validated scalar types, with two-space indentation, one trailing newline, no HTML escaping and no YAML
comments. Signed filenames, retained paths and OCI media types follow that selection.
Rendering, offline JSON/YAML schema validation, local previews, declaration and pinning, Plan replay,
canonical statements, hosted signing and push jobs, and local/OCI signature verification with bounded
referrer discovery are implemented and contract-tested. Only the platform-token profile has a separate push
job. Its push-only retry uses the successful signer's exact artifact ID and retains its signing attempt.
Scoped production and anonymous profiles push in the signing job, so retrying that job after a push failure signs again.
Development and build-only GitHub Plans capture exports without signing or
push jobs; generation reports that limit. Hosted signing requires the admitted production keyless route
and reader/writer profiles in ADR-33. Export files remain provider Run artifacts for seven days across those
profiles. Hosted keyless signing and push have no recorded external acceptance Run.
NVKE's InstallManifest contract is proposed in [lia-campbell/nvke PR #4](https://github.com/lia-campbell/nvke/pull/4),
not yet in NVKE. Its `install-seed` and `install-site` bundles are distinct from the management outputs
`management-seed-provisioned` and `management-site-capnico`. The maintained Release Plans lack the required
`install-seed` output, so schema conformance tests use synthetic Release facts.
[ADR-33](docs/adr/0033-release-export.md) owns the decision, syntax, limits and evidence.
_Avoid_: Install manifest generator, deployment plan, seventh public object

**Lifecycle status**:
The deferred qualified-lane acceptance or withdrawal contract, requiring authenticated freshness and time authority; its diagnostic status implementation is retired.
_Avoid_: Build status, local clock, mutable release contents

## Catalog language

**Component catalog**:
Reusable producer, source, tool, and pin declarations from which Definitions select their inputs.
The catalog v3 kind remains `SourceBuildRegistry`; the `Catalog` kind is deferred to catalog v4.
A registry may select shared, digest-pinned declaration fragments; its lock still owns the complete expanded
source and artifact key sets. Fragments are authoring inputs, not additional lifecycle objects.
Command operands may reference confined files; loading expands their exact bytes into the existing argv.
Captured compile inputs retain these files, while resolved command identities exclude their paths.
Source-derived command and artifact-path bindings use an exact tag or explicitly normalized release version;
commit-only release-version use requires an authored packaging stream. Complete source-bound producer
copies retain their declared contracts while following an explicitly named catalog producer's source pin.
_Avoid_: Inventory, registry destination

**Component producer**:
A catalog declaration describing how to build or acquire a named component from pinned inputs and which target
platforms it supports. It carries build or acquisition instructions, never a deployment placement taxonomy.
Producer mode `acquired` (formerly `acquisition`) describes byte-preserving acquisition of a pinned prebuilt
artifact. Only the mode value changed; the `acquisition` JSON key is unchanged. Internal
`pull` and `prebuilt-acquire` terms, and the `prebuilt-acquire/v2` and `acquired/v2` provenance build types,
retain their existing identities.
_Avoid_: Named output, artifact, authored build group

**Pinned-tool producer**:
A component producer that runs one released, digest-pinned executable inside a digest-pinned container. Its
builder type is `pinned-tool` and it belongs to the existing `wrapped-build` source lane; it is not an
acquisition of the tool. Defined in [ADR-27](docs/adr/0027-pinned-tool-producers.md), which owns its
[Build identity](docs/adr/0027-pinned-tool-producers.md#2-logical-identity-covers-the-tool-its-arguments-and-its-inputs),
[execution](docs/adr/0027-pinned-tool-producers.md#3-execution-offline-isolated-fixed),
[inputs](docs/adr/0027-pinned-tool-producers.md#4-declared-inputs-are-captured-files-and-typed-material-bindings) and
[outputs](docs/adr/0027-pinned-tool-producers.md#5-outputs-one-file-or-a-producer-written-oci-layout);
the file form and one layout root with its explicit regular-file material closure are implemented.
AICR layouts pass a fixed, separately owned post-render integrity check before packaging.
_Avoid_: Run-wide pipeline tool, release executable output, build script

**Internal tool artifact**:
A pinned catalog producer's result required for execution within one Run but excluded from delivered
Release membership. ADR-19 requires its complete Plan dependency graph, authenticated producer bytes,
consumer-bound evidence and successful completion. Build-time tools are logical consumer inputs;
observation-only tools retain separate observation identity. This is an internal role, not a seventh
public object or a separate preparation/publication lifecycle. Native disk jobs build their Packer runtime
through rootless BuildKit, load the exact result into the job daemon and consume it within the original
owner. Standalone Debian scanning can select an in-Run runtime through its bounded package profile.
Cross-job restoration of a live runtime capability remains unavailable.
_Avoid_: Optional helper, delivered output, path as proof, publication exception

**Component catalog overlay**:
An ordered, predecessor-bound catalog change replacing a complete component producer or performing an exact
toolchain-pin substitution for an explicit sorted component set and host architecture. Substitution fails if
any selected producer does not carry the expected old pin; it is not a partial producer merge.
Explicit maintenance inputs may regenerate complete producer copies and ordered predecessor bindings.
Source metadata bindings derive build environment values from each copied producer's own pin.
_Avoid_: Output selection group, mixin, deployment topology

**Derived pin set**:
An explicit catalog mapping from one pinned upstream declaration to source or acquired-artifact versions.
Re-pinning the umbrella updates its members atomically. Loading re-derives their versions from the pinned tree;
unknown or missing members in selected collections fail closed. This checks declared version agreement.
Local chart versions come from pinned source metadata when the deployment declaration omits them.
Published package versions remain explicit producer inputs; neither is a release-acceptance claim.
_Avoid_: Dynamic output selection, qualification record, independently bumpable member

**Execution requirements**:
A deterministic per-step request for minimum CPU, memory, and ephemeral storage, eligible runner-host
platforms, typed host capabilities, and an executor wall-time budget. It is carried once in the full IR embedded
in the Plan; scheduler operations reference that instruction. It does not enter Build identity, and is not
proof that a runner satisfies it.
_Avoid_: Runner observation, target/toolchain platform, build network, builder-specific settings, output size

**Execution class**:
An Environment declaration binding one named route to host platform, allocatable resources, exposed capabilities,
and a timeout ceiling. It is a deterministic planning input, not proof about the host eventually selected.
_Avoid_: Runtime observation, target/toolchain platform, provider attestation

**Execution binding**:
The compiler-selected exact execution class and resolved preferred-capability choice for one requested Plan node.
Plan validation recomputes the selection from the Environment inventory; the binding remains outside Build identity.
_Avoid_: Runtime proof, authored requirement, mutable runner label

**Local host observation**:
Point-in-time diagnostic Linux facts about host platform, cgroup-v2-capped CPU and memory, available workspace
capacity, and KVM exposure. Observation is relative to the executor's already-open workspace-directory
capability; the observer lifetime-protects its duplicate, checks write and traversal access, and closes every
retained handle before returning. It does not accept execution requirements or a selected binding, authenticate
Environment membership, own an execution deadline, reserve resources, or authorize work.
_Avoid_: Execution admission, runtime proof, execution class, provider attestation, resource reservation

**Local VM admission**:
An opaque, single-use, same-process capability binding the exact current Plan bytes and one selected VM build,
its execution request and binding, cgroup-capped Linux host observations, and retained workspace/KVM handles.
Capacity is re-observed inside the authored callback deadline immediately before work. It is current-availability
authority reused by the local VM adapter and the explicitly operator-trusted native ARC disk route, not provider allocation, resource reservation, qualification evidence,
or proof that a subprocess consumed the held KVM descriptor.
_Avoid_: Serialized receipt, hosted-runner attestation, resource reservation, KVM-consumption evidence

**VM-image producer form**:
The catalog-selected invocation contract within a VM-image component: either an exact command argument vector or
a direct-Packer project, build name, and public variable bindings. Material bindings are shared authoring data,
but only direct Packer currently names an explicit manifest handoff. A command producer without materials lowers;
a material-bearing command/Make producer remains unavailable until it gains a typed handoff instead of an
inferred argument or environment variable.
_Avoid_: Builder type, output format, evidence lane

**Build-material manifest**:
A deterministic description of one producer's declared component inputs: binding name, observed component name,
output kind, selected architecture, exact artifact digest, and a slash-relative path beneath a private staging
root. A producer-owned projection may replace only the envelope schema and per-binding kind vocabulary; it does
not replace the authenticated input fields. The manifest is not an authenticated observation or a host-path
authority.
_Avoid_: Node-SKU staging manifest, producer receipt, absolute staging path

**Guest package capture**:
A source-reported record of package archives retained during a guest installation event, distinct from a
catalog component acquisition or build-material input. Checking its held archive proves declared member-byte
correspondence, not acquisition origin, installed content, a complete closure or live-Run authority.
The optional producer `acquisitionArchive` selects one output-directory-relative carrier. Collection holds
that carrier under the original Packer artifact owner before cleanup; an independently supplied path cannot
attach capture authority to a disk. The selection is a producer input, not a new public lifecycle object.
_Avoid_: Full disk SBOM, authenticated download trace, build-material manifest

**VM-image builder**:
A from-source builder capability for a disk-image output. The catalog binds one VM-image producer form and its
artifact path. Generic build requirements use the shared execution contract. Typed IR/Plan lowering is admitted;
VM execution remains a separately admitted capability.
_Avoid_: Disk format, public output format, virtual machine artifact
