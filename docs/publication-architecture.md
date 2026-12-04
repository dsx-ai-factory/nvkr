# One authenticated release entry point, independently consumable artifacts

The release index and its metadata live in `<publication.repositoryPrefix>/releases`. Deliverables and their
SBOM attestations live in sibling repositories named after the Definition outputs. For NVKE these are
`<publication.repositoryPrefix>/nvkectl`, `…/nvke-controller`, and `…/nvke-helm`.

## Required publication transports

The Environment can explicitly select OCI with `publication.transports: [oci]`. Omitting `transports`
preserves the existing OCI behavior and authored identity. The existing `repositoryPrefix` and credential
settings still apply to this route; output repositories remain compiler-derived.

The recognized APT-only selection is `[apt]`, and both transports are selected as `[apt, oci]` in that
sorted order. Every selected route is required. Direct APT publication is not implemented: either selection
currently returns `engine-capability` before catalog, generation or execution work, without an OCI fallback.
APT-only does not require OCI settings to report this capability gap. A local unsigned APT layout or its OCI
upload does not satisfy a request for a signed, installable APT repository.

## OCI representation

Omitting `publication.ociRepresentation` preserves the existing artifact format. Explicit `artifact-v1`
uses that format while binding the authored selection into the Environment and Plan identity.
To select the alternative NVKR wrapper format before packaging and signing, add this field to the
existing publication settings:

```yaml
publication:
  ociRepresentation: nvkr-compatible-v1
```

This changes newly constructed NVKR wrappers and records the choice in the immutable root index.
Helm archives, native images, disks and imported manifests retain applicable exact payload bytes and
formats. New signed evidence retains the standard Sigstore envelope; affected identities and attestations
are recomputed before signing. It does not guarantee acceptance of every member by every registry.
Compatible raw SBOM wrappers use a truthful NVKR config type; clients filtering only for CycloneDX
`artifactType` may not discover them. NVKR still checks complete root-bound evidence and subjects.
Use an updated NVKR consumer for this explicit profile. Existing pinned publications are not rewritten,
and a registry rejection never automatically changes this selection.

For a Helm publication to a registry that rejects unknown NVKR config media types, select the narrower
standard Helm profile instead:

```yaml
publication:
  ociRepresentation: helm-standard-v1
```

It emits a standard Helm chart manifest without custom `artifactType`, preserving the original chart
archive and Helm config. Raw Helm evidence and publication metadata use separate manifests with canonical
binding records carried under `application/octet-stream`; NVKR validates their logical types and exact
subject bindings. Signed SBOMs and Cosign artifacts keep their standard signed envelopes, which the registry
must also accept. Other output families and imported manifests retain their existing formats, so mixed
publication acceptance requires separate validation. Raw evidence discovery by CycloneDX type alone is not
supported in this profile; NVKR uses exact root membership.

Omission and explicit `artifact-v1` preserve existing construction. Existing pinned publications and release
identities are unchanged. Selecting `helm-standard-v1` creates new affected manifest, evidence-subject and
publication identities before signing; it does not rewrite an old release. Install an updated NVKR reader
before consuming the new profile. Local interoperability checks exercise stock Helm pull/show/template
and compare archive bytes; they do not establish live GitLab or hosted signing acceptance.

## Registry diagnostics

Publication observes the existing client's requests and reports the actual failing operation:
base API check, blob upload, manifest upload, evidence attachment, referrer discovery or readback.
HTTP status and structured registry error codes determine the error class and recommended next action.
Authentication refusal is distinct from an unsupported operation; `MANIFEST_INVALID` does not establish
which manifest field was rejected. DNS and certificate failures retain typed causes without displaying
credential-bearing URLs. Permanent refusals do not trigger an alternate manifest upload.

For a separate read-only base check, use the internal diagnostic adapter:

```sh
bin/nvkr factory registry-check --repository registry.example/product
```

The JSON report distinguishes the observed Distribution V2 API family, the optional advertised
`registry/2.0` header, and the exact OCI specification version, which remains unknown. A base response does
not prove push permission, artifact-type acceptance, referrer support or complete publication acceptance.
Normal publish traffic can add observations of successful upload or referrer responses; those observations
are descriptive and do not certify conformance. The check uses the publication credential pair
`NVKR_REGISTRY_USER` and `NVKR_CREDENTIAL` when both are set, otherwise the existing ambient registry
credential owner. A half-set pair is a usage error before network I/O. `--anonymous` overrides both
sources; `--plain-http` explicitly selects HTTP for a local registry. The report identifies the selected
source as `explicit`, `ambient` or `anonymous`, never a credential value. To diagnose a CI refusal, run
with the same scoped credential that publication uses; a different personal Docker login tests another identity.
Network requests have a 15-second bound; ambient credential-helper behavior remains with the existing
credential owner. The diagnostic issues no test uploads or cleanup requests. Proxy HTML and missing
endpoints produce endpoint guidance rather than a guessed older protocol or silent downgrade.
Missing V2 endpoints and unclassified protocol failures following a successful HTML/proxy base response
use non-retryable `invalid-catalog` (16). Explicit HTTP refusals, transient responses and missing digest
readback keep their established classifications.
The pinned client used by the read-only check discards structured bodies on HTTP 404. For that status,
the check reports endpoint configuration without inferring authorization or unsupported-operation details;
an existing publication failure can expose those details through its own structured diagnostics.
Publication preserves caller deadlines. Without one, full-layout and disk pushes have a 30-minute
deadline; metadata-root publication has a 20-minute deadline. A timeout requires reconciling partial
uploads and uncertain tag changes before retrying the same identified bytes.
Metadata-root publication first checks its members in a read-only phase. A timeout there identifies the
member and reports that no upload was attempted; upload uncertainty applies after the write phase begins.

## Troubleshoot Helm and registry rejections

For GitLab or another registry reporting `MANIFEST_INVALID` or `unknown media type` during a Helm push,
first inspect the failed operation and run the [read-only registry check](#registry-diagnostics).
The base API version does not establish whether that registry accepts a particular artifact format.

| Error or observation | Next action |
|---|---|
| Authentication/authorization refusal (`401` or `403`) | Check the configured credential and permissions for the exact repository. |
| Timeout, throttling (`408` or `429`) or server failure (`5xx`) | Reconcile partial uploads and uncertain tag changes, then retry transient failures with the same identified bytes. |
| `MANIFEST_INVALID` or another permanent manifest rejection | Check the manifest media type and repository policy. This code alone does not identify the incompatible field. |
| Explicit `UNSUPPORTED` diagnostic | Check the refused operation and select an admitted alternative before constructing a new publication. |
| Digest, size or readback mismatch | Investigate the exact bytes and expected digest; do not accept or rewrite mismatched artifacts. |
| HTML response or missing base endpoint | Check the registry endpoint and proxy routing; an older supported protocol has not been established. |

When the rejected format involves NVKR's optional custom `artifactType`, review the
[explicit compatible representation](#oci-representation). For Helm it retains the chart archive and real
Helm config while constructing a wrapper without that optional field. Choose it in the Environment before
planning, packaging and signing; regenerate the Plan and workflow with the updated Environment as described
in [pipeline generation](generate-pipeline.md). The new wrapper has its own digest and evidence bindings.
Existing pinned publications are preserved. Required signed profiles and complete membership remain mandatory;
the compatible setting cannot make a registry accept every imported or signed format.

## Required S3 copy

To copy every selected artifact and its original evidence to S3, use an Environment with
`apiVersion: nvkr.dev/environment/v2` and add a destination beneath the existing `publication` settings:

```yaml
publication:
  credentialRef: github:GITHUB_TOKEN
  repositoryPrefix: ghcr.io/example/product
  objectStores:
    - name: artifacts
      provider: s3
      s3:
        region: us-east-1
        bucket: example-artifact-bucket
        prefix: product/artifacts
        expectedBucketOwner: "123456789012"
        roleRef: github:ARTIFACT_PUBLISH_ROLE_ARN
```

The expected bucket owner is a pin sent with every S3 call, not a credential. Author it as the literal above, or
replace it with `expectedBucketOwnerRef: github:ARTIFACT_BUCKET_OWNER` (exactly one of the two) to keep the
account ID out of a public repository. Then set the protected workflow variable `ARTIFACT_BUCKET_OWNER` in
`nvkr-release` to the twelve-digit account ID that owns the bucket. The publisher refuses any other value before
it opens a session. The Plan records the variable name, not the ID, so changing the variable changes the pin
without a Plan change; protect it like the role variable. Only the generated GitHub publication jobs resolve it.

Keep the original signing identity, pinned cosign selection and hosted execution settings. Set the protected
workflow variable `ARTIFACT_PUBLISH_ROLE_ARN` in `nvkr-release` to the operator-provisioned workload role. The publisher obtains
a short-lived AWS session from GitHub OIDC; credentials are never authored in the Environment. Configure
role trust for audience `sts.amazonaws.com`, the exact repository and protected release Environment subject,
and the default-branch ref. The legacy subject is `repo:OWNER/REPO:environment:nvkr-release`; the immutable
form is `repo:OWNER@OWNER_ID/REPO@REPOSITORY_ID:environment:nvkr-release`. Match the actual configured subject.
In role trust, require the exact `token.actions.githubusercontent.com:repository_id`, `:repository_owner_id`,
`:ref` and `:environment` condition keys alongside `:aud` and `:sub`; AWS maps these directly, without
customizing the GitHub subject. The linked contract gives the complete condition-key names and example;
protect deployment branches, reviewers and workflow changes. Signing jobs can share that Environment and
OIDC permission, so this trusts the release context rather than isolating a single generated job. See
[the role-trust contract and official setup links](https://github.com/dsx-ai-factory/nvkr/blob/main/docs/adr/0020-artifact-publication-and-target-configuration.md#s3-file-delivery-contract).
Its prefix-scoped permissions are `s3:PutObject`, `s3:GetObject`, `s3:GetObjectVersion`,
`s3:AbortMultipartUpload` and `s3:ListMultipartUploadParts`. Independent consumers use separate read-only
credentials with `s3:GetObject` and, for versioned locators, `s3:GetObjectVersion`. A denied version read
fails without falling back to current bytes. For general-purpose SSE-KMS buckets with a customer-managed
key, the writer also needs `kms:GenerateDataKey` and `kms:Decrypt` on that key; read-only consumers need
`kms:Decrypt`. The role and key policy must authorize these uses. See [SSE-KMS permissions](https://docs.aws.amazon.com/AmazonS3/latest/userguide/UsingKMSEncryption.html).
A generic registry secret keeps its original grants; select a
scoped `GITHUB_TOKEN` or separate read credential for read-only source access. Custom S3-compatible HTTPS
endpoints and `addressing: path` are explicit
options; provider compatibility must be tested separately.

The generated S3 publication step follows the original signature and verification steps. Its failure fails
the Run. It copies the existing artifacts, signatures, provenance and SBOM bundles without changing their
subjects. Every object receives a complete pinned readback before the final immutable transport inventory
is written. The job records that exact inventory locator. Raw QCOW2 bytes are available at their digest blob
key, with the original output name and payload binding in the inventory.

Optional `transfer` fields on the destination are `maxObjectBytes`, `maxTotalBytes`, `maxObjects` and
`operationTimeoutSeconds`; defaults are 64 GiB, 256 GiB, 8192 and 1200 seconds. A total-only budget lowers the
omitted per-object default to that total when smaller; explicitly inconsistent limits remain invalid.
The complete inventory must fit before any upload, including its worst-case provider-pin encoding. The inventory
is bounded at 128 MiB, with retained proof bundles bounded at 8 MiB each and 16 MiB combined. Object-count ceilings also share
these independent byte limits. The operation timeout is at most 3509 seconds, leaving 60 seconds for
cleanup plus 30 seconds of clock skew and one second of expiry precision within a one-hour workload session.
A temporary session must cover
both deadlines; insufficient lifetime fails before writes. SDK callers use the same publication owner and
byte-provider interface. A consumer restores
the original closure and verifies every original proof and exact input/output binding under its own policy;
an inventory, ETag or S3 metadata alone is not authenticity evidence. See the
[consumer API and implementation boundary](https://github.com/dsx-ai-factory/nvkr/blob/main/docs/adr/reconciliation/object-store-publication.md#object-store-publication).

This is artifact publication. Serving an APT repository, extracting a new boot-file format, booting a disk,
installing a package and qualifying a release retain their separate contracts and acceptance evidence.

## Selective boot assets

The core lifecycle API supports an explicit Environment v3 `selective-boot-v1` destination mode with
named QCOW2 outputs and one exact EFI bundle member/profile per selected architecture. Every selected
asset is required at each boot destination. Plan v7 binds the selection, literal serving mapping and
separate preparation/final phase budgets. Existing v2 destinations continue to copy the full publication.
Public CLI/client adapters remain unavailable; [#385](https://github.com/dsx-ai-factory/nvkr/issues/385) owns them.

API integrators prepare an opaque expectation with `lifecycle.PrepareBootInputs`. In a fresh bounded phase,
`Consumer.WithPreparedBootAssets` authenticates selected original output-local publications, copies raw
QCOW2/EFI bytes, and checks complete pinned S3 and HTTPS responses. Its callback receives a live preliminary
receipt; the returned description cannot recreate that receipt or claim eventual Release membership.
After aggregate signing, `PublishBootSelection` reauthenticates original membership and proofs, repeats
both raw reads, publishes intact controls/proofs and commits/readbacks the inventory last. Completion is
withheld until cleanup succeeds. A `delivery.BootInventoryError` retains the exact attempted inventory
for `RetryBootSelection`; preserve any observed version pin when retrying.
The expected invocation is always the original aggregate's exact invocation, including on a later retry;
do not replace it with the retry process's current attempt.

Independent consumers choose the original aggregate reference/invocation, exact compiled inputs, selection,
destination, serving configuration, signer identity/issuer and disk-evidence minimum. Pass these with the
pinned inventory locator to `VerifyBootSelection`, using `selected-boot-artifacts` policy scope. Artifacts
and proofs come entirely from S3; missing bytes cannot fall back to OCI. Verification also retrieves every
raw asset through the configured HTTPS serving endpoint. Bearer readers require the configured credential;
anonymous readers pass none. An inaccessible endpoint fails verification even when S3 and trust acquisition
succeed. Independently provisioned pinned cosign and certificate/transparency trust remain required. Bounded public-good TUF acquisition is online,
so registry independence does not imply disconnected verification. The result authenticates selected
artifact bytes and their original Release membership, with no omitted-payload, freshness or boot-safety claim.

The admitted `https-content-addressed-v1` serving profile requires ordinary TLS hostname verification,
literal content-addressed paths and complete uncompressed responses. Redirects, query strings, expiring URLs,
userinfo and mutable aliases are rejected. Choose anonymous reads explicitly or provide the separate bearer
credential referenced by the serving configuration. Publisher IAM is not provisioning-client access.
Operators retain exact objects/versions and preserve DNS/CDN/TLS, digest-to-bytes mapping and read access
for the promised period. API checks establish equality at observation time, not durable availability.
Record actual provisioning-network retrieval under [#383](https://github.com/dsx-ai-factory/nvkr/issues/383);
local fixtures establish no EFI chainload, Secure Boot, imaging, reboot or first-boot acceptance.

MachineImage rendering is unavailable in production. The [NVKE catalog candidate](https://github.com/dsx-ai-factory/nvkr/blob/main/inputs/catalogs/nvke/machineimage/README.md)
is a standalone Go module and maintained template, with no renderer in NVKR's root module or vendored CRD.
It reads the CRD from the catalog's locked NVKE controller source commit and checks rendered documents
against its OpenAPI schema with kube-openapi. Guarded Go predicates implement the known creation-time
CEL rules; unknown rule text, rule locations and unsupported schema features fail closed.
Generic boot descriptions supply named raw digests, platforms and destination URLs; proposed disk metadata
remains separately supplied and unauthenticated. No producer or workflow invokes the candidate. Local
schema validation does not establish Kubernetes admission, authenticated import or boot compatibility.
The strict imager profile/source pin arrives through [#516](https://github.com/dsx-ai-factory/nvkr/issues/516)
and [NVKE #2365](https://github.com/dsx-ai-factory/nvke/issues/2365). [#517](https://github.com/dsx-ai-factory/nvkr/issues/517)
also retains authenticated render integration and amd64/arm64 boot acceptance. No MachineImage is
registered or cluster changed. Signed provenance, served-byte integrity and TLS authentication are distinct
from iPXE loader authentication and firmware Secure Boot; neither boot-enforcement claim is supported here.

### Generated selective route

`run generate` admits a selective Environment only for hosted GitHub Linux jobs, keyless cosign signing and
`publication.mode: per-output-v1`. Local and dry-run execution, development, Tekton, GitLab, projection
plugins and aggregate-only publication fail with `CodeEngineCapability` before any output. A selective
destination looks like this; every value is an operator choice, not an approved production destination:

```yaml
apiVersion: nvkr.dev/environment/v3
publication:
  mode: per-output-v1
  bootSelection:
    schemaVersion: nvkr.dev/boot-selection/v1
    disks:
      - output: node-image
        platform: linux/amd64
    imagers:
      - output: qcow-imager
        member: imager.efi
        platform: linux/amd64
        profile: example-profile-v1
  objectStores:
    - name: boot
      mode: selective-boot-v1
      provider: s3
      s3:
        region: us-east-1
        bucket: example-boot-bucket
        prefix: product/boot
        expectedBucketOwner: "123456789012"
        roleRef: github:BOOT_PUBLISH_ROLE_ARN
        # Or, instead of the literal owner: expectedBucketOwnerRef: github:BOOT_BUCKET_OWNER
      serving:
        profile: https-content-addressed-v1
        origin: https://boot.example.test
        prefix: /product/boot
        readerMode: bearer
        credentialRef: github:BOOT_READER_TOKEN
```

The workflow runs each destination in the ADR-20 order as separate jobs. `prepare-boot/<destination>`
starts after the selected output-local publications are verified. It authenticates them, copies the raw
QCOW2 and EFI bytes and checks pinned S3 and HTTPS readback. Aggregate assembly waits for that job.
`publish-boot/<destination>` starts after the aggregate is signed and verified. It reauthenticates
membership, publishes the original proofs and commits the inventory last. Only the two phase jobs receive
the S3 writer role and the serving reader. Signing jobs keep only registry and signing credentials, and
the finalizer reads the registry without S3 access. Run finalization requires provider-observed success of
every phase job, so a failure after OCI publication completed still fails the Run. The Run uses schema
`nvkr.dev/run/v6`, so readers that predate it refuse the record instead of misreading it. A completed Run
lists each destination's pinned inventory locator under `bootInventories` in `run.json`. That locator is what
[#383](https://github.com/dsx-ai-factory/nvkr/issues/383) and consumers pin; it is not a selected-artifact receipt.

Operators provide:

- The protected `nvkr-release` variable named by `roleRef`, holding the writer role ARN. Role trust, S3 and
  KMS permissions follow [Required S3 copy](#required-s3-copy).
- The secret named by `serving.credentialRef` when `readerMode: bearer`. It reaches only the two phase jobs
  and is sent to the serving origin, so it must be a dedicated reader secret. Validation refuses any
  `NVKR_` secret and any credential the Environment already binds, such as the registry writer.
  `readerMode: anonymous` passes no credential.
- A role session lifetime that covers each phase. Each phase job exchanges its own GitHub OIDC token for a
  fresh session, which must outlast `operationTimeoutSeconds` plus the 60-second cleanup and 31-second
  allowance. The default one-hour session covers the maximum.
- Retention of the exact objects, versions and inventories, plus the DNS, TLS and read access behind the
  serving origin, for the promised period. Rendered URLs are content-addressed and immutable. The transport
  provides no retention guarantee or garbage collection.
- Independent reader access for provisioning clients and verifiers. The writer role is not reader access.

NVKR changes no IAM, bucket policy, DNS or credential. Generation and contract tests do not exercise a
live provider; reconciliation records that evidence separately.

## Registry graph

Solid arrows are OCI descriptors within a repository. Dashed metadata arrows bind exact sibling locations
and manifest digests; they are not cross-repository OCI descriptors. Signature attachments are external to
what they sign.

```mermaid
flowchart TB
  subgraph release["…/releases"]
    R["Release OCI index"] --> M["Metadata manifest"]
    M --> J["Canonical config: outputs, repositories, digests, evidence membership, document digests and stages"]
    RS["Release signature and SLSA attestation"] -. authenticates .-> R
  end
  subgraph cli["…/nvkectl"]
    C["CLI manifest"] --> CC["Binary file/platform config"]
    C --> CL["CLI payload layer"]
    CB["SBOM referrer manifest"] -. "OCI subject" .-> C
    CB --> CE["Empty OCI config"]
    CB --> CD["Sigstore bundle: verification material and signed DSSE statement containing CycloneDX; exact binary subject"]
    CS["Artifact signature and SLSA attestation"] -. authenticates .-> C
  end
  subgraph image["…/nvke-controller"]
    I["Native image manifest"] --> IC["Native image config"]
    I --> IL["Native image layers"]
    IB["SBOM referrer manifest"] -. "OCI subject" .-> I
    IB --> IE["Empty OCI config"]
    IB --> ID["Sigstore bundle: verification material and signed DSSE statement containing CycloneDX; native manifest subject"]
    IS["Artifact signature and SLSA attestation"] -. authenticates .-> I
  end
  subgraph helm["…/nvke-helm"]
    H["Helm artifact manifest"] --> HC["Helm chart config: Chart.yaml metadata"]
    H --> HL["Final chart archive; exact management-plane image digest embedded"]
    HB["Final-package SBOM referrer manifest"] -. "OCI subject" .-> H
    HB --> HE["Empty OCI config"]
    HB --> HD["Sigstore bundle containing CycloneDX; final archive subject, packaging stage"]
    SB["Source SBOM referrer manifest"] -. "associated artifact" .-> H
    SB --> HE
    SB --> SD["Sigstore bundle containing CycloneDX; original source-archive subject, source-build stage"]
    HS["Artifact signature and SLSA attestation"] -. authenticates .-> H
  end
  J -. "artifact digest" .-> C
  J -. "artifact digest" .-> I
  J -. "artifact digest" .-> H
  J -. "evidence digest" .-> CB
  J -. "evidence digest" .-> IB
  J -. "evidence digest" .-> HB
  J -. "evidence digest" .-> SB
  RUN["Run completion: separate descriptive claim"]
```

## Why each wrapper exists

The release index remains one release signature target. An index has no config, so one metadata manifest
carries its canonical config. That config alone owns output names, sibling repository locators, exact
manifest identities, build bindings, and evidence membership. No deliverable or SBOM payload
is copied into the release repository, and no separate lifecycle-binding object is published.

The CLI retains its file/platform config for extraction. The management-plane image (`nvke-controller`) retains its native manifest, config and layers.
Helm has one artifact manifest, its real Chart.yaml-derived config, and one chart-archive layer — a
standards-conformant Helm OCI chart, without a nested publication root.

Each SBOM has one standard OCI referrer manifest with an empty config and one Sigstore v0.3 bundle layer.
The bundle contains the signed in-toto statement, CycloneDX predicate, certificate/key verification material
and transparency evidence. The raw CycloneDX document is not published separately. The OCI manifest provides
registry discovery and transport; the bundle supplies the SBOM's own cryptographic authentication. There is
no additional signature on the SBOM wrapper and no redundant SLSA attestation about the SBOM wrapper.

Evidence shared by multiple output projections belongs to the first sorted output membership's repository.
Other memberships reference that same exact bundle through the release. Independent referrer discovery is
available at the owning output; this avoids pretending that one OCI subject can name multiple repositories.
The maintained CLI, management-plane image and Helm outputs each own their evidence, with two distinct inventories for Helm.

## Signing and publication order

1. Build and observe outputs, generate private raw SBOMs, bind Helm to the exact management-plane image, and prepare the
   complete local release closure.
2. Create and verify a CycloneDX attestation for each SBOM's exact subject. Replace the private raw evidence
   with the verified bundles, then derive the final release metadata and index digest.
3. Publish deliverables first, their SBOM bundles next, and the release index last. Verify served manifest
   digests at the owning repositories.
4. Sign and attest each deliverable manifest, then the release index. SLSA predicates describe the producing
   Run; signing operations do not claim new builds.
5. Authenticate the root, retrieve the complete distributed closure, verify all deliverable signatures and
   provenance, and independently verify every SBOM bundle before writing successful hosted verification.

For `publication.mode: per-output-v1`, steps 1–5 run independently for each named output. Each route also
publishes an internal signed metadata root at `<prefix>/releases-<output>`, bound to the full Plan and current
workflow run attempt. Aggregate assembly verifies these roots, exact production predicates and SBOM bundles,
checks the frozen output set, and publishes only the combined release metadata at `<prefix>/releases`.
Aggregate verification and finalization fetch manifests/configs and evidence, never payload layers. The
finalizer restores six carriers (metadata, reference, signing record, predicate, verification record and cosign),
and still requires every provider job to succeed. Metadata readers reject extra blobs and enforce a 512 MiB
control/evidence limit per root. Each output's full payload validation remains in its own publication route;
independent consumers retain full payload validation under `artifact-publication` scope. The separate
`authenticity` scope authenticates root/output signatures, provenance and required SBOM bundles using the
metadata/evidence closure, and explicitly leaves payload integrity unchecked. This mode is GitHub-only and requires production cosign
signing. The assembly step and the finalizer receive only registry-read access; the finalizer job has no
OIDC or package-write permission.

The SBOM-attestation step uses the same protected workflow identity and issuer as artifact signing. Its job
has OIDC access, and the step itself receives no registry credentials. Artifact publication and signing keep
their scoped registry access on their own steps. These effects are not an atomic remote transaction: failure can leave payloads or partial evidence;
no rollback or cross-run resume is claimed.

Dry runs and unsigned local development can retain raw SBOM preparation layouts and create no signed bundles. A
publishing local Run under the local publication profile signs its SBOM bundles with the profile's ephemeral key.
An Environment with the ADR-18 §8 local publication profile is admitted only for local execution. A dry run
still passes base Plan admission, so an unsupported selection such as a bearer boot reader is refused, but it
needs neither Linux nor an executable local signer: a dry run with publication requested returns the static
graph without creating a workspace. Other local Runs under the profile require Linux. A publishing Run signs
with the ephemeral key named by `NVKR_LOCAL_SIGNING_KEY` and copies to each object store, full-mirror or selective
boot, with a temporary identity and CA supplied at run time:

| Variable | Requirement |
|---|---|
| `NVKR_LOCAL_S3_ACCESS_KEY_ID` | Access key ID of the temporary identity |
| `NVKR_LOCAL_S3_SECRET_ACCESS_KEY` | Its secret access key |
| `NVKR_LOCAL_S3_SESSION_TOKEN` | Its session token; required, so a long-lived key pair is refused |
| `NVKR_LOCAL_S3_EXPIRATION` | RFC 3339 expiry. Admission requires it to outlive the longest destination's operation timeout (20 minutes by default) plus 60 seconds of cleanup, and each copy checks its own timeout and cleanup again when it opens its session, so budget for the build and earlier destination copies too |
| `NVKR_LOCAL_S3_CA_FILE` | Absolute path to a regular PEM file of at most 1 MiB holding the endpoint's CA, the only trust for that endpoint |

After the Plan, host, signer and any inspection request are admitted and before any build, the Run reads these inputs and completes one
TLS handshake with each endpoint under that CA. A missing or short-lived input, an unreachable endpoint or a CA
the endpoint's certificate does not chain to fails there. Generation refuses the profile.
Production publication and the authenticated Release consumer reject raw preparation evidence. Production
SBOM creation uses pinned cosign `attest-blob --new-bundle-format --type cyclonedx --hash …`; the adapter then
runs `verify-blob-attestation` with the exact digest, configured identity and issuer, and normal transparency
verification. No production verification bypass is enabled.

## Subjects and evidence scope

OCI `subject` associates an evidence manifest with a deliverable for discovery. The signed statement's subject
is the precise thing inventoried: a CLI binary, the native management-plane image manifest, the original Helm source archive,
or the final bound Helm archive. These can be different digests and are not interchangeable.

The CycloneDX predicate retains the covered stage and scanner input. Release metadata binds the canonical
document digest, exact bundle blob and manifest digests, subject kind/digest, stage, and sorted output membership.
The consumer checks the signed statement's subject and reconstructs the exact canonical document before
checking those bindings. Helm source evidence cannot satisfy the final-package slot.

The release signature authenticates evidence membership and exact bytes through metadata. Individual artifact
signatures authenticate their deliverables; SBOM bundle signatures authenticate their subject-bound inventories.
Neither standalone check establishes complete release membership. Run completion remains a separate descriptive
claim, and none of these checks establishes qualified reproduction, vulnerability clearance, or deployment acceptance.

## Independent consumption

Use a trusted cosign installation and an externally selected workflow identity/issuer. Artifact signatures and
SLSA attestations are standard Sigstore v0.3 bundles under the cosign 3.1.3 contract. Select each required
predicate explicitly at the deliverable's exact manifest reference. The examples use the current NVKE
producer identity; historical Releases require their original independently trusted signer identity:

```sh
cosign verify-attestation --type https://sigstore.dev/cosign/sign/v1 \
  --certificate-identity 'https://github.com/dsx-ai-factory/nvkr/.github/workflows/nvkr-run-nvke.yml@refs/heads/main' \
  --certificate-oidc-issuer 'https://token.actions.githubusercontent.com' "$ARTIFACT_REF"
cosign verify-attestation --type slsaprovenance1 \
  --certificate-identity 'https://github.com/dsx-ai-factory/nvkr/.github/workflows/nvkr-run-nvke.yml@refs/heads/main' \
  --certificate-oidc-issuer 'https://token.actions.githubusercontent.com' "$ARTIFACT_REF"
```

Discover SBOM bundles through OCI referrers, or select their exact manifest digests from an authenticated
release. Fetch the single `application/vnd.dev.sigstore.bundle.v0.3+json` layer and verify it independently:

```sh
cosign verify-blob-attestation --bundle sbom.bundle.json --type cyclonedx \
  --digest "$EXPECTED_SUBJECT_SHA256_HEX" --digestAlg sha256 \
  --certificate-identity 'https://github.com/dsx-ai-factory/nvkr/.github/workflows/nvkr-run-nvke.yml@refs/heads/main' \
  --certificate-oidc-issuer 'https://token.actions.githubusercontent.com'
```

The expected digest comes from independently checked bytes or authenticated release metadata, not from blindly
trusting the downloaded bundle. For the management-plane image it is the native manifest digest; for CLI/Helm it is the specific binary
or archive digest. Referrer discovery alone establishes no trust. The registry adapter uses the standard
referrers API or the library's OCI fallback index; discovery indexes are not additional SBOM documents.

The NVKR adapter downloads only the required signature and provenance bundles, verifies their exact bytes with
`verify-blob-attestation`, and derives identity from the embedded certificate after successful verification.
It does not copy the artifact or fall back to legacy attachments. Existing legacy signatures/provenance must
be reissued as bundles before the updated consumer can accept them.

For qualification, select the independent qualifier identity from the reviewed policy. The following
shows the example qualifier path; it must match the actual approved workflow, and must differ from the
builder identity used above:

```sh
cosign verify-attestation --type https://nvkr.dev/qualification-evidence/v2 \
  --certificate-identity 'https://github.com/dsx-ai-factory/nvkr/.github/workflows/nvkr-qualify-nvke.yml@refs/heads/main' \
  --certificate-oidc-issuer 'https://token.actions.githubusercontent.com' "$ARTIFACT_REF"
```

Use an exact `repository@sha256:...` reference for every selected output. A valid cosign result authenticates
the attestation's signature, identity and subject; it does not implement NVKR's complete-set semantics.
Independent acceptance must also:

1. Authenticate the producer publication and derive the complete selected output set from its original,
   checked Definition/Plan, rather than from whichever attachments happen to be present.
2. Require the strict `nvkr.dev/qualification-evidence/v2` record for every exact subject under the separately
   trusted qualifier identity and issuer. Reject absent, malformed, duplicate/ambiguous or mismatched records.
3. Check the complete record binds the intended source Run and attempt, input identities, qualifier invocation
   and independently selected policy. Require all selected output verdicts and complete applicable smoke
   evidence to pass. An external suite marked `not-evaluated` supplies no passing result.
4. Require the same complete successful evidence across the entire selected set. Reject missing outputs,
   different subjects, different final qualification invocations or differing complete records, even if
   individual signatures pass. One complete record may retain authenticated original producer or worker
   attempts from permitted same-run retries.
   Earlier attachments left by a failed publication do not prove completion.

Retain the exact Run/artifact references and positive and controlled-failure verification transcript for
hosted acceptance. The commands and contract tests are not that transcript. There is no general release
authorization command in this stack; verifying one attachment cannot grant it. Current qualification
acceptance gaps remain in [reconciliation](https://github.com/dsx-ai-factory/nvkr/blob/main/docs/adr/reconciliation/m3-mvp-scope-and-acceptance-boundary.md#m3-mvp-scope-and-acceptance-boundary).

## Validation boundary

Contract tests in [delivery](https://github.com/dsx-ai-factory/nvkr/tree/main/pkg/nvkr/delivery), [signing](https://github.com/dsx-ai-factory/nvkr/tree/main/pkg/nvkr/sign) and
[factory](https://github.com/dsx-ai-factory/nvkr/tree/main/pkg/nvkr/factory) cover missing, substituted, duplicate and unbound evidence, wrong subjects
and stages, failed signing/verification, raw-evidence rejection, isolated repositories and failed fetches.
Legacy finalization compares restored raw SBOM handoffs and final Helm package inspection; per-output
finalization authenticates exact document bindings through signed metadata and independently verifies bundles.

The [recorded hosted candidate](https://github.com/dsx-ai-factory/nvkr/blob/a187d6b702cbc1a70452760c606c2c4de1ed6618/docs/evidence/2026-10-06-team-demo-pipeline.md) completed hosted publication,
signing, verification and finalization for 34 outputs, including both native disks. It used an explicitly
admitted validation branch and `build-provenance-v1` disk evidence. This does not establish main-only
execution, independent full-payload disk consumption, strict disk inspection or qualification. Current
support and remaining acceptance are owned by [reconciliation](https://github.com/dsx-ai-factory/nvkr/blob/main/docs/adr/reconciliation/README.md).

Earlier [hosted release history](https://github.com/dsx-ai-factory/nvkr/blob/a187d6b702cbc1a70452760c606c2c4de1ed6618/docs/evidence/hosted-release-history.md#cosign-bundle-discovery) retains
the mixed-attestation discovery incident and its exact cosign interoperability limits. Historical
layouts and unsigned loopback replays do not establish acceptance of the current publication format.

See the pinned [cosign attestation options](https://github.com/sigstore/cosign/blob/v3.1.3/cmd/cosign/cli/options/attest_blob.go)
and [verification options](https://github.com/sigstore/cosign/blob/v3.1.3/cmd/cosign/cli/options/verify.go) for the adapter's command contract.
