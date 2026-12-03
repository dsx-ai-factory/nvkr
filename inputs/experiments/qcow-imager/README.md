# qcow-imager source preparation

This candidate records the source and patch inputs for [the EFI producer work](https://github.com/dsx-ai-factory/nvkr/issues/516).
It does not yet build an EFI. Both architecture producers are explicitly excluded, and no maintained
Definition selects this catalog. No prebuilt or published custom toolchain image is selected.

## Source selection

The [NVKE wrapper at `28b9e338`](https://github.com/dsx-ai-factory/nvke/blob/28b9e338c1d08a4a0427b7c6d79c8174358ad991/os-image/efi/Makefile)
selects NVIDIA/infra-controller `288755ffba508af7086af5463779f5ebf6e8ef8f`.
The catalog preserves that repository identity and independently pins both gitlinks:
mkosi `52448a27f6f869c108352ed82fcfb9be633703fb` and iPXE
`bbd7821bd42da5456ee068a471ef73d525ea26a1`. The EFI tasks use mkosi; recording iPXE
keeps the complete upstream source descriptor authenticated without recursive Git discovery.

The two source patches come from that exact NVKE revision:

| Catalog patch | NVKE source | Original SHA-256 |
|---|---|---|
| `release-stale-disk-state.patch` | `os-image/efi/patches/0001-release-stale-disk-state.patch` | `ba7d20f4b6a141e357cf254f2e4a2da093c348c6abdc08688daf1d42cf7772d5` |
| `mkosi-grub-architecture.patch` | `os-image/efi/patches/mkosi/0001-scope-grub-pc-bin-to-x86-64.patch` | `613ea16353e88934905eb9f4d6e1430fb549e642ffd8d2a03e72ef60a99c26d9` |

The installer patch has been regenerated with three lines of context against the pinned upstream
files. Its resulting file bytes match NVKE's zero-context patch, while ordinary NVKR patch checks
remain enabled. Its catalog digest therefore differs from the original patch digest above. The mkosi
patch is byte-for-byte unchanged and applies to the independently acquired child before parent assembly.
Upstream symlink text remains unchanged.

Refresh the Git pins through the owning CLI, with flags before the source name:

```sh
nvkr catalog pin --catalog inputs/experiments/qcow-imager/catalog \
  --commit 288755ffba508af7086af5463779f5ebf6e8ef8f qcow-imager
nvkr catalog pin --catalog inputs/experiments/qcow-imager/catalog \
  --commit bbd7821bd42da5456ee068a471ef73d525ea26a1 qcow-imager-ipxe
nvkr catalog pin --catalog inputs/experiments/qcow-imager/catalog \
  --commit 52448a27f6f869c108352ed82fcfb9be633703fb qcow-imager-mkosi
nvkr catalog pin --catalog inputs/experiments/qcow-imager/catalog \
  --tag 0.37.24 cargo-make
```

## Remaining build closure

Both upstream profiles resolve Ubuntu noble packages from main, restricted, universe and multiverse.
The ARM64 profile also declares the NVIDIA CUDA SBSA repository. The package names, including
`linux-image-virtual` and `systemd-boot`, do not pin the kernel, EFI stub, initrd contents or transitive
package bytes. mkosi's `ToolsTree=default` resolves a second package root. Both roots need immutable
repository metadata and exact package inventories before either producer can be enabled.

The upstream Rust channel is `1.97.1`. The wrapper does not pin cargo-make, but the selected
infra-controller revision's `setup-mkosi-environment` action and root Makefile agree on `0.37.24`.
The candidate pins that cargo-make source release independently. Its Cargo dependency acquisition
and the Rust distribution bytes still need to be captured in the runtime lock.
The runtime must be built during the Run from its complete acquisition lock. The producer must then
build offline with admitted Linux namespace capabilities, without invoking the wrapper's host setup
or changing host sysctls. The existing in-Run runtime owner is being integrated separately in
https://github.com/dsx-ai-factory/nvkr/pull/597.

The original binary bundle must bind the exact `qcow-imager.efi` member, bytes, size, architecture and
versioned profile. PE/UKI inspection and producer packaging must precede signing; selective extraction
does not issue a replacement signature. `delivery.BuildImagerBundle` supplies the capture/inspection/package
boundary, with synthetic structural tests for both architectures, malformed sections and post-inspection
pathname substitution. It checks the [PE header](https://learn.microsoft.com/en-us/windows/win32/debug/pe-format)
and a single-profile [UKI layout](https://uapi-group.org/specifications/specs/unified_kernel_image/), requiring
an initrd for this installer use. It does not execute the stub or validate kernel/initrd behavior. Factory
selection does not invoke it yet. [NVKE's imager contract](https://github.com/dsx-ai-factory/nvke/issues/2365)
still owns compatible script arguments and imaging/reboot acceptance. Source preparation establishes
neither native build acceptance nor boot compatibility, Secure Boot trust or qualified reproduction.
