# Artifact dependency SBOMs

The NVKE Definition selects a catalog-pinned Syft executable using `sbomTool: syft`. The scanner
is acquired as a normal pipeline tool. SBOM steps run offline after artifact observation and consume the exact
payloads plus their producer records. The output format and declared producer determine the inventory method.

| Artifact | Discovery | Scope |
|---|---|---|
| CLI executable | Syft reads compiled binary metadata | Embedded Go modules and other recognizable binary packages |
| Nested qcow-imager EFI executable | mkosi queries the target image's dpkg database during the build | `mkosi-manifest/v1`: Ubuntu package names, versions, architectures and release bound to the EFI digest; no scan of the compressed image; local Runs only, because the open Run holds the report |
| Artifact kind `file`, including executables from pinned-tool producers | Catalog-pinned Syft scans the exact file bytes | `syft-file-payload/v1`: discovered packages bound to the file digest and scanner executable pin; zero discovered packages is permitted |
| OCI image export | Syft reads the final image filesystem | Installed OS packages and recognizable application dependencies |
| Helm source archive | NVKR reads standard chart metadata | Source-build stage: bundled charts and declared chart dependencies/locks |
| Bound Helm package | NVKR re-inspects the final archive after image binding | Packaging stage: chart declarations/references in the exact delivered bytes |
| Generic OCI bundle | NVKR's bounded archive reader inventories every regular file | `bundle-files/v1`: delivered paths, exact hashes, sizes and modes; referenced images/charts/providers are not inspected |
| Original Debian package output | Pinned package reader exports the held payload and the offline scanner inspects it under the selected native profile | Exact raw package subject, platform and tool-bound payload inventory; no installation or runtime claim |
| Plain or LUKS2 QCOW2 disk | Pinned Syft scans the running guest offline as the final provisioning operation | `guest-inventory-v1`: producer-reported packages before shutdown, bound to the final disk digest; no independent final-filesystem or material correspondence claim |
| Producer-only disk fallback | Original held producer and material observations | `build-provenance-v1`; no installed inventory |
| Separate Debian archive metadata diagnostic | `InspectDebianArchiveMetadata` uses the selected Syft executable with the fixed private name `subject.deb`, independent of the caller's filename | Package identity only; `syft-debian-archive-metadata/v1` is rejected by dependency SBOM attachment and serialized BOM validation; no maintained factory output invokes this diagnostic |

Ordinary `InspectDependencies` and held-only `InspectHeldDependencies` retain hint-free host-file scanning;
factory callers use those dependency APIs. The separate diagnostic's private `.deb` discovery hint supplies
no format, target-architecture or payload-coverage authority. The existing
digest-pinned `dpkg-deb` material reader owns authoritative Debian expansion and platform checks.
Raw Debian output retains the source-created archive through ordinary producer/result authentication.
With publication and `sbomTool` configured, `packageInspectionProfiles` selects pinned reader/scanner
executables, an OCI runtime built in that job, and expansion/time bounds for the separate payload-inspection path. The resulting live
receipt binds raw bytes, platform and tool pins; the metadata diagnostic cannot supply it. Without `sbomTool`,
the output retains declaration-only composition evidence. Neither route proves installation or runtime acceptance.

The scanner executable is authenticated before use. Subject bytes must match the producer digest. Its output
is normalized into CycloneDX 1.5: deterministic identities/order, package URLs, versions and artifact dependency
edges. File-location records are excluded from dependency counts. Missing versions remain unknown. Missing
inputs, substituted bytes/tools and scanner failures are errors. Empty inventories are errors except for a
successful `syft-file-payload/v1` scan: zero discovered packages does not claim that the file has no dependencies.
File payloads use a fixed private filename, which can prevent filename-based discovery.

Helm dependency inspection reads standard `Chart.yaml`/`Chart.lock` files.
It reads version declarations directly and never executes shell scripts. External charts
are references, not vendored packages; their transitive dependencies are not claimed. The Helm subject is the
built source archive, preceding the separate image-binding and packaging operation.

A `bundle-oci` output always receives a file inventory, including without `sbomTool`. Its source-build
document binds the producer archive; its packaging document binds the final OCI manifest and the exact
archive inspected. AICR recipes, Argo CD applications, Helm values and Terraform files are inventoried as
files. The inventory makes no claim about referenced packages, deployment success or hardware compatibility.
Other outputs without `sbomTool` still emit declaration-only source metadata and do not claim dependency
inspection. Neither path enables vulnerability scanning or qualified reproduction.

One release index references each required CycloneDX attestation bundle once in its owning artifact repository.
The document appears only inside that signed statement; raw SBOM files remain private job handoffs. Its metadata records exact subject,
covered stage, raw document digest, typed document identity and output membership. Build-time per-build
indexes remain internal handoffs. Packaging verifies their output/build/producer/scanner bindings, transforms the
documents to explicit stage subjects, and adds the final Helm packaging inventory. Before publication a
separate stage creates and verifies subject-bound Sigstore bundles, then derives the final release index. The native management-plane image
SBOM targets the delivered image manifest and records the scanned export digest. Signing the release index
covers all these exact bytes recursively. Source-archive evidence is never relabeled as final-chart evidence.
A from-source component's SBOM records the source it was built from as the component properties `nvkr:repo`, `nvkr:tag`
(the exact git tag, module prefix included), `nvkr:commit` and `nvkr:treeHash`. A release built before `nvkr:tag` was
recorded has SBOMs without it.
See [the registry graph](publication-architecture.md) for every remaining manifest and attachment.

Signed producer evidence in the producer-only disk mode explicitly records
deferred inspection; it is not the dependency inventory described for binaries, images and charts above.
Maintained NVKE Environments select `guest-inventory-v1` for AMD64 and ARM64, including FDE.
Packer downloads the report and removes the scanner and report from the guest before shutdown.
Missing, malformed or empty reports fail the Run; they never select the fallback automatically.
`release verify --minimum-disk-evidence guest-inventory-v1` requires this signed scope for every
selected disk and rejects producer-only members. The old strict and installed-package modes are retired.
Guest inventory describes the guest before shutdown, not an independent scan of the final QCOW2.
The [live evidence reference](https://github.com/dsx-ai-factory/nvkr/blob/main/docs/nvke-os-live-inspection.md#validation-boundary)
describes contract coverage and validation limits.

## Verification on real outputs

[Recorded offline dependency scanning](https://github.com/dsx-ai-factory/nvkr/blob/a187d6b702cbc1a70452760c606c2c4de1ed6618/docs/evidence/2026-09-10-combined-run.md#offline-dependency-scanning)
retains the exact artifact/scanner identities, inventory counts and measured-fixture limitations.
Unknown package versions remain unknown; an artifact or source digest does not supply a missing release version.

The opt-in `TestRealArtifactsThroughSBOMExecutor` test reads `NVKR_SBOM_ARTIFACT_DIR`, `NVKR_SBOM_PLAN`, and
`NVKR_SBOM_SCANNER`; `NVKR_SBOM_OUTPUT_DIR` optionally retains the resulting documents. It exercises graph
admission, real scanning, deterministic document validation and index digests for all three outputs. The
scanner bytes must match the generated plan's executable pin. Run on Linux with networking disabled.

The separate opt-in `TestRealDebianArtifactDependencies` exercises `InspectDebianArchiveMetadata` on controlled
gzip/xz fixtures, not a compiled factory output. [Development prerequisites](https://github.com/dsx-ai-factory/nvkr/blob/main/DEVELOPMENT.md#opt-in-integration-checks)
identify its tool pins and command. The same bytes scanned without the diagnostic's hint must return
`CodeProvenanceMissing`, with no accepted inventory, under the selected Syft version. Revalidate the discovery
premise when changing the selected factory catalog Syft pin. Native amd64 execution has not been recorded. Non-archive bytes named `.deb` produce no
accepted inventory; corrupt payload members and complete embedded dependency discovery are not established.

Contract tests also cover stable ordering/version identities, detached dependency graphs, malformed/empty
reports, scanner substitution, changed subject bytes, unsafe archive members and missing payload/tool edges.
