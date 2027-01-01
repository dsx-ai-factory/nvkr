# ADR-20 — Artifact publication & target-registry configuration

- **Decision status:** Accepted (2026-11-14). njhensley accepted the selective boot-asset extension on
  2026-12-15. The GitLab extension and the Release provenance member in §6 remain proposed.
- **Revised:** Accepted by njhensley on 2026-11-20 on the maintainer's own behalf — destination staging
  by digest, with platform-token access as the adopter default.
- **Revision proposed (2026-12-10):** Private/internal platform-token package seeding and acceptance of
  workflow-created package administration under §6.
- **Revision proposed (2026-12-17):** §6's signed GitLab additions would refine the accepted job-scoped OIDC
  direction with a remote-key signer and admit that profile's per-output publication. Neither is accepted.
- **Implementation maturity:** Implementation and test evidence do not
  constitute governance ratification.
- **Acceptance-test maturity:** Green unit tests alone do not
  establish end-to-end conformance.
- **Deciders:** njhensley
- **Index:** ADR-20 in the consolidated NVKR ADR set (added to close the publish-targets gap).
- **Relates to:** ADR-17 (external-interface seams), ADR-18 (pipeline emission), ADR-06 (publication / referrers),
  ADR-16 (promotion), ADR-04 (signing).
- **Satisfies:** FR-21 (standard, replaceable interfaces), SEC-03 (zero-binary), SEC-09 (secret handling),
  SEC-13 (registry-by-digest).

- **Scope:** Sections 3–4 specify deferred qualified publication. Diagnostic transport construction is
  implemented as stated in §4. Section 2's selective boot-asset extension has core lifecycle APIs and
  generated GitHub phase orchestration; producer integration and rendering remain deferred.
  Section 6 defines v1 publication, including the accepted stage/release split.
  Section 7 is deferred registration.

## Context

The emitted pipeline produces verified artifacts — OCI images, helm-OCI bundles, `.deb` and nix packages, disk
images, and the trust objects — that must be published to **operator-controlled** registries and repositories.
Operators need to configure *where* those artifacts go without coupling the artifacts to any one environment.
This ADR fixes the target-configuration surface and the emitted publish phase.

## Decision

### 1. Payload identity is destination-free; derived outputs are publication-bound

Publishing the same verified artifact bytes to *different* registries preserves their **artifact digests**;
only the location differs. This makes no claim that two executions reproduce identical bytes. Target registries
and repositories are **environment configuration**, declared **outside producer instructions** and **excluded from `buildDigest`**,
because they are transport rather than a build input. This preserves define-once / publish-many and
cross-environment byte-identity for ordinary payload outputs.

The bounded exception is a catalog `release-inventory` producer with schema `aicr-inventory-v1`. Its
`nvkr.build` identity includes the producer graph, schema, exact publication repository prefix and sorted
material names, output names, formats and logical Build Digests. Observed package
digests are runtime dataflow, not retroactive logical identity. Derivation authenticates every named sibling
package and uses the same inventory projection as release export to emit one regular file. Standalone
`bundle-oci` packaging emits a deterministic gzip archive with one regular `artifacts/inventory.yaml` file.
It reads neither the registry nor the Release.

Standalone inventory packaging derives `dev.nvkr.inventory.file.digest` from the held archive and records
that exact file digest in the OCI manifest's JSON annotations. Metadata-only inspection requires this
manifest-bound digest to match the producer's file subject without transporting the archive. Packaging,
full layout inspection and checked payload acquisition also recompute it from the preserved archive;
a self-consistent manifest cannot authorize a false file claim. Any metadata inspection, including
description of a complete local layout, rejects standalone inventories packaged before this change
without the binding; repackage those inventories to migrate. Full payload inspection still accepts
these older inventories. Public CI metadata carriers remain JSON-only with their existing size limits.

A publication block is mandatory; missing publication and development attempt relocation fail capability
admission before work. The destination must be fixed at Plan compilation. A different prefix requires a new
derivation, Build Digest, evidence and publication; copying or rewriting an old inventory does not authorize
new locations. Other Environment changes remain bound by Environment and Plan identity. This exception
does not change source producer identities, signing policy, credentials or the downstream deployment boundary.
This member is artifact bytes, not an ADR-31 description. Other inventory schemas, fully rendered catalog
and installer derivations remain unadmitted and fail closed.

The management-bundle contract in [ADR-34](0034-management-cluster-bundle-inputs.md) binds both the
inventory key and selected output name in that projection. Rebinding a key to another output changes identity even when their formats
and Build Digests match; equal Build Digests do not authorize sibling package or reference substitution.
Standalone delivery retains the archive above. Recipe and bundle builds consume the authenticated file
after sibling packaging, so publication binding propagates through their material edges. The compiler
computes publication requirements from the complete closure and refuses build-only or attempt-relocated
execution before work. A prefix change requires a new inventory and consuming bundle; ordinary sibling
Build identities remain unchanged. Inventory production reads neither the Release nor the registry.
The post-sign publication qualifier authenticates the producing Plan's inventory-key to named-output
mapping against its exact signed Run evidence and Release binding, validates the Plan and recomputes the
inventory Build projection (ADR-34 §4). It re-projects authenticated signed membership and compares both the
retained inventory archive and the authenticated consumer inventory with that projection, including the
archive's canonical envelope (ADR-34 §4). This verification does not enable qualified execution.

Management rendering remains designed. Bundles carry references to charts and image indexes in the
same Release, not their bytes. Offline AICR execution receives no credentials; the Run's input reader and
publication writer remain separate scoped principals. Bundle read access, chart pulls and node image pulls
are downstream credential uses. A signature on a reference bundle does not verify a chart archive fetched
by version at install time, validate install-time values or establish deployment acceptance.

A proposed catalog-owned downstream renderer consumes serving configuration as content. Its Build includes that configuration,
render profile and selected producer Build dependencies. Mapping changes alter its Build, artifact and enclosing identities;
source QCOW2/EFI bytes and Builds remain unchanged. Copy-only relocation retains the ordinary transport rule.
Runtime versions, read times and receipts are excluded from render Build identity and YAML.

### 2. Target configuration surface

Environment (`nvkr.dev/environment/v1`, or v2 with object-store destinations) owns runtime settings, required
publication transport selection,
the admitted OCI publication namespace, credential references and signing identity/issuer policy.
`publication.transports`, when present, is a nonempty, sorted, unique selection of `apt`, `oci`, or both.
Omission preserves the existing OCI selection and canonical bytes. Every selected transport is required;
availability of OCI cannot satisfy an APT selection. The current input owner recognizes APT but rejects
any selection containing it with `CodeEngineCapability` before catalog or execution work, without requiring
OCI namespace or credentials for an APT-only request. Plan validation, generation and execution repeat
that admission. Direct APT service destinations, credentials, repository signing and authenticated read-back
remain unimplemented; selection is not an enabled publisher or service approval.
Future APT publication keeps signing customer-controlled through Environment configuration.
Publication signing defaults are the existing cosign path for OCI and standard OpenPGP/GPG repository
metadata signing for APT. The OCI path retains explicit customer identity/issuer policy; APT must retain
customer signing-service/key references and exact public-key trust bindings. Private signing keys are not
catalog or Plan data. Consumer verification policy separately authenticates the expected signer and payload.
ADR-18's Tekton route binds distinct publisher, smoke and qualifier public keys to exact cluster service
accounts. Private keys reside only in role-scoped Kubernetes Secrets. Its OCI transport is anonymous and
its publication mode is `per-output-v1`; signing and complete published-byte verification remain required.
This route does not reinterpret GitHub secret references or keyless certificate policy as cluster authority.
NVIDIA-specific services are optional adapters, not hard-coded signing authorities. Local development without
publication/signing remains explicitly unsigned and unqualified. Required publication must fail before work
when its lane's signing or trust inputs are absent; it cannot silently downgrade to unsigned output. ADR-18's
explicit ordinary unsigned GitLab profile is the bounded exception below. APT/GPG adapter
configuration, key management and authenticated read-back remain deferred, so these defaults do not admit
APT publication today.

#### Ordinary unsigned GitLab publication

This proposed GitLab extension requires maintainer review; the existing ADR acceptance does not ratify it.
The ordinary GitLab profile may explicitly select unsigned HTTPS OCI publication without changing signed
GitHub, Tekton or consumer-policy contracts. It accepts anonymous transport or the exact credential reference
`gitlab:CI_JOB_TOKEN`, with no signing configuration. The job token is publication authentication, separate
from the configured API reader. Every selected publication, including anonymous transport, requires an
authenticated protected branch under ADR-18's exact invocation policy. Authenticated publication requires provider-reported enabled registry metadata
for the authenticated current project and a destination inside that exact project's registry namespace.
Every derived output and evidence repository must remain inside it; a lexical sibling is not a child.
The native registry username is `gitlab-ci-token`. An isolated TLS transport confines authenticated requests
to the selected registry, admitted repositories and the selected provider's exact `/jwt/auth` token endpoint,
with only the admitted repository scopes. On this authenticated route, digest-addressed blob reads may
follow one HTTPS redirect from an admitted repository to object storage. Storage requests carry no registry
or API credentials; manifests and token requests gain no cross-origin authority. Anonymous publication
enforces HTTPS on every request and may follow the HTTP client's ordinary redirect policy; it does not
use the authenticated route's one-hop or same-project authority limits and sends no publication credentials.
Both routes still verify each exact blob and its size during readback.
No ambient registry keychain supplies publication credentials. Both isolated GitLab routes use the same
direct TLS owner as API and carrier access: optional Plan-bound `gitlab.certificateAuthority` replaces
system roots, omitted CA refuses ambient certificate-file/directory overrides, and ambient proxy settings
are ignored. The default, non-isolated registry transport is unchanged.

Only the compiled `publish/release` route is admitted. The publisher validates the complete local closure,
writes its existing digest-addressed representation,
then independently pulls and inspects the complete published closure before recording the immutable reference.
Push success alone is insufficient. A failed operation grants no accepted publication outcome or rollback
promise, even if remote uploads remain. The profile refuses plain HTTP, other publication credentials, `per-output-v1`,
user-selected image aliases and object-store destinations. Existing chart-scoped discovery tags retain their
ordinary non-authoritative semantics. Format compatibility remains an explicit packaging choice, never a
response-driven rewrite. Publication and its Run remain unsigned and `static-unqualified`; byte integrity
does not establish signer authenticity, qualification or production acceptance.

#### Shared destination and output rules

Explicit OCI selection is independently bound to Environment and Plan identity without changing native or
aggregate logical Build identity. Compiler snapshots own the selection independently of caller mutations.
`publication.repositoryPrefix` is an explicitly
qualified, untagged repository prefix; credentials, anonymous access and plain HTTP are transport settings.
When publication is configured, the release index and metadata publish under
`<repositoryPrefix>/releases`. Each deliverable and its SBOM attestation bundles publish in
`<repositoryPrefix>/<output-name>`. The signed
release metadata binds canonical sibling repository names and manifest digests; no complete closure is copied
into the product repositories.
Omitting publication produces a build-only Run. In the implemented schema, destinations and a separate
output-to-destination map are not authored. The S3 extension contract below specifies the bounded exception.
The generated internal routes still bind exact package inputs and targets.
Each derived route owns one publication authority and its publication reference, split into payload staging
and release by reference under §6. Staging alone cannot issue an accepted release. When signing is configured,
its sign and verification operations bind that same route's package, reference and signature artifacts.
Another publisher or signer cannot acquire route authority merely by naming an existing target.

The publisher uploads each publication root by its content digest, without creating or advancing `latest`,
a fixed version tag, or a development tag. It returns the digest-pinned reference recorded in the Run.
Explicit low-level tagged publication remains a discovery operation; automatic version/channel aliases and
promotion policy are not implemented by this lifecycle configuration.

A Helm chart deliverable has a bounded discovery exception: after its manifest is durably published at its digest,
the release operation additionally advances two chart-scoped tags — the chart's own `<version>` (matching what real
`helm push` itself would tag) and a `<version>-<digest>` tag that is a deterministic, collision-free function of
the chart's exact published content. Both remain non-authoritative discovery hints under the same tag rule
stated above and in §6; no consumer, evidence binding, or release acceptance path treats either tag as
identity. These two automatic aliases are scoped to `helm-oci` outputs.

A second explicit exception is `publication.imageTags`, mapping an exact aggregate OCI output name to one
literal non-authoritative tag in that output's sibling repository. Admission rejects unknown, native-only or
non-image outputs before registry I/O. Before the first image alias update, the release operation reads back
and verifies the entire staged closure, including every sibling payload and required SBOM. This is its
mandatory pre-root readback, not a separate alias-only payload pass; the post-sign verifier retains its own
independent full-closure readback under §6.
It then verifies each alias against the exact index bytes, media type and digest. Existing exact aliases are
checked without rewriting them. Failure can leave an alias advanced; no rollback, compare-and-swap or
multi-tag transaction is promised. Tags never replace immutable references, signed membership or acceptance.

Definition owns selected components, byte-changing packaging intent, and catalog tool selectors (`sbomTool`,
`cosignTool`). Catalog source declarations own release URL templates, executable
members, formats, platform and version constraints. The generated source lock owns the resolved tool URL,
archive digest and executable digest (ADR-22). Environment contains no executable pins. A dry-run signing
Environment does not acquire the selected cosign executable. Output-affecting tools remain bound to Build
identity; evidence tools affect catalog/plan/evidence identity without changing the logical source-build graph.


Environment may also map a canonical source URL to an HTTPS fetch mirror and a GitHub secret reference
through `sourceAccess`. This changes transport and Environment identity, not the canonical source, pinned
commit/tree, or build identity. The current adapter binds credentials to the matching GitHub fetch execution step and, for private
pin-set sources, the bootstrap regeneration and Run finalization steps that re-read pinned Git trees.
Admission permits an entry when its canonical repository is used by a compiled fetch or by a pin-set
source in a catalog snapshot that compilation revalidates. An acquired-chart-only selection can therefore
retain its pin-set source credential without inventing a producer fetch. Unused repository entries remain
errors; revalidation credentials are not passed to artifact acquisition, build or publication steps.
Production jobs require dispatch on the default branch or an exact `githubDispatchBranches` entry (ADR-18).
The separate development mode admits manual branch dispatch with the same fixed source-read steps.
Signed development uses the explicit isolated publication contract below; arbitrary job setup and variables
remain rejected. Branch code
participates in source retrieval and must be reviewed before using that credentialed mode. Git configuration
is transient and repository-scoped. Secret values never enter a remote URL,
serialized plan or transported source tree. Local and GitLab execution reject this configuration until those
adapters support equivalent credential isolation.

OCI is the current v1 publication transport. Executable, APT-repository and Helm outputs can share a recursive
OCI closure; an APT tree inside it is not an enabled direct APT-server publisher. Direct package repository publishers remain deferred and fail capability admission. Object-store copying retains the complete signed-publication contract below; the separate selective boot-asset extension has core lifecycle APIs and generated GitHub phase orchestration. Authenticated catalog-renderer producer integration and production rendering remain deferred. Credential values never enter serialized inputs.
Transport settings stay replaceable by environment owners.

The pipeline-attested disk transport uses a distinct OCI manifest over the unchanged QCOW2 payload. Its one
`application/vnd.qemu.qcow2` layer binds the exact payload digest and size. The checked config declares the
guest platform; the layer media type and manifest annotations declare the QCOW2 format and encryption.
Production consumption requires the explicit encryption declaration to match the release binding: `none`, or
`luks2` only with signed `guest-inventory-v1` or `build-provenance-v1` evidence. Unknown, missing or substituted declarations fail closed;
the diagnostic reader keeps a missing encryption declaration unknown. Manifest identity and payload identity are separate.
An importing descriptor walk retains its verified disk owner through the same phase's payload copy instead
of reopening and hashing that inode again for selection. A standalone producer wrapper is selected and
verified in one payload pass. Every copy/export still rehashes its held bytes; separate hosted publication
and evidence boundaries authenticate their own closures and share one exact-output membership comparison.
The destination stage consumes the original held preparation; the release job receives only controls,
evidence and immutable references under §6. Both boundaries authenticate their exact closures.
The disk stage adapts the held QCOW2 directly to the registry image interface, without copying its bytes
into another local OCI layout. Exact bounded manifest/config bytes remain detached from mutable paths.
Every upload body independently reads and hashes the held inode, checks its exact size and unchanged
metadata, and remembers local integrity failures across transport retries. After the registry write, an
unconditional full rehash covers deduplication paths that skipped the body; immutable-reference readback
remains mandatory before release-root publication. Closing the owner cancels future reads, joins active
file reads and revokes body adapters. It issues no live producer receipt or stronger evidence claim.
Other native output kinds retain their existing private publication layout.
Remote acquisition may restart only a one-layer disk body interrupted by a typed HTTP/2 peer
`PROTOCOL_ERROR` reset. At most three attempts share the caller's deadline (or a thirty-minute default
when none exists), with one- and two-second cancellable waits. Each failed private layout must be removed
before another attempt starts, and the same immutable root and complete closure are reauthenticated.
Close, filesystem, integrity and other protocol errors do not authorize recovery. Destination commit and
post-commit inspection remain outside retry; no publication or signing operation is repeated.
The wrapper platform describes the guest artifact; native runtime and resource admission come from the
frozen root producer's execution binding. `build-provenance-v1` consumes the original live held disk and
authenticated transitive material trace. `guest-inventory-v1` additionally consumes the original Packer
owner's pinned offline Syft report from the running plain or FDE guest (ADR-13 §6).
Both paths rehash the exported QCOW2, use the same atomic package/evidence
transaction, preserve every producer evidence slot and bind raw payload separately from OCI identity.
The disk binding carries its descriptive evidence mode in signed release metadata. Document validators require
matching source-bound documents and reject invented inspection claims. Consumer acceptance is independently
bound by `VerificationPolicy.minimumDiskEvidence` in the policy digest: pipeline-attested policy defaults to
`build-provenance-v1`; `guest-inventory-v1` requires guest inventory for every selected disk. The retired
`packages` and `strict` pipeline minima are rejected. Qualified disk publication remains unavailable. No path accepts a
restored pathname or decoded description as live producer authority. The compiler describes the wrapper's output-repository and evidence edges.
Receipt-gated packaging and consumer APIs are implemented. The explicit native ARC grouped executor consumes
the live producer-evidence packaging operation. Maintained NVKE inputs select guest inventory for plain
and FDE disks on both architectures. Guest inventory is a before-shutdown producer report, not independent
final-disk inspection or material/file reconciliation (ADR-13 §6). Validation limits are described
in the [live evidence reference](../nvke-os-live-inspection.md#validation-boundary). The ordinary local scheduler
still rejects disk publication.
Local admission rejects that unsupported publication graph before runtime, source or workspace work;
compiler-only and dry-run inspection remain available. Transport construction alone does not authenticate
composition or authorize release.

For artifact-publication consumption, the verified lifecycle owner may export
the complete held transport closure after matching its authenticated aggregate
invocation to the expected originating Run/attempt. Export requires that same owner's
opaque exact-input receipt binding the Definition, Environment and Plan expectation.
Export uses the existing descriptor-relative, fsynced no-replace transaction and never reopens producer
paths. Subsequent binary/chart/image extraction preserves their existing owning
checks; archive transport checksums remain separate from native OCI subjects.
This export grants no runtime verdict or stronger release/evidence lane. Contract
tests exercise origin mismatch, closure substitution, closed capabilities and
pre-start cancellation; externally exercised end-to-end consumption remains unrecorded.

An S3 object retains those same payload bytes and original proof subjects, not an alternate Build identity.
The copier and independent consumer below reuse the original publication and exact-input verification.
Boot URL serving and intended-client acceptance remain separate from object-store publication. Qualified disk reproduction remains capability-gated. An FDE payload
containing a private unlock credential cannot pass the existing no-secret publication rule. ADR-10's
public `changeit` bootstrap value has no confidentiality requirement. Its native ARC publication route admits
`guest-inventory-v1` and the `build-provenance-v1` fallback, retains the exact producer encryption declaration through wrapper and signed
metadata, and makes no independent final-filesystem, secure-deployment or confidentiality claim. The consumer's
minimum evidence policy rejects fallback evidence when guest inventory is required; no separate confidentiality
policy is implied by accepting a disk. The separate raw diagnostic route remains build-only.

#### S3 file delivery contract

The implemented full-mirror mode copies the complete existing signed artifact closure. The first provider is S3;
other providers implement the same byte transport interface. The source remains the original OCI publication:
its manifest, raw payload, build identity, SLSA provenance and SBOM bundles are unchanged. The copier admits
every supported publication format through the same streaming path, including executables and assets,
images and indexes, charts, repository/bundle archives, raw QCOW2 and original Debian packages. Copying an
archive preserves its members without creating a new native-file schema or claiming direct repository serving.

**Configuration and required execution.** Environment v2 adds sorted, uniquely named
`publication.objectStores` destinations. Each has `name`, `provider: s3`, `s3` and optional `transfer` bounds.
The S3 configuration contains explicit `region`, `bucket`, nonempty literal relative `prefix`, exactly one of
a literal twelve-digit `expectedBucketOwner` or an `expectedBucketOwnerRef` of the form
`github:VARIABLE_NAME`, and a `roleRef` of the form `github:VARIABLE_NAME`. Optional `endpoint` is an HTTPS
origin; `addressing` is `virtual` or `path`. Omission selects the SDK's regional AWS endpoint and virtual
addressing. The role reference resolves a protected workflow variable, never a credential value in a Plan. Under
the ADR-18 §8 local publication profile a destination omits `roleRef`, authors a literal `expectedBucketOwner`
and names a literal-loopback HTTPS `endpoint`; its temporary identity and CA are run-time inputs
([local publication profile](#local-publication-profile)).
The owner is a pin sent with every S3 call, not a credential. A literal is reviewed with the Environment and
is part of the Plan identity. A reference keeps the account ID out of a public repository: the generator binds
the named workflow variable on the one publication job that writes the destination, the Plan records only the
variable name, and the publisher requires exactly twelve digits before it opens a session. Changing that
variable changes the pin without changing Plan bytes, so it is a protected-environment setting. The reference
variable must differ from the role variable and from every reserved `GITHUB_` name. Only the generated GitHub publication jobs resolve an
owner reference.

In full-mirror mode each destination is required for the whole selected Definition. There is no implicit subset or best-effort
success. A normal generated publish operation follows the original aggregate verification; the existing
provider-job finalizer requires its success alongside every original operation. Missing or failed publication
fails the Run. The publisher reauthenticates the exact whole-Plan input receipt and every original output
before copying. It admits original signing, hosted execution on Linux or the local publication profile, destination
and budgets before writes. Under the local publication profile each copy, including the selective boot phases, runs in the local Run
with run-time credentials.
Development Environments reject object-store destinations before catalog or generation work.
OCI remains required as the source; this does not satisfy a selected unavailable APT publication transport.
Old inputs retain their original canonical bytes and logical Build identities. No new Definition, Run,
publication-root identity family, public object or worker supervisor is introduced for transport.

The transfer bounds are maximum unique object bytes, total unique stored bytes, object count and operation
seconds. Defaults are 64 GiB per object, 256 GiB total, 8192 objects and 1200 seconds. A smaller total-only
budget lowers the omitted per-object default to that total; explicitly inconsistent limits remain invalid.
Authored operation
timeouts are at most 3509 seconds, reserving the default 60-second cleanup bound and a 31-second session
allowance (30 seconds of clock skew plus one second of expiry precision) within a one-hour workload session.
Returned temporary credentials must still cover the actual operation and cleanup deadlines; the reserve does
not waive that check or tolerate an arbitrarily inaccurate host clock. The complete known inventory, including
original proof
bytes and conservative final-inventory headroom, is admitted before the
first write. The canonical `nvkr.dev/publication-mirror/v1` inventory has an independent 128 MiB control
limit. Provider pins retain their 1024-byte UTF-8 limit; preflight reserves their worst-case JSON encoding.
Object-count limits (default 8192, maximum 32768, including the final inventory) are ceilings jointly bounded
by control and stored-byte limits, not a promise that every maximum-sized inventory fits. Distinct retained
proof bundles are limited to 8 MiB each and 16 MiB combined, on both publication and independent consumption;
shared proof bytes are retained once and every proof subject must be consumed.
Limits cannot exceed the source/publication and provider limits. One fresh store owns each
bounded operation; SDK request retries and whole multipart restarts remain separately bounded and do not
reset its deadline. SDK retry counts apply per API invocation, rather than promising a cross-call request ledger.

**Authentication.** Generated publication uses the protected GitHub Environment `nvkr-release` and exchanges
an AWS-audience GitHub OIDC token through the official AWS SDK's web-identity provider. The operator binds
role trust to that Environment, the exact repository and owner IDs, and the admitted default branch. This
example is the `Condition` portion of the publishing role's trust policy, with exact operator values replacing
uppercase placeholders:

```json
{
  "StringEquals": {
    "token.actions.githubusercontent.com:aud": "sts.amazonaws.com",
    "token.actions.githubusercontent.com:sub": "repo:OWNER/REPO:environment:nvkr-release",
    "token.actions.githubusercontent.com:repository_id": "REPOSITORY_ID",
    "token.actions.githubusercontent.com:repository_owner_id": "OWNER_ID",
    "token.actions.githubusercontent.com:ref": "refs/heads/main",
    "token.actions.githubusercontent.com:environment": "nvkr-release"
  }
}
```

The example shows the legacy subject format. For GitHub's immutable format the corresponding Environment
subject is `repo:OWNER@OWNER_ID/REPO@REPOSITORY_ID:environment:nvkr-release`. Select the one exact subject
matching the repository's actual configuration, including any custom template; do not allow both formats
or a repository-wide `repo:ORG/REPO:*` wildcard by default. Substitute the actual default-branch ref when it
is not `refs/heads/main`. AWS maps the listed `repository_id`, `repository_owner_id`, `ref` and `environment`
claims directly to role-trust condition keys; these checks need no GitHub subject customization. They are
not S3 session-policy keys. See the [AWS GitHub claim mapping](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference_policies_iam-condition-keys.html#condition-keys-wif)
and [GitHub subject formats](https://docs.github.com/en/actions/reference/security/oidc).

Protect the Environment's deployment branches and reviewers and protect workflow changes on that branch.
Signing jobs also have OIDC permission and may share this Environment: the policy trusts the protected
release context, rather than isolating the publisher from other trusted jobs satisfying the same conditions.
A `job_workflow_ref` condition applies only when an actual reusable workflow supplies that claim.
A single temporary session must expire after the operation and cleanup bounds. The S3 client uses that fixed
session without ambient credential discovery, profile fallback or background refresh. SDK callers may instead
supply an explicit temporary runtime session. Consumers use their own scoped read credentials and signer policy.

The writer needs `s3:PutObject`, `s3:GetObject` for HEAD/current reads, `s3:GetObjectVersion` for
exact-version reads, and `s3:AbortMultipartUpload`/`s3:ListMultipartUploadParts` for its own multipart IDs,
restricted to the literal bucket/prefix and expected owner. Read-only consumers need `s3:GetObject` and,
when a locator carries a version, `s3:GetObjectVersion`. On versioned buckets both writer readback and
independent consumption require that exact-version permission; a denial never downgrades to a current read.
See [S3 GetObject permissions](https://docs.aws.amazon.com/AmazonS3/latest/API/API_GetObject.html).
For general-purpose buckets using SSE-KMS with a customer-managed key, the writer additionally needs
`kms:GenerateDataKey` and `kms:Decrypt` on that exact key for multipart upload and mandatory readback.
Read-only consumers need `kms:Decrypt`. Effective role and key-policy authorization must permit those uses;
KMS actions target the KMS key, not the S3 bucket-policy action list. See [SSE-KMS permissions](https://docs.aws.amazon.com/AmazonS3/latest/userguide/UsingKMSEncryption.html).
Neither path needs bucket listing, deletion, enrollment or bucket-policy changes. An SDK success cannot
prove that effective IAM grants are narrow; provisioning and policy review remain operator responsibilities.
Provider denial fails closed. No tool changes credentials or IAM policies on the user's behalf.

**Immutable storage and evidence.** Blob keys are `<prefix>/blobs/sha256/<raw-hex>`. Raw QCOW2 is the actual
unchanged layer blob, with its name, digest, size and key recorded in the transport inventory; consumers need
not extract it from an extra tar archive. The inventory preserves each original publication reference,
root digest, exact layout members, and original signature/provenance bundle bindings. SBOM bundles remain
inside their original checked closure. S3 metadata and ETags are observations, never in-toto proof or identity.

Use `If-None-Match: *` for single PUT and multipart completion. An acknowledged write, conditional conflict
or indeterminate result requires one complete pinned read and hash/size verification before reuse. Prefer
an observed exact version; otherwise require a strong ETag and `If-Match`. A denied version read never
falls back to an unversioned read. Conditional retry uses the same immutable bytes and key. Completion
`409` abandons and cleans the owned upload before a bounded fresh restart. `NoSuchUpload` cannot authorize
a restart without reconciliation. The SDK interprets embedded completion errors; HTTP 200 alone is insufficient.
Sequential multipart operations own their request/response and cleanup lifetimes; cancellation closes reads
and joins owned work before releasing source owners. Cleanup has a separate bounded context and reports
failure instead of returning success. No detached process or durable background uploader is created.

After every blob and proof has passed full readback, write the inventory last at
`<prefix>/publications/<original-root-hex>/<inventory-raw-hex>.json` and verify it too. The returned exact key,
hash, size and version/validator locate a completed copy. The inventory is transport metadata, not another
signed release or destination authorization. Multiple independent Runs may share a prefix safely because
all writes are immutable and conditional. Failure may leave partial immutable objects or an inventory whose
acknowledgement was lost; it never advances `latest`, rolls back remote bytes, or authorizes producer success.
There is no exactly-once, cross-Run pending-state, namespace enrollment or freshness claim.

**Independent consumption.** Restore the pinned inventory and original layouts with independently supplied
bounds. Authenticate the original signatures, provenance and SBOMs under the consumer's policy with registry
access disabled; require the original whole-Plan exact-input receipt. Rejoin every actual output-local wrapper
descriptor, raw/semantic subject, build, platform, inputs and invocation to the authenticated aggregate.
Equal logical inputs do not authorize a different descriptor. This is the existing artifact-publication
scope, not qualified Release acceptance or a signature authorizing the chosen bucket/prefix.

Provider dependencies must be pinned, permissively licensed and reviewed through the repository dependency,
notice and vulnerability gates before engineering admission. Record the dated scan result and its exact
implementation head in linked evidence; engineering admission does not establish
organizational license approval or operational provider acceptance.

The byte transport requires no new artifact parser or signer. New artifact formats, direct APT serving,
EFI/iPXE extraction, clean boot URLs, Secure Boot, installation and runtime qualification retain their owning
contracts and independent acceptance. Publication tests establish transport and ownership behavior.
Organizational ratification is separate from implementation.

#### Selective boot-asset publication and MachineImage binding

The pipeline-attested selective boot-asset publication contract from [#514](https://github.com/dsx-ai-factory/nvkr/issues/514) is accepted;
the catalog-owned downstream renderer design in §1 remains proposed. The core lifecycle APIs are implemented ([#515](https://github.com/dsx-ai-factory/nvkr/issues/515)).
Existing full-mirror schemas, bytes and verification stay unchanged.
Generated GitHub phase orchestration is admitted only on the route below ([#384](https://github.com/dsx-ai-factory/nvkr/issues/384)); producer integration and rendering remain separate acceptance work.

NVKR's root Go module remains independent of downstream CRDs and rendering conventions. The NVKE catalog owns
its MachineImage candidate as a separate Go module and maintained template under
`inputs/catalogs/nvke/machineimage/`. It consumes generic preliminary or selected boot descriptions
(named disk/platform raw digests, imager members/profiles and destination URLs), with separately supplied
proposed disk metadata. It reads the CRD directly from the catalog's locked `nvke-controller` source commit;
no CRD is vendored and no floating or dirty-working-tree schema is used. Rendering validates the complete
set against that source's served OpenAPI schema with kube-openapi before emitting any manifests.
Schema admission rejects unsupported features and references. A guarded table binds exact CEL rule text
and schema location to Go predicates; any unknown rule in the CRD fails closed. The known immutability
transition rule is inapplicable to new candidates. These checks are not a CEL interpreter, Kubernetes
admission or boot evidence.

This catalog experiment is not a declared producer, generated execution route or NVKR lifecycle API.
Production rendering remains unavailable. Candidate descriptions authenticate nothing; metadata bindings,
ordinary producer/material integration, signed artifact handoff and trusted import remain unimplemented.
The candidate names fingerprint exact pre-name YAML bytes, not a typed Build or Release identity. Its
annotations distinguish output/destination pairs and record the imager raw digest. No eventual aggregate,
content or inventory identity enters the rendered bytes. Existing source Build and Plan identities are
unchanged by this unregistered candidate. Future producer admission must bind the program, template,
source CRD, exact raw dependencies and authorized metadata through the existing material/Build owners.

NVKE owns CRD compatibility, iPXE/template conventions and downstream registration. Strict imager
profile/source admission remains with [#516](https://github.com/dsx-ai-factory/nvkr/issues/516) after mkosi
step 3 and [NVKE #2365](https://github.com/dsx-ai-factory/nvke/issues/2365), followed by recorded amd64/arm64
boot evidence. [#517](https://github.com/dsx-ai-factory/nvkr/issues/517) remains open for those integrations.
The delivery constructor records `inspection: pe-uki-v1` in the original binary-bundle v2 boot
metadata only after checking the same captured bytes it packages: bounded PE/UKI layout, executable
stub, kernel architecture headers (including the amd64 64-bit load flag) and an initrd.
Selected boot consumption requires that marker;
legacy uninspected metadata remains readable only as a description. The marker is a producer claim
authenticated with the original subject, not a caller-issued receipt, firmware trust, profile
compatibility or boot evidence. The existing `nvkrbootmock` test-only binary permits uninspected
synthetic bindings without adding the marker; production binaries do not.
An executable Definition output may declare `imager: {member, profile}` for exactly one
producer on one Linux platform. Factory packaging routes that original declaration through
`BuildImagerBundle`, preserving the captured EFI bytes under the declared regular member name.
The declaration participates in Definition/Plan identity and the original bundle's metadata;
an Environment's boot selection cannot supply or replace it. This packaging integration is
contract-tested with synthetic UKIs. The experimental catalog also passed this inspection in one
native local Run each on amd64 and arm64. The amd64 Run predates the current amd64 producer's
shared-script changes for arm64. Boot acceptance and a hosted Run remain outstanding.
The remaining render ordering and binding requirements below describe future admitted catalog producers,
not an NVKE-specific renderer or general templating engine in NVKR Go.

**Admission.** `selective-boot-v1` requires a new Environment/Plan version and explicit destination modes.
The new schema has no mode default; old schemas keep full mirror on omission and reject selective fields. Select sorted, nonempty QCOW2 outputs, one
compatible EFI output/regular member/profile per architecture, and named destinations. Require every selected asset
at every boot destination; additional full mirrors require complete copies. Reject empty, duplicate, unknown, unused, ambiguous, foreign
or incompatible selections, globs, implicit platforms and unsupported formats before effects.
The compiler fixes complete OCI membership and an acyclic graph before work, including any render. Revalidate at every
executable boundary; equal bytes/Build Digests never authorize siblings. Selection/destination/serving configuration binds
Environment/Plan; render Build follows §1. Mapping changes require new render bytes/identities, never rewrites. No late members may attach.

Admit only GitHub Linux, keyless signing and `publication.mode: per-output-v1`, or the local publication profile below
with its ephemeral-key signer; reject other local and dry-run Runs, development, Tekton and aggregate-only routes. A Definition declaring rendering fails before partial output on other routes or without selective destinations.
Selective publication without rendering skips only render/sign.
Before I/O, admit signer/evidence policy, capabilities, serving/read access and resource/session limits. Inherit the S3
rules above. Unsupported routes/stronger policy use `CodeEngineCapability`, malformed selection the owning input code,
missing trust `CodeTrustPolicyMissing`, and subject/membership failures `CodeVerifyFailed`.

**Bindings.** Canonical `nvkr.dev/publication-boot-selection/v1` inventory binds aggregate reference/invocation,
Definition/Environment/Plan, selection and serving configuration, with sorted records below. Reject unknown versions,
duplicate keys and missing, extra, unbound or conflicting records. Neither inventory schema decodes as the other. Preserve old wire bytes with golden fixtures.

| Record | Required binding |
|---|---|
| Selected use | Output name/kind, platform, Build, output-local root and preparation/signing invocations, OCI descriptor, raw QCOW2 or EFI member name/hash/size, compatible profile |
| Stored object | Payload/control/proof role, raw digest/size, literal destination/key, exact version or strong validator, every shared logical use |
| Original proof | Aggregate index/config/manifests, original signature/production attestation, selected output-local controls/signatures/provenance, policy-required SBOM/disk evidence and subject/stage joins |
| Serving mapping | Raw binding, authorized configuration identity, destination pin, content-addressed client URL |
| Declared render | Output name, signed descriptor and complete dependency/profile/URL set; required iff declared |

Preserve signed documents intact, including required shared SBOMs owned by unselected repositories. Retain
every document required by `minimumDiskEvidence` and signed encryption declarations; match encryption to the wrapper. Original EFI metadata must
bind member name/hash/size/architecture; otherwise reject or extend its original format before signing. Copy only selected
raw payloads and required proofs. No unselected layers, bundle fallback, truncated documents, reference-only proofs,
copier signatures or unsigned subset assertions.
Delivery owns raw-member inspection/transport, `sign` proof authentication, `lifecycle` policy/input/membership joins and
opaque receipts, factory dependencies/finalization, CLI/SDK adaptation. Catalog producers own downstream schema/template rendering;
NVKR consumes their ordinary artifacts without CRD-specific Go types or logic. Structured records use canonical typed identities;
raw SHA-256 is blob integrity only.

**Limits.** Preparation/rendering and final publication each admit a fresh store/session and operation/cleanup deadlines
before I/O; no background refresh. Each defaults to 1200 seconds, maximum 3509. SDK/multipart retries share that phase's
deadline/read allowance; restarted phases admit fresh limits. Per destination, retain full-mirror object/total/count ceilings.

| Budget | Bound and reservation before payload writes |
|---|---|
| Controls/evidence | Owner document caps; 512 MiB cap/reservation per required aggregate/output-local root. |
| Signatures/provenance | 8 MiB per bundle; 16 MiB combined cap/reservation. SBOM/disk evidence stays in the control pool. |
| Inventory | Maximum/reservation 128 MiB; reserve one object. |
| Total/count | Exact payload sizes plus all reservations and Plan-derived maximum control/proof object count. Count shared bytes once; check every use. |
| Reads | Plan-declared finite allowance per phase covering acquisition, proof verification, pinned/HTTPS reads and retry/failed responses. Reject insufficient mandatory-pass allowance before I/O; debit actual bytes locally. |

The conservative source-read reservation uses the delivery source-layer ceiling (64 GiB per selected
output-local disk or executable), independently of the destination raw-object ceiling. Preparation acquires
the whole executable bundle before extracting the selected EFI; unselected bundle members can be larger
than that EFI. Phase accounting bounds response reads during acquisition; `OpenPublication` enforces
source-layer admission after staging. The reservation covers successful sources, not a per-layer preflight
check. Selected destination object/total limits remain unchanged. Both compiled phase allowances retain this conservative source
reservation. This correction changes opt-in v7 Plan Digests on recompilation when the destination object
ceiling is below 64 GiB; it changes neither producer Build Digests nor existing full-mirror Plans.

Reject insufficient reservations or oversized documents. Later phases recompute unique bytes/count from the Plan,
authenticated controls and checked destination objects, never transported counters. Controls must fit owner caps and
reservations.

**Order.** Inventory and signature attachments stay outside Release membership. Each step requires prior checks.

1. Authenticate remotely verified signed output-local publications and raw bindings under policy, never producer-workspace paths.
2. Copy raw QCOW2/EFI to immutable keys; fully hash/size-check pinned S3 readback and declared HTTPS responses.
   Issue a live preliminary receipt bound to output/member, inputs/invocations, policy, bytes, destination pins and mapping.
   It proves bytes and observed availability, never aggregate membership.
3. Hand generic receipt-bound inputs and authenticated metadata to the predeclared catalog producer.
   Its script/template renders the artifact using the CRD from its locked NVKE source and admitted profile;
   lifecycle owns the authority handoff, without interpreting downstream CRD fields.
   Exclude its eventual aggregate root, release-content and inventory digests from bytes and identity inputs. Predicted URLs
   cannot replace receipts. The ordinary output job publishes/signs the prepared artifact through authenticated producer handoff.
4. Assemble/publish/sign/verify every required OCI member. A separate final selective job reauthenticates aggregate membership
   and selected output/local-root/descriptor/platform/Build/raw-file/input/invocation joins, repeats pinned S3/HTTPS checks,
   and authenticates any signed render through OCI against the complete expected dependency/profile/URL set.
5. Publish/read back intact proofs at every destination, then commit and fully read back inventory last at
   `<prefix>/boot-publications/<original-root-hex>/<inventory-raw-hex>.json`. Record render identity; keep YAML in OCI.
   Lifecycle then issues selected-publication completion; provider success also requires successful cleanup.

Preparation holds S3-writer, registry-reader and serving-reader access. Signing holds only registry/signing credentials.
The final selective job gets a fresh S3-writer session and registry/serving-reader access. Credentials never enter render bytes;
transported descriptions cannot restore receipts. The registry-read-only finalizer fetches no payloads and requires aggregate
authentication plus provider-observed success of every exact compiled destination job, never local success files. Run completion is not a selected-artifact receipt.
Return inventory locators through completed Runs/authenticated discovery, never by patching signed renders. Inventory/discovery remain
descriptive pending independent verification. Separately signed downstream rendering requires a different reviewed contract.

**Serving.** Admit an authorized HTTPS origin, literal content-addressed mapping, exact destination/key/pin and explicit
anonymous or credential-reference reader. Reject userinfo, credentials, expiring URLs, queries/fragments, redirects, mutable
aliases and ambiguous versions. Runtime versions/validators belong in receipts/inventory, never render URLs/YAML.
Require full hash/size checks; HEAD/status is insufficient. Exact-version denial fails without URL/current-version fallback.
Generic hosted-network checks prove equality at check time; inaccessible origins fail. Provisioning-network retrieval needs
separate #383 evidence and independent reader access. Operators preserve TLS hostname, digest-to-bytes mapping and retained
objects/exact versions for the promised period. Transport verifies no durable routing/availability and provisions no networking,
IAM or credentials; trust roots, signing roles and branch policies stay unchanged. Full mirror retains no serving claim.
Record TLS/read-auth/parser assumptions in the profile.

**Verification.** Independently supply expected aggregate digest reference, invocation, authored inputs, selection/platforms,
Verification Policy, serving configuration, pinned inventory locator and storage/proof/read/time limits. Obtain selected payloads/proofs entirely from
S3 with OCI/attestation retrieval disabled. Provision ADR-04 workflow identity/issuer, pinned verifier and certificate/transparency
trust independently; fully disconnected verification is excluded. Repeat all original proof, evidence, membership and raw-byte
joins above, compare exact selection/mapping, and fully read pinned S3 objects and HTTPS bytes from the consumer's network.
Lifecycle's selected-artifact receipt binds those expectations/bytes. It grants no whole-publication/exact-input receipt,
full export, omitted-payload checks, qualified acceptance, freshness/revocation or boot safety. Stronger policy fails admission.
Before registration/use, the importer also authenticates the render through the normal Release path, compares dependencies
and preserves authenticated script/checksum. Imager checksum-before-write, firmware enforcement, Secure Boot, chainload,
imaging, reboot and first boot need their own mechanisms and external evidence.

**Recovery.** Missing selected payload/proof, mismatch, denied pinned read or exhausted budget fails without partial receipt
or fallback; omitted unselected payloads are expected. Cancellation/cleanup failure revokes incomplete receipts, closes reads
and stops/joins work under bounded cleanup. Retries repeat admission/authentication, including signed-output reuse under §6's
same-run rules; changed bindings require new Run/Plan identities. Reconcile conflicts/lost acknowledgements by full pinned hash/size
readback. Lost inventory acknowledgement requires its exact attempted locator and reauthentication of every object/proof.
The API retains that descriptive locator in `BootInventoryError`, including any observed version/validator;
`RetryBootSelection` requires the reconstructed inventory to match it. An unknown pin permits conditional creation
and pinned readback; a known pin permits only that exact read, with no current-version fallback. Cleanup failure
after inventory readback also retains the locator and withholds completion.
The expected inventory invocation is the aggregate's exact authenticated invocation, including when retrying
from a later process or workflow attempt; it is not the retry's current attempt. Earlier output-local
preparation/signing invocations retain their same-run ordering checks.
The generated final job reads that invocation from the aggregate release metadata, an input of its compiled
phase, as a description that membership authentication must match. Adding that input changes opt-in v7
Plan Digests on recompilation; it changes neither producer Build Digests nor existing full-mirror Plans.
Aggregate signing may occur on a later same-run attempt than assembly. The original authenticated production
proof supplies that signing invocation; it must not precede assembly or cross runs. It does not replace the
aggregate assembly invocation in the inventory or receipt.
Exclude timestamps/sessions/attempt counters from canonical inventory; equal subjects/pins
yield identical bytes. Changed pins require new authenticated completion and separately addressed inventory, never mutable aliases.
Local commits retain kernel-released locks, byte-CAS/no-replace, recovery and directory fsync. Orphans may remain; no atomic
multi-destination rollback, garbage collection or transport retention guarantee is provided.

The render profile declares one CR per disk/architecture/destination QCOW2/EFI URL pair before work; the signed output is exactly that deterministic set.
For example, two amd64 disks and two destinations require four CRs; one selected amd64 EFI may serve both disks.
Every pair is mandatory, with no first-success destination or automatic URL fallback.

Tests cover every rule above. Prove complete OCI membership, selected-only S3 payloads and sufficient intact proofs with
OCI retrieval disabled. ADR-11/12/19 and #517 own render schema/packaging/evidence.

### 3. The emitted publish phase

The generated pipeline gains a **publish phase after the unconditional terminal verify**:

- **only verified artifacts publish** — publish is gated on verify;
- for an atomic release, publish and promote are gated on the **completeness check** (ADR-16), so a partial set is
  not publishable as a release;
- maintained OCI pushes use the delivery module's registry adapter with Environment-owned destinations and
  credentials. Qualified publication and direct package repositories remain deferred. Required S3 copies use the existing signed OCI publication as their source, as specified above.

### 4. Content-addressed, referrers-attached

The qualified clearance and commit protocol below is deferred. Its unused same-process implementation has
been removed; the transport representation remains implemented for diagnostic and pipeline publication.

Artifacts publish **by digest**. The authenticated Authorization (clearance) carries an exhaustive canonical
publication manifest for every cleared subject and every required ValidationVector, SBOM, provenance, and status
referrer. Each attachment binds both its NVKR semantic identity and its raw OCI blob digest and media type.
Publication must match that manifest exactly: zero, missing, extra, type-confused, or substituted referrers fail
before a push. Consumers select ReleaseSets by **immutable digest**, and a mutable tag cannot bypass
digest-plus-signature verification (SEC-13).

The clearance is the signed **root/commit object over that manifest**, not a member of its own referrer closure;
including its own blob or detached signature would be circular. It is published separately by its
`nvkr.clearance` identity with exact detached `RoleClearance` signature material, and it is the discovery and
commit point a downstream consumer authenticates before trusting the manifest. A status checkpoint targets the
ADR-06 `publicationIdentity`, so it is discoverable from this Publication Root; it MUST NOT be attached to
arbitrary component OCI subjects. Package and object releases carry their ValidationVector and evidence closure
through the object-store side of the same root protocol rather than silently discarding OCI-shaped referrer
inputs.

That non-circular root/discovery/signature protocol is mandatory for a qualified publication claim. The delivery
module implements its transport representation as an OCI image index with artifact type
`application/vnd.nvkr.publication-root.v4`: every child is an exact OCI manifest or nested index, and the canonical
root config binds each child's name, kind, artifact type, OCI descriptor digest, exact payload or root blob
digest, semantic digest, size, and optional platform. The registry tag is only a discovery hint; the publisher
returns, and the consumer requires, `repository@sha256:<root-index-digest>`. Full-layout pull materializes and verifies the
complete recursive closure before the destination becomes visible.

`publication.ociRepresentation` is an explicit Environment-owned construction choice, admitted before
artifact work and bound into Environment and Plan identity. Omission preserves existing construction
and authored bytes. Explicit `artifact-v1` uses the same wrapper format while recording the additional
authored choice. `nvkr-compatible-v1` opts into the following representation for newly constructed
NVKR wrappers; unknown selections fail with `engine-capability` before staging or generation.

| Content | Explicit compatible representation |
|---|---|
| Helm | Real Helm config and unchanged TGZ layer; omit the optional NVKR `artifactType` and retain logical type in a digest-bound annotation and publication membership |
| Binary bundles | Existing binary config and files; change only the NVKR manifest/index representation |
| Generic, Debian/APT and raw SBOM carriers | Exact payload bytes; truthful `application/vnd.nvkr.artifact.config.v1+json` for the exact `{}` config; logical type in checked annotations and membership |
| Publication metadata | Existing canonical root JSON and schema; explicit selection in the digest-bound `dev.nvkr.oci.representation` root-index annotation; compatible root wrapper/index |
| Signed SBOMs and cosign artifacts | Preserve the standard Sigstore bundle `artifactType`, empty config, subject and layer; the attestation owner constructs signed envelopes |
| Native images/indexes, disks and imported/pinned manifests | Preserve exact bytes and their own format; no conversion or promise that the registry accepts every member |

`helm-standard-v1` is a separate explicit construction profile for registries that accept the standard
Helm chart format but reject unregistered NVKR artifact/config media types. It uses the same Helm config
and unchanged chart layer as the compatible profile, omitting the chart manifest's `artifactType` and
retaining its logical type in the checked annotation and publication membership. Raw evidence owned by
a Helm output remains a separate subject-bound manifest: its canonical delivery-object binding config is
carried as `application/octet-stream`, with no manifest `artifactType`. The metadata manifest uses the same
opaque config media type for the unchanged canonical root record; its index records the explicit profile.
Readers validate the selected config profile, logical type, canonical schema, exact payload and subject
bindings. The raw evidence referrer type is the opaque config type, not a CycloneDX filter.

This profile leaves other output families and imported manifests unchanged. Signed SBOM and Cosign
envelopes retain their standard bundle `artifactType`, empty config and subject; registries must separately
admit that standard signed format. A Helm-only unsigned compatibility test does not prove acceptance of a
mixed or signed publication. Neither this option nor the compatible option changes omitted/default or
explicit `artifact-v1` construction. Existing published artifact and release-root identities stay unchanged.
Selecting the new profile before construction changes Environment/Plan identity and affected new wrapper,
evidence-subject and root identities, while preserving chart archive bytes and logical Build identity.
Existing pinned publications are never migrated; affected evidence must be generated and signed for the
new subjects. Updated consumers are required for the new profile.

The standard referrer type for a compatible raw SBOM wrapper follows its truthful config media type.
Its NVKR logical-type annotation is not the standard `artifactType` filter: a client filtering exclusively
for CycloneDX may not discover it. NVKR still checks exact manifest/document digests, subject and complete
root membership. Compatible roots require an updated reader; old-layout support in that reader does not
promise that older clients accept the compatible format. Signed-profile requirements remain mandatory.

Construction derives affected descriptors, evidence subjects and root identities before signing or
transport. Metadata export and attested completion preserve exact inspected bootstrap bytes and selected
intent; reading an old representation does not migrate it. Full declared membership remains mandatory.
Structured refusals follow [ADR-03](0003-coded-error-and-exit-code-contract.md#2-retryable-vs-input-classification).
Neither a vendor name, a successful `/v2/` response nor an ambiguous manifest rejection selects a format.
No error, capability observation or unknown result authorizes field removal, a weaker policy or retry with
different identified bytes. A different representation requires a deliberate construction transaction.

Generic registry diagnostics are owned by delivery, independent of vendor names and format construction.
A read-only base check reuses the existing pinned ORAS authentication client and registry credential owner.
Publication passively observes its existing pinned registry client's normal requests without adding probes,
reading/replacing bodies, changing retry policy or retaining secrets and raw URLs. Operation-local reports
distinguish the observed Distribution V2 API family and recognized optional `registry/2.0` advertisement
from an unknown exact OCI Distribution specification version. Authentication challenges, denials, proxy
responses and absent endpoints are observations, never evidence that a particular older protocol is supported.
Upload and referrer responses are reported separately; base reachability never establishes push permission
or custom artifact acceptance. No vendor-version inference or global capability cache is used.

Failures carry the exact typed response's request stage where available, sanitized status/codes and a next
action for credentials/permissions, endpoint/proxy routing, unsupported operations, manifest policy/media,
integrity or transient connection failures. Evidence attachment failure cannot authorize unsigned fallback.
The internal diagnostic CLI is a presentation adapter over delivery and issues no test upload or deletion.
Read-only network checks have a 15-second deadline; ambient helper behavior remains with its existing owner.
Publication retains caller deadlines; otherwise full-layout and disk pushes use a 30-minute deadline,
and metadata-root publication uses a 20-minute deadline. Observations neither mint authority nor
alter a frozen Plan, selected representation, exact signed bytes, imported manifests or required membership.

The config uses `nvkr.dev/publication-root/v4` and `application/vnd.nvkr.publication-root.config.v4+json`.
Its release metadata binds the exact Definition, Environment, compiled Plan and release-content identities.
Its output bindings carry Build Digest and exact named output membership; deployment cluster metadata is
removed. Distinct named single-platform native image outputs may reference the same exact manifest in
separate sibling repositories. Each keeps its own output, Build Subject and evidence bindings. Shared
physical descriptors require identical native media type, size, blob and semantic digests, and platform;
conflicting aliases, repeated logical names and duplicate direct index descriptors remain errors. Inspection
checks every logical output and evidence binding while accounting for the distinct physical descriptor
closure. This does not merge producer identities or grant publication or qualification authority.
Readers reject earlier metadata and removed fields. ValidationVector v3 and ReleaseSet/Inventory v4
remain implemented. The retired clearance and publication-manifest families remain reserved and nonminting;
retained transport media identifiers do not imply a current clearance issuer or verifier.

One metadata acquisition reuses its registry puller across the root and admitted sibling repositories.
Authentication negotiation is reused within each repository for that operation; the puller and its
authentication state are not retained for another acquisition. Every requested manifest, config and evidence blob retains
its exact descriptor, size, digest and complete metadata inspection checks. Session reuse neither caches
verified authority nor substitutes a previous logical member's checks. The caller's deadline and the
metadata acquisition bound still cover the complete operation.

Single-platform executable outputs use `application/vnd.nvkr.binary-bundle.v1`. The Binary Bundle's canonical config binds OS,
architecture, purpose, optional ReleaseSet and Inventory identities, and every file's name, absolute install
suggestion, mode, ordinary SHA-256, and size. Its one deterministic
`application/vnd.nvkr.binary-bundle.layer.v1.tar+gzip` layer has an OCI title, so a general-purpose client such as
ORAS can download it and ordinary `tar` can unpack it. Debian packages may also be projected into a deterministic
Acquire-By-Hash repository; that APT Projection is not a new release artifact, and an unsigned `Release` file is
development-only.

Diagnostic `release pull --output <name> --out <directory>` obtains one named output directly from the pinned
registry release root. It checks the complete bounded release metadata/evidence closure before format admission,
then downloads only the selected output's complete payload closure. Delivery checks exact descriptors and
format-specific payload membership before exposing the new destination. The supported projections are:

| Output format | Projection directly beneath the destination |
|---|---|
| `executable` | Exact regular bundle files by recorded name, SHA-256, size and mode; an explicit platform-set output writes every child's files under `<os>-<arch>/`; absolute installation suggestions are not followed |
| `disk-image` | `<output-name>.qcow2` containing the exact plain or declared LUKS2-encrypted QCOW2 payload bytes; no decryption |
| `helm-oci` | `<output-name>.tgz` containing the unchanged compressed chart archive |
| `bundle-oci` | `<output-name>.tar.gz` containing the unchanged validated generic bundle archive; no extraction or execution |
| `oci` | A standard OCI layout retaining exact native OCI or Docker schema-2 manifests, configs and layers; an aggregate OCI index includes every declared native platform and its full payload closure |
| `apt-repository` | The complete checked repository tree of regular files and owner-readable, searchable directories; every file, including indexes, is digest-bound to the archive, and links and special files are rejected |

The destination parent must already exist, and existing destinations are rejected.
Failure or cancellation before commit exposes no destination. A failed parent-directory sync after commit
reports failure even though the complete destination may exist. Delivery owns admission, metadata and payload
checks, destination publication and private temporary-data cleanup; lifecycle bounds the overall deadline.
Unknown selections fail with a coded usage error; malformed or unsupported format metadata fails with a coded
error before payload or destination work. The command does not accept a local layout, infer a host platform,
select only one aggregate platform, install or execute downloaded files, or load images into a runtime. It runs on macOS and
Linux and checks byte integrity only: signatures and consumer policy remain unverified, no verification receipt
is issued, and no accepted Release or stronger evidence lane is implied. Explicit `artifact-publication`
verification retains its complete payload and policy checks; `authenticity` retains its signature/evidence-only scope.

ADR-16's hosted artifact-check path uses a narrower delivery owner: it verifies the complete publication one
output at a time and releases non-executable payload scratch after each output's format, descriptor and
content checks. All named outputs and every declared native image child remain mandatory. The owner retains
checked control documents, evidence and exact executable bundle bytes for subsequent qualification and smoke work;
it exposes no layout or disk export for discarded payloads. Late failure or cancellation prevents issuance
and closes retained bytes. This is a retention distinction, not metadata-only verification or a new evidence
lane. The ordinary held `Publication` and verified Release export paths keep their complete payload owners.
Registry image-index import copies the already verified held closure directly into the caller's private stage,
without an intermediate layout or second complete snapshot. The import borrows the owner through completion,
preserves exact index and child bytes, and retains complete publication binding and payload checks.

The public CLI constructor emits only a visibly `diagnostic` root and requires `--allow-diagnostic` before push.
It cannot set publication identity, publication-manifest digest, or clearance digest. Qualified publishing is
not implemented. The unused qualified constructor, legacy filesystem publication adapters, clearance authentication and
release-only receipt implementation are removed. A future qualified publisher must consume
authenticated clearance, match its exact ReleaseSet, Inventory, publication manifest, payloads, referrers and
detached proof bytes, and implement the complete root commit protocol before it may emit a qualified root.
Full publication inspection verifies structural and content closure but does not authenticate a claimed qualified
root. Qualified consumption requires an implemented clearance verifier and the operator's trust policy;
no current diagnostic operation grants that authority.

The diagnostic `publish chart` command verifies a pinned local Helm OCI layout
and extracts its unchanged archive to a new local path. Its descriptive result
grants no Release authority; it uploads nothing and is not remote publication or
a production signing/verification gate.

### Executable image indexes

ADR-28 §6 owns the standard OCI image-index packaging for executable outputs with an explicit Linux
`platforms` set. Each child contains one deterministic file layer and a minimal image config without a
command or entrypoint. PublicationRoot records the `executable-index` kind and an explicit executable
binding: the aggregate Build Digest, every native Build Digest, raw-file subjects, selected executable roles
and complete semantic file records. Media types and annotations cannot select this verifier.

On the signed lane, publication signs and attests the index and every child manifest. The ordinary unsigned
GitLab profile does not sign the index or its children. Each native SBOM's OCI attachment subject
is its child manifest; its statement still names the exact raw executable. Consumers verify the complete
membership and retain every platform before exposing file access. Delivery's retained-file API requires an
explicit platform, while diagnostic `release pull` exports all platforms. Hosted qualification and native
smoke checks implement ADR-28 E7 and cover every selected executable on every required platform. Local
diagnostic and validation consumers that select a native executable remain deferred and reject an index
with `engine-capability`; E7 does not cover those CLI routes.
Missing children or evidence fail closed. These paths have local contract tests; external hosted publication
and qualification remain unexercised.

### Runnable image indexes — pipeline-attested lifecycle integration

The delivery module can assemble and open a standard runnable OCI image index over an explicit, nonempty,
unique set drawn from `linux/amd64` and `linux/arm64`. Definition v5 admits an OCI output with that explicit
`platforms` set instead of `platform`, selecting one producer independently on every required platform.
Compilation freezes all native Build Digests, results and platform-scoped evidence before index assembly.
The aggregate has its own typed logical Build Digest; it does not change native producer identity. Lifecycle
production, index-subject signing/attestation, publication and consumption are implemented and contract-tested
for the pipeline-attested lane. This does not establish a dual-native hosted release or qualified acceptance.

Each assembly input names one platform, one single-manifest OCI layout and its exact native manifest digest.
The complete request is admitted before filesystem access. Delivery captures bounded regular files through
held directory descriptors into anonymous immutable capabilities, then verifies every manifest, config,
compressed layer and expanded layer identity. Native config platform must equal its requested platform;
platform metadata on input descriptors, when present, must agree. An opened aggregate requires platform
metadata on every child. The shared native-image verifier admits baseline AMD64 (omitted variant) and
baseline ARM64 (omitted variant or `v8`) for single-image inspection/import as well as aggregate children.
This intentional native-admission restriction rejects AMD64 `v3` with `CodeVerifyFailed`; it does not
rewrite image bytes or declare that variant invalid OCI. `TestContainerImageNativeVariantAdmission`
records the standalone contract. Other variants,
unknown structural index/manifest fields, duplicate JSON keys, nested indexes, artifact/attestation manifests,
subject-bearing manifests, missing or repeated platforms/descriptors, unreachable blobs, wrong sizes,
symlinks and nonregular files fail closed. Standard image-config metadata is retained without rewriting it.

Assembly emits canonical index bytes with one descriptor per platform in sorted order. The index and native
child manifest digests are exact OCI blob identities, not logical Build Digests. Child manifest/config/layer
bytes remain unchanged; identical blobs shared by children are stored once. A held `ImageIndex` exposes
only defensive descriptions and an atomic no-replace layout writer; caller paths and descriptions cannot
substitute another child after validation. Closing joins active operations and releases the held files; shallow handle copies share synchronization and revocation.
The writer requires an existing parent directory, writes and syncs a private sibling through directory
descriptors, and atomically commits without replacing an existing destination, then syncs the parent.
Cancellation before commit removes the private stage. A directory-sync failure after commit is reported as
failure even though a complete layout may exist; callers must inspect that result before retrying.

Release v4 and PublicationRoot v4 bind aggregate identity and exact platform/child Build, payload and evidence
membership. Every child retains required native-image SBOM coverage; equal Build Digests do not substitute
for another named output/platform use. Consumer validation checks the complete membership before exposing
it, and release navigation describes the index and each child without claiming signature authority. Helm
bindings require their chart platform to belong to the index's declared and observed coverage and embed the
complete index digest. No post-build manifest rewrite or `platform: multi` is admitted. Explicit discovery
aliases follow the post-readback rule in section 2. NVKE ARC/per-output metadata-only publication composition
and a dual-native hosted build/sign/publication remain separate, unexercised integration work. See
[multi-architecture nvke-controller delivery](../multiarch-nvke-controller-delivery.md).

### 5. Credentials by reference, never embedded

The target config names a registry or repository plus a **credential reference** resolved from the CI engine's
secret mechanism, which is transport. **No secret** enters any artifact, manifest, SBOM, log, or the config
itself (SEC-09); signatures remain detached (SEC-03).

Publication verification admits a declared credential before registry resolution or pull. A missing username
or secret returns `NVKR-E-TRUST-POLICY-MISSING`, without consulting ambient Docker credentials or writing a
verification record. Resolution and closure retrieval use the same admitted credential values.

### 6. Pipeline-attested publication

NVIDIA's hosted workflow publishes signed artifact bytes to its configured OCI registry. ADR-04 owns keyless
signature/attestation storage and ADR-16 owns evidence tiers and full release acceptance. The compiler generates
one release index from named outputs; normal authors do not wire payload → root → route.
ADR-31's qualification results index is not artifact publication: it writes unsigned descriptions of
qualification attempts, never artifact bytes, to a separate object store whose target is not part of `publication`.

#### Destination staging and release by reference

Destination staging by digest is the accepted pipeline-attested transport. The publisher is split into two operations:

1. **Stage:** after observation and offline packaging, the producer's final fixed push step admits the
   destination and uploads the unchanged payload closure directly to its final output repository, untagged
   by digest. Native architecture jobs stage their own manifests and complete payload closures. After
   authenticating exact children and platform membership, the aggregate stage makes every child manifest,
   config and layer resolvable by digest in the aggregate output repository before writing the index there.
   It copies any missing child closure from its admitted staged references without changing bytes or digests;
   a manifest in another repository alone does not satisfy this requirement. No cross-repository mount is
   required. This aggregate-stage transfer is distinct from release by reference and is not a CI-storage
   round trip. The stage exports bounded preparation
   controls, raw evidence documents and immutable references bound to the exact named output, Plan and
   originating Run/attempt. No private CI payload copy is required for this output edge.
2. **Release:** a separate job authenticates those bindings and independently reads back the complete staged
   payload closure by digest, checking every descriptor, payload size/digest, format, platform and evidence
   subject before accepting it. It attests the bound evidence, derives the final metadata, signs by reference
   and publishes the release root. Signature/provenance and served evidence verification still gate completion.
   The release job does not rebuild, repack, restore from CI storage or re-upload product payloads. Bounded
   streaming readback replaces payload custody; it must finish and issue an owner-held, exact-subject receipt
   before root publication. That receipt is private to the release publisher's process; it is not passed to
   the separate post-sign verifier, which performs its own complete served-byte readback. A caller-provided
   digest or success flag cannot substitute for either boundary's checks.

Staging grants no release authority. Consumers authenticate the signed root, exact named-output membership
and subject-bound evidence under their own policy; unsigned staged objects and mutable tags are insufficient.
The release job alone holds OIDC minting authority and the `nvkr-release` environment (or the distinct
development release environment). It runs no candidate producer code. Stage and release writes are separate
effects; interrupted runs may leave unreferenced unsigned objects. Retention must preserve objects reachable
from retained signed roots and active attempts, not infer liveness from tags: staged and released content are
both digest-addressed. No server-side cross-repository mount, remote rollback or garbage-collection protocol
is assumed by this decision.

#### Adopter default and independent credentials

The platform-token profile is the default for new adopters: the source repository's own GHCR namespace, `GITHUB_TOKEN` with
job-scoped `packages: write` in producer staging and release-write jobs, `packages: read` in read-only jobs,
and OIDC signing only in release jobs. The token is supplied to the fixed registry step, never the producer
container. Its write grant nevertheless lasts for the whole job; verification and assembly in a release-write
job perform only reads but cannot receive a separately downscoped platform token. This requires zero
configured registry secrets; namespace, workflow identity, issuer and deployment policy are still admitted
explicitly. The corresponding GitLab profile uses `CI_JOB_TOKEN` for its own
project registry and job-scoped OIDC for release signing. This future signed profile is distinct from the
ordinary unsigned GitLab extension in §2 and does not enable signing there. Tekton continues to require its explicit cluster keys and service-account
separation; it does not inherit GitHub tokens or keyless identity.

**Proposed (2026-12-17, not accepted):** ADR-18 §1's [signed GitLab release profile](0018-pipeline-ir-and-ci-adapter-emission.md#proposed-signed-gitlab-release-profile)
would refine job-scoped OIDC signing into an audience-bound release-job token authorizing a remotely held,
version-pinned KMS or Vault Transit key. Consumers would pin its public key independently; project/ref and
job identity would remain signer assertions under the key-service boundary. This addition is not implemented
and grants no signing capability to the ordinary unsigned profile.

For the platform-token destination profile, repository linkage is admitted and the unlinked-package requirement is dropped. Repository-token
access can expose packages to forks of a public source repository; that exposure and the loss of independent
package principals are accepted for this profile. This does not enable fork publication, PR signing or
untrusted dispatch. Destination visibility is the staged payload's visibility; the platform-token profile does not promise binary
confidentiality from repository readers or forks. Package identity and visibility must be authenticated by
the provider; unknown or inaccessible metadata fails closed. For a private/internal publishing repository, a
successful job-token read of a `private` package is treated as the grant evidence under the assumption that
`GITHUB_TOKEN` can read only private packages granted to this repository (GitHub documents that isolation for
registry downloads, not specifically for the Packages REST API read NVKR performs; a `private` package
granted to several repositories is readable from each, so the read proves "granted to this repository", not
"owned by it", and it shows read access only, not the write role the job needs; a read-only grant is not
detected by admission). `internal` packages remain admitted on the enterprise-wide-read basis below with no
grant claim. Absent or `null` `repository` link fields stay admitted for `private` and `internal` packages
across seeding, confirmation, and later runs on private/internal publishing repositories. A present
`repository` link must carry a nonzero repository ID and canonical `owner/name` full name and name a `private`
or `internal` repository; it need not be the publishing repository, so a link to another private/internal
repository is admitted. Any other present link (malformed, invalid identity, or non-private) fails closed with
`NVKR-E-TRUST-POLICY-MISSING`. When both `NVKR_CREDENTIAL` and `NVKR_CI_REPOSITORY_TOKEN` are supplied,
platform-token admission refuses mismatched tokens; as ADR-18 notes, NVKR does not introspect token type or
scopes with GitHub if a broader credential is supplied in both bindings. Because reading a `public` package
proves no repository grant and public publishing repositories retain their existing contract, a destination
package with `public` visibility (admitted only under `publication.allowPublicPackages: true`) and every
destination of a public publishing repository continue to require exact publishing-repository linkage; the
opt-in does not change admission of `private` or `internal` packages.
Destination packages are internal/private by default; an unexpected public package fails admission before
payload writes. Public destinations require an explicit `publication.allowPublicPackages: true` in the
Environment. This boolean defaults to false when omitted, is bound into Environment/Plan identity,
and is enforced at every destination admission. This opt-in permits public visibility; it neither changes
package visibility nor waives identity, signature or evidence checks. The independent GHCR credential profile retains
its private/internal requirement regardless of this opt-in.

ADR-18 separately admits `githubCarrier: platform-token-v1` for the residual CI carrier. That opt-in
requires a private/internal source repository and a private/internal carrier readable by the job token under
the same private-grant, internal enterprise-wide-read, and present-link refusal rules above; destination
public-visibility opt-in never relaxes carrier admission. It is compatible with
this platform-token publication profile or with no publication, and incompatible with independent
publication credentials. Uploads may initialize a missing `ci-artifacts` package with the same
metadata-only seed and private/internal admission below. Downloads never seed a package.
This changes neither destination-staging migration nor release authority. Hosted carrier support is
unproven pending an explicitly authorized private/internal repository proof Run with no stored
credentials.

For private/internal publishing repositories, this revision proposes reversing the requirement for human
initialization, disabled inheritance and Write-without-Admin Actions access. NVKR accepts workflow-created
output, evidence, release, export and carrier packages as-is after authenticating their policy.
[GitHub documents](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry#pushing-container-images)
that the first workflow push with `GITHUB_TOKEN` creates a private package and automatically links the
workflow repository. NVKR nevertheless verifies visibility after creation instead of trusting this default.

[GitHub's workflow defaults](https://docs.github.com/en/packages/managing-github-packages-using-github-actions-workflows/publishing-and-installing-a-package-with-github-actions#default-permissions-and-access-settings-for-packages-modified-through-workflows)
make repository administrators package administrators and grant package-admin access to publishing
repositories. A workflow token with that
access may delete or restore versions. This revision proposes accepting that trade-off for private/internal
repositories. Package administration shares the publishing repository's trust boundary, without requiring settings
the job token cannot configure. Internal visibility allows enterprise-wide reading. There is no promise
of independent package principals or deletion isolation.
[Inheritance is normally enabled but can be disabled by the organization](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility#about-inheritance-of-access-permissions).
GitHub's public package APIs expose neither inheritance nor Actions roles; NVKR does not verify or change
them, demand an attestation, or probe deletion/restoration. Creation and metadata access must succeed.

Before any seed, NVKR authenticates a private/internal publishing repository. Each admission call checks
its complete package set before seeding. The publisher admits the release target separately first,
so its metadata seed may precede inspection of output and evidence destinations. It writes only the
existing fixed empty-image seed, without filesystem layers, source labels, Run data or product bytes.
It then reads the Packages API with the job token and requires the exact package
name/type/owner, private/internal visibility, and the job-token access and present-link policy above (absent
or `null` `repository` link fields and valid links to any private/internal repository stay admitted across
seeding, confirmation, later rechecks, and subsequent runs of existing private/internal destinations on
private/internal publishing repositories; any malformed, invalid-identity, or non-private present link fails
closed). Destination packages with `public` visibility (admitted under `publication.allowPublicPackages: true`)
and every destination of a public publishing repository continue to verify exact `repository` linkage in
package metadata. Confirmation
must succeed before the final check that
allows admission to return. Every seed check (pre-seed, confirmation, and each seeded package's final recheck)
refreshes the publishing repository's visibility while retaining its initial ID; for destinations that existed
at entry under the platform-token profile, admission performs a single publishing-repository refresh before the
final recheck loop and reuses that refreshed snapshot across those existing-destination rechecks. A changed ID
is refused. Public or unknown visibility, invalid or non-private present link
metadata, wrong package identity, inaccessible metadata and exhausted confirmation fail closed before payload
access.
Carrier uploads repeat admission immediately before
payload writes; downloads only admit existing packages. No seed or payload write changes package settings.

The admission call that seeds a destination requires private/internal visibility at confirmation and
final revalidation, even with the public opt-in. Later admission calls treat that package as existing
and apply the existing visibility and job-token access policy above. Carriers always refuse public visibility.

Public publishing repositories cannot use automatic seeding. Their existing destination behavior and
explicit public-package opt-in remain unchanged, with human initialization and linkage before dispatch.
For those repositories, operators still disable inherited access and grant **Write**, not **Admin**, under
**Manage Actions access**; NVKR does not verify those settings. Existing unsuitable packages require
operator correction.

The `privacy-probe-v1` tag is reserved for NVKR's fixed seed. A Packages API 404
does not provide atomic create-if-absent: a concurrent creator may create the package before the seed
push, which can move that tag. The seed contains no product payload and changes no visibility, link
or access setting; subsequent checks still refuse unsafe package metadata. The
[pipeline setup guide](../generate-pipeline.md#platform-token-destination-setup) describes both cases.
Contract tests cover seeding output, evidence, release, export and carrier packages, delayed confirmation,
unsafe metadata, cancellation and final revalidation. They do not establish hosted GHCR acceptance;
this seed path has no recorded external proof Run. An authorized hosted proof must start with an absent
package, record its seeded identity and private/internal job-token read, exercise payload transfer through
the generated workflow, and include a grant-isolation control against the same private package and Packages
REST endpoint confirming success with a granted repository's job token and denial with an ungranted
repository's job token from the same organization with the same package read permission (`packages: read`),
so the denial reflects the grant and is distinguishable from a permission, organization, or provider failure.
That same ungranted job token must also succeed in reading a separate private control package granted to its
own repository; record outcomes (without credentials), separating target denial from authentication,
rate-limit, and provider errors. The proof must also record that the carrier credential passed to the generated
composite transfer action equals the step's own `github.token`, because carrier admission refuses unequal
tokens. A precreated package does not cover first-time seeding.

The fixed `github:NVKR_REGISTRY_WRITE` policy is opt-in for maintained production lanes and external
registries. Its release writer stays in `nvkr-release`; producers require a distinct stage-only writer
available to their fixed push step, never a copy or widening of that environment secret. Before admitting
this profile, the implementation must fix one stage-writer credential reference and its secret home for
each production/development policy, validate its separation from the release writer, and bind it to the
fixed stage step. An arbitrary reference or missing binding must fail capability admission before work.
This decision does not allocate a secret name or enable the profile ahead of that implementation.
Independent readers retain read-only bindings. External-registry credentials follow the same split with explicitly admitted
credential references. The independent stage writer is scoped to required destination repositories and has
no OIDC or release-environment authority. The fixed stage operation performs no deletion. Registry ACLs may
not distinguish staging from other writes in one repository: the accepted residual risk includes a
compromised producer adding unsigned objects or moving
non-authoritative tags. Step-scoped delivery is not a machine boundary or a promise of append-only access.

GHCR package admission moves to the stage step, before the first payload upload. It admits the exact output
repositories and profile using metadata derived without opening payload bytes, and the push must retain the
inspected root digest. Release writes separately admit their evidence/root destinations. The independent
GHCR credential profile retains API-confirmed private/internal visibility and no repository linkage for all
target and output/evidence sibling packages; the platform-token profile uses the job-token visibility and
access policy above.
NVKR-produced Helm manifests retain source URLs in the chart archive and Helm config, but do not
promote them to `org.opencontainers.image.source`: GHCR can use that annotation to create repository
linkage after admission. This deterministic packaging rule applies across execution targets; publication
never rewrites an already identified artifact to remove the annotation.
The source repository metadata lookup uses the job's automatic repository token, passed separately only to
the fixed GHCR admission steps. Independent package credentials therefore need no source-repository scope
for this check. They are not replaced by the repository token for package metadata or registry operations;
in the platform-token profile, that token is explicitly the selected package credential. Neither enters producer containers.
Repeated metadata checks may use ADR-18's bounded operation-local authenticated ETag revalidation; no
admission check is skipped, and errors cannot reuse an earlier successful policy response.
Unknown or inaccessible policy fails closed. Public packages fail the independent GHCR profile and fail the
platform-token profile unless its explicit Environment visibility opt-in is admitted.
Both the independent-credential profile and the private/internal platform-token seed path above reuse
the metadata-only seed before admission, under their respective privacy and access policies.
After a seed, API absence alone permits up to six confirmation attempts with
2-, 4-, 8-, 16- and 32-second cancellation-aware waits. Each API check retains its existing bounded
availability/rate-limit retries under the caller's operation deadline. A 404 can also hide a package
that the credential cannot access; retrying it never grants access or bypasses the privacy check.
An explicit unsafe policy or another API error stops confirmation immediately; six absent responses
retain `trust-policy-missing`, and deadline/cancellation failures retain `timeout`. No payload upload or
repeat seed occurs during confirmation. The existing metadata inspector derives sibling references without opening product
payloads; the actual push must retain that inspected root digest. Hosted GHCR layouts outside this metadata
contract are rejected rather than falling back to unchecked publication. Local and other-registry transport
contracts remain unchanged. These checks cannot lock future provider visibility or establish independent
package grants; public-source access configuration and hosted execution remain separate operational evidence.

The signed metadata references each deliverable manifest once in its own sibling repository: binary bundle,
unchanged native container image, Helm artifact or exact-QCOW2 wrapper. The OCI index directly references only its metadata manifest. Helm has one artifact manifest, its real Chart.yaml-derived config, and one chart-archive layer — a
standards-conformant Helm OCI chart, readable by `helm pull`/`helm show`/`oras pull` without an NVKR-specific
decoder — and its former nested publication root is removed. The native image is pullable from its own output repository by its manifest
digest, without the release index. Local OCI-layout index files are handoff scaffolding, not registry wrappers.

The retained full-layout attestation path, used until its route migrates to destination staging, consumes
one disposable private preparation into a new final layout. The caller transfers
exclusive ownership with no concurrent users or writers; source and destination must share a filesystem.
Admission rejects overlapping paths, unexpected layout entries, symlinks within the source tree and
hardlinked files before signing. The inventory has the existing bounded OCI blob count.
Delivery prepares and checks the signed bundles and new metadata before claiming the source directory,
and checks its original file inventory before and after ownership transfer. Claiming atomically moves that
exact source directory into private staging without replacement. Only unchanged blobs reachable from the
final closure are moved into the final stage; old preparation metadata and raw SBOM objects are discarded.
The complete final closure is inspected before atomic no-replace publication. Payload bytes and their
descriptors remain unchanged, while signed
bundles and publication metadata derive the final root identity. No hardlink connects a retained source
layout to the final layout.

Before the source is claimed, failure preserves it. After the claim, delivery owns cleanup of the private
trees on returned failure; retry requires restoring or rebuilding the preparation. Interruption can leave
private staging but cannot publish a partially attested final layout. This is disposable workflow ownership,
not a durable resume protocol or authority recovered from a pathname. Callers must stop using the consumed
preparation; the handoff does not revoke independently held writable descriptors. Every later publication
or consumption boundary still authenticates its exact bytes. SBOM attestation and registry credentials
for release remain on generic hosted runners, outside the ARC producer boundary. The destination stage
writer is the explicit producer-side exception above.

The explicit `publication.mode: per-output-v1` runs on GitHub or under the local publication profile. It uses one
output-local publication route per required output, retaining the full compiled Plan. Each route observes its exact payload and producer records,
stages the output, reads it back independently, attests its required SBOMs, publishes the evidence, then signs and verifies its own metadata root
at `<prefix>/releases-<output>`. These roots are internal publication handoffs, not additional product outputs.
Their signed metadata binds the exact Plan digest and workflow invocation, including run attempt.
Partial retries may reuse an authenticated output-local root from an earlier attempt of the same GitHub
run. The server, repository, run ID and workflow builder must match exactly; canonical positive attempt
numbers must satisfy preparation ≤ signing ≤ the consuming attempt. Different runs, future attempts,
changed Plans or missing evidence fail closed. Signing may retry against an earlier prepared root without
rewriting its metadata or original predicate. This exception applies to pipeline-attested metadata
assembly/finalization and ADR-16's independent artifact checks; it does not relax qualified execution or live
disk ownership. Qualification authenticates the successful completion attempt separately and preserves each
output's original preparation and signing identities rather than requiring every output to be rebuilt.
Output-local chart reproduction transports its bound image packages and their producer/evidence
closure. Those packages are validation dependencies; only the selected chart enters that route's
published output membership.

Per-output GitHub handoffs move only bounded controls, evidence and references across the producer/release
boundary. The preparation producer retains complete-byte inspection and stages its exact payload closure.
The release owner authenticates the served closure before consuming its references. The SBOM attestation
operation reads only the controls and canonical documents and returns only attested controls and bundles.
On GitHub it is a step of the output's release job (ADR-18 §8) and holds no registry credential. Returned
metadata must preserve every output descriptor, repository, payload digest/size, Build Subject and release
identity. Only raw CycloneDX evidence may become a verified bundle containing the identical decoded document.
The release owner verifies those bundles under the admitted signer policy and authenticates the complete
final control/evidence closure against the readback receipt before publishing the root. No restored producer
path, detached description or caller-supplied verification flag grants this authority. The SBOM attestation
neither reads nor re-uploads payloads.

After full staged-byte readback and evidence binding, the release owner exports separate bounded signing metadata
whose root must equal the digest-pinned publication reference before the metadata is committed. This is a
pre-sign description, distinct from the remote verifier's authenticated output handoff. The signer checks
its exact route, named output, Plan, Definition, Environment and invocation bindings, re-derives all signing
subjects, and verifies required SBOM bundles before signing. The separate post-sign verifier independently
retrieves and authenticates the complete served payload closure, signatures, provenance and evidence against
the final root. The release publisher's process-local readback receipt cannot cross into that verifier;
detached signing metadata or a persisted success flag cannot replace its own byte checks. The publisher's
pre-root readback and the verifier's post-sign readback remain separate full-payload passes. Eliminating one
would require a separately specified single-process owner or authenticated cross-process record; this decision
does not introduce either. Independent consumers retain their own complete-byte verification. Legacy routes
retain their existing contracts until migrated. This removes CI payload restoration and re-upload while
retaining the pipeline-attested verification boundaries;
it does not establish qualified execution or a stronger SLSA level.

Release assembly authenticates every output-local root and its exact production predicate under the configured
workflow identity/issuer, verifies its SBOM bundles, and joins its named output to the independently frozen
requirements. It merges shared evidence only when document, subject and stage bindings agree, choosing the
first sorted output's existing bundle and repository. It publishes a single aggregate root at `<prefix>/releases`.
The aggregate identifies its current assembly invocation. Each output's `publication` binding preserves
the digest-pinned output-local root reference and its original preparation and signing invocation IDs.
These descriptions acquire authority only through the authenticated release; assembly derives them from
the verified output receipt. A finalizer retry may authenticate an unchanged aggregate from an earlier
attempt of the same run under the same ordering and Plan checks.
Assembly authenticates independent output roots with a bounded worker pool; the receipt join and shared-evidence
selection retain canonical output order. Aggregate deliverable signature/provenance verification occurs once in
the mandatory post-sign publication-verification operation, using subjects derived from the served, digest-bound
metadata closure and the unchanged identity/issuer policy. Aggregate signing does not repeat that check. A signed
aggregate alone cannot authorize a successful publication or Run: any failed output check prevents the verification
record and completion. No persisted verification record, cross-process cache or prior Run authorizes skipping a check.
Finalization and independent consumers retain their separate authentication boundaries.
The execution-only `NVKR_VERIFY_WORKERS` budget defaults to four and admits canonical integers from one through
sixteen; it changes no Plan, Build, release or evidence bytes. Workers join before return, preserve input order in
results and error reporting, and check all outputs on ordinary verification failure. Caller cancellation stops new
checks and joins active checks. Assembly emits diagnostic timings for metadata validation, remote signature/provenance,
SBOM verification and metadata construction; these timings never enter identity or evidence.
Cancellation selects the timeout code, including when an earlier output failed; the error chain and diagnostic
retain those earlier failures. A retry must perform the complete verification again.
Assembly, aggregate signing/verification and Run finalization use bounded manifests, configs, evidence bundles
and digest references; they never retrieve output payload layers. Metadata inspection issues no full-payload
verification capability. It admits at most 512 MiB of control/evidence blobs per root and rejects extra blobs.
Each output route still verifies its full payload closure. The independent Release consumer's
`artifact-publication` scope retrieves and verifies full payloads through its existing held owner.

In this mode finalization requires every provider job to succeed, then reauthenticates the aggregate root,
exact Plan/invocation-bound production predicate, output signatures/provenance and SBOM bundles. Persisted
success records and unverified metadata cannot authorize a complete Run. This is the pipeline-attested lane:
it trusts the admitted producing workflow's output-local byte checks, not qualified reproduction. Registry
read access suffices for assembly and finalization. The finalizer job receives no OIDC minting or
package-write permission. Assembly performs only reads inside the aggregate route's release job (ADR-18 §8):
the independent profile supplies a reader, while the platform-token profile retains that job token's write grant.
Production GitHub per-output publication may opt into the fixed `github:NVKR_REGISTRY_WRITE`
policy. Release publishers and signers receive that environment secret and its explicit account; verification,
assembly and finalization receive `NVKR_REGISTRY_READ` and its explicit account. Producers receive only the
distinct stage writer. These jobs request no workflow-token package permissions. Maintained production and
nightly inputs retain this opt-in policy; the platform-token profile is the new-adopter default, with its explicit fork-exposure tradeoff.
Arbitrary static credentials remain rejected. The retained maintained-production qualification profile
requires the fixed production writer policy on both the publication and every target, matching its emitted
credentials and permissions; the platform-token profile does not implicitly authorize that qualification pair.
Signed development uses the dedicated credential profile until the per-attempt mechanism below is specified
and implemented. Legacy publication without this mode
retains its full-closure assembly/finalization path. Local execution admits the new mode only under the local
publication profile, whose Run has one invocation and no retry reuse; dry-run signing does not admit it. Interrupted production runs can leave independently
published outputs; no production cross-run reuse, rollback, retention protocol or atomic multi-repository
transaction is added.

**Proposed signed GitLab per-output publication (2026-12-17, not accepted):** ADR-18 §1's signed profile would
require both §2's proposed same-project authenticated HTTPS registry admission and this addition. It would admit
`per-output-v1` only for that signed profile, with destination staging, full pre-root payload readback and separate
post-sign verification unchanged. The ordinary unsigned profile would still refuse this mode. Current GitLab
admission refuses signing and non-empty publication mode
(`pkg/nvkr/factory/gitlab.go:78` and `pkg/nvkr/factory/gitlab.go:84`).

For this proposed profile, each output-local root and its production predicate must bind the exact Plan,
GitLab API/server, project ID, pipeline ID, commit, protected ref, pipeline source, generated configuration
reference and original preparation/signing job IDs. Aggregate assembly must preserve those output bindings
and identify its own signing job; finalization must authenticate its current finalizer job and the complete
required-job set through the provider API. These GitLab pipeline/job identities replace GitHub's run/attempt
binding for this profile only. A required-job failure requires a fresh pipeline, and no output-root reuse across
pipelines or from retried required jobs is admitted. Replaced, missing or ambiguous original jobs fail closed;
no synthetic GitHub attempt number supplies GitLab authority. Consumers must verify the signed bindings under
their independent key and expected-builder policy. Those bindings remain signer assertions, not consumer-side
provider receipts. This addition requires joint acceptance with ADR-18's signed profile and changes no existing
GitHub or local retry rule. Implementation and real-server signing/publication evidence remain required.

One canonical release metadata config, carried by one manifest because an OCI index has no config, owns
the Definition, Environment and compiled Plan identities, output names, sibling repository locators, descriptor
identities, output-to-Build-Digest/component mappings, content subject and
required evidence membership. There is no separately published lifecycle-binding object. Output identity is
the deliverable manifest digest (APT retains its typed repository identity); input layout-index hashes are not
Artifact identities. The qualified representation in §4 remains a separate protocol, not a compatibility path
for former pipeline publications. The current consumer rejects pipeline roots without this metadata.

The delivery module owns the one canonical release-content projection and its digest for both producer and
consumer. It contains sorted exact output names, kinds, artifact digests, Build Digests and components; repository
references are excluded. This ownership consolidation preserves existing canonical content bytes. The compiler
still joins independently frozen output requirements to observed payloads before publication. The consumer does
not reconstruct compiler records or derive both expectations and observations from release metadata.

Consumer `authenticity` scope uses the bounded metadata/evidence reader, then authenticates the root and
every required named output's signature and subject-bound production provenance under the external policy.
It independently verifies every required SBOM bundle and enforces exact membership, subject/stage bindings
and the policy's minimum disk evidence. Aggregate images retain native child manifests/configurations and
platform-scoped evidence. It retrieves no artifact payload layers and issues only ADR-17's distinct
authentication capability, which cannot authorize export or exact-input matching. A signed disk inventory
authenticates the producer's inspection claim; this scope performs no consumer-side disk inspection.

Ordinary full-publication consumer integrity checking opens an opaque delivery publication with an explicit
lifetime. It snapshots the index and blobs into bounded anonymous retained files, verifies every reachable descriptor and evidence slot,
and checks format-specific payload membership against that exact closure. Private extraction workspaces are
removed before the capability is returned. Later source-path replacement cannot change the checked output
projection, and defensive copies cannot mutate the held view; closing releases the file capabilities and rejects
further projections. Signature and policy verification remain in the lifecycle consumer. This capability proves
integrity and membership only, never signer authority by itself. Path-based diagnostic operations retain their
independent revalidation at each call.

This full-publication owner's large QCOW2 payloads use streamed anonymous filesystem snapshots rather than
payload-sized RAM files.
The consumer snapshot root uses the process `TMPDIR` (the platform temporary directory when unset),
including when registry acquisition has a separate workspace. Before payload copies, the consumer admits
aggregate unique QCOW2 bytes against writable free space and rejects detected tmpfs/ramfs storage with
`CodeEngineCapability`; the error identifies the scratch location and asks for a disk-backed `TMPDIR`.
This is point-in-time capacity, not a reservation or proof of physical backing. Linux overlayfs reports
capacity for its writable layer but does not identify that layer's backing mount, so a non-memory-backed
statfs result cannot certify physical disk storage. General VM ephemeral scratch may be memory-backed;
its separate execution admission uses the same allocation facts without this consumer snapshot policy.
Payload export checks the exact held digest and size again, and the original publication owner controls the
snapshot lifetime. These transport capabilities cannot restore the live reconciliation receipt used by
production packaging.

Registry and local release navigation use the bounded metadata reader. It validates exact metadata digests,
schemas and memberships across the complete release metadata and evidence closure, without downloading or
reading artifact payload layers. Its detached description joins exact sibling output and evidence references,
all output memberships, Build/component subjects and evidence stage/subject bindings. Locators are explicitly
labeled as derived from the supplied root reference; the detached view does not establish registry availability.
Registry acquisition fetches sibling manifests, configs and bounded evidence documents with at most 16
concurrent member workers. First failure cancels and joins all workers before staging cleanup; synchronized
byte accounting retains the per-object and 512 MiB total acquisition bounds. Index/layout bytes remain
deterministic. Bounded control-document reads hash an owned memory snapshot; payload capabilities
still use sealed descriptors. Repeated metadata checks within one visit may reuse these verified bytes
in a private, capped 32 MiB memo, discarded between visits and before refetching a rejected cache entry.
A root-digest-keyed, expendable metadata cache rechecks each blob and the complete closure
before reuse, never caching signature or consumer-policy acceptance. A checked stage and per-root kernel
lock prevent partial cache publication; corrupt entries are refetched. Cache loss after a crash is a miss,
not a durable authority transition. Optional acquisition progress is descriptive and provisional: loading
entries and counts cannot assert completeness, even when all downloads have finished. For aggregate
images it also fetches the exact finite native child manifests/configs bound by the index and release metadata,
never their layers. Child platform, digest and size substitutions fail before a metadata view is returned. Local inspection
accepts complete or metadata-only layouts and does not probe the supplied registry namespace. Executable,
image and disk platform labels describe checked config metadata; contradictory metadata labels are rejected.
Text, readable JSON and Mermaid explicitly label metadata inspection, leave payloads, signatures and consumer
policy unverified, and report qualification as a declaration. JSON escapes nonprinting Unicode without
changing decoded string values, and empty build-subject collections are arrays. Output filtering occurs only
after the whole metadata closure is checked. The diagram presents published relationships, not an inferred
build graph. Navigation adds no canonical identity or publication authority and leaves explicit
artifact-publication verification's full payload and policy checks unchanged. Loopback-registry, admission, cancellation and zero
payload-layer download contracts include disk releases; the [historical v3 metadata browsing validation record](https://github.com/dsx-ai-factory/nvkr/blob/a00a6b11ddf711268bc10a7ea2baa33f839ccec9/docs/evidence/2026-10-06-release-browse-metadata.md)
separately records the earlier external inspection scope. Current readers require publication-root v4 and
reject that v3 release; current-schema external acceptance is not established by the dated record.

Artifact descriptions expose checked OS/architecture and Helm chart version in both bounded metadata and
held full-payload projections. Chart version is read from the exact Helm config, separately from appVersion;
full inspection also compares config metadata with the archive's Chart.yaml. Native image indexes retain
their explicit child platform membership rather than a false single-platform label. Legacy chart outputs
without a declared platform remain unlabeled. These descriptive additions do not change canonical release
content bytes or substitute for the existing typed identities.

Release description export projects the complete metadata closure into `nvkr.dev/release-description/v1`.
It requires only the immutable publication reference as metadata input; an optional cached layout must match
that exact root. No separate Plan, mapping, platform selection, producer checkout or unpublished workspace is
accepted. Export and unfiltered JSON browsing share one explicit versioned wire description, backed by the
same delivery-owned metadata reader. The schema does not directly serialize internal authority-bearing
types or add a public lifecycle object, canonical identity or publication format.

Helm output descriptions include `helm.defaultDigest` as an additive field in that read schema, using
`sha256:<64 lowercase hex>` for the final compressed chart archive. Delivery projects the existing
publication blob digest only after checking its binding to the single Helm chart-content layer.
The output's existing digest and reference continue to identify the OCI manifest. Non-Helm outputs omit
the Helm description. This spelling matches AICR's component-registry input; consumers still own mapping
outputs to registry entries and chart coordinates. Existing publication records need no migration,
and metadata-only export does not read or verify the archive bytes.

Every named output is retained, without a consumer-role dictionary or producer allowlist. Native artifacts
keep their config-declared OS/architecture; aggregate images keep the published index digest and exact child
platform membership. Helm chart version remains distinct from appVersion and says nothing about workload
compatibility. Source repository/commit descriptions remain attached to their exact evidence/output/component
bindings. There is no release-wide source pin, inferred Git tag or rule requiring all uses of one repository
to share a revision. Missing or redacted source properties stay explicit descriptions, not invented pins.

Metadata inspection scope and the publisher's declared qualification are separate fields. Export reads no
artifact payload layers and authenticates no signatures or consumer policy. Its JSON cannot restore a held
capability or become a verification receipt. Consumer-owned code selects deployment roles, target platforms,
compatible source revisions and complete offline dependencies, then authenticates accepted artifacts under
its policy. Full release verification retains its existing payload and policy checks. Unpublished packages
remain Run artifacts and are not converted into a publication by this export interface.

Each required SBOM is embedded once as a CycloneDX predicate in a signed in-toto statement inside a standard
Sigstore v0.3 bundle. Its standard OCI referrer manifest retains the bundle `artifactType`, exact `{}`
config under OCI's empty-config media type, subject and bundle layer in the owning output repository;
no raw SBOM copy is published. Its OCI subject is the associated deliverable manifest, while the statement
subject remains the exact inventoried binary, native image manifest, or source/final archive. Shared evidence
belongs to the first sorted output membership's repository. Membership binds the exact subject, stage,
canonical document digest, bundle blob and manifest digests, and typed document identity. The CLI inventories its exact binary; nvke-controller inventories
the native manifest and records the scanned OCI-export input; Helm has distinct source-archive and final-bound-
package inventories. Identical evidence may have one published document with sorted output memberships only
after each output's exact producer/evidence handoff is validated. Equal Build Digests cannot satisfy missing
output uses. Per-build indexes stay internal. Missing, substituted, duplicate or unbound evidence fails
construction and consumption. A protected pre-publication stage creates and verifies the bundles before
assembling the final release metadata; production publication and authenticated consumption reject raw
preparation evidence. Legacy finalization regenerates canonical documents from raw handoffs. Per-output finalization authenticates
the same exact document bindings through the current Run's signed metadata and independently verifies their bundles.

For disk-root and material inventories, document byte integrity is checked before provenance properties are
read. Missing provenance is reported as `CodeProvenanceMissing` before the semantic identity and exact-subject
gate; if both defects exist, that first error does not imply the subject is valid. A provenance-complete document
with a substituted semantic identity or subject fails with `CodeVerifyFailed`. Both gates remain mandatory.

Signatures, SLSA provenance and SBOMs use the same standard Sigstore v0.3 bundle format as OCI referrers
(ADR-04); their predicate types remain distinct. One root signature covers evidence and output repository/digest bindings through metadata; one SLSA attestation targets that
same root. Signature/attestation attachments stay outside the signed index to avoid circular identity. Each deliverable manifest also receives its own signature and subject-bound production attestation in its
own repository for independent consumption. Output-local and legacy signing process deliverables before their
root; per-output aggregate signing binds the assembled metadata without re-signing or re-verifying deliverables.
Hosted verification
requires every child signature and attestation before recording success. The Release consumer still authenticates
membership and SBOM coverage through the root. Standalone verification does not establish that release-wide claim. Run completion is a separate descriptive
record, not signed merely because its referenced bytes are signed. Production consumers resolve only sibling repositories within the chosen release namespace and fetch every pinned manifest.
Development consumers additionally admit the same-run earlier-attempt origins defined in the development
publication section below, preserving each output's original namespace.
Artifact-publication acceptance additionally verifies the full payload closure; authenticity explicitly leaves
payload integrity unchecked. Metadata cannot redirect credentials
to another host or namespace. The stage operation validates local bytes and uploads unchanged deliverables
to their final repositories. The release publisher checks staged bytes by reference before publishing the
release index; output-local post-sign verification independently pulls the full distributed closure. The
legacy publisher retains local validation, upload and readback until its route migrates.
Per-output aggregate verification fetches only control documents and evidence. Plain `release inspect` is descriptive and exposes deliverables, not
SBOMs as extra products. No tag-based cosign signature substitutes for qualified clearance. The full graph and
wrapper rationale are in [publication architecture](../publication-architecture.md).

A Helm output accepts one observed source archive component carrying exactly one top-level chart directory —
its name discovered from the archive itself rather than assumed, the same shape a real `helm package` .tgz has
— extracted through the bounded transport adapter and repacked deterministically, re-rooted onto the chart's
own declared name exactly as `helm package` would produce it. Lifecycle observation checks the exact archive
against its producer result and independently reproduces the publication payload. Optional Definition Helm
settings contain only a named relationship map: `helm.images: {controller: nvke-controller}` binds a chart slot to an OCI
output on the same platform, or an aggregate output containing that platform. The selected source producer owns `helm.chart` (`.` for the archive root or a
direct child directory) and each slot's `values.digest` path in `values.yaml`. Compilation joins the relationships with that output's resolved catalog,
including catalog overrides. Every catalog slot must be bound exactly once; missing mappings, unbound slots
and unknown slots fail. Mappings participate in catalog identity and are frozen in the plan, whose validation
re-derives the package bindings. The compiler adds each distinct image package as an explicit dependency and
checks exact typed source/image membership at execution. `imageOutput` is replaced by this relationship map;
old Definitions and generated plans must be migrated/regenerated.

Helm values and catalog pin sets share bounded dotted-field/literal `[key=value]` traversal in
`internal/documentpath`. Pin sets require complete selected-list membership; Helm mappings select explicit
values while permitting unrelated chart settings. All digest targets must exist as distinct string scalars.
A catalog slot's optional `values.digestFormat: sha256-hex` writes the validated SHA-256 hex
without its algorithm prefix for source templates that already supply `sha256:`. Omission
writes the full OCI digest. Unknown formats fail catalog/Plan admission; the format is catalog
identity and frozen package dataflow, not inferred from a value path or template. No template
rewriting or new digest algorithm is introduced.

Packaging inspects each native image or aggregate index package, writes its manifest or index digest to the mapped values and refreshes
wrapper-level checksums when the chart is nested. With `chart: "."`, no bookkeeping is written
inside the chart; any upstream `checksums.txt` remains chart content. Templates, repository and tag defaults remain unchanged. Source links and ambiguous value
selections fail. Values serialization preserves semantic values, not exact formatting; document-level
comments separated from the root mapping may be omitted. Template bytes remain unchanged. No Environment publication prefix enters chart bytes. An operator supplies a repository
containing the same image through deployment values. The source chart must already consume its digest
value; NVKR does not infer or rewrite template behavior. Normal Helm overrides remain possible, including
changing or clearing the digest. Deployment-value enforcement is outside this packaging contract.
Acquired charts remain immutable and cannot use these bindings.

Contract tests cover multiple slots, admission, unchanged templates and identical package bytes across
Environment repository choices. Opt-in real Helm tests render the pinned NVKE controller chart for two
repositories using the packaged digest value. This does not establish installation, signatures, runtime
availability or a new full nvke-controller-plus-charts build. See the [binding implementation guide](../declarative-helm-bindings.md).

A Helm output may instead select one acquired `raw` chart package. The compiler requires an acquisition
producer and transports its result explicitly. Packaging checks the result and a bounded, no-follow held
snapshot against the pinned pull digest, validates the chart archive, and wraps the exact compressed bytes
as the OCI chart layer. The layer digest therefore remains the upstream package pin; the enclosing manifest
has its own digest. Acquired charts cannot be repacked or image-bound. Lifecycle observation independently
reproduces the wrapper and checks its manifest. This path is exercised by a
[local four-chart NVKE Run](https://github.com/dsx-ai-factory/nvkr/blob/a187d6b702cbc1a70452760c606c2c4de1ed6618/docs/evidence/producer-acquisition-observations.md#acquired-helm-charts); it establishes neither upstream
signature verification nor qualification. Dependency scanning of acquired `raw` charts remains unsupported.

Push, sign and pull-back verification are separate effects: later failure may leave bytes or partial evidence in
the registry. No atomic remote rollback or cross-run resume is claimed. A complete local Run does not establish
the deferred qualification/manifest acceptance in ADR-16. Retention and recovery require deployment ownership.

#### Proposed Release provenance member

This layout is proposed for signed pipeline-attested Releases and is not implemented. New plain and
composite roots both use `nvkr.dev/publication-root/v6` (ADR-01 §5). Only composite roots carry the
composition record. The logical root type remains `application/vnd.nvkr.publication-root.v4` and the
config media type remains `application/vnd.nvkr.publication-root.config.v4+json`, subject to §4's
representation rules. Readers dispatch on the config's `schemaVersion`.

The root index still names only the metadata manifest. Its one layer is `provenance.json` with media
type `application/vnd.nvkr.provenance-description.v1+json`. Only `helm-standard-v1` uses
`application/octet-stream` for both config and layer. Readers require the exact types for the selected
profile, the same layer title and the same canonical [ADR-36](0036-run-and-release-provenance-description.md)
schema. The signed index binds the manifest by digest and thus the config and the layer descriptor
(title, media type, byte size and SHA-256). Count the layer against the 512 MiB metadata acquisition
bound and enforce ADR-36 §2's per-document limit before decoding. It is neither a deliverable nor a
separate referrer.

Before signing and on reading, require the description to match the config's Plan digest, content subject,
exact named outputs, native children, producer subjects and SBOM memberships. Preserve composition
bindings. For per-output publication, each output-local root is also a v6 root. Its `provenance.json`
layer describes only its own output and records its preparation invocation ID. It omits its own root
reference, which depends on the finished document, and its signing invocation ID, because signing may run
in a later attempt. In the aggregate description, each output's entry carries that output-local root's
digest-pinned reference and its preparation and signing invocation IDs. Assembly derives them from the
verified output receipt. They must equal the output's `publication` binding in the aggregate metadata, and
the preparation ID must equal the one in the output-local `provenance.json`. Before signing and on
reading, an output-local root's `provenance.json` preparation ID must equal the preparation invocation in
its own signed metadata. Assembly takes an output's other facts only from the `provenance.json` of
the root it authenticated for that output name, joins them in output order and checks them against the
final evidence selection. Reject an entry whose root or attempt belongs to another output, even when the
two outputs' payload digests match.

For a per-output v6 Release, the ADR-16 artifact check must also re-check each aggregate entry against
its output's own signed record. It authenticates the output-local root that the entry references under
the same policy. The entry's preparation ID and the facts that assembly takes from that root's
`provenance.json` must equal the root's exactly. The check rejects a differing, missing or extra fact
with `verify-failed`, naming the output and the field. The root reference and signing invocation ID are
aggregate-only and compare with the output's `publication` binding instead. A root that cannot be
fetched or authenticated keeps its existing fetch or trust code. When reading an aggregate Release, the
comparisons above that need an output-local root belong to this re-check. A reader of an output-local
root still compares its preparation ID with its own signed metadata. Comparisons within the signed
aggregate, such as an entry against its `publication` binding, stay with every reader, planning
included. Release execution runs the ADR-16 artifact check, including this re-check, before any
selected byte is staged or streamed (ADR-36 §3). Release planning reads only the signed aggregate and
its bound SBOMs (ADR-32 §3) and opens no output-local root, so an assembly defect that copies a wrong
fact that passes the aggregate and SBOM checks can reach a plan. ADR-36 §3 states this limit, and
[issue 958](https://github.com/dsx-ai-factory/nvkr/issues/958) tracks extending the re-check to planning.

Reference production attestations by their deliverable subjects.
Never include the enclosing root digest or its later signatures in the document. The release-content
projection is unchanged.

Reject missing, duplicate, extra, mistyped or substituted layers and conflicting claims. A failed v6
check cannot fall back to a legacy reader. Existing v4 and composite v5 roots retain their original
layer-free metadata manifests and signing rules. Root authentication alone never replaces the ADR-16
artifact check.

### Disposable signed development publications

The explicit GitHub development Environment can exercise the complete pipeline-attested publication graph,
including the admitted native ARC disks. It requires `per-output-v1`, real cosign signing and the GitHub OIDC
issuer. Its namespace is exactly `ghcr.io/<owner>/<repo>/development`, bound to that source repository's
`.github/workflows/nvkr-dev.yml@refs/heads/…` certificate identities with an anchored prescribed regexp.
Production workflow identities, arbitrary registry hosts/prefixes, anonymous/plain-HTTP access, mutable
image-tag configuration and arbitrary credential references fail admission before work. This is a distinct
trust policy within the existing evidence lane, not a new evidence tier or production authorization.

`pkg/nvkr/development` owns the canonical namespace grammar. The factory owner derives each actual target
as `<prefix>/runs/<run-id>/attempts/<attempt>/<repository-leaf>` from the admitted hosted invocation,
revalidating source repository, dev workflow identity and canonical positive run/attempt IDs. No GitHub
expression is interpolated into the committed Plan. The Plan binds the policy and route leaves; the runtime
projection changes only transport location. Every publication, signing and verification boundary checks the
same namespace grammar; metadata authentication admits only current or earlier attempts of the same run. Existing subject,
Plan, invocation, SBOM and signature checks remain mandatory. Native output digests and logical Build identity
are unchanged. Helm aliases remain scoped inside that attempt's output repository.

Development and production support failed-job and full-workflow retries within the same immutable GitHub
run. Retained work keeps its original source request, publication location, preparation and signing
invocations. New publication work uses the current attempt's namespace; signing and verification can
consume earlier immutable references after exact Plan, named-output and evidence checks. Assembly may
join outputs from different attempts of that run and records each original origin. Other runs, future
attempts, changed inputs and incomplete evidence fail closed. Qualification reauthenticates the full
closure against the successful completion attempt; it never treats a prior success flag as authority.
Payload and evidence locators are derived from each recorded publication origin's namespace, even when
the aggregate root is published in a later attempt. Delivery admits that change of namespace only for
canonical non-future attempts of the same development run; ordinary production references remain siblings.
Each attempt's packages remain independently discoverable for cleanup. Expired or deleted inputs require
rebuilding the affected dependency closure; a fresh dispatch does not implicitly reuse another run.

Signed development uses the dedicated development credential profile. Platform-token development
publication remains deferred; admitting fixed production packages and the CI carrier does not admit
development publication or its per-attempt package lifecycle.
The dedicated profile's fixed `github:NVKR_DEV_REGISTRY_WRITE`
reference selects only the development release publisher, with a distinct stage-only writer for producers.
Generated publishing/signing steps use that secret and `NVKR_DEV_REGISTRY_WRITE_USER`; verification,
assembly and finalization instead receive `NVKR_DEV_REGISTRY_READ` and `NVKR_DEV_REGISTRY_READ_USER`.
The usernames are provider variables. This dedicated profile grants no repository-token package-write permission.
For the independent-credential profile, the operator must configure token scopes and package ACLs so these
development principals cannot modify production packages. The same development account may hold separate
write, read-only and cleanup tokens;
token scope still differs by phase. Provider ACLs are external prerequisites, never inferred from a prefix.
Any future platform-token development route must preserve development namespaces and distinct signing identities, but does not promise independent
package principals or credential isolation from other packages accessible to the repository token.
Only a release job that signs or attests holds `id-token: write`. The grant is at job scope, so that job's
publication and verification steps share it (ADR-18 §8). For the dedicated-credential profile, the distinct
default-branch cleanup environment holds the cleanup token; branch execution receives no deletion credential.
Any future platform-token development profile requires its own deletion/restoration policy.
ADR-20 proposes accepting package-admin workflow authority for the private/internal production profile above.

Development qualification requires the dedicated development credential profile; the default platform-token
publication profile does not authorize its qualifier/smoke pair.
Development qualification may attach its distinct predicate to existing immutable output subjects in the
selected successful source run's original publication namespaces. It never rebuilds or republishes their payloads, changes
aliases, or writes production qualification predicates. The final qualifier uses the dedicated development
writer; native smoke uses the reader. Original producer signatures and complete artifact verification are
required before qualification signing. Attachments are disposable with their subject packages. Qualification
does not reserve a namespace against cleanup: run while source packages and provider metadata remain
available. Concurrent cleanup or expired inputs cause failure, not a bypass or a rebuild.

The dedicated-credential development cleanup owner supports read-only preview by default and explicit apply. It inventories
private or internal GHCR container packages under only the exact reserved namespace, authenticates account/package identity
and the matching `nvkr-dev.yml` manual-dispatch attempt, and requires completion plus at least 24 hours
of age for that attempt, the latest attempt of the same run, its package and every version. Source-repository linkage on package metadata is
not proof of ownership and is not required: preserved native images can carry upstream annotations.
Public, missing/empty and unknown visibility are rejected during inventory and again immediately before deletion.
Visibility must remain unchanged between inventory and deletion, including changes between private and internal.
Internal visibility permits enterprise-wide reading; deletion still requires package-admin authority.
The reserved namespace policy plus authenticated provider account, package and attempt checks determine
cleanup scope. Ambiguous names, malformed/unknown run records, incomplete inventories or API errors fail
closed. An active or young latest attempt retains all original packages of that run. After the complete
namespace inventory and package-metadata checks, cleanup admits at most 25 eligible packages in name order
per invocation. This bounds the expensive candidate work so a backlog can make progress within the operation
deadline. Preview reports that same batch; later invocations drain the remainder. All selected candidate
admission precedes deletion; each candidate's
package/version metadata and run eligibility are rechecked immediately before deleting that whole package.

The handwritten repository cleanup workflow uses only default-branch code, a separate protected
`nvkr-dev-cleanup` Environment and dedicated `NVKR_DEV_REGISTRY_CLEANUP` credential. Its hourly schedule
applies cleanup; manual dispatch defaults to preview. It never executes producer artifacts or feature-branch
code. Whole-package deletion removes its versions and referrers without guessing reachability from tags.
A report records candidates and API-confirmed deletions even on partial failure. Mutation is not retried
after an ambiguous outcome. Calls, response sizes and pagination are bounded and cancellation-aware.

The 24-hour age is eligibility, not an exact expiry SLA. GitHub's deletion/restoration and physical garbage
collection remain provider behavior; Sigstore transparency records remain external and are not erased.
Production packages, old shared prefixes and arbitrary registries are outside this protocol. The protocol
assumes deleted attempt namespaces are never repopulated by an external writer. Retry publication writes
new namespaces while signatures may attach to retained earlier subjects. Cleanup cannot reserve packages
against a retry starting after its final provider check; a missing subject fails closed. Provider ACL enforcement and successful real deletion require
separate external evidence.

### Local publication profile

The local profile of ADR-18 §8 drives the same publication, referrer, signing, pull-back verification and
object-store operations as hosted execution, against a loopback OCI registry and loopback S3-compatible
store. Plain HTTP and anonymous access are admitted for the loopback registry only. Object-store
destinations use HTTPS. The operator supplies the endpoint's certificate authority and an explicit temporary
identity at run time; the authority is the only trust for that endpoint. No workload-identity exchange
occurs, and a profile destination omits the role reference, which every other route requires, and authors a
literal expected bucket owner, since a local Run has no variables to resolve a reference from. Like the
signing key, neither the authority nor the credentials enter the Environment, Plan or any record.
The Run's publish, sign and copy operations name one Run-wide local invocation, which the copy joins.

The profile also admits `per-output-v1` and `selective-boot-v1` destinations. Both selective boot phases run
in the local Run with the same bodies as the hosted phase jobs, under the profile's key policy in the
`unqualified-local-execution` lane, the run-time S3 identity and authority above, and anonymous serving from a
literal-loopback origin; a bearer serving reader is refused. The key policy's trust is the configured public key, so
no keyless trust root is acquired. Hosted selective boot rules are unchanged.

Local publications are disposable. They establish interoperability of the publication code with the
selected local services. They are not provider acceptance, production-registry acceptance, a development
publication or a release. A consumer policy pinned to a hosted identity rejects them. Their lane is
`unqualified-local-execution`.

Status: Environment admission of loopback destinations, aggregate-route and per-output publication with
ephemeral-key signing and pull-back verification, the full-mirror copy and its S3-only consumption, and both
selective boot phases with S3-only selected consumption in the local lane are implemented. No producer emits an
imager boot binding yet (#516), and local disk packaging needs the deferred grouped executor and a KVM host, so
the local proof makes two test-only substitutions that release builds do not contain: a mock disk producer, and
an imager boot binding synthesized from the Environment's own boot selection. The local proof shows the consumer
authenticating and returning that binding, not a producer emitting it.

### 7. Operator release registration — deferred

An optional signed `ReleaseRegistration` index may let an operator map a segment to an already-cleared,
published release. It carries references, not artifacts or validation authority, and remains post-v1 with no
implementation. Registration is internal discovery machinery, not another normal authored product object.

A future design must use a strict versioned index, a separately allocated digest family, and explicit signer
policy. Each entry must reference exact named outputs, target platforms, authenticated publication contents and
clearance. Names, tags, paths and repository locations cannot establish identity; a byte-identical mirror
preserves the referenced identity. Deployment roles, categories, cluster context and qualification are outside
the current artifact model and must not be added to build or release identity merely to support discovery.

No endpoint adapter, registration schema, or registration authority is implemented. Any later implementation
requires its own admission, exact-byte persistence, authenticated endpoint response and operational evidence;
it cannot derive availability or qualification from a plan or caller-provided success flag.

## Consequences

**Positive**
- Operators fully control destinations; the same verified artifacts publish anywhere without changing their
  identity.
- Qualified publication is gated on verification and completeness. V1 uploads bytes before signing and
  pull-back verification; visibility alone cannot establish acceptance.
- Transports are standard and swappable, and content addressing with referrers keeps consumers on immutable
  digests.

**Negative / costs**
- The target config is an environment surface that must stay out of the build identity — a boundary reviewers
  must hold.
- Credential handling depends on the CI engine's secret mechanism, which is per-engine plumbing.

**Neutral**
- Publication identity and discovery are ADR-06; this ADR adds the *targets* and the *publish phase*, not new
  trust mechanisms.

## Alternatives considered

- **Declare publication destinations in producer instructions.** Rejected — perturbs `buildDigest` and couples a build to one
  environment; targets are transport, not definition.
- **NVKR hosts a registry or release-stream service.** Rejected — deployment owners supply storage and discovery. The v1 NVIDIA workflow publishes bytes; qualified publication remains operator-owned.
- **Qualified publication before authorization.** Rejected — only verified, cleared contents may be published
  as a qualified release. V1's distinct ordering is stated in §6.

## Follow-ups

- **ADR-17:** ownership and capability admission for production publication adapters.
- **ADR-16:** the completeness/promotion gate the release publish is bound to.

## Acceptance evidence

The selective boot-asset contract tests in `pkg/nvkr/factory/boot_publication_github_test.go` generate
and validate a GitHub workflow without a render step. They check that aggregate assembly waits for
preparation and that final publication follows aggregate signing and verification. In the
single-destination fixture, they also check that only the preparation and final selective-publication
jobs receive the S3 writer role and serving credentials. Separate completed-run carrier tests check that
inventory locators match their destinations. A Linux-only test checks that finalization requires
successful preparation and publication jobs for the tested destination. These tests do not establish a maintained hosted Run, live
S3 or HTTPS delivery, MachineImage rendering, or an EFI build or boot on `linux/amd64` or `linux/arm64`.

The container-image delivery adapter has contract tests for exact OCI-export archive import, native image
manifest/config/layer closure, decompressed layer identities, platform selection, safe archive members and
unchanged image identities inside a publication root. Public OCI outputs lower to one built OCI-export
component, checked against its producer bytes before publication; consumer projection checks the native image
and its platform. The [combined hosted Run](https://github.com/dsx-ai-factory/nvkr/blob/a187d6b702cbc1a70452760c606c2c4de1ed6618/docs/evidence/2026-09-10-combined-run.md) exercises CLI, nvke-controller and
source Helm production, image-bound chart packaging, GHCR publication, real keyless signing and complete
finalization. This historical layout had three duplicated publications. Independent consumers authenticated all three; downloaded payload checks
exercise the native image, recovered CLI and rendered chart binding. Acquired native OCI and Docker-schema-2
images have contract tests for exact producer-result edges, platform, full blob closure, byte-preserving import,
offline scanner transport and unchanged upstream manifest subjects. Only the local layout index is normalized
as transport scaffolding; upstream manifest, config and layer bytes are unchanged. A native Docker manifest is
not relabeled as an OCI manifest. These tests do not prove hosted acquisition, scanner execution, mirroring,
signing or independent registry consumption of the new acquired-image outputs. Source Helm archive selection
and exact producer observation also have focused contract tests.
This adapter does not mint qualified execution or release authority.

Current contract evidence in `pkg/nvkr/factory/*_test.go` and `pkg/nvkr/delivery/*_test.go` covers target exclusion
from build identity, independently required output membership, exact evidence closure, semantic-versus-blob
digest separation, no implicit I/O, deterministic binary and
APT layouts, recursive OCI closure verification, extraction, and rejection of missing, extra, or substituted
bytes.

The single-entry layout and stage-bound evidence require a new authorized hosted publication run.

Synthetic disk transport tests cover both declared native platforms, distinct raw-payload and wrapper identities,
component evidence membership, held consumer projection and loopback-registry byte-preserving transport.
Guard tests reject missing or unrelated receipt owners and profiles, and local admission tests reject the
unwired publication graph without execution. The successful original-live-Run receipt-to-package-to-hosted-finalization
path has not been exercised by those tests. Synthetic QCOW2 fixtures and controlled inspection seams do not
prove a complete NVKE filesystem scan, the original live build-to-inspection join, native execution, keyless
signing or production publication. Both native-generated NVKE builds and independent signed disk consumption
remain required operational evidence.

Qualified end-to-end acceptance requires publishing one cleared mixed-artifact ReleaseSet to operator-selected targets,
discovering every referrer by immutable digest, authenticating the downstream clearance, and proving that
different destinations preserve every semantic and blob identity while omitted credentials never enter logs or
payload bytes.
