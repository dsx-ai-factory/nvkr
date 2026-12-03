# Architecture implementation and evidence

This ledger carries no global review date: each row is current as of the change that last edited it.
ADR-01–31 own the lane-specific engineering contracts, accepted by njhensley on 2026-11-14
on the maintainer's own behalf. This acceptance does not resolve operational owner questions or unpause
the S3 work (#383–#385).
njhensley accepted the ADR-18 and ADR-20 revisions on 2026-11-20 on the maintainer's own behalf:
destination staging with platform tokens as the adopter default. Their [execution](adr-18.md) and [publication](adr-20.md) rows distinguish that decision
from the still-active CI-carrier implementation.
This ledger owns current implementation and remaining acceptance. Code and contract tests,
recorded external execution, and organizational approval are separate facts. Historical source and
schema results do not transfer to a changed candidate.

[ADR-23](../0023-upstream-artifact-behavioral-validation.md) defines upstream artifact
test interfaces in the consolidated set. Implementation and local CLI proof
are tracked below; organizational approval, CI and broader acceptance remain pending.

[ADR-24](../0024-imported-validator-catalog.md), revised 2026-11-30, defines validator registrations discovered
by path, ordered selection, binding to a completed Run, one TestEnvironment per invocation, the
`container-command/v1` executor and ValidationResult. `validators run` still executes the earlier provisional slice: an indexed catalog with loading,
discovery and frozen local-plan profile dispatch, with contract tests but no new actual upstream catalog
execution. Registration discovery, ordered selection, Run binding and the `container-command/v1` executor are
implemented and contract-tested without a command that runs them; the executor's verdict follows ADR-24's
interim process-outcome rule until a registration declares a result interpreter. `validators` (hidden, in development) is the sole NVKR interface for these suites.
Result interpreters, ValidationResult, `validators run` over registrations, migration off the index, native
AMD64/ARM64 runtime acceptance and controller/chart suites remain outstanding.

[ADR-25](../0025-generic-oci-bundles-and-aicr-producers.md) additionally admits generic OCI bundles and
ordinary pinned AICR producers. Its contract and rendering evidence remain distinct from hosted delivery
and hardware acceptance, as recorded below.

[ADR-26](../0026-definition-composition.md) defines composite Definitions: complete member Definitions pinned by
`nvkr.definition` digest, joined into one effective Definition, one Plan, one Run and one Release whose
membership is the exact union of member outputs. Implemented, contract-tested units are listed in its row
below, including named composite development bundles (U5). A historical
[83-output hosted publication](adr-26.md#hosted-gpu-site-publication) is recorded; current-candidate execution
and independent consumer verification remain unrecorded. Hosted complete-composite qualification binds composition and every output through handoff, checks, smoke,
qualification evidence and the production manifest. GPU-site production/development pairs select explicit
policies, including artifact-only bundle archive validation. Local composite qualification rehearsal and member
Release reuse remain deferred and fail closed; reuse follows the result-reuse decision.
Contract coverage includes `TestQualificationAuthenticatesCompleteComposition` and
`TestGPUCompositeQualificationPairs`; these do not establish external service or hosted acceptance.
The 2026-11-17 maintainer decision replaces the combined production path with the composite and
retires standalone family/legacy ARM64 nightly bundles. Independent consumer verification remains
unrecorded acceptance work; the decision explicitly supersedes that former retirement prerequisite (ADR-26 U10).

[ADR-27](../0027-pinned-tool-producers.md) defines pinned-tool producers: catalog components that run one released,
digest-pinned executable offline in a pinned container, with no shell, a fixed argument vector and typed material
inputs, emitting one file or a producer-written OCI layout. Units T1–T7 include the
layout-import handoff for one root with its complete explicit regular-file material closure. The AICR-specific
post-render validation boundary retains upstream verification before packaging. Current contract and local
execution evidence are recorded in [ADR-27](adr-27.md) and [AICR deployment bundles](aicr-deployment-bundles.md);
hosted Run and consumer verification remain unexercised. AICR v1.2.0-rc1 ships the local OCI layout output (NVIDIA/aicr#3538) that AICR
bundles need.

[ADR-28](../0028-multi-platform-executable-indexes.md) defines multi-platform executables: one tool source and
one lock transaction cover every platform of a release, and an executable output may declare a `platforms` set
published as a standard OCI image index over minimal per-platform images. Per-platform tool declarations,
pin lists and native utility selection are implemented; executable index outputs remain designed, not
implemented, and executables publish only as Binary Bundles. It also inventories the existing per-platform
executable deliveries to retrofit.

[ADR-29](../0029-cluster-observation-and-artifact-attribution.md) defines cluster information gathering and
optional descriptive comparison with selected NVKR artifacts. It is design only. The proposed observation
owner, shared in-process Kubernetes reader and AICR Go integration remain unimplemented and subject to
dependency admission. Existing conformance execution retains its separate strict admission and checks.

[ADR-30](../0030-authenticated-result-reuse.md) defines pipeline-attested cross-Run reuse of complete named
outputs: a Plan-derived reuse key, untrusted discovery, owner-issued acceptance receipts, typed refusals and a
`reused` Run origin. It is designed, not implemented: no code, contract test, hosted Run or qualification
exercises reuse, and every Run still executes every required output.

[ADR-31](../0031-qualification-results-index.md) defines a qualification results index: each production
qualifier attempt's unsigned outcome, and an errored outcome for a failed producer Run, published create-only
as a canonical record and a TestGrid build. Selection, projection, the publishing protocol and the
`nvkr-results-publish` helper are implemented and contract-tested. The generated publish job is not, so no Run
publishes and no TestGrid view has read an outcome.

[ADR-32](../0032-validation-plan.md) proposes a validation plan: a descriptive list of targets for one published
release, read by the fast route with no per-output verification. It is proposed and not implemented, and no executor
or workflow consumes a plan.

[ADR-33](../0033-release-export.md) proposes release export: NVKR fills a file in a format the consumer
defines, such as NVKE's install manifest, from a verified Release, checks it against the consumer's schema and
signs it in CI after publish. Nothing is implemented.

[ADR-34](../0034-management-cluster-bundle-inputs.md) records the accepted management-bundle design.
Authored files, directory staging and inventory-consuming builds for this route remain unimplemented.
In-Run toolchain binding and receipt enforcement are implemented. Compilation, receipt revocation,
recorded-result binding and credential refusals have contract tests; factory completed-evidence
revalidation has local Run evidence but no dedicated substitution test. The [ADR-34 ledger](adr-34.md)
records an unqualified local ARM64 Run; native AMD64 and hosted runtime execution remain unexercised.
Existing inventory and pinned-tool evidence does not cover the extension.

## Ledger files

Each section lives in its own file; edit only the file that owns the affected row.

- [Current boundary](current-boundary.md)
- [AICR deployment bundles](aicr-deployment-bundles.md)
- [External test output and local diagnostic boundary](external-test-output-and-local-diagnostic-boundary.md)
- [M3 MVP scope and acceptance boundary](m3-mvp-scope-and-acceptance-boundary.md)
- [M4 release manifest issuance](m4-release-manifest-issuance.md)
- [Object-store publication](object-store-publication.md)
- Support by owner, one file per owner row group: [01–03](adr-01-03.md), [04](adr-04.md), [05](adr-05.md), [06](adr-06.md), [07–08](adr-07-08.md), [09](adr-09.md), [10](adr-10.md), [11–12](adr-11-12.md), [13](adr-13.md), [14](adr-14.md), [15](adr-15.md), [16](adr-16.md), [17](adr-17.md), [18](adr-18.md), [19](adr-19.md), [20](adr-20.md), [21](adr-21.md), [22](adr-22.md), [23](adr-23.md), [24](adr-24.md), [25](adr-25.md), [26](adr-26.md), [27](adr-27.md), [28](adr-28.md), [29](adr-29.md), [30](adr-30.md), [31](adr-31.md), [32](adr-32.md), [33](adr-33.md), [34](adr-34.md)
- [Feature-branch pipeline development](feature-branch-pipeline-development.md)
- [Ubuntu 24 node-image inputs](ubuntu-24-node-image-inputs.md)
- [Native disk execution and inspection](native-disk-execution-and-inspection.md)
- [Local ARM64 development inputs](local-arm64-development-inputs.md)
- [ADR-17 CLI presentation and inspection](adr-17-cli-presentation-and-inspection.md)
- [Local ARM64 demo presentation](local-arm64-demo-presentation.md)
- [Experimental OS source producers and OVN outputs](experimental-os-source-producers-and-ovn-outputs.md)
- [Output-local publication and metadata assembly](output-local-publication-and-metadata-assembly.md)
- [Hosted artifact transport lifetime](hosted-artifact-transport-lifetime.md)
- [Native ARC disk route](native-arc-disk-route.md)
- [Maintained input and schema boundaries](maintained-input-and-schema-boundaries.md)
- [External run references](external-run-references.md)
- [Remaining decisions](remaining-decisions.md)
- [Consumer acceptance scopes](consumer-acceptance-scopes.md)
