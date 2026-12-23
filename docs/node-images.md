# Build a node image from component materials

A disk output combines different kinds of inputs into one VM image. In the plain-image NVKE example below,
producers build an agent Debian package, networking archives, an OCI image archive and a chart archive;
another producer acquires an installer ISO. Source-owned commands prepare those files for Packer, which
creates the final unencrypted QCOW2 disk. Selecting these components does not automatically install or
unpack them.

## Select the root and every material

This is the complete [ARM64 KVM Definition](https://github.com/dsx-ai-factory/nvkr/blob/main/inputs/definitions/diagnostics/os-arm64.yaml):

```yaml
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

apiVersion: nvkr.dev/definition/v5
catalog:
  base: ../../catalogs/node-images
  overlays:
  - ../../catalogs/node-images/variants/diagnostic-arm64-kvm.yaml
internalTools:
- catalog:
    base: ../../catalogs/tools/packer-runtime
  components:
  - nvkr-packer-runtime
  format: oci
  name: nvke-node-image-arm64-runtime
  platform: linux/arm64
  result: nvkr-packer-runtime
  sbomTool: syft-arm64
kind: Definition
metadata:
  description: Build the ARM64 non-FDE NVKE node QCOW2 on a native KVM host.
  name: nvke-os-arm64-kvm
outputs:
- components:
  - dsx-imds-node-attestor-agent
  - nvke-agent-diagnostic
  - nvke-cni-calico-diagnostic
  - nvke-cni-ovn
  - nvke-doca-ovs
  - nvke-image-inputs-diagnostic
  - nvke-kubeadm-distro-diagnostic
  - nvke-node-boot
  - nvke-node-identity
  - nvke-node-image-diagnostic
  - nvke-node-sysconfig
  - nvke-patched-installer-iso
  - nvke-spire-agent
  - ovn-kube-ubuntu
  - ovn-kubernetes-chart
  - ubuntu-installer-iso
  format: disk-image
  name: nvke-node-image-arm64
  platform: linux/arm64
  runtimeTools:
    nvke-agent-diagnostic: nvke-node-image-arm64-runtime
    nvke-cni-calico-diagnostic: nvke-node-image-arm64-runtime
    nvke-doca-ovs: nvke-node-image-arm64-runtime
    nvke-image-inputs-diagnostic: nvke-node-image-arm64-runtime
    nvke-node-boot: nvke-node-image-arm64-runtime
    nvke-node-identity: nvke-node-image-arm64-runtime
    nvke-node-sysconfig: nvke-node-image-arm64-runtime
    nvke-kubeadm-distro-diagnostic: nvke-node-image-arm64-runtime
    nvke-node-image-diagnostic: nvke-node-image-arm64-runtime
    nvke-patched-installer-iso: nvke-node-image-arm64-runtime
    nvke-spire-agent: nvke-node-image-arm64-runtime
```

`nvke-node-image-diagnostic` is the disk-producing root. NVKR requires exactly that root and all its direct and
transitive material producers. The explicit list repeats information reachable through the catalog graph:
today this is a selection consistency check. Missing dependencies, unrelated extras and multiple roots
are errors. **Selecting only the root does not expand its dependencies.**

## Connect producers by exact names

The [catalog](https://github.com/dsx-ai-factory/nvkr/blob/main/inputs/catalogs/node-images/registry.yaml) declares these `materials` mappings:

| Consuming component | Binding name → supplying component |
|---|---|
| `nvke-node-image-diagnostic` | `image-inputs → nvke-image-inputs-diagnostic`; `installer-iso → nvke-patched-installer-iso` |
| `nvke-image-inputs-diagnostic` | `agent → nvke-agent-diagnostic`; `calico → nvke-cni-calico-diagnostic`; `doca-ovs → nvke-doca-ovs`; `kubeadm-distro → nvke-kubeadm-distro-diagnostic`; `nvke-node-boot → nvke-node-boot`; `nvke-node-identity → nvke-node-identity`; `nvke-node-sysconfig → nvke-node-sysconfig`; `ovn → nvke-cni-ovn`; `spire-agent → nvke-spire-agent` |
| `nvke-cni-ovn` | `ovn-chart → ovn-kubernetes-chart`; `ovn-image → ovn-kube-ubuntu` |
| `nvke-spire-agent` | `imds-agent → dsx-imds-node-attestor-agent` |
| `nvke-patched-installer-iso` | `installer-source → ubuntu-installer-iso` |

The left side is the consumer's input label; the right side is an exact catalog component key.
Changing an output's selection cannot redirect these references. Update the consuming producer too,
or use a compatible overlay behind the existing key. See [catalogs and components](catalogs-and-components.md).

## Hand checked files to the source-owned build

During execution, NVKR checks material bytes against their producer observations, stages them read-only,
and supplies a manifest recording each binding's component, architecture, digest and staged path.
Ordinary material-consuming commands read files under `/nvkr/inputs/materials/`.

The NVKE composer understands the package/archive contents and creates `image-inputs.tar`. The Packer
project understands that archive and the patched ISO. Its declared manifest projection labels those
inputs `archive` and `disk-image` without changing their component identities, digests or paths.
NVKR provides the checked handoff; the source-owned build defines how those formats become a disk.

The maintained node-image OVN producers declare `Section: admin` and `Priority: optional` in their
chart and image Debian packages, matching NVKE's package convention. They check both fields before
exporting their archives. NVKE's local APT publisher uses reprepro, which rejects packages missing
either field. These packaging checks do not establish a successful native image build.

## Replay the OVN repository import

Run `make verify-ovn-repository` from the repository root as a non-root user on native
Linux AMD64 or ARM64 with the pinned Go version, Git and local rootful Docker.
Rootless Docker, `userns-remap` and Podman shims are unsupported, and the check refuses
them before it builds anything. Allow network access for source, toolchain and APT
downloads, and space for the image builds under Docker and `TMPDIR`. The check uses
fresh temporary directories and needs no KVM.

The replay runs the chart and Debian builds as the caller so the test can clean up
the output directories. Production Runs use each image's default user. The check
compares package metadata and the bytes indexed in this replay. It does not establish
byte identity with a hosted Run.

The check selects the host architecture's plain disk in `inputs/definitions/nvke/disks.yaml`,
builds its OVN chart, image and Debian archive, and builds the selected Packer runtime.
Inside that runtime, a Go test overlay calls the pinned NVKE publisher's repository
builder offline. It skips full stream selection, which also requires Calico and kubeadm.
It requires reprepro to reject a copy of the charts package without `Section`, then
compares both original packages' control fields and SHA-256 values with the `kubernetes`
index and the reviewed fixture in `pkg/nvkr/factory/ovn_packages_test.go`. Review and
update the fixture when the OVN pin changes.

The log records the selected pins, archive and member hashes, importer results and
normalized index entries. Run once per native architecture. This checks the maintained
node-image pair only, not standalone OVN variants, full image composition or a disk boot.

## Inspect without starting a VM

After [building the CLI](quickstart.md#build-only-the-cli), run from the repository root.
This AMD64 inspection example needs no Docker, KVM or Packer execution:

```sh
NVKR_OS_DIR=$(mktemp -d "${TMPDIR:-/tmp}/nvkr-os.XXXXXX")
bin/nvkr run plan \
  --definition inputs/definitions/diagnostics/os-amd64.yaml \
  --environment inputs/environments/local-linux-amd64-kvm.yaml \
  --format json > "$NVKR_OS_DIR/plan.json"
bin/nvkr run graph --plan "$NVKR_OS_DIR/plan.json" \
  --view producers --format mermaid > "$NVKR_OS_DIR/materials.mmd"
bin/nvkr run local \
  --definition inputs/definitions/diagnostics/os-amd64.yaml \
  --environment inputs/environments/local-linux-amd64-kvm.yaml \
  --attempt os-preview --dry-run
```

Expect `pending`, `static-unqualified` and zero observed outputs. No attempt workspace or QCOW2 is created.
The Mermaid file describes dependencies; see [user concepts](user-concepts.md) for the identity distinctions.

In-Run runtime production requires native Linux and Docker on the selected architecture.
A static preview does not establish that those execution capabilities are available.
The maintained wrapper linked below also supports the explicit local diagnostic bootstrap route.

## Execute with the matching runtime

Native Docker/KVM execution requires matching Linux architecture, a running Docker daemon and CLI, a
Buildx builder that can stream the Docker exporter (container-backed, or the containerd image store), Git,
`jq`, KVM access, 8 CPUs, 10 GiB memory,
64 GiB free workspace storage, and access to pinned source/toolchain inputs. Follow the
[maintained wrapper instructions](https://github.com/dsx-ai-factory/nvkr/blob/main/inputs/definitions/diagnostics/README.md) for source-locked toolchain bootstrap
and a fresh immutable attempt. These instructions select the Linux Docker/KVM route;
they do not admit Podman execution. The separate
[native Ubuntu and Mac demo guide](https://github.com/dsx-ai-factory/nvkr/blob/main/docs/local-nvke-demo.md#native-linux-and-mac-path)
describes native Packer preparation, shared three-VM deployment and its pending
complete customer setup/runtime acceptance.

A successful local Run retains its disk and record under `.nvkr/runs/<attempt>/`; it remains unqualified.
Material tracing and published `build-provenance-v1` evidence do not establish a complete installed-software
inventory or exact-byte reproduction. [Release inspection and verification](release-quickstart.md) apply
their own scopes; native evidence limits are recorded in the [live evidence reference](https://github.com/dsx-ai-factory/nvkr/blob/main/docs/nvke-os-live-inspection.md#validation-boundary).

## Migrate from published native toolchains and out-of-band disk inspection

This is a breaking input and evidence change. Migrate the producing Definition,
Environment and consuming Verification Policy together, then regenerate their
bundles with the new CLI. Existing frozen Plans and signed releases retain their
original identities; editing a description does not upgrade their evidence.

1. Replace `packer-native` toolchain pins and the `native-toolchains` overlay with
   the maintained catalog's in-Run Packer runtime producer. Each native disk job
   builds that producer with rootless BuildKit, then admits its image in the job's
   Docker daemon. Stop scheduling the retired native-toolchain maintenance workflow
   and remove its policy and command invocations. No separately published runtime
   image is required.
2. Remove `diskInspectionProfiles`, inspector-native pins and references to
   `nvkr-disk-inspect`. Remove the private `m2-candidate/toolchains` reader root and
   its credential reference only where that credential served the retired runtime
   repository. Retain credentials used by other source or publication routes.
3. Select the pinned native `guest-syft` material with each disk root and use the
   maintained Packer template patch. It scans the plain or FDE guest offline after
   provisioning, downloads the report, and removes the scanner and report before
   shutdown. The report is bound to that attempt's final QCOW2 digest.
4. Replace retired disk evidence modes with `diskEvidence: guest-inventory-v1` to
   require guest inventory, or explicitly choose `build-provenance-v1` for the
   producer-only evidence contract. The previous omitted default selected strict
   out-of-band evidence; omission now selects producer-only evidence. Audit every
   Environment and per-output override before regenerating. An explicitly empty
   per-output override also selects producer-only evidence, even when the
   Environment-wide mode requires guest inventory.
   The maintained template still collects a guest report in either mode: this
   fallback is an evidence selection, not a workaround for a failed provisioner.
   A failed scan, oversized report or cleanup failure does not downgrade evidence.
5. Replace consumer `minimumDiskEvidence: packages` or pipeline-attested `strict`
   with `guest-inventory-v1` when every selected disk must carry guest inventory.
   `build-provenance-v1` accepts either current mode and does not require an
   installed package inventory. Guest inventory is producer evidence before
   shutdown; it does not provide the retired independent reconciliation claim.
   If independent reconciliation is required, neither current mode satisfies it.
6. Follow the [maintained generation procedure](https://github.com/dsx-ai-factory/nvkr/blob/main/inputs/definitions/nvke/README.md#generate-and-check-the-maintained-workflow)
   to refresh member pins and generate/check the complete bundle set. Review the
   changed Plan and Build identities and start a fresh Run. Do not edit generated
   workflows, Plan stores or lock files to preserve their old identities.

SDK callers must remove `LocalRunOptions.DiskInspection` and calls to
`Run.InstalledDiskInventories()`; the separate `sbom.DiskInspectionRuntime` is removed.
The original Run collects guest inventory during Packer execution without a separately owned inspector.
`DiskEvidenceStrict` and `DiskEvidencePackages` remain exported for compatibility with descriptions,
but pipeline-attested verification rejects them. Select `DiskEvidenceGuestInventory` or
`DiskEvidenceBuildProvenance` according to the consumer requirement.

Keep historical signed documents unchanged. Current published-Release verification rejects missing
or retired `installed-packages-v1`/strict evidence modes. They are not silently
reinterpreted by the new verifier; use the verifier and policy appropriate to the
historical release, or rebuild and publish under the new contract. Before accepting
new disk releases, inspect evidence from native Runs on both architectures. Unit
tests and successful runtime-container SBOM scans do not establish that the guest
scan ran. The [live evidence reference](https://github.com/dsx-ai-factory/nvkr/blob/main/docs/nvke-os-live-inspection.md#validation-boundary) records the current
external acceptance limits.
