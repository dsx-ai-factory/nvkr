## Object-store publication

ADR-20's [object-store publication contract](../0020-artifact-publication-and-target-configuration.md#s3-file-delivery-contract)
uses the original signed OCI publication and whole-Plan consumer receipt. Environment v2 configures required
S3 destinations. A generated ordinary publication operation retrieves the complete original payload/evidence
closure, retains original signatures/provenance, verifies every remote byte and writes an immutable transport
inventory last. Existing Run finalization requires every provider operation to succeed, including each S3 copy.
The source artifact and signature identities are unchanged; object metadata supplies no signing authority.

An S3 destination authors exactly one expected bucket owner: a literal `expectedBucketOwner`, or an
`expectedBucketOwnerRef` naming a protected GitHub workflow variable so the account ID need not appear in a
public repository. The generator binds that variable only on the destination's own publication job, the Plan
records the variable name, and both GitHub publishers require exactly twelve digits before opening a session.
`TestObjectStoreEnvironmentAdmission` (exactly-one, malformed, reserved and role-colliding references),
`TestObjectPublicationBucketOwnerReference` (binding to the one publisher job, no literal in the workflow file,
Plan identity and refusals of a missing, redirected or unplanned owner variable) and
`TestBootPhaseAccessResolvesExpectedBucketOwner` (unset, short, long, non-digit and padded values, no echo of
the value) cover this as local contracts. The Plan-versus-runtime owner comparison in the selective phase
store admission has no direct test of the reference branch. A reference makes the owner an administrator-set
variable rather than reviewed Plan bytes. No hosted Run has resolved an owner reference.

`delivery.ObjectStore` is the byte-provider boundary; the first implementation uses pinned official AWS SDK
clients, conditional creation, version/ETag-pinned reads and bounded sequential multipart cleanup. Workload OIDC
is exchanged once for a temporary session covering the operation/cleanup deadlines. Ambient profiles,
background refresh, namespace enrollment, cross-Run CAS state and a second signed delivery protocol are absent.
`sign` retains and verifies original bundles. `lifecycle` owns exact-input and aggregate/local descriptor joins
both before copying and during independent consumption. Raw/semantic subjects remain distinct from OCI
wrapper descriptors. Independent registry-disabled consumption is exposed through
`lifecycle.VerifyObjectPublication`; no equivalent CLI or `client/v1` route is implemented. The
[publication guide](../../publication-architecture.md#required-s3-copy) describes configuration and links this
boundary. No new native-file taxonomy is required to transport existing artifacts.

The linked provider dependencies are official AWS SDK for Go v2 core `v1.47.5`, credentials `v1.20.13`,
S3 `v1.114.6`, STS `v1.51.6` and Smithy Go `v1.28.7`, with their required transitive AWS modules pinned in
`go.mod`/`go.sum`. The official source/tag and Apache-2.0 license review is reflected in the generated linked
module notice inventory; no SDK config/profile/SSO resolver or transfer-manager dependency is added.
Notice drift and the repository-pinned vulnerability scanner are automated dependency gates.
`go mod verify` is a separately recorded manual local check, outside `make check` and Merge Gate;
the dated [dependency scan and notice evidence](../../evidence/2026-11-04-object-store-dependency-admission.md)
records the exact scanned head, scanner outcome and engineering-admission scope. Dependency engineering admission is separate from
operator IAM review, provider acceptance and named-decider ratification.

Local contract tests and repository checks are recorded with the implementation review. They are not a live
S3 service exercise, provider qualification, default-branch workflow acceptance or independent operational
consumer transcript. No new storage credentials, IAM permissions, boot network or deployment were provisioned
by this change. Such external evidence remains outstanding and must name the actual provider and exact Run.

S3 copying does not establish actual EFI chainload, imaging/reboot, direct VM boot, native-package installation,
Secure Boot or qualification. Downstream serving and intended-client authentication remain separate. The pinned
NVKE source documents its [imager parameter compatibility boundary](https://github.com/dsx-ai-factory/nvke/blob/ff21ba8c07cafff74b68e238a8876af11e5beded/os-image/efi/README.md#L36);
matching transport bytes cannot resolve that product decision. No live boot/install acceptance is asserted.

### Selective boot-asset publication

The [ADR-20 selective contract](../0020-artifact-publication-and-target-configuration.md#selective-boot-asset-publication-and-machineimage-binding)
has core APIs for explicit Environment v3 selection, Plan v7 phase budgets, raw QCOW2/EFI member ownership,
preliminary availability, final original membership/proof publication and independent S3-only consumption.
`PrepareBootInputs` issues the compiled expectation; `WithPreparedBootAssets` lends a revocable preliminary
receipt. `PublishBootSelection` and `VerifyBootSelection` issue only `SelectedBootReceipt` after cleanup.
Original full Release metadata remains intact; unselected payloads and proofs are not required by this route.
Old Environment, BinaryBundle and full-mirror inventory bytes retain compatibility coverage.
Selected descriptions retain unselected logical evidence entries; an omitted source on those entries is
unchecked, never verified source absence. Source acquisition reserves the full 64-GiB layer ceiling for
each selected output-local disk/executable, including the entire binary bundle around an EFI member.
The lower raw destination-object ceiling does not reduce that reservation. Phase metering bounds transfer
reads; source-layer size is checked by the retained owner after staging. Opt-in v7 read allowances and Plan
Digests change on recompilation for destination object ceilings below 64 GiB; producer Build Digests and
maintained full-mirror Plans do not.
Initial registry discovery preserves the phase exhaustion code before signature-error normalization.

`TestBootMembershipAuthenticatesOnlySelectedOriginalProofs` and its rejection table cover original aggregate,
local-root/descriptor, input/invocation, member/platform/profile and disk-evidence joins. Delivery tests cover
independent full pinned/HTTPS reads, bounded sparse restoration, deterministic inventory-last publication,
cancellation/owner cleanup and exact-attempt recovery. `TestBootS3OnlySelectedProofRoundTrip` uses the AWS SDK
against a local TLS fixture with original proof bytes and disabled registry proof discovery. Its cryptographic
runner is synthetic; it is not a live Sigstore or S3 acceptance transcript.
The round trip obtains its expectation and limits from a compiled v7 Plan and calls the exported
preparation, publication, retry and verification APIs. Private test adapters replace trust and OCI acquisition;
they preserve phase bounds and exercise post-inventory cleanup failure without claiming integrated live trust acceptance.
`TestBootSelectionAgainstS3Service` runs the same exported preparation, publication and S3-only verification
against a real S3-compatible service: `make test-boot-s3` starts a throwaway loopback SeaweedFS with a fresh TLS
CA and an anonymously readable bucket. Conditional writes, pinned reads, session-shaped credentials and
anonymous serving reads go over the wire. A same-size payload replacement fails verification at the
ETag-pinned read, which the service refuses with 412. Merge Gate runs it on AMD64 and ARM64 hosted runners
without secrets; each runner selects a synthetic non-FDE disk and imager for its own architecture. The
fixture keeps the replayed trust and OCI adapters, so this is not AWS, CDN, signing or produced-disk acceptance.

Bounded keyless verification authenticates public-good Sigstore trust through the same pinned TUF libraries
and bootstrap as cosign 3.1.3, with a fresh private cache and one phase read budget. Cosign receives that exact
trusted-root snapshot; ambient metadata and unmetered verifier trust fetches are excluded. Signed synthetic TUF
fixtures cover authentic updates, rollback-cache isolation, tampered targets, cancellation and exhausted budgets.
Live Linux cosign/TUF service acceptance remains unexercised. No new signing trust, IAM, bucket, credential,
provisioning network or retention policy is configured here.

The MachineImage formatting candidate belongs to the NVKE catalog under
`inputs/catalogs/nvke/machineimage/`, outside NVKR's root Go module. A separate Go program and maintained template consume generic
boot descriptions and proposed disk metadata, read the CRD from the catalog's locked `nvke-controller` Git commit, and
validate all rendered documents against its served OpenAPI schema before output. No CRD is vendored.
Go contracts exercise both architectures, complete pair ordering, schema rejection,
selection/metadata checks, literal URLs, exact pins, offline partial-clone reads and no partial output.
The nested-module suite runs through `make test-ci-tools` with synthetic schemas; `NVKE_SOURCE` selects
the catalog's actual pinned CRD for the rendering contracts. kube-openapi validates the admitted schema
subset. Exact CEL rule text and locations select guarded Go predicates; unknown rules anywhere in the
CRD, unsupported schema features and schema panics fail closed. The known immutability rule is skipped
for new candidates. These checks do not establish CEL-interpreter/API-server admission or EFI execution.
No producer or workflow invokes the candidate, and no production rendering API is added. Descriptions
remain unauthenticated; authorized metadata, declared producer/material integration, signed packaging,
trusted import and external boot acceptance remain unimplemented. The admitted imager profile/source pin
is owned by #516's mkosi EFI lane after step 3 and NVKE #2365. NVKE owns CRD/script conventions and
registration; generic NVKR delivery, signature and lifecycle owners retain their existing boundaries.

Generated GitHub execution is admitted only for hosted Linux jobs, keyless cosign signing and
`per-output-v1` publication. Each destination's `prepare-boot` and `publish-boot` phases run as separate
jobs. The ordinary object publication executor routes them to `lifecycle.ExecuteGitHubBootPublication`,
which calls `WithPreparedBootAssets` and `PublishBootSelection`; the command layer only dispatches. Only
those jobs receive the S3 writer role and serving reader. A bearer reader must be a dedicated secret:
Environment validation refuses `NVKR_` secrets and any credential the Environment already binds
(`TestBootBearerReaderIsDedicatedSecret`); a bearer phase with an unset token fails before reading carriers.
`TestBootGeneratedReaderBindingRefusesSubstitution` refuses a missing or substituted generated reader binding.
The final phase reads the aggregate invocation from release metadata as a description that membership
authentication must match, and refuses one from another run or a later attempt before publishing. Its
completion record names its destination; finalization refuses a relabeled or oversized record. Hosted finalization
requires every provider job, including both phases, and records each destination's pinned inventory
locator as `bootInventories` in a `nvkr.dev/run/v6` Run. Only a complete v6 Run carries locators, one per
sorted destination; v4/v5 Runs refuse the field. Local and dry-run Runs outside the local publication profile,
development, Tekton, GitLab, projection-plugin, aggregate-only and `execute-node` phase routes return
`CodeEngineCapability` before output.
`TestBootGeneratedWorkflowOrdersPhasesAndSplitsCredentials`,
`TestBootPhaseJobsReadRegistryWithoutWriteCredential`, `TestBootPublicationRefusesUnadmittedRoutes`,
`TestBootFinalizationRequiresEveryPhaseJob` (Linux) and `TestHostedBootInventoriesRequireExactPinnedLocators`
cover order, credential split, refusals and finalization on a synthetic Environment v3 fixture.
`TestBootFinalSourcesBindAggregateMetadata` binds the final phase's invocation to release metadata whose
root matches the published aggregate. `TestBootRunMajorCarriesOnlyCompleteLocators` covers the Run major.
`TestBootPhasesRoundTripRecordsIntoRunLocator` carries the preparation record to the final phase and the
final record into the Run locator through a synthetic lifecycle publisher. It then runs finalization's
locator step on a synthetic completed v6 Run, writes and inspects that record, and records a failed Run
without locators when the carrier is missing. No local fixture authenticates a hosted reference release,
so a complete per-output finalization writing `bootInventories` is first exercised by #383.
No maintained Environment carries a selective destination yet, and no maintained bundle changed. These
are generation and contract checks only. No selective provider Run, independent provisioning-client,
chainload, boot, qualification or organizational ratification evidence is claimed.

Under the ADR-18 §8 local publication profile, a local Run runs both phases itself through the same phase
body with the profile's key policy in the `unqualified-local-execution` lane, the operator's run-time S3
identity and CA, and anonymous loopback serving. It finalizes from its authenticated per-output reference
release and records `bootInventories` like hosted finalization. Explicit-key verification inside a metered
phase acquires no keyless trust root. `make e2e-local-boot` runs this end to end with hello as the imager
and a test-only mock disk: the `nvkrbootmock` build replaces the KVM Packer producer with a synthetic QCOW2
header and widens the native-ARC disk packaging admission for every local-profile Plan in that build; release
builds contain neither.
The selected disk and imager, the inventory and the full mirror then verify from a throwaway loopback
SeaweedFS over TLS alone, and the pipeline lane and an unrelated key are refused. Evidence: local
linux/amd64 runs on 2026-12-04 under emulation and the fork CI run
https://github.com/njhensley/nvkr/actions/runs/47254222887 (ubuntu-24.04). It exercises no built disk image, no
producer-emitted imager binding (#516) and no hosted Run.
Existing full-mirror evidence is unchanged. See the [operator boundary](../../publication-architecture.md#selective-boot-assets).

| Owner | Outstanding scope |
|---|---|
| [#515](https://github.com/dsx-ai-factory/nvkr/issues/515) | Core selection, raw-member proofs, limited receipts, serving, recovery and S3-only verification are contract-tested; external acceptance remains with the owners below. |
| [#517](https://github.com/dsx-ai-factory/nvkr/issues/517) | Catalog Go module/template candidate uses the CRD from pinned NVKE source; NVKR's root module remains agnostic. Production integration, admitted imager profile, authority/dependency joins, signed packaging, trusted import and chainload/imaging/first-boot evidence remain. |
| [#516](https://github.com/dsx-ai-factory/nvkr/issues/516) | Signed EFI member/platform/profile binding; separate mkosi producer lane. |
| [#384](https://github.com/dsx-ai-factory/nvkr/issues/384) | Generated GitHub phase orchestration, credential split and required finalization are contract-tested. The approved maintained Definition, Environment v3 destination and regenerated bundle remain. |
| [#383](https://github.com/dsx-ai-factory/nvkr/issues/383) | Provider/Run selected-only inventory, original proofs, pinned-read/fault evidence and independent S3-only client access. |
| [#385](https://github.com/dsx-ai-factory/nvkr/issues/385) | CLI/SDK adapters with limited results and preserved full-mirror behavior. |

The last three issues still describe whole-copy acceptance and need coordinated scope updates. Record contract, UI, provider/client and boot evidence separately; none substitutes for air-gap trust distribution, firmware trust, qualification or FDE confidentiality.
