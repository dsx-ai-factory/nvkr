# Direct-Packer toolchain image

This directory defines the runtime built inside each maintained disk job and used
by local direct-Packer diagnostics. The default host-platform images contain Packer 1.16.2, the QEMU plugin 1.1.8,
QEMU for both supported guest architectures, AMD64 and ARM64 UEFI firmware, `qemu-img`,
`ssh-keygen`, Python, `tar`, a shell and the core utilities used by the NVKE
Packer project. It also contains Go 1.27.5, crane 0.22.1, nfpm 2.48.0,
Helm 4.3.1 and ORAS 1.3.6,
`dpkg-scanpackages`, `cloud-localds`, a native C compiler, Git, GnuPG, `reprepro`, 7-Zip
and xorriso. The source lock records earlier non-FDE validation against NVKE
`726f76944404e1106626b8333d3576bdf67b575b`; the catalog-admitted signed-repository
patch supplies `reprepro` for current image-inputs composition. The recorded ARM64 local image
validated the older closure, not these updated bytes. The local launcher builds
and validates a fresh attempt-bound image; this does not update maintained pins
or establish a complete image-bake result. Helm and ORAS share this image rather
than requiring a separate chart wrapper image. The compiler pin matches NVKR's
`.go-version` because this image also builds the source-bound local bootstrap
runner. `validatedNVKE.goVersion` retains the historical source's workspace
version, 1.27.1; it does not select the image compiler or validate a rebuilt image.

`toolchain.lock.json` binds the Ubuntu and download-helper multi-platform base
indexes, one immutable Ubuntu archive snapshot, and the official Packer and
QEMU-plugin release archive and extracted executable digests for both host
architectures. It also pins the official Go, crane and nfpm archives and the
extracted crane, nfpm, Helm and ORAS executables. Helm archive hashes come from
`get.helm.sh` release checksums; ORAS archive hashes come from its GitHub release
checksum file. Extracted binary hashes were measured from those exact archives.
Both include Apache-2.0 license text, retained in the final image. The download
helper supplies the CA bundle needed to bootstrap the signed Ubuntu snapshot
from a minimal Ubuntu base. The Dockerfile reproduces Packer 1.16.2's documented
namespaced plugin layout and checksum file from the separately verified plugin
executable. It never executes a target-architecture Go binary while assembling
an image. No plugin discovery or download is performed by NVKR at runtime.

The Dockerfile defaults `BASE_IMAGE` and `DOWNLOAD_IMAGE` to the same multi-platform
index digests that [local builds](build.sh) read from `toolchain.lock.json`. The
[runtime producer](../../inputs/catalogs/tools/packer-runtime/scripts/build-runtime.sh)
passes both digests explicitly to BuildKit. When updating either index, change the
lock, the Dockerfile default and its source tag comment, and the runtime producer.
Then advance the runtime source pin, regenerate the dependent Plans and refresh
the runtime Build Digests in [local-bindings.json](local-bindings.json).

The November 9 source refresh selects snapshot `20261109T000000Z` and current
Ubuntu 26.04 and download-helper indexes. Both architectures' release archives
were checked against upstream checksum files and their executable hashes were
measured from those archives. These are source inputs for a fresh preparation;
runtime image bytes are measured separately in each Run.

The in-Run runtime catalog applies `patches/apt-stall.patch` and
`patches/signed-repository.patch` to the pinned source for normal and nightly builds.
The direct local build helper copies the Dockerfile and Ubuntu-source helper into
private scratch and applies both patches in catalog order after verifying their
exact SHA-256 pins. Contract tests bind the local patch list and hashes to both
catalog producers. The signed-repository patch installs and checks `reprepro`.
APT uses 60-second HTTP/HTTPS connection and data
inactivity timeouts with five retries per failed file. Progressing downloads can
outlive that interval; there is no whole-command cutoff. The existing outer loop
retains three attempts with 15/30-second backoffs and preserves the final status.
The 3,600-second runtime producer deadline remains the total backstop, including
package configuration, which APT's transport timeouts do not cover. Fixed start/end
lines identify update or install, elapsed seconds and exit status without printing
arguments or mirror locations. Mirror APT output remains suppressed. Local and
nightly builds use the same patched APT helper and publisher tools.

The AMD64 demo launcher, also used by `nvkr-nightly.yml`, selects `--nightly` with
`--diagnostic-local`. Its `nightly-packer.lock.json` pins Packer 1.15.4 and QEMU
plugin 1.1.6 to match
[NVKE's source contract](https://github.com/dsx-ai-factory/nvke/blob/2f31480b360cbd7fc9d9db7a6ba274a8d0fd5049/os-image/packer/versions.pkr.hcl).
The archive hashes were checked against the official release checksum files and
the executable hashes measured from those archives. This selection changes only
Packer and its plugin; all other image inputs still come from `toolchain.lock.json`.
It requires native AMD64 diagnostic validation and keeps the observed image ID
bound to the attempt. The maintained runtime catalog selects the corresponding
locked Packer versions. Check the nightly inputs without building with
`toolchains/nvkr-packer/build.sh --nightly --arch amd64 --check`.

Build and validate one local host architecture. The runtime check proves the
exact Packer, plugin, Go, crane, nfpm, Helm and ORAS versions; QEMU/QCOW2 and firmware
availability; the SSH-key, Debian-package and ISO-composition tools; and a real
`packer validate` call through the preinstalled QEMU plugin:

```sh
toolchains/nvkr-packer/build.sh --arch arm64
toolchains/nvkr-packer/build.sh --arch amd64
```

Native builds run the toolchain under NVKR's read-only, network-disabled,
capability-dropped container profile. A non-native image may be assembled with
`--cross-build-only`, but that mode is structural evidence only and must be
followed by the same validation and a real bake on a native host before
publication.

The [October 6 native preparation record](https://github.com/dsx-ai-factory/nvkr/blob/e8bc47af0bc4c4017cf3dad1f13b03b1468f3643/docs/evidence/2026-10-06-native-arc.md#native-amd64-assembly-and-validation)
records a successful AMD64 Docker assembly and this script's native validation.
It includes the retained image archive and exact identities; it grants no
publication or redistribution approval.

Use `--check` for the network-free source-lock validation, including agreement
with NVKR's `.go-version`. When that pin changes, update the locked Go version and
both archive digests from the [official Go downloads](https://go.dev/dl/?mode=json)
together. Building uses the fixed Ubuntu snapshot and verifies every release archive before
extracting them. The command does not push, sign, or write a transport digest.

For Docker builds behind a TLS proxy, `NVKR_BUILD_CA_BUNDLE` supplies a trusted
public CA bundle as an ephemeral, read-only BuildKit secret. Its mode permits
APT's unprivileged downloader to read it; it is never copied into the image.
`NVKR_BUILD_ARCHIVES` selects a local directory through the `nvkr_archives`
[named build context](https://docs.docker.com/reference/cli/docker/buildx/build/#build-context).
Place the official Packer, QEMU plugin, Go, crane, nfpm, Helm and ORAS release archives
there under their upstream filenames for the selected architecture. Helm uses
`helm-v4.3.1-linux-<arch>.tar.gz`; ORAS uses `oras_1.3.6_linux_<arch>.tar.gz`. Local mode copies
them through read-only build mounts and applies the same archive and executable
checksum checks. Missing or corrupt inputs fail; local mode never falls back to
downloading release archives. The pinned base images and signed Ubuntu snapshot
still require network access. Both optional inputs require Docker Buildx.

Set `NVKR_UBUNTU_SNAPSHOT_BASE_URL` to use a reachable snapshot mirror.
It travels through a BuildKit secret and keeps the locked timestamp.
See [Ubuntu sources](../README.md#ubuntu-sources-for-native-toolchains) for URL limits and identity scope.
`NVKR_UBUNTU_SOURCE=archive` is an emergency, non-reproducible local mode.
It requires `--diagnostic-local` and refuses `--nightly` or a mirror override.
Its image carries `dev.nvkr.toolchain.ubuntu-source=archive`.
It must not be used for release or production.

```sh
CONTAINER_RUNTIME=docker NVKR_BUILD_ARCHIVES=/absolute/path/to/archives \
  NVKR_BUILD_CA_BUNDLE=/etc/ssl/certs/ca-certificates.crt \
  toolchains/nvkr-packer/build.sh --arch amd64
```

Docker builds use Buildx with `SOURCE_DATE_EPOCH=0` and the Docker exporter's
`rewrite-timestamp=true` option for deterministic image creation and layer-file
timestamps. Docker explicitly streams the image archive to `docker image load`,
separating timestamp rewriting from image-store unpacking; failure in either
stage stops validation.
The fixed epoch does not itself prove identical image
bytes. Repeat a native Docker build on fresh runners and compare the resulting
image IDs before adding a Docker pin.
`localDockerImages` records maintained local Docker identities. A null entry
permits a diagnostic build but is not itself an
execution pin. The local Docker wrapper freezes the exact observed image ID
into an attempt-specific catalog overlay before compiling the Plan; NVKR
rechecks that ID before execution. This binds loaded image bytes to the attempt Plan, not toolchain provenance,
and does not make the image an approved
maintained toolchain. Maintained disk Definitions instead build this Dockerfile through
rootless BuildKit inside each disk job and load the observed image into that job's daemon.
The selected runtime Build is a logical dependency; its archive, manifest and config
digests are authenticated observations of that Run.
`images` remains `null` because a local image ID is not an OCI repository
digest. The build command fails if a rebuilt image differs from its recorded
runtime-specific local ID.
For first-time **local diagnostic** execution, `--diagnostic-local` permits fresh
native assembly against the same locked sources without matching the older local
image ID. Archive/executable digests, image structure and all native tool/Packer
validation remain enforced. Cross-architecture diagnostic builds are rejected.
The developer launcher freezes the observed ID in an attempt-specific catalog
overlay before execution. This does not update maintained pins, establish
reproducibility, authorize redistribution or change publication gates. Default
builds retain the recorded-ID check. Never use a mutable tag as execution identity.

For script callers, `--print-validated-image-id` prints only the exact image ID
that passed native validation; build and validation diagnostics go to stderr.
It emits no ID on failure and rejects `--check` and `--cross-build-only`.
The developer launcher uses this returned ID directly, without resolving the
build tag again. Image structure and identity also come from one inspection
result before validation, so a retag cannot change the validated subject.

Maintained Definitions select this source through an internal runtime Build.
Each disk job builds and loads its own image; its computed manifest and config
digests admit execution. There is no separate runtime publication or pin-refresh workflow.

The runtime catalog's explicit BuildKit arguments and the local build helper both follow
`toolchain.lock.json` (and `nightly-packer.lock.json` for the nightly Packer/plugin pair).
When changing locks or Dockerfile sources, update those authored arguments, advance the runtime
source pin, regenerate the dependent Plans and refresh the runtime Build Digests in `local-bindings.json`.
The catalog contract test checks the Dockerfile defaults and stages, build arguments, platform
and OCI output. `TestRuntimeSourcePinMatchesCheckout` also compares the Dockerfile, Ubuntu-source
helper and both locks byte-for-byte with the selected source commit and fails on drift.
Ordinary tests use local Git objects and skip this comparison if a shallow checkout lacks the commit.
Merge Gate's `upstream-pins` job fetches the commit before running `make test-upstream-pins`
on relevant pull requests and every merge group and push to main. To run just the comparison, use
`NVKR_TEST_EXTENDED=1 go test -count=1 -run '^TestRuntimeSourcePinMatchesCheckout$' ./toolchains/nvkr-packer`
from the repository root. This extended check can fetch a missing commit into test scratch
even when the checkout is not shallow.
Review the source diff at the selected commit before accepting the generated identities.
The former scheduled native-image refresh is retired. Dependency and vulnerability review must
continue through normal source-lock maintenance: review Go, upstream tool archives and Ubuntu
snapshot fixes for both architectures. Rebuilding unchanged locks does not acquire security fixes;
there is currently no automated weekly reminder.

The Packer executable remains an external subprocess under the repository's
license policy; it is not linked into `nvkr`. The image preserves the release
archives' Packer BUSL-1.1 and QEMU-plugin MPL-2.0 license texts. Ubuntu package
copyright records remain under `/usr/share/doc`; the Go BSD-3-Clause, crane
Apache-2.0 and nfpm MIT texts are retained with the toolchain notices.

This repository does not record NVIDIA approval to redistribute Packer under
BUSL-1.1 or a completed vulnerability review of this image. Building and using the
runtime inside a job does not establish organizational redistribution approval.
The null repository image digests record that this lock does not select a
published runtime. Organizational review remains separate from technical admission.

The [October 6 candidate record](https://github.com/dsx-ai-factory/nvkr/blob/e8bc47af0bc4c4017cf3dad1f13b03b1468f3643/docs/evidence/2026-10-06-native-arc.md#candidate-publication-exception)
records the user's explicit exception for four measured native images used only by NVKE.
The former candidate overlay is retired; the record does not mark general review gates approved.

This source and a successful container build prove only the toolchain layout.
They do not prove an NVKE QCOW2 bake, bootability, publication, pipeline
attestation or qualified reproduction.

## Native preparation and catalog selection

Run preparation from the final composed NVKR checkout with its pinned Go toolchain. Check the source lock
without network, then build and inspect only the matching architecture on each native Linux host:

```sh
toolchains/nvkr-packer/build.sh --check
packer_arch=arm64
CONTAINER_RUNTIME=docker toolchains/nvkr-packer/build.sh --arch "$packer_arch"
docker image inspect --format '{{.Os}}/{{.Architecture}} {{.Id}}' \
  "localhost/nvkr-packer-toolchain:dev-${packer_arch}"
```

Use `packer_arch=amd64` on the separate native AMD64 host. This build helper requires Docker Buildx
with a builder that can stream the Docker exporter: a container-backed driver, or the default `docker`
driver on a daemon using the containerd image store. `build.sh` refuses the `docker` driver on the
classic store before building; create a builder with
`docker buildx create --name nvkr-toolchain --driver docker-container` and select it with
`BUILDX_BUILDER=nvkr-toolchain`.
A cross-build does not supply native execution proof. A rebuilt image differing from
a recorded runtime-specific local pin must be investigated; do not overwrite or bypass the check.
Preparation neither pushes nor signs an image, writes a source lock, or supplies an approved repository digest.

The local Go launcher and ARM64 shell adapter use `local-bindings.json` to declare compatible
catalog names, exact predecessor pins or in-Run runtime Build digests and components,
architectures and explicit component sets. `fromRun` rules require an explicit
`runtimeProducers` compatibility list; a different valid producer is rejected before
replacement. Refresh those identities from the compiled native and nightly diagnostic
Definitions when changing the runtime recipe, after reviewing compatibility. The factory binds
those selectors to each compiled catalog digest and selected output. Output names, disk counts,
equal image strings and shared catalogs do not extend component membership. Add an explicit binding
when another compatible producer group needs this image; unknown local IDs and unclassified image
routes fail before assembly. The ordinary Environment image-access classifier owns public routes.

Before assembly, the factory recompiles the proposed substitutions in memory and inventories every
image consumer. After native validation, each launcher checks the returned image ID and Linux
architecture in the selected daemon, emits predecessor-bound overlays, recompiles, and compares
all named outputs, catalog digests, Build Digests and image consumers against the expected selection.
These are local diagnostic checks. They do not supply hosted release evidence or demonstrate a
successful NVKE image bake.

Maintained disk outputs bind runtime consumers through `runtimeTools` and a native
internal OCI producer. The original Run owns its archive, Docker load and consumer
use. Independent BuildKit and compatibility-toolchain selections remain explicit.
Closing the Run revokes its production capability and releases the held archive; it does not delete
the loaded image from Docker. Content-addressed images can be shared, and post-Run boot diagnostics
still use the observed image ID. Hosted jobs rely on disposable daemons. On a persistent local daemon,
the operator must remove unused runtime images by their observed IDs after Runs and diagnostics finish.
Local diagnostic substitution removes only the replaced runtime dependencies and
does not grant Darwin admission to the maintained in-Run runtime route.
An already static consumer is skipped only when its prior native Packer bundle and
Mac host selection authenticate through the existing native bundle owner.

The source lock's historical `validatedNVKE` commit is not validation of the capture-enabled NVKE source.
The [NVKE README](../../inputs/definitions/nvke/README.md) owns current source selections, candidate exceptions
and generated execution requirements; the machine-managed locks and overlay own their exact values.
Native preparation and registry read-back do not establish source-owner release acceptance, runtime
isolation, a full image bake, organizational approval or independent consumer acceptance.
