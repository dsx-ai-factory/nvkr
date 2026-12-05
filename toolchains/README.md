# Execution helper

`nvkr-exec/` owns the execution helper and its pins. Maintained NVKE Definitions select their own
pinned utility images. The old worker-specific Go/CGO builders, image lock, and rootfs/musl/QEMU contexts
have been removed; the NVKE OS-image build owns Kubernetes, containerd, runc and crictl.

`nvkr-packer/` owns the source and acquisition lock for the multi-architecture
Packer/QEMU runtime. Each maintained disk job builds it with rootless BuildKit,
loads the resulting archive into its Docker daemon, and admits the computed image
identity for that job. Local diagnostic preparation can build the same source
before a Run. Neither route requires a separately published runtime image.

Use `inputs/` and the demo index for current workflows. Hosted disk execution uses
the native ARC/KVM route; reconciliation records its external acceptance limits.

`nvsentinel-debian/` owns the candidate Ubuntu 24.04/26.04 Go and dpkg build images for the NVSentinel catalog. Its lock records both architectures and local image IDs; these are not published hosted pins. See its README for exact inputs and reconstruction.

NVSentinel OCI producers use the existing rootless BuildKit handler, official Go SDK manifests and
unchanged upstream Dockerfiles where provided. No custom ko toolchain is required.

`quickstart/` pins the official native Go SDK archives used by the consent-based local quickstart setup.

`management-runtime/` owns the scratch runtime built from pinned source inside a Run for pinned-tool
management producers. The Run retains its native production receipt through recipe, bundle and fixed
verification steps; this runtime is never published.
