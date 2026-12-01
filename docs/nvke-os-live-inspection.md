# Live disk evidence handoff

This engineering reference describes the original producer ownership used by disk evidence.
[Node images](node-images.md) covers authoring and execution; [ADR-13](adr/0013-supply-chain-evidence.md)
owns evidence contracts and [reconciliation](adr/reconciliation/adr-13.md) records validation limits.

Factory retains staged producer/material observations during successful disk execution. The validated
Plan owns the selected graph; each catalog producer owns its exact material edges. Held handoffs bind
consumed material bytes to the successful invocation and original named output, Plan and Build.
Missing or substituted observations fail closed. Equal-byte sibling outputs cannot reuse an invocation.
Reopening a result file or decoding a Run record cannot recreate these live capabilities.

The fallback `build-provenance-v1` uses the original held QCOW2 and authenticated material trace.
It reports that installed-content inspection was not performed. The trace covers staged producer outputs;
base-ISO contents, network downloads and installed file placement are not inferred from archive digests.

## Guest inventory

Maintained disk jobs build the Packer runtime inside the Run with rootless BuildKit, then load its
computed image into the job daemon. The original runtime owner admits native platform and exact
archive/manifest/config identities before any consumer uses that image.

For `guest-inventory-v1`, the last Packer provisioning sequence uploads the selected pinned Syft
executable, verifies its digest and scans the guest root with networking disabled. Packer downloads
CycloneDX 1.5 and removes both scanner and report from the guest before shutdown. Plain and LUKS2
outputs use their own guest reports; an encrypted output never borrows a plain sibling's inventory.

The Packer owner retains the bounded report alongside the final QCOW2. Factory requires that original
open owner, exact named output, Plan, Build and scanner material before binding the normalized inventory
to the final QCOW2 digest. Missing, malformed or empty inventory and collection/cleanup failures fail
closed. Failure does not silently choose the fallback. Closing the owner revokes further evidence work.
The existing SBOM attestation operation signs the final subject-bound documents.

The published scope is producer-reported guest composition before shutdown. It establishes neither
independent inspection of the final filesystem, post-scan equality, material/file correspondence,
vulnerability clearance, deployed confidentiality nor qualified reproduction. Consumer policy can require
`minimumDiskEvidence: guest-inventory-v1` for every selected disk, including FDE.

## Validation boundary

Focused contracts cover report normalization, malformed reports, final-subject binding, bounded transfer,
original-owner admission and revocation. The NVKR template patch applies and reverses against the pinned
NVKE source. Current native Packer execution and hosted populated-SBOM publication must be recorded
separately on both architectures; unit tests and historical Runs do not establish that acceptance.

The previous retained-image diagnostic, optional lifecycle installed-inventory API and strict out-of-band
inspection appliance are retired. Historical signed documents retain their original bytes and scope.
