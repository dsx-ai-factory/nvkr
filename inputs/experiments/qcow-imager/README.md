# qcow-imager EFI experiment

This experiment builds `qcow-imager.efi` from pinned source for
[the EFI producer work](https://github.com/dsx-ai-factory/nvkr/issues/516). The amd64 and arm64
producers share a nested rootless BuildKit recipe and run natively on each platform. No maintained
Definition selects this catalog. No prebuilt or published custom toolchain image is selected.
See [Native builds](#native-builds) for the recipe, inventories and local build evidence.

## Source selection

NVKR owns this EFI producer; NVKE's existing imager build will be retired separately.
The catalog now pins NVIDIA/infra-controller
[`26f237132f8eb3b06ff2000ba639ad317a19f6aa`](https://github.com/dsx-ai-factory/infra-controller/commit/26f237132f8eb3b06ff2000ba639ad317a19f6aa),
a descendant of the [TLS-default fix](https://github.com/dsx-ai-factory/infra-controller/pull/8922).
The selected source enables TLS verification by default and adds curl's `-k` only for
`insecure_tls=yes`. This removes the unconditional `curl -k` behavior in the source
still selected by [NVKE's imager build](https://github.com/dsx-ai-factory/nvke/blob/e9644d2d4bf90b2f563c4a036cfa30772480c945/os-image/efi/Makefile#L30),
which pins `288755ffba508af7086af5463779f5ebf6e8ef8f`. This source comparison does not
establish what bytes an existing deployed EFI contains.

The catalog preserves the NVIDIA repository identity and independently pins all four parent gitlinks,
plus the one gitlink inside doca-platform:

| Parent path | Source | Commit |
|---|---|---|
| `pxe/mkosi` | systemd/mkosi | `84af20892b61c8e177e391f997ded8b4cb5514f2` |
| `pxe/ipxe/upstream` | ipxe/ipxe | `bbd7821bd42da5456ee068a471ef73d525ea26a1` |
| `helm-prereqs/doca-platform` | NVIDIA/doca-platform | `15f1775b1baa453fa8d7f53082ece17f8f2bf091` |
| `helm-prereqs/doca-platform/third_party/forked/nvidia-external-attacher/external-attacher` | kubernetes-csi/external-attacher | `40d44ae14961a415348180a0e666651e82e44eb7` |
| `helm-prereqs/nv-rms` | dsx-ai-factory/nv-rms | `5db9c6b3c3805a8549920111c097358d67b4c2c4` |

The EFI build uses mkosi. The two Helm children and the nested external-attacher child are declared
only to satisfy NVKR's exact-gitlink rule; the EFI build does not use them. Source acquisition fetches
every declared child, including these, to authenticate the complete parent descriptor without
recursive Git discovery. The first real acquisition refused the source until the nested child was
declared: doca-platform carries its own `.gitmodules`.

The installer patch carries
[NVKE's cleanup failure-propagation fix](https://github.com/dsx-ai-factory/nvke/pull/2337)
at `bcc4376f2cd39273eff49802f80c872c96bfc853`. The mkosi patch retains the change from
the [NVKE wrapper at `28b9e338`](https://github.com/dsx-ai-factory/nvke/blob/28b9e338c1d08a4a0427b7c6d79c8174358ad991/os-image/efi/Makefile).

| Catalog patch | NVKE source | Original SHA-256 |
|---|---|---|
| `release-stale-disk-state.patch` | `os-image/efi/patches/0001-release-stale-disk-state.patch` | `c49ffbbb336776f316e28f89e7e20c9f296887e349d3951dd2d191c180a60156` |
| `mkosi-grub-architecture.patch` | `os-image/efi/patches/mkosi/0001-scope-grub-pc-bin-to-x86-64.patch` | `613ea16353e88934905eb9f4d6e1430fb549e642ffd8d2a03e72ef60a99c26d9` |

Both patches were re-derived with four lines of context against the selected trees.
The installer helper uses subshell-local `pipefail` for required LVM deactivation, device settling
and signature cleanup; partition probing remains best effort. Its tests cover every required failure
and the best-effort probe. The cleanup call remains immediately after `precheck_image_identifiers`,
before writing the image. The upstream test's `stub_main_host_operations` additionally stubs cleanup,
so its cloud-init and partition-table cases remain isolated from storage operations.
A separate main-flow case requires cleanup failure to stop before the image write.
The refreshed installer patch SHA-256 is
`8bc8c6eb1c8fc2c09acb46cf939bb33723203abbf05d86183f428d51a096c52e`.
The mkosi patch still removes the same
architecture-independent `grub-pc-bin` entry, now under
`mkosi/resources/mkosi-tools/mkosi.conf.d/debian-kali-ubuntu/mkosi.conf`.
Their catalog digests therefore differ from the original patch digests above. The mkosi patch applies
to the independently acquired child before parent assembly. Upstream symlink text remains unchanged.

For each patch, the original NVKE additions/deletion were relocated to these anchors and the renamed
mkosi path in a zero-context reference patch, including the explicit host-operation test stub
and main-flow failure case above.
Applying that reference with `git apply --unidiff-zero`
and the regenerated patch with ordinary `git apply` to separate copies produced byte-identical files.
Both passed apply checks and reverse checks; reversing each restored every original file byte-for-byte.
These checks ran outside any enclosing Git repository so paths could not be silently skipped.
The resulting SHA-256 values are:

| Patched file | SHA-256 |
|---|---|
| `pxe/common_files/disk_imaging.sh` | `1c314e99766f33abeafee89f530c85f7936431531c1282b33381850076ddeccf` |
| `pxe/common_files/disk_imaging_test.sh` | `412b3a015d03d4c76a62f95e0f4cfafcce16f028a1b3f021713f9f9fd17a9e7b` |
| mkosi tools `debian-kali-ubuntu/mkosi.conf` | `c7e5b23208b4c908ac448e74a9b58f0d94ce95584933a84871cd7216b0438533` |

The patched upstream test script also passes through `run_partition_table_tests` with GNU Bash
on macOS, including the cleanup failure cases. Only the scratch copy's `/proc/cmdline` read is
redirected to `/dev/null`; the tests supply kernel arguments through their existing `read` stubs.
The full patched test script also passes unchanged in a local, offline `ubuntu:24.04` container,
including the Linux-dependent update-grub tests requiring util-linux `findmnt` and `dpkg-realpath`.
These mocked control-flow checks establish neither native imaging nor an EFI build.
Repeat the patch and focused test checks when refreshing pins.
The selected imager now preserves checksum-command failure with
`PIPESTATUS`; its parser still accepts `image_disk`, not NVKE's `disk_strategy` argument.
The compatible profile remains part of [NVKE's imager contract](https://github.com/dsx-ai-factory/nvke/issues/2365).

Refresh the parent and all five children together: inspect the new parent tree and set each child pin
to its exact gitlink commit, including the gitlink inside doca-platform. `catalog pin` does not check this relationship; mismatched children fail
only when source acquisition authenticates the parent tree. Verify both patches against the new
pinned trees as part of every refresh. Declare and pin new child sources one at a time:
`catalog pin` refuses to write a lock while another declared source remains unpinned.
Use the owning CLI, with flags before the source name:

```sh
nvkr catalog pin --catalog inputs/experiments/qcow-imager/catalog \
  --commit 26f237132f8eb3b06ff2000ba639ad317a19f6aa qcow-imager
nvkr catalog pin --catalog inputs/experiments/qcow-imager/catalog \
  --commit bbd7821bd42da5456ee068a471ef73d525ea26a1 qcow-imager-ipxe
nvkr catalog pin --catalog inputs/experiments/qcow-imager/catalog \
  --commit 84af20892b61c8e177e391f997ded8b4cb5514f2 qcow-imager-mkosi
nvkr catalog pin --catalog inputs/experiments/qcow-imager/catalog \
  --commit 15f1775b1baa453fa8d7f53082ece17f8f2bf091 qcow-imager-doca-platform
nvkr catalog pin --catalog inputs/experiments/qcow-imager/catalog \
  --commit 40d44ae14961a415348180a0e666651e82e44eb7 qcow-imager-external-attacher
nvkr catalog pin --catalog inputs/experiments/qcow-imager/catalog \
  --commit 5db9c6b3c3805a8549920111c097358d67b4c2c4 qcow-imager-nv-rms
```

## Native builds

Each Definition declares one executable output whose single member is `qcow-imager.efi`.
Its matching local Linux Docker Environment grants `rootless-nested-build-v1`.
Without that grant the Definition does not compile. Commands that compile without an Environment,
such as `nvkr resolve`, refuse this component with `NVKR-E-ENGINE-CAPABILITY` (ADR-10). Run the build
on a Linux host with Docker, setting `arch` to the host architecture:

```sh
arch=arm64 # or amd64
bin/nvkr run local \
  --definition "inputs/experiments/qcow-imager/definition-$arch.yaml" \
  --environment "inputs/experiments/qcow-imager/environment-local-$arch.yaml" \
  --attempt "qcow-imager-$arch-001" --ui=plain
```

| Architecture | Upstream mkosi profile | Kernel package | Inventory |
|---|---|---|---|
| amd64 | `qcow-imager` | `linux-image-nvidia-hwe-26.04` | `catalog/imager/amd64.lock` |
| arm64 | `qcow-imager-aarch64` | `linux-image-nvidia-64k-hwe-26.04` | `catalog/imager/arm64.lock` |

The producer runs one Dockerfile build inside the pinned rootless BuildKit service. Its files are
`catalog/scripts/build-imager.sh`, `catalog/imager/Dockerfile`, `catalog/imager/imager.sh` and the
selected inventory. The catalog inlines all four into the build command, so their bytes are
part of the Build identity.

| Step | Network | Privilege | What it does |
|---|---|---|---|
| Base image | Docker Hub | BuildKit pull by digest | Ubuntu resolute, the same pin as the Packer runtime |
| `acquire` | Ubuntu snapshot service, HTTPS | ordinary step | Downloads exactly the inventory and checks every file |
| `runtime` | none | ordinary step | Installs `apt-utils` and `python3` for mkosi from the checked packages |
| script test | none | ordinary step | Runs upstream's `disk_imaging_test.sh` |
| `build` | none | `security.insecure` | Runs mkosi and exports `qcow-imager.efi` and its package manifest |

mkosi runs from the pinned submodule with the arguments of upstream's build task for that profile.
The arm64 profile includes an Ubuntu archive keyring in `mkosi.skeleton` and a `mkosi.postinst.chroot`
hook that decompresses gzip kernels. Its finalize hook removes the entire firmware directory;
the amd64 hook keeps CPU microcode. The recipe uses neither Rust nor cargo-make, and it never calls
the upstream setup that changes host sysctls.

The `qcow-imager-aarch64` profile also carries separate key files under `mkosi.apt`.
The `acquire` step has no access to the upstream source tree and uses the base image's Ubuntu
archive keyring. The recorded arm64 initrd contains the Ubuntu archive keyring but none of the
`mkosi.apt` key files.

The recipe removes `openssh-server` from upstream's package list before mkosi runs, so the image
carries no SSH server. The build fails if upstream stops listing that package. It also adds these
mkosi arguments:

- `--with-network=no`, `--cache-only=always`, `--package-directory` and
  `--tools-tree-package-directory`: the checked packages are the only package source for the image
  and for mkosi's tools tree. This overrides upstream's `WithNetwork=yes`.
- `--manifest-format=json`: mkosi reads the image's dpkg database before cleanup. The build
  prefixes that manifest with the EFI checksum. The local Run that launched the build holds this
  report; the producer result file does not carry it. The executable SBOM step checks the checksum
  against the observed EFI and uses the manifest for CycloneDX, not the download list below.
  The manifest is evidence, not a second bundle member. The selected Syft pin is a graph input;
  this method does not run Syft on the compressed image. Only the amd64 Definition selects a
  Syft pin; the arm64 Definition selects none, so its Runs emit no SBOM.
- `--root-password=`: upstream sets the root password to `password`. The recipe clears that setting,
  so root keeps the distribution default, a locked account.
- `--remove-files=/etc/ssh/ssh_host_*`: a guard. Installing an SSH server creates host keys while
  the image is built, and every copy of the EFI would then carry the same private keys. No package
  in the image creates them now.

No stage is pushed, tagged or reused by a later Run.

### Package inventory

Each inventory lists every Ubuntu package the build may read for the build host, mkosi's tools tree
and the image. Each line gives name, version, architecture and SHA-256.
The packages come from the Ubuntu snapshot service at `20261215T000000Z`, suites `resolute`,
`resolute-updates` and `resolute-security`. APT checks the snapshot's signed release files with the
base image's Ubuntu archive keyring. The `acquire` step then fails unless:

- every listed file downloads and matches its SHA-256;
- the download directory holds exactly the listed files;
- each file's own package name, version and architecture match its line.

Later steps have no network, and all three install only from that directory. A package
outside the inventory cannot be installed, so a changed dependency fails the build.

To refresh the inventories, choose a new snapshot timestamp and set it in
`catalog/scripts/build-imager.sh` and both inventory headers; a test compares them.
On each architecture, run an online mkosi build of its profile against that snapshot, with `openssh-server`
removed from the profile as the build does, and list every `.deb` it downloads for the build host,
the tools tree and the image, with the fields above, sorted by name. Review the diff, then run the
build: its offline steps show whether the list is complete.

### Local builds

On 2026-12-16, before the in-build SBOM change, one cold `nvkr run local` per architecture
completed in the `unqualified-local-execution` lane. Each started with empty nested BuildKit state,
downloaded its packages and passed `pe-uki-v1` inspection at packaging.

| | amd64 | arm64 |
|---|---|---|
| Host | Ubuntu 24.04, Docker 29.10.2 | Docker Desktop Linux VM, Docker 29.4.2 |
| Packages | 528 | 523 |
| EFI SHA-256 | `9af11e208fe1e7f99e3870a028a0e4a04db61d00658e571bd078bd47217768dd` | `d758a9a4025e90144532e0bb46cb55231b42c7d694013f123b6f636f52a4e62e` |
| Size | 328769024 bytes | 299674624 bytes |
| Run time | 533 s | 1222 s |
| Acquire / mkosi | 358 s / 101 s | 974 s / 83 s |

The amd64 measurement predates the arm64 branches in the shared scripts, and both predate the
SBOM change to `imager.sh` and the `Dockerfile`. Those bytes enter Build identity, so neither
measurement describes a rebuild of the current producer.
The arm64 Run used a case-sensitive Linux volume. An earlier attempt on a macOS bind mount
failed the prepared source comparison before the build. The cause of that mismatch is unknown.

In both EFIs, root's password field is locked and no account has a usable password. Neither image has an
`sshd` binary, SSH client, SSH service or socket unit, or host keys. systemd's own SSH
helpers remain: its generator, its proxy and the `ssh-access.target` unit. With no `sshd` in the
image they have no server to start. No boot has been observed.

A later Linux AMD64 Run on 2026-12-16 completed with `mkosi-manifest/v1` and 266 packages.
Rehashing the EFI gave the same SHA-256 as the in-build checksum, producer result, CycloneDX
subject and index. The recomputed typed SBOM digest also matched the index.

| Local Run | Digest |
|---|---|
| Run | `sha256:4601e9cf71b5dc6f549abe27d330cd7e31e24047b5c603a3811e06b1bdef16ad` |
| EFI (328768000 bytes) | `sha256:53b77040bf9b7bd89203e2908b5dc149d229ac6e8f5461f4bfa5d81f14f0ab37` |
| CycloneDX SBOM | `sha256:4418750df10b6854a5bdf9e6f508b53a4b9026e0d98c696d66efc1b2ff11a474` |

That Run also predates the arm64 branches in the shared scripts, and no arm64 build has produced
an image manifest or SBOM.

These local builds show no hosted or signed Run, no boot and no imaging pass on hardware.
No second build has shown the same digest, so bit-for-bit reproduction is not demonstrated.
The profile name `qcow-imager-v1` in
the Definition is the producer's declaration; nothing checks that the image behaves as that profile.

## Remaining build closure

The inventories pin package bytes. They do not make the EFI reproducible: no second build has
shown the same digest.

The original binary bundle must bind the exact `qcow-imager.efi` member, bytes, size, architecture and
versioned profile name. The name is an original producer declaration, not a check of the profile's
behavior or its correspondence to UKI content. PE/UKI inspection and producer packaging must precede
signing; selective extraction
does not issue a replacement signature. `delivery.BuildImagerBundle` supplies the capture/inspection/package
boundary; ordinary `BuildBinaryBundle` refuses boot bindings in production. The existing
`nvkrbootmock` test-only build can still synthesize bindings and establishes no inspection claim.
Successful inspection writes `inspection: pe-uki-v1` into the original signed v2 boot metadata.
Selected boot consumption rejects an absent or unknown inspection marker; legacy uninspected
metadata remains readable for diagnostics. A caller's marker cannot replace inspection.
The boundary has synthetic structural tests for both architectures, malformed sections and post-inspection
pathname substitution. It checks the [PE header](https://learn.microsoft.com/en-us/windows/win32/debug/pe-format)
and a single-profile [UKI layout](https://uapi-group.org/specifications/specs/unified_kernel_image/), requiring
an initrd for this installer use. It checks the stub's machine type and the embedded kernel's
architecture headers (`HdrS`, boot protocol 2.12 or newer, and the
[64-bit x86 load flag](https://docs.kernel.org/arch/x86/boot.html)
within the kernel's file-backed virtual bytes; `ARM\x64` for an arm64 Image, or Linux zboot
signatures plus a bounded embedded ARM64 PE machine header). The tests use structural fixtures.
The recorded arm64 EFI contains a Linux zboot kernel (`7.0.0-2026-nvidia-bos-64k`).
The entry point must be within file-backed
virtual `.text` bytes. Payload section flags are not constrained: UKI payload sections have no
required flag combination, and structural inspection is not loader acceptance. It does not execute
the stub or validate the complete kernel, initrd behavior, or profile compatibility. An executable
Definition output with one component may declare `imager: {member: qcow-imager.efi, profile: <versioned-name>}`;
factory packaging then invokes this inspection boundary and binds the original declaration.
The Environment's boot selection cannot supply that declaration. This wiring is contract-tested,
and both native builds exercised it. [NVKE's imager contract](https://github.com/dsx-ai-factory/nvke/issues/2365)
still owns compatible script arguments and imaging/reboot acceptance. Source preparation establishes
neither native build acceptance nor boot compatibility, Secure Boot trust or qualified reproduction.
