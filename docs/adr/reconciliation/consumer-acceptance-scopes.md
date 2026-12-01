## Consumer acceptance scopes

Current publication-root v4 and composite v5 bind the exact Definition, Environment and Plan identities. Optional consumer
expectations are checked before external work; the lifecycle owner authenticates the complete output match
and issues a policy/publication-bound opaque receipt. Current readers reject historical v3 roots, including
the Run 37533806963 demo release. That browsing record does not establish current-schema external acceptance.

A verified publication's held closure can be exported only with its owner's
exact-input receipt and expected aggregate invocation. Named binary/chart
extraction and image export retain delivery ownership. The downstream harness
uses the held publication directly rather than adding another command interface.

The standalone input-staging command and compile-only adapter are removed.
The [NVKE nightly workflow](../../nvke-nightly.md) now selects one public hosted
AMD64 job for build and native NVKR Go E2E. It freezes NVKE main once and derives
temporary source overlays through the existing catalog/local-input owners before
the normal toolchain preparation. The existing AMD64 NVIDIA Definition/catalogs
remain the authored selection. The v0.23.0 image-input producer retains its explicit
DOCA material edge; source freezing preserves commands, materials and toolchains.
Source preparation loads each distinct catalog stack once within its bounded
invocation, retaining full per-output overlays and graph validation. Its real-Git
regression checks that shared outputs do not repeat the pinned metadata fetch;
there is no cross-invocation cache or change to the five-minute deadline.
The runtime NVKE source freeze leaves committed catalog
inputs unchanged; the native helper self-pin follows its separate maintenance owner.
`TestEndToEnd` builds fresh local Runs, bootstraps the real site
VM through kind/Lima, checks readiness and tenant workload/DNS, and joins cleanup.

Ordinary manual branch dispatch and the daily 03:17 UTC trigger are retained.
There is no promotion helper, lock ref, NVIDIA runner, protected environment,
repository secret, signing/publication permission, Actions upload or shared cache.
Build output and ordinary test outcomes enter the public job log; raw deployment
errors and identity values remain private on the disposable runner. The retired
ARM64 build/publish/consume nightly and its legacy consumer remain uninvoked.

The six-hour job passes its remaining deadline to Go, which reserves two hours
for independent cleanup. Live KVM, disk and available memory are prerequisites.
The explicit small profile selects a 7-GiB site, 3 GiB per tenant, four vCPUs and
512 MiB host/QEMU headroom in the nightly configuration. Initial admission requires
13,824 MiB; the temporary 6-GiB bootstrap backend joins before tenant creation
rechecks 6,656 MiB beside the site. This is a
functional-test allocation, not a minimum hardware or OOM-causality claim.
Four attempts of [Run 44166550042](https://github.com/njhensley/nvkr/actions/runs/44166550042)
observed 14,064–14,289 MiB available and failed the former 14,336-MiB requirement
before exercising the installer fix. Only the nightly headroom allowance changes:
reducing tenants alone cannot reduce the initial 6-GiB bootstrap requirement,
and a smaller site has no recorded acceptance. The observed range leaves
752–977 MiB above the 13-GiB peak guest allocation. Admission still fails closed
below its selected memory or CPU requirement and reserves nothing. Contract tests
cover both boundaries and the observed range.
[Fork Run 44213539138](https://github.com/njhensley/nvkr/actions/runs/44213539138)
exercised the new allowance through complete site/tenant acceptance and cleanup.
The small profile also sets the site's system reservation and the tenant's
Reserved/SystemReserved/KubeReserved memory to 256Mi, appends the guest kubelet
`--kube-reserved=cpu=1000m,memory=256Mi,ephemeral-storage=1Gi` override and restarts
it, sets OVN control-plane/node-zone memory requests to 128Mi, and adds 64Mi
memory requests to the seven site telemetry collector roles and three target
allocators. The November 3–5 small-profile runs below cover these guest settings
with the former 1-GiB host/QEMU headroom, not the revised nightly allowance or
the default reservations.

The demo supplies four 1-GiB static volumes and writable guest directories for
NKTP's persistent queues alongside the PostgreSQL and SPIRE volumes. The default
StorageClass has no dynamic provisioner. Queue data survives Pod restarts in the
site VM and is removed with that disposable VM; this is demo storage, not a
production durability claim. Database volumes are reserved for their exact
PostgreSQL and SPIRE claims so early queue claims cannot consume them while other
volumes become Available. This reservation correction has contract and rendered-chart
checks; it is later than the hosted Run recorded below.

Runtime fixes admit the installer's legacy/current controller identity, bounded
writable helper staging with source-supported shell, unchanged pinned-context
readiness convergence, current/retained image-URL placeholders and unfiltered
pool inventory with exact tenant ownership. Original private error capture,
identity rejection, actual host cloud-init/workload/DNS acceptance, unknown-completion
retention and natural tenant deletion/wait remain enforced. The existing deletion wait
can retry owner-classified joined read-command exit-1 failures after deletion starts,
without repeating the mutation. Fresh valid absence remains required; malformed
inventory, changed ownership and unsafe or canceled work are not retryable. Temporary diagnostic
classifiers, failure-only health/curl probes, console drop-ins and the resource
sampler are removed; required behavior retains focused regression coverage.

During the controller output rename, installer admission accepts `cwe` and
`nvke-controller` as the source's `imageArtifact` value. Both remain bound to the
exact checked metadata bytes; changing between them invalidates that selection.
This local admission contract does not translate Release output names for NVKE:
its source metadata must select `nvke-controller` to consume newly named Releases.
Hosted acceptance of that source-metadata transition remains unrecorded.

[Run #38](https://github.com/depohmel/nvkr/actions/runs/41684210103) completed on
November 3, 2026 (New York) on exact NVKR `6c9c0ec4b82876db5b9db9bdcf421a7c48f1fcbd`,
with frozen NVKE `cd0093ec4db83447f4cbab423d2948b75427d6af`. Fresh local builds,
identity policy/handoff/final proof, site and tenant CP/worker checks, actual host
cloud-init and exact workload/image/marker/DNS acceptance, natural deletion and
waiting, and joined VM/backend/DNS/network cleanup all passed in one attempt.
The parent passed in 5673.26 seconds, site in 7.90 and tenant in 468.92. All
post-steps succeeded and Actions artifact count was zero. Raw marker/host output
remained private; the passed tenant path enforces those checks. This record
covers that exact revision, including diagnostic removal, review fixes, the v0.23.0
main integration and preservation of its DOCA graph during source freezing.
It does not establish acceptance of later commits,
prove that earlier failed reads recurred, or resolve their private causes.

The first passing scheduled Run on `dsx-ai-factory/nvkr` main was
[Run 41766922589](https://github.com/dsx-ai-factory/nvkr/actions/runs/41766922589),
completed November 4, 2026 at 04:58:11 UTC on exact NVKR
`88756843da1d2c175110c73cfd8af095ed3728fa`, with frozen NVKE
`9c9c98e45e594b0605eb4b2f6fbb1b0cace1ec55`.
[Run 41961405274](https://github.com/dsx-ai-factory/nvkr/actions/runs/41961405274)
also passed on November 5, 2026 at 04:58:14 UTC on exact NVKR
`47853151ba22789c96f9beb9454755b2c465685a`, with frozen NVKE
`073f3318f659993a12e20a7d1eefa2b4fc6623df`.
Both were `schedule` events on `main`, completed with `conclusion=success` on
attempt 1, and passed the cleanup-bearing `TestEndToEnd` parent plus its site and
tenant subtests. All job steps and post-steps succeeded; neither Run uploaded
Actions artifacts. These records establish the hosted build/site/tenant diagnostic
and joined cleanup only for those exact source pairs and the explicit small profile.

The earlier [fork Run 44192853985](https://github.com/njhensley/nvkr/actions/runs/44192853985)
passed the 13,824-MiB initial admission at NVKR
`809a0d02b068ac90596ef61894795fa2c2c450c4` with NKTP chart injection and temporary
diagnostics that were removed before the complete Run below.

[Fork Run 44213539138](https://github.com/njhensley/nvkr/actions/runs/44213539138)
passed on November 18, 2026 at 02:27:38 UTC, attempt 1, at exact NVKR
`2b552e01a3123dba50332e1d58f2775b9f10ed67` and frozen NVKE
`d36f0b61ad1b0369087ddb3a277eec99fe63dbdb`. All 34 selected outputs, site and
tenant subtests, and the cleanup-bearing parent passed. The parent passed in
4190.20 seconds, site in 5.81 and tenant in 339.40. Initial admission observed
14,308 MiB against 13,824 required; tenant admission observed 7,950 MiB against
6,656 required. This Run used main's optional NKTP chart handling without chart
injection or temporary diagnostics, together with the controller sibling-chart,
queue storage, memory and checkout fixes. Every job step and post-step succeeded;
Actions artifact count was zero and public deployment output contained only phase
markers. Subsequent main integration and evidence-only commits are outside this
Run. Its acceptance remains unsigned functional evidence for the exact source
pair, not a Release, qualification or a passing upstream scheduled cycle.

The obsolete requirement in [#353](https://github.com/dsx-ai-factory/nvkr/issues/353)
to close [#228](https://github.com/dsx-ai-factory/nvkr/issues/228) is retired:
the maintainer already closed #228 as superseded and
[withdrew that criterion](https://github.com/dsx-ai-factory/nvkr/issues/353#issuecomment-6619290403).
The replacement is the hosted E2E from
[the hosted AMD64 change](https://github.com/dsx-ai-factory/nvkr/pull/283), with
[the validator consolidation](https://github.com/dsx-ai-factory/nvkr/pull/306)
removing `run artifact-test`. The scheduled passes do not establish acceptance of
the retired upstream bootstrap interface or its negative/cleanup matrix.

Trusted source code retains sudo/Docker access on the disposable hosted machine.
These unsigned local diagnostics grant no conformance or qualified release acceptance.

The archive correction selects source-built tarball assets in executable bundles
through exact resolved-component and producer/output membership. Helm and disk
inspection retain their separate paths. Bounded-reader, serialized-shape and
executor/finalization contracts cover exact subjects and reject method/scanner
substitution. A separate Linux ARM64 diagnostic reconstructed the simulator archive
from pinned source `6ffc2e5cae6739215b5cccf71f2692dcfa8da1c4` with the catalog's
epoch `1791419815`. The archive digest was
`sha256:dcdcf029cb3f2b72e06b9de987ab32c2ecb2e83ae73b92e1eca64235d21af5c6`;
the owning API emitted a validated `archive-content/v1` document with 13 regular
file members and no scanner claim. This was a reconstructed input, not a downloaded
CI artifact or proof of hosted publication. Its file hashes do not establish
package versions or transitive dependencies.
Site-specific NICo provisioning targets and the special TestGrid publisher remain deferred.
Unsigned runtime reports do not mint qualified conformance or promotion receipts.

Consumer Verification Policy binds `minimumDiskEvidence` into its typed digest. Pipeline-attested policy
defaults to `build-provenance-v1`, which accepts either current producer evidence mode.
The `guest-inventory-v1` minimum requires producer guest inventory for every selected disk, including FDE.
Retired `packages` and pipeline-attested `strict` minima are rejected. Qualified verification remains
deferred and cannot accept either current producer mode. Every disk in the authenticated closure must
meet that policy before a capability is issued. Synthetic publication contracts cover enforcement and
failed-policy cleanup; they do not establish production disk-release acceptance.

Consumer authenticity uses the same pinned reference and policy with a separate closeable
`AuthenticatedRelease` capability. It validates the complete metadata/evidence closure, authenticates the
root and every required named output's signature and subject-bound production provenance, and verifies
required SBOM bundles. It applies the disk-evidence minimum without downloading or reinspecting artifact
payloads. Its description reports `payloadIntegrityVerified: false`; it grants no payload export,
exact-input receipt, qualification or revocation acceptance. Contract fixtures cover rejected signatures,
missing or substituted evidence, whole-release membership, policy enforcement, capability separation and
zero payload-layer retrieval. These are controlled contracts, not a recorded external authenticity run.

Consumer signature, provenance and SBOM bundle reads resolve registry access like the consumer's payload
reads. With neither `--anonymous` nor explicit transport credentials, the bundle reader consults the same
default keychain; an explicit signing credential still takes precedence, and explicit transport passwords
are not widened to it. Bundle verification by cosign stays offline against an empty private Docker
configuration. A registry 401 or 403 on the referrers index reports `NVKR-E-FETCH-FAILED`, distinct from
`NVKR-E-SIGNATURE-INVALID`. A denied candidate does not end the search: later valid evidence still
authenticates, and with none the last candidate failure sets the code, so a sole denied candidate reports
`NVKR-E-FETCH-FAILED` while a later malformed candidate reports `NVKR-E-SIGNATURE-INVALID`. Contract tests with an `httptest` registry cover keychain-authenticated
reads, anonymous-only reads with and without a keychain, a missing or rejected keychain credential, and
the credential-plus-keychain conflict. No private-registry consumer verification has been re-run since
this change; the earlier private GHCR readback that failed with `NVKR-E-SIGNATURE-INVALID` remains the
only external record.
