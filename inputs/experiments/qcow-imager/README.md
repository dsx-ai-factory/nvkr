# qcow-imager source preparation

This candidate records the source and patch inputs for [the EFI producer work](https://github.com/dsx-ai-factory/nvkr/issues/516).
It does not yet build an EFI. Both architecture producers are explicitly excluded, and no maintained
Definition selects this catalog. No prebuilt or published custom toolchain image is selected.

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

The catalog preserves the NVIDIA repository identity and independently pins all four parent gitlinks:

| Parent path | Source | Commit |
|---|---|---|
| `pxe/mkosi` | systemd/mkosi | `84af20892b61c8e177e391f997ded8b4cb5514f2` |
| `pxe/ipxe/upstream` | ipxe/ipxe | `bbd7821bd42da5456ee068a471ef73d525ea26a1` |
| `helm-prereqs/doca-platform` | NVIDIA/doca-platform | `15f1775b1baa453fa8d7f53082ece17f8f2bf091` |
| `helm-prereqs/nv-rms` | dsx-ai-factory/nv-rms | `5db9c6b3c3805a8549920111c097358d67b4c2c4` |

The EFI tasks use mkosi. The two Helm children are declared only to satisfy NVKR's exact-gitlink
rule; the EFI tasks do not use them. Source acquisition fetches every declared child, including these
Helm sources, to authenticate the complete parent descriptor without recursive Git discovery.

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

Refresh the parent and all four children together: inspect the new parent tree and set each child pin
to its exact gitlink commit. `catalog pin` does not check this relationship; mismatched children fail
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
  --commit 5db9c6b3c3805a8549920111c097358d67b4c2c4 qcow-imager-nv-rms
nvkr catalog pin --catalog inputs/experiments/qcow-imager/catalog \
  --tag 0.37.24 cargo-make
```

## Remaining build closure

Both upstream profiles resolve Ubuntu resolute packages from main, restricted, universe and multiverse.
Their kernel packages are `linux-image-nvidia-hwe-26.04` on amd64 and
`linux-image-nvidia-64k-hwe-26.04` on arm64. These package names and `systemd-boot` do not pin the
kernel, EFI stub, initrd contents or transitive package bytes. mkosi's `ToolsTree=default` resolves
a second Ubuntu resolute package root. Both roots need immutable repository metadata and exact
package inventories before either producer can be enabled.

The upstream Rust channel is `1.100.0`. The wrapper does not pin cargo-make, but the selected
infra-controller revision's `setup-mkosi-environment` action installs exactly `0.37.24`, while
`Makefile.toml` specifies only `min_version = "0.37.24"`. The root Makefile does not select a version.
The independent cargo-make Git pin is a placeholder for the future runtime lock: no component or
source-preparation declaration consumes it. Upstream acquires a release binary on amd64 and uses
crates.io on arm64; this Git pin does not authenticate either acquisition. Its Cargo dependency acquisition
and the Rust distribution bytes still need to be captured in the runtime lock.
The runtime must be built during the Run from its complete acquisition lock. The producer must then
build offline with admitted Linux namespace capabilities, without invoking the wrapper's host setup
or changing host sysctls. The in-Run runtime owner from
https://github.com/dsx-ai-factory/nvkr/pull/597 is merged on main. This candidate's mkosi runtime
and complete package closure remain unintegrated.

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
signatures plus a bounded embedded ARM64 PE machine header). These are structural fixtures;
the first native build must still establish the actual kernel format. The entry point must be within file-backed
virtual `.text` bytes. Payload section flags are not constrained: UKI payload sections have no
required flag combination, and structural inspection is not loader acceptance. It does not execute
the stub or validate the complete kernel, initrd behavior, or profile compatibility. An executable
Definition output with one component may declare `imager: {member: qcow-imager.efi, profile: <versioned-name>}`;
factory packaging then invokes this inspection boundary and binds the original declaration.
The Environment's boot selection cannot supply that declaration. This wiring is contract-tested;
the excluded producers still cannot build. [NVKE's imager contract](https://github.com/dsx-ai-factory/nvke/issues/2365)
still owns compatible script arguments and imaging/reboot acceptance. Source preparation establishes
neither native build acceptance nor boot compatibility, Secure Boot trust or qualified reproduction.
