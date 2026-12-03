## Support by owner

Maintained native disk Environments select guest-inventory-v1 for plain and
FDE outputs on AMD64 and ARM64. The NVKR-side template patch runs the pinned
Syft 1.51.1 executable offline after package provisioning, downloads CycloneDX
1.5, and removes the scanner and report before shutdown. The original Packer
owner retains the report; factory binds its normalized package inventory and
scanner digest to the final QCOW2 subject. The existing SBOM attestation path
carries this explicit producer-reported scope.

build-provenance-v1 remains the fallback. Consumer policy can require
guest-inventory-v1; retired strict and installed-package disk modes cannot
satisfy current publication admission. Guest inventory describes the running
guest before shutdown. It does not establish independent final-filesystem
inspection, file reconciliation, confidentiality or key hygiene.

Focused contracts cover deterministic inventory projection, exact final subject,
malformed reports, bounded download transport, original report ownership and
revocation. The patch passes apply and reverse checks against the pinned NVKE
template. The [native hosted attempt at 9fbabc03](https://github.com/dsx-ai-factory/nvkr/actions/runs/46756968082)
built all eight runtime images and launched their consumers by the computed manifest
digests. All eight Packer builds completed after guest Syft execution, report download
and cleanup. Six disk jobs admitted nonempty bounded report transport, then failed
source SBOM construction because in-Run runtime metadata still used an empty prebuilt
toolchain property. The two Ubuntu 26 ARM64 jobs failed the combined report-transport
check; the logs do not establish which condition failed. Raw guest reports were not
retained, so nonempty normalized guest package inventory remains unverified. No disk
evidence packaging, disk publication or guest SBOM attestation completed.

The corrective contracts carry the selected runtime producer plus authenticated
manifest/config observations into source SBOMs and reject substitutions when reading
persisted evidence. Transport failures distinguish tar reads, type, name, empty or
oversize reports and report count, with bounded header diagnostics. The
[subsequent native Run at 209a2636](https://github.com/dsx-ai-factory/nvkr/actions/runs/46798962372)
built and admitted all eight runtimes and completed every guest scan and Packer build.
All four AMD64 and both Ubuntu 24 ARM64 outputs passed guest evidence packaging,
including nonempty package inventory and final QCOW2 binding, then failed destination
staging because its stage-only writer was unavailable. Ubuntu 26 ARM64 plain/FDE
reports were 17,034,810/17,060,801 bytes and exceeded the then-current 16 MiB cap.
All eight disk attestation/publication/signing jobs were skipped. Raw guest SBOMs
and exact package counts were not independently retrieved.

The guest-report transport and readback limit is now a hard 32 MiB (33,554,432 bytes),
matching the existing inventory-document limit. Focused boundary contracts cover
acceptance through the exact cap and refusal above it without truncation. Both guest
commands already disable Syft file metadata selection. The
[native Run at 5012cd18](https://github.com/dsx-ai-factory/nvkr/actions/runs/46826868582)
completed runtime admission, guest inventory packaging, immutable staging, SBOM
attestation, publication, signing and hosted verification for seven of eight disks:
all four AMD64 outputs and the Ubuntu 26 plain/FDE and Ubuntu 24 FDE ARM64 outputs.
This includes all four FDE outputs and both formerly oversized Ubuntu 26 ARM64 reports.
The successful packaging gates enforce nonempty package inventory and final QCOW2
binding; raw report sizes and exact guest package counts were not independently retrieved.
These are development-root publications, not default-branch production releases or
qualified acceptance. Ubuntu 24 plain ARM64 failed KVM admission on attempt 1;
attempt 2 built and admitted its runtime but timed out waiting three hours for guest
SSH, before scanning or producing a QCOW2. Its underlying boot/SSH cause is unknown.
Overall native acceptance remains seven of eight; subsequent merge and review fixes
have not been exercised by a native Run. See the
[operator migration steps](../../node-images.md#migrate-from-published-native-toolchains-and-out-of-band-disk-inspection).

| Owner | Implemented and contract-tested | Remaining capability or acceptance |
|---|---|---|
| 13 Evidence | Executable-target SBOMs select architecture-specific toolchain pins for Linux and Darwin ARM64 while preserving native Go compiler identities, without widening execution admission; exact offline binary/image dependency scanning, separate `InspectDebianArchiveMetadata` diagnostics and bounded Helm metadata inventories, including acquired raw charts; separately scoped archive member/hash inventories for source tarball assets in executable bundles; stage-bound signed CycloneDX bundles; declared upstream evidence intake for CycloneDX 1.4–1.6 or SPDX 2.3 JSON SBOMs and in-toto v0.1/v1 SLSA v1 provenance, read from `file://`, `https://` or a pinned release archive member, with Sigstore v0.3 provenance bundles verified by a digest-pinned cosign under a declared signer identity and issuer, as a package contract; no command invokes this intake since the legacy `sbom` and `attest` commands were removed; NVKE original-owner producer/material evidence and final-QCOW2-bound guest inventory; neutral bounded Debian payload scanning in an in-Run runtime | Archive inventories describe files, not package dependencies; their hosted producer path remains unexercised. Raw Debian outputs preserve their source-created bytes and ordinary producer/result subject; publication adds a standard carrier and selected scanners use the bounded pinned-reader payload path. Factory callers retain ordinary hint-free binary inspection; no maintained factory output invokes the separate Debian metadata diagnostic. Dependency SBOM attachment and serialized BOM validation reject its method. Raw-Debian carrier, graph and payload-inspection contracts are local evidence; no hosted signed raw-Debian Run or real package-install acceptance is recorded. Seven native outputs completed guest inventory packaging and signed, attested development-root publication at 5012cd18; Ubuntu 24 plain ARM64 remains unaccepted. The out-of-band disk inspection stack is retired. Upstream-signature contract tests use the AICR v1.1.2 linux/amd64 attestation and SPDX SBOM with a fake cosign runner; one opt-in local run of cosign v3.0.6 on macOS verified that bundle online. No maintained catalog declares signed upstream evidence yet, the stock cosign path is Linux-only, and offline/air-gapped trust roots are unsupported. Optional pipeline-attested vulnerability reports are designed in ADR-13 §3 only; scanner execution, report schema implementation and signed report membership/verifier are not implemented. Qualified report-to-SBOM receipts and publisher-evidence adapters are removed; qualified signed evidence publication remains deferred |

## Optional vulnerability report contract

G1 defines `nvkr.dev/vulnerability-scan/v1` in [ADR-13 §3](../0013-supply-chain-evidence.md#3-optional-pipeline-attested-vulnerability-reports--design-contract)
for report-only pipeline-attested evidence. It binds named output, stage/subject and OCI child membership,
inventory, scanner, DB, policy, coverage and raw/semantic result digests. Operational timing stays outside
logical Build identity. Findings do not add a merge/publication gate; failed or unsupported collection is
incomplete, never clean. No scanner has been executed and no vulnerability report has been published as
acceptance evidence for this slice.

The Grype archive pins are approved-plan inputs, not locally verified executable evidence. A literal compatible
DB snapshot remains unselected. G2 must pin it and prove offline deterministic semantic matching, input/subject
authentication, bounds/cancellation and failure handling, including normalized-inventory versus direct-scan
comparisons per admitted format. G3 must add optional graph nodes and versioned signed report membership with
its consumer verifier together, then record real image and binary Runs. Neither slice is implemented here.
Toolchain reports and enforcement remain later work; qualified vulnerability receipts, waivers, chart checks
and strict disk vulnerability coverage are not enabled by this contract.
