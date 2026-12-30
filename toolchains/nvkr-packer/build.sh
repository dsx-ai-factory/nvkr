#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
lock="${here}/toolchain.lock.json"

usage() {
  cat <<'EOF'
Usage: build.sh [--check] [--cross-build-only] [--diagnostic-local] [--nightly] [--print-validated-image-id] [--arch amd64|arm64] [--tag IMAGE]

  --check             Validate the source lock without building an image.
  --cross-build-only  Build a non-native image without claiming runtime validation.
  --diagnostic-local  Validate fresh native bytes for an attempt-specific local pin,
                      not the older recorded local image ID. No maintained-pin update.
  --nightly           Use NVKE-compatible Packer/plugin pins for the AMD64 demo/nightly.
                      Requires --arch amd64 and --diagnostic-local (or --check).
  --print-validated-image-id
                      Print only the native-validated immutable ID on stdout;
                      send build and validation diagnostics to stderr.
  --arch              Build one host architecture. Defaults to the normalized host arch.
  --tag               Local image name. Defaults to localhost/nvkr-packer-toolchain:dev-ARCH.

This command builds and validates a local image. It never pushes, signs, or
writes an image digest into the lock.
EOF
}

check_only=0
cross_build_only=0
diagnostic_local=0
nightly=0
print_validated_image_id=0
arch=""
tag=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    --check)
      check_only=1
      shift
      ;;
    --cross-build-only)
      cross_build_only=1
      shift
      ;;
    --diagnostic-local)
      diagnostic_local=1
      shift
      ;;
    --nightly)
      nightly=1
      shift
      ;;
    --print-validated-image-id)
      print_validated_image_id=1
      shift
      ;;
    --arch)
      [[ $# -ge 2 ]] || { usage >&2; exit 2; }
      arch="$2"
      shift 2
      ;;
    --tag)
      [[ $# -ge 2 ]] || { usage >&2; exit 2; }
      tag="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [[ "${nightly}" -eq 1 && ( "${arch}" != amd64 || "${cross_build_only}" -eq 1 || ( "${diagnostic_local}" -ne 1 && "${check_only}" -ne 1 ) ) ]]; then
  echo '--nightly requires --arch amd64 and --diagnostic-local (or --check); cross builds are not admitted' >&2
  exit 2
fi

if [[ "${print_validated_image_id}" -eq 1 ]]; then
  if [[ "${check_only}" -eq 1 || "${cross_build_only}" -eq 1 ]]; then
    echo '--print-validated-image-id requires native image validation, not --check or --cross-build-only' >&2
    exit 2
  fi
  # Keep the result separate from build output. Emit nothing on this descriptor
  # until the exact inspected image has passed the native smoke below.
  exec 3>&1 1>&2
fi

command -v jq >/dev/null 2>&1 || { echo "jq is required" >&2; exit 1; }

# This image also compiles the NVKR bootstrap, whose Makefile requires the
# repository's exact Go patch. Reject drift before building either architecture.
bootstrap_go_version="$(cat "${here}/../../.go-version")"
if [[ ! "${bootstrap_go_version}" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
  echo "invalid bootstrap Go pin in .go-version" >&2
  exit 1
fi
if ! jq -e --arg version "${bootstrap_go_version}" '.go.version == $version' "${lock}" >/dev/null; then
  echo "Packer toolchain Go version must match .go-version (${bootstrap_go_version}); update the locked version and both archive digests" >&2
  exit 1
fi

jq -e '
  .schemaVersion == "nvkr.dev/packer-toolchain/v1" and
  (.ubuntuSnapshot | type == "string" and test("^[0-9]{8}T[0-9]{6}Z$")) and
  (.baseImage | type == "string" and test("^ubuntu@sha256:[0-9a-f]{64}$")) and
  (.downloadImage | type == "string" and test("^curlimages/curl@sha256:[0-9a-f]{64}$")) and
  .validatedNVKE.commit == "726f76944404e1106626b8333d3576bdf67b575b" and
  .validatedNVKE.goVersion == "1.27.1" and
  .validatedNVKE.packerProject == "os-image/packer" and
  .validatedNVKE.requiredBuild == "nke-node-non-fde.qemu.nke-non-fde" and
  .packer.version == "1.16.2" and
  .packer.license == "BUSL-1.1" and
  .qemuPlugin.source == "github.com/hashicorp/qemu" and
  .qemuPlugin.version == "1.1.8" and
  .qemuPlugin.license == "MPL-2.0" and
  .go.license == "BSD-3-Clause" and
  .helm.version == "4.3.1" and .helm.license == "Apache-2.0" and
  .oras.version == "1.3.6" and .oras.license == "Apache-2.0" and
  .crane.version == "0.22.1" and
  .crane.license == "Apache-2.0" and
  .nfpm.version == "2.48.0" and
  .nfpm.license == "MIT" and
  .publicationGates.packerBUSLRedistributionApproval == "not-recorded" and
  .publicationGates.vulnerabilityReviewApproval == "not-recorded" and
  ([.packer.archives, .packer.binaries, .qemuPlugin.archives, .qemuPlugin.binaries,
    .go.archives, .crane.archives, .crane.binaries, .nfpm.archives, .nfpm.binaries,
    .helm.archives, .helm.binaries, .oras.archives, .oras.binaries] | all(
    (keys | sort) == ["amd64", "arm64"] and
    all(.[]; test("^sha256:[0-9a-f]{64}$"))
  )) and
  (.localDockerImages | keys | sort) == ["amd64", "arm64"] and
  all(.localDockerImages[]; . == null or test("^sha256:[0-9a-f]{64}$")) and
  (.images | keys | sort) == ["amd64", "arm64"] and
  all(.images[]; . == null or test("^.+@sha256:[0-9a-f]{64}$"))
' "${lock}" >/dev/null

packer_lock="${lock}"
if [[ "${nightly}" -eq 1 ]]; then
  packer_lock="${here}/nightly-packer.lock.json"
  jq -e '
    (keys | sort) == ["packer", "qemuPlugin"] and
    .packer.version == "1.15.4" and .packer.license == "BUSL-1.1" and
    .qemuPlugin.source == "github.com/hashicorp/qemu" and
    .qemuPlugin.version == "1.1.6" and .qemuPlugin.license == "MPL-2.0" and
    ([.packer.archives, .packer.binaries, .qemuPlugin.archives, .qemuPlugin.binaries] | all(
      keys == ["amd64"] and all(.[]; test("^sha256:[0-9a-f]{64}$"))
    ))
  ' "${packer_lock}" >/dev/null
fi

# shellcheck source=toolchains/nvkr-packer/ubuntu-sources.sh
source "${here}/ubuntu-sources.sh"
ubuntu_source="${NVKR_UBUNTU_SOURCE:-snapshot}"
case "${ubuntu_source}" in
  snapshot) ;;
  archive)
    [[ "${diagnostic_local}" -eq 1 && "${nightly}" -eq 0 && -z "${NVKR_UBUNTU_SNAPSHOT_BASE_URL:-}" ]] || {
      echo 'archive mode requires --diagnostic-local, refuses --nightly and snapshot mirror overrides' >&2; exit 1;
    }
    echo 'WARNING: live Ubuntu archive; non-reproducible diagnostic image, forbidden for release or production' >&2
    ;;
  *) echo 'unsupported Ubuntu source mode' >&2; exit 1 ;;
esac
if [[ -n "${NVKR_UBUNTU_SNAPSHOT_BASE_URL:-}" ]]; then
  nvkr_validate_ubuntu_snapshot_base "${NVKR_UBUNTU_SNAPSHOT_BASE_URL}"
  export NVKR_UBUNTU_SNAPSHOT_BASE_URL
  echo 'snapshot mirror override in use' >&2
fi

if [[ "${check_only}" -eq 1 ]]; then
  echo "Packer toolchain source lock is valid"
  exit 0
fi

command -v mktemp >/dev/null 2>&1 || { echo "mktemp is required" >&2; exit 1; }

case "$(uname -m)" in
  x86_64) native_arch=amd64 ;;
  aarch64|arm64) native_arch=arm64 ;;
  *) echo "unsupported host architecture: $(uname -m)" >&2; exit 1 ;;
esac

if [[ -z "${arch}" ]]; then
  arch="${native_arch}"
fi
case "${arch}" in
  amd64|arm64) ;;
  *) echo "unsupported architecture: ${arch}" >&2; exit 2 ;;
esac

if [[ "${arch}" != "${native_arch}" && "${cross_build_only}" -ne 1 ]]; then
  echo "refusing to validate ${arch} toolchain on ${native_arch}; use --cross-build-only or run on a native ${arch} host" >&2
  exit 1
fi

runtime="${CONTAINER_RUNTIME:-docker}"
if [[ "${diagnostic_local}" -eq 1 && "${arch}" != "${native_arch}" ]]; then
  echo '--diagnostic-local requires native validation; cross builds are not admitted' >&2
  exit 1
fi
[[ "${runtime##*/}" == docker ]] || { echo 'this toolchain build requires Docker Buildx' >&2; exit 1; }
command -v "${runtime}" >/dev/null 2>&1 || { echo "Docker is required" >&2; exit 1; }

build_inputs=()
if [[ -n "${NVKR_BUILD_ARCHIVES:-}" || -n "${NVKR_BUILD_CA_BUNDLE:-}" ]]; then
  [[ "${runtime##*/}" == docker ]] || { echo 'archive/CA inputs require Docker Buildx' >&2; exit 1; }
fi
if [[ -n "${NVKR_BUILD_ARCHIVES:-}" ]]; then
  [[ -d "${NVKR_BUILD_ARCHIVES}" ]] || { echo 'archive context is not a directory' >&2; exit 1; }
  build_inputs+=(--build-context "nvkr_archives=${NVKR_BUILD_ARCHIVES}" --build-arg NVKR_ARCHIVE_MODE=local)
fi
if [[ -n "${NVKR_BUILD_CA_BUNDLE:-}" ]]; then
  [[ -f "${NVKR_BUILD_CA_BUNDLE}" ]] || { echo 'build CA bundle is not a regular file' >&2; exit 1; }
  build_inputs+=(--secret "id=nvkr_ca_bundle,src=${NVKR_BUILD_CA_BUNDLE}")
fi

if [[ -n "${NVKR_UBUNTU_SNAPSHOT_BASE_URL:-}" ]]; then
  build_inputs+=(--secret "id=nvkr_ubuntu_snapshot_base,env=NVKR_UBUNTU_SNAPSHOT_BASE_URL")
fi

uid="$(id -u)"
gid="$(id -g)"
identity_dir=""
image_archive=""
build_context=""
cleanup_identity() {
  local cleanup_status=0
  if [[ -n "${identity_dir}" ]]; then
    if [[ -n "${image_archive}" ]] && ! rm -f -- "${image_archive}"; then
      cleanup_status=1
    fi
    if [[ -n "${build_context}" ]]; then
      if ! rm -f -- "${build_context}/Dockerfile" "${build_context}/ubuntu-sources.sh" \
        "${identity_dir}/source/apt-stall.patch" "${identity_dir}/source/signed-repository.patch"; then
        cleanup_status=1
      fi
      if ! rmdir -- "${build_context}" "${identity_dir}/source/toolchains" "${identity_dir}/source"; then
        cleanup_status=1
      fi
    fi
    if ! rm -f -- "${identity_dir}/passwd" "${identity_dir}/group"; then
      cleanup_status=1
    fi
    if ! rmdir -- "${identity_dir}"; then
      cleanup_status=1
    fi
  fi
  if [[ "${cleanup_status}" -ne 0 ]]; then
    echo 'could not remove private toolchain build temporary files' >&2
    return "${cleanup_status}"
  fi
  identity_dir=""
  image_archive=""
}
cleanup_on_exit() {
  local exit_status=$?
  trap - EXIT
  if ! cleanup_identity && [[ "${exit_status}" -eq 0 ]]; then
    exit_status=1
  fi
  exit "${exit_status}"
}
trap cleanup_on_exit EXIT
case "${runtime##*/}" in
  docker)
    identity_dir="$(mktemp -d "${TMPDIR:-/tmp}/nvkr-packer-identity.XXXXXX")"
    image_archive="$(mktemp "${identity_dir}/image.XXXXXX")"
    printf 'nvkr:x:%s:%s:NVKR Builder:/nvkr/work/home:/bin/sh\n' "${uid}" "${gid}" \
      >"${identity_dir}/passwd"
    printf 'nvkr:x:%s:\n' "${gid}" >"${identity_dir}/group"
    chmod 0400 "${identity_dir}/passwd" "${identity_dir}/group"
    identity_args=(
      --mount "type=bind,src=${identity_dir}/passwd,dst=/etc/passwd,readonly"
      --mount "type=bind,src=${identity_dir}/group,dst=/etc/group,readonly"
    )
    ;;
  *)
    echo "unsupported container runtime: ${runtime}" >&2
    exit 1
    ;;
esac

# Mirror the catalog's admitted patch list and order. Contract tests bind these
# exact hashes to both runtime producers; no YAML parser or host Go is required.
# Apply only authenticated copies in private scratch, never to the checkout.
command -v git >/dev/null 2>&1 || { echo 'git is required' >&2; exit 1; }
build_context="${identity_dir}/source/toolchains/nvkr-packer"
mkdir -p "${build_context}"
cp "${here}/Dockerfile" "${here}/ubuntu-sources.sh" "${build_context}/"
while read -r patch_digest patch_name; do
  patch_copy="${identity_dir}/source/${patch_name}"
  cp "${here}/../../inputs/catalogs/tools/packer-runtime/patches/${patch_name}" "${patch_copy}"
  if command -v sha256sum >/dev/null 2>&1; then
    actual_digest="$(sha256sum "${patch_copy}" | cut -d' ' -f1)"
  else
    actual_digest="$(shasum -a 256 "${patch_copy}" | cut -d' ' -f1)"
  fi
  [[ "${actual_digest}" == "${patch_digest}" ]] || {
    echo "runtime patch hash mismatch: ${patch_name}" >&2; exit 1;
  }
  (
    unset GIT_DIR GIT_WORK_TREE GIT_INDEX_FILE
    export GIT_CEILING_DIRECTORIES="${identity_dir}"
    git -C "${identity_dir}/source" -c core.hooksPath=/dev/null apply \
      --no-index --whitespace=error-all "${patch_copy}"
  )
done <<'PATCHES'
a2e2757b6121f6b5f308566cc386edcd918068a83d3ab9bed6d8882fa340d6ac apt-stall.patch
e4c01c09bc2a5a067634b5ecbdf66471ded049e9318dcb56ed8fc6bd7772c04e signed-repository.patch
PATCHES

base_image="$(jq -r '.baseImage' "${lock}")"
download_image="$(jq -r '.downloadImage' "${lock}")"
snapshot="$(jq -r '.ubuntuSnapshot' "${lock}")"
packer_version="$(jq -r '.packer.version' "${packer_lock}")"
packer_digest="$(jq -r --arg arch "${arch}" '.packer.archives[$arch]' "${packer_lock}")"
packer_binary_digest="$(jq -r --arg arch "${arch}" '.packer.binaries[$arch]' "${packer_lock}")"
plugin_version="$(jq -r '.qemuPlugin.version' "${packer_lock}")"
plugin_digest="$(jq -r --arg arch "${arch}" '.qemuPlugin.archives[$arch]' "${packer_lock}")"
plugin_binary_digest="$(jq -r --arg arch "${arch}" '.qemuPlugin.binaries[$arch]' "${packer_lock}")"
go_version="$(jq -r '.go.version' "${lock}")"
go_digest="$(jq -r --arg arch "${arch}" '.go.archives[$arch]' "${lock}")"
crane_version="$(jq -r '.crane.version' "${lock}")"
crane_digest="$(jq -r --arg arch "${arch}" '.crane.archives[$arch]' "${lock}")"
crane_binary_digest="$(jq -r --arg arch "${arch}" '.crane.binaries[$arch]' "${lock}")"
nfpm_version="$(jq -r '.nfpm.version' "${lock}")"
nfpm_digest="$(jq -r --arg arch "${arch}" '.nfpm.archives[$arch]' "${lock}")"
nfpm_binary_digest="$(jq -r --arg arch "${arch}" '.nfpm.binaries[$arch]' "${lock}")"
tag="${tag:-localhost/nvkr-packer-toolchain:dev-${arch}}"

build_command=("${runtime}" build)
if [[ "${runtime##*/}" == docker ]]; then
  # Buildx passes the fixed epoch into BuildKit's image config and history,
  # then rewrites image-layer file timestamps to the same epoch on export.
  # Explicit stdout export avoids an automatic image-store unpack, which cannot
  # be combined with timestamp rewriting. Hold the archive in private temporary
  # storage and load only after successful export; failed builds must not
  # become misleading secondary image-format errors.
  # Runtime-specific recorded IDs remain independent and are checked below;
  # changes to the image sources require fresh measurements.
  "${runtime}" buildx version
  "${runtime}" version --format 'Docker server {{.Server.Version}}'
  # Streaming the Docker exporter needs a container-backed Buildx driver, or
  # the docker driver on a daemon using the containerd image store. The
  # docker driver on the classic store rejects the export ("Docker exporter
  # is not supported for the docker driver"); refuse before building.
  # Only the docker driver depends on the daemon's image store; a
  # container-backed builder may also be bound to another context.
  buildx_driver="$("${runtime}" buildx inspect | sed -n 's/^Driver:[[:space:]]*//p')"
  daemon_storage=""
  if [[ "${buildx_driver}" == docker ]]; then
    daemon_storage="$("${runtime}" info --format '{{json .DriverStatus}}')"
  fi
  if [[ "${buildx_driver}" == docker && "${daemon_storage}" != *io.containerd.snapshotter* ]]; then
    cat >&2 <<'EOF'
the selected Docker Buildx builder uses the docker driver on a daemon without the
containerd image store, which cannot stream the Docker exporter this build uses.
Select a container-backed builder, for example:
  docker buildx create --name nvkr-toolchain --driver docker-container
  export BUILDX_BUILDER=nvkr-toolchain
or enable the containerd image store in the Docker daemon.
EOF
    exit 1
  fi
  build_command=("${runtime}" buildx build
    --output "type=docker,dest=-,rewrite-timestamp=true"
    --build-arg SOURCE_DATE_EPOCH=0)
fi

# Bash 3.2 treats an empty array expansion as unset under nounset. Optional
# archive/CA inputs must add no arguments, without weakening failure handling.
if [[ "${#build_inputs[@]}" -gt 0 ]]; then
  build_command+=("${build_inputs[@]}")
fi
build_command+=(
  --platform "linux/${arch}" \
  --build-arg "TARGETARCH=${arch}" \
  --build-arg "BASE_IMAGE=${base_image}" \
  --build-arg "DOWNLOAD_IMAGE=${download_image}" \
  --build-arg "UBUNTU_SNAPSHOT=${snapshot}" \
  --build-arg "UBUNTU_SOURCE=${ubuntu_source}" \
  --build-arg "PACKER_VERSION=${packer_version}" \
  --build-arg "PACKER_ARCHIVE_SHA256=${packer_digest#sha256:}" \
  --build-arg "PACKER_BINARY_SHA256=${packer_binary_digest#sha256:}" \
  --build-arg "QEMU_PLUGIN_VERSION=${plugin_version}" \
  --build-arg "QEMU_PLUGIN_ARCHIVE_SHA256=${plugin_digest#sha256:}" \
  --build-arg "QEMU_PLUGIN_BINARY_SHA256=${plugin_binary_digest#sha256:}" \
  --build-arg "GO_VERSION=${go_version}" \
  --build-arg "GO_ARCHIVE_SHA256=${go_digest#sha256:}" \
  --build-arg "CRANE_VERSION=${crane_version}" \
  --build-arg "CRANE_ARCHIVE_SHA256=${crane_digest#sha256:}" \
  --build-arg "CRANE_BINARY_SHA256=${crane_binary_digest#sha256:}" \
  --build-arg "NFPM_VERSION=${nfpm_version}" \
  --build-arg "NFPM_ARCHIVE_SHA256=${nfpm_digest#sha256:}" \
  --build-arg "NFPM_BINARY_SHA256=${nfpm_binary_digest#sha256:}" \
  --file "${build_context}/Dockerfile" \
  --tag "${tag}")

# Helm and ORAS are shared preparation/transport tools, not separate images.
for tool in helm oras; do
  prefix="$(printf '%s' "${tool}" | tr '[:lower:]' '[:upper:]')"
  build_command+=(
    --build-arg "${prefix}_VERSION=$(jq -r --arg tool "${tool}" '.[$tool].version' "${lock}")"
    --build-arg "${prefix}_ARCHIVE_SHA256=$(jq -r --arg tool "${tool}" --arg arch "${arch}" '.[$tool].archives[$arch] | ltrimstr("sha256:")' "${lock}")"
    --build-arg "${prefix}_BINARY_SHA256=$(jq -r --arg tool "${tool}" --arg arch "${arch}" '.[$tool].binaries[$arch] | ltrimstr("sha256:")' "${lock}")")
done
build_command+=("${build_context}")

if [[ "${runtime##*/}" == docker ]]; then
  if "${build_command[@]}" >"${image_archive}"; then
    if [[ ! -f "${image_archive}" || -L "${image_archive}" || ! -s "${image_archive}" ]]; then
      echo 'Docker Buildx returned no nonempty regular image archive; refusing image load' >&2
      exit 1
    fi
  else
    build_status=$?
    printf 'Docker Buildx export failed (exit %s); image load and validation were not attempted\n' "${build_status}" >&2
    exit "${build_status}"
  fi
  "${runtime}" image load --input "${image_archive}"
else
  "${build_command[@]}"
fi

inspection="$("${runtime}" image inspect "${tag}")"
if ! jq -e --arg arch "${arch}" '
  length == 1 and
  (.[0].Id | type == "string" and test("^(sha256:)?[0-9a-f]{64}$")) and
  .[0].Os == "linux" and
  .[0].Architecture == $arch and
  (.[0].Config.Env // []) == ["PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"] and
  ((.[0].Config.Volumes // {}) | length == 0)
' <<<"${inspection}" >/dev/null; then
  echo "toolchain image declares ambient environment or writable volumes" >&2
  exit 1
fi

# Structure and identity must describe the same inspection result. A second
# tag lookup could select different bytes before the native validation.
image_id="$(jq -er '.[0].Id' <<<"${inspection}")"
if [[ "${image_id}" =~ ^[0-9a-f]{64}$ ]]; then
  image_id="sha256:${image_id}"
fi
expected_local_image="$(jq -r --arg arch "${arch}" '.localDockerImages[$arch] // empty' "${lock}")"
if [[ -n "${expected_local_image}" && "${image_id}" != "${expected_local_image}" && "${diagnostic_local}" -ne 1 ]]; then
  echo "local toolchain image ID ${image_id} does not match locked ${arch} ID ${expected_local_image}" >&2
  exit 1
fi
if [[ "${diagnostic_local}" -eq 1 ]]; then
  echo 'Diagnostic local toolchain: bind the measured ID in attempt inputs; no maintained-pin, publication or qualification claim.' >&2
fi
if [[ "${arch}" != "${native_arch}" ]]; then
  cleanup_identity
  trap - EXIT
  printf 'built structurally checked cross-architecture toolchain %s (%s)\n' "${tag}" "${image_id}"
  echo "run this build on a native ${arch} host before publication"
  exit 0
fi

"${runtime}" run --rm \
  --platform "linux/${arch}" \
  --network none \
  --read-only \
  --cap-drop ALL \
  --security-opt no-new-privileges \
  --user "${uid}:${gid}" \
  "${identity_args[@]}" \
  --hostname nvkr-packer \
  --tmpfs /nvkr/work:rw,nosuid,nodev,mode=1777 \
  --env CHECKPOINT_DISABLE=1 \
  --env HOME=/nvkr/work/home \
  --env "EXPECTED_GO_VERSION=${go_version}" \
  --env "EXPECTED_PACKER_VERSION=${packer_version}" \
  --env "EXPECTED_QEMU_PLUGIN_VERSION=${plugin_version}" \
  --env PACKER_PLUGIN_PATH=/nvkr/toolchain/packer/plugins \
  --env PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin \
  --env TMPDIR=/nvkr/work/tmp \
  --entrypoint sh \
  "${image_id}" -ec '
  mkdir -p "${HOME}" "${TMPDIR}"
  test "$(CHECKPOINT_DISABLE=1 packer version)" = "Packer v${EXPECTED_PACKER_VERSION}"
  plugin=/nvkr/toolchain/packer/plugins/github.com/hashicorp/qemu/packer-plugin-qemu_v${EXPECTED_QEMU_PLUGIN_VERSION}_x5.0_linux_'"${arch}"'
  test -x "${plugin}"
  test "$(cat "${plugin}_SHA256SUM")" = "$(sha256sum "${plugin}" | cut -d" " -f1)"
  test "$(packer plugins installed)" = "${plugin}"
  command -v qemu-img >/dev/null
  command -v qemu-system-aarch64 >/dev/null
  command -v qemu-system-x86_64 >/dev/null
  command -v ssh-keygen >/dev/null
  command -v bash >/dev/null
  command -v sh >/dev/null
  command -v install >/dev/null
  command -v mktemp >/dev/null
  command -v stat >/dev/null
  command -v mv >/dev/null
  command -v rm >/dev/null
  command -v chmod >/dev/null
  command -v chown >/dev/null
  command -v dirname >/dev/null
  command -v python3 >/dev/null
  command -v tar >/dev/null
  command -v curl >/dev/null
  command -v cloud-localds >/dev/null
  command -v dpkg-scanpackages >/dev/null
  command -v file >/dev/null
  command -v gcc >/dev/null
  command -v git >/dev/null
  command -v go >/dev/null
  command -v gpg >/dev/null
  command -v reprepro >/dev/null
  command -v gzip >/dev/null
  command -v make >/dev/null
  command -v crane >/dev/null
  command -v nfpm >/dev/null
  command -v 7z >/dev/null
  command -v unzip >/dev/null
  command -v xorriso >/dev/null
  test "$(GOTOOLCHAIN=local go version)" = "go version go${EXPECTED_GO_VERSION} linux/'"${arch}"'"
  test "$(crane version)" = "0.22.1"
  test "$(helm version --template "{{.Version}}")" = "v4.3.1"
  oras version | grep -Eq "^Version:[[:space:]]+1.3.6$"
  nfpm --version | grep -Eq "^GitVersion:[[:space:]]+2.48.0$"
  dpkg-scanpackages --version >/dev/null
  7z i >/dev/null
  xorriso -version >/dev/null 2>&1
  case "$(qemu-system-x86_64 -help)" in *"-vnc "*) ;; *) exit 1 ;; esac
  qemu-system-aarch64 -device virtio-gpu-pci,help >/dev/null
  qemu-system-aarch64 -device qemu-xhci,help >/dev/null
  qemu-system-aarch64 -device usb-kbd,help >/dev/null
  case "$(qemu-system-aarch64 -help)" in *"-vnc "*) ;; *) exit 1 ;; esac
  test -f /usr/share/OVMF/OVMF_CODE_4M.fd
  test -f /usr/share/OVMF/OVMF_VARS_4M.fd
  test -f /usr/share/AAVMF/AAVMF_CODE.fd
  test -f /usr/share/AAVMF/AAVMF_VARS.fd
  key="${TMPDIR}/id_ed25519"
  ssh-keygen -q -t ed25519 -N "" -f "${key}"
  test "$(ssh-keygen -y -f "${key}" | cut -d" " -f1-2)" = "$(cut -d" " -f1-2 "${key}.pub")"
  mkdir -p "${TMPDIR}/packer-probe"
  cat >"${TMPDIR}/packer-probe/probe.pkr.hcl" <<EOF
packer {
  required_version = "= ${EXPECTED_PACKER_VERSION}"
  required_plugins {
    qemu = {
      source  = "github.com/hashicorp/qemu"
      version = "= ${EXPECTED_QEMU_PLUGIN_VERSION}"
    }
  }
}
source "qemu" "probe" {
  iso_url          = "https://example.invalid/installer.iso"
  iso_checksum     = "none"
  ssh_username     = "probe"
  accelerator      = "none"
  disk_size        = "1G"
  format           = "qcow2"
  headless         = true
  shutdown_command = "echo ready"
  output_directory = "/nvkr/work/packer-probe-output"
}
build {
  sources = ["source.qemu.probe"]
}
EOF
  packer validate "${TMPDIR}/packer-probe/probe.pkr.hcl" >"${TMPDIR}/packer-validate.out"
  grep -Fx "The configuration is valid." "${TMPDIR}/packer-validate.out" >/dev/null
'

cleanup_identity
trap - EXIT
printf 'validated local toolchain %s (%s)\n' "${tag}" "${image_id}"
echo "publish through an approved registry workflow, then record the immutable repository digest before catalog use"
if [[ "${print_validated_image_id}" -eq 1 ]]; then
  printf '%s\n' "${image_id}" >&3
fi
