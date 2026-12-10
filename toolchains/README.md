# Execution helper

`nvkr-exec/` owns the execution helper and its pins. Maintained NVKE Definitions select their own
pinned utility images. The old worker-specific Go/CGO builders, image lock, and rootfs/musl/QEMU contexts
have been removed; the NVKE OS-image build owns Kubernetes, containerd, runc and crictl.

`nvkr-packer/` owns the source and acquisition lock for the multi-architecture
Packer/QEMU toolchain used by the local direct-Packer executor. Its image is not
catalog-eligible until both platform variants are published and pinned by their
immutable repository digests.

`nvkr-disk-inspect/` supplies the staged installed-package diagnostic API's
libguestfs runtime. Repository tests compare declared pin and architecture-mapping
strings, not the Dockerfile's complete grammar or runtime closure. The image is
unpublished, unqualified, and not a maintained lifecycle toolchain. See its README
for the mandatory non-root, credential-free and network-less execution boundary.

Use `inputs/` and the demo index for current workflows. Generated hosted OS-image integration remains deferred.

`nvsentinel-debian/` owns the candidate Ubuntu 24.04/26.04 Go and dpkg build images for the NVSentinel catalog. Its lock records both architectures and local image IDs; these are not published hosted pins. See its README for exact inputs and reconstruction.

NVSentinel OCI producers use the existing rootless BuildKit handler, official Go SDK manifests and
unchanged upstream Dockerfiles where provided. No custom ko toolchain is required.

`quickstart/` pins the official native Go SDK archives used by the consent-based local quickstart setup.

`management-runtime/` owns the scratch runtime built from pinned source inside a Run for pinned-tool
management producers. The Run retains its native production receipt through recipe, bundle and fixed
verification steps; this runtime is never published.

## Ubuntu sources for native toolchains

Packer and disk inspection default to `https://snapshot.ubuntu.com/ubuntu`.
Each timestamp comes from that image's `toolchain.lock.json`.
Set `NVKR_UBUNTU_SNAPSHOT_BASE_URL` to use a reachable mirror of the same snapshot.
`nvkr-packer/build.sh` and `scripts/prepare-native-toolchains.sh` pass it as the
`nvkr_ubuntu_snapshot_base` BuildKit secret, mounted read-only (mode `0444`), like the CA bundle.
The URL never becomes a build argument or label, so setting a mirror does not change the
committed inputs compared by toolchain maintenance. Dockerfile changes still require fresh image measurements.
A different mirror must serve the same signed snapshot. Whether it produces identical image bytes
needs separate measurement.
An internal mirror requires a runner that can reach it.

The URL must use HTTPS and be at most 2048 ASCII characters.
Credentials, whitespace, quotes, escapes, queries and fragments are refused.
Only letters, digits and `._~:/-` are allowed.
APT still parses the URL and checks Ubuntu signatures.
APT output is visible for public snapshot and archive sources. With a mounted mirror secret,
APT output is suppressed because it can expose the URL; failures return a generic message
and preserve the APT exit status. A URL-free `snapshot mirror override in use` notice appears
in build logs and the `ubuntu-source.log` retained with native preparation measurements,
including on cache hits. Ubuntu signature checks
do not establish that a mirror served the locked snapshot; the mirror operator must ensure that.
The acquisition steps omit shell command tracing to keep mirror paths out of logs.
Source files, APT indexes and the temporary log are removed in the acquisition step.
There is no automatic fallback to a live archive.

For an emergency local Packer build, use:

```sh
NVKR_UBUNTU_SOURCE=archive toolchains/nvkr-packer/build.sh --diagnostic-local
```

Archive mode uses the live Ubuntu archive and security suites.
AMD64 uses `archive.ubuntu.com` and `security.ubuntu.com`.
ARM64 uses `ports.ubuntu.com/ubuntu-ports` for both.
These builds are non-reproducible diagnostics. They carry
`dev.nvkr.toolchain.ubuntu-source=archive`; normal builds carry `snapshot`.
This label is not a secret, and it changes image configuration identity.
Archive mode refuses a snapshot mirror override.
In archive mode, `nvkr-packer` requires `--diagnostic-local` and refuses `--nightly`.
Native preparation refuses archive mode before any build.
Candidate description and publication require
`dev.nvkr.toolchain.ubuntu-source=snapshot`; missing, empty and other values are refused.
Do not select archive images for a release or production run.
Only native toolchain maintenance enforces this label; enforcement in other release consumers is left to maintainers.
