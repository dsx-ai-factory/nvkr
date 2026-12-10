#!/usr/bin/env bash
# SPDX-License-Identifier: Apache-2.0
# Native preparation produces measurements, not publication approval.
set -euo pipefail
trap 'printf "Native toolchain preparation failed at line %s\n" "${LINENO}" >&2' ERR

arch="${1:-}"
case "${arch}" in amd64|arm64) ;; *) echo 'usage: prepare-native-toolchains.sh amd64|arm64' >&2; exit 2 ;; esac
[[ "$(uname -s)" == Linux ]] || { echo 'native Linux is required' >&2; exit 1; }
case "$(uname -m)" in x86_64) host_arch=amd64 ;; aarch64|arm64) host_arch=arm64 ;; *) echo 'unsupported native host architecture' >&2; exit 1 ;; esac
[[ "${arch}" == "${host_arch}" ]] || { echo 'cross-architecture measurement is forbidden' >&2; exit 1; }
root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "${root}"
[[ -z "$(git status --porcelain --untracked-files=normal)" ]] || { echo 'native preparation requires a clean source checkout' >&2; exit 1; }
# shellcheck source=toolchains/nvkr-packer/ubuntu-sources.sh
source "${root}/toolchains/nvkr-packer/ubuntu-sources.sh"
[[ "${NVKR_UBUNTU_SOURCE:-snapshot}" == snapshot ]] || {
  echo 'native preparation refuses non-snapshot Ubuntu sources for candidate publication' >&2; exit 1;
}
if [[ -n "${NVKR_UBUNTU_SNAPSHOT_BASE_URL:-}" ]]; then
  nvkr_validate_ubuntu_snapshot_base "${NVKR_UBUNTU_SNAPSHOT_BASE_URL}"
  export NVKR_UBUNTU_SNAPSHOT_BASE_URL
fi
build_tls=()
if [[ -n "${NVKR_BUILD_CA_BUNDLE:-}" ]]; then
  [[ -f "${NVKR_BUILD_CA_BUNDLE}" ]] || { echo 'build CA bundle is not a regular file' >&2; exit 1; }
  build_tls=(--secret "id=nvkr_ca_bundle,src=${NVKR_BUILD_CA_BUNDLE}")
fi
if [[ -n "${NVKR_BUILD_ARCHIVES:-}" ]]; then
  [[ -d "${NVKR_BUILD_ARCHIVES}" ]] || { echo 'archive context is not a directory' >&2; exit 1; }
  build_tls+=(--build-context "nvkr_archives=${NVKR_BUILD_ARCHIVES}" --build-arg NVKR_ARCHIVE_MODE=local)
fi
if [[ -n "${NVKR_UBUNTU_SNAPSHOT_BASE_URL:-}" ]]; then
  build_tls+=(--secret "id=nvkr_ubuntu_snapshot_base,env=NVKR_UBUNTU_SNAPSHOT_BASE_URL")
fi
for tool in docker jq sha256sum timeout gzip; do
  command -v "${tool}" >/dev/null || { printf 'required preparation tool is missing: %s\n' "${tool}" >&2; exit 1; }
done
inspector_lock=toolchains/nvkr-disk-inspect/toolchain.lock.json
jq -e '.ubuntuSnapshot | type == "string" and test("^[0-9]{8}T[0-9]{6}Z$")' "${inspector_lock}" >/dev/null
inspector_snapshot="$(jq -er '.ubuntuSnapshot' "${inspector_lock}")"
export GOTOOLCHAIN=local
[[ "$(go env GOVERSION)" == "go$(cat .go-version)" ]] || { echo 'the exact pinned Go compiler is required' >&2; exit 1; }
daemon_arch="$(docker info --format '{{.OSType}}/{{.Architecture}}')"
case "${arch}:${daemon_arch}" in amd64:linux/x86_64|amd64:linux/amd64|arm64:linux/aarch64|arm64:linux/arm64) ;; *) echo 'Docker daemon must match the native host' >&2; exit 1 ;; esac

output=".nvkr/native-toolchains/${arch}"
mkdir -p "${output}" bin
# Retain source selection even when BuildKit reuses cached acquisition layers.
{
  printf 'Ubuntu source mode: snapshot\n'
  if [[ -n "${NVKR_UBUNTU_SNAPSHOT_BASE_URL:-}" ]]; then
    printf 'snapshot mirror override in use\n'
  fi
} >"${output}/ubuntu-source.log"
CONTAINER_RUNTIME=docker timeout --signal=TERM --kill-after=30s 150m \
  toolchains/nvkr-packer/build.sh --arch "${arch}" 2>&1 | tee "${output}/packer-build.log"
CGO_ENABLED=0 GOOS=linux GOARCH="${arch}" timeout --signal=TERM --kill-after=30s 15m \
  go build -trimpath -buildvcs=false -o "bin/nvkr-disk-inspect-${arch}" ./cmd/nvkr-disk-inspect
mkdir -p "${output}/context/bin" "${output}/context/toolchains/nvkr-packer"
cp toolchains/nvkr-packer/ubuntu-sources.sh "${output}/context/toolchains/nvkr-packer/"
cp "bin/nvkr-disk-inspect-${arch}" "${output}/context/bin/"
# Serial ceilings total 330 minutes: Packer 150, helper 15, inspector 120,
# five bounded probes 25, archives 20. The 360-minute job retains cleanup/upload
# headroom; image export/load run together, not as additional serial budgets.
timeout --signal=TERM --kill-after=30s 120m docker buildx build \
  "${build_tls[@]}" \
  --platform "linux/${arch}" --build-arg "TARGETARCH=${arch}" --build-arg SOURCE_DATE_EPOCH=0 \
  --build-arg "UBUNTU_SNAPSHOT=${inspector_snapshot}" --build-arg UBUNTU_SOURCE=snapshot \
  --output 'type=docker,dest=-,rewrite-timestamp=true' \
  -f toolchains/nvkr-disk-inspect/Dockerfile -t "localhost/nvkr-disk-inspect:local-${arch}" "${output}/context" \
  2>"${output}/inspector-build.log" | timeout --signal=TERM --kill-after=30s 120m docker load

packer_id="$(docker image inspect --format '{{.Id}}' "localhost/nvkr-packer-toolchain:dev-${arch}")"
inspector_id="$(docker image inspect --format '{{.Id}}' "localhost/nvkr-disk-inspect:local-${arch}")"
for image_id in "${packer_id}" "${inspector_id}"; do
  [[ "${image_id}" =~ ^sha256:[0-9a-f]{64}$ ]]
  [[ "$(docker image inspect --format '{{.Os}}/{{.Architecture}}' "${image_id}")" == "linux/${arch}" ]]
done
run=(timeout --signal=TERM --kill-after=10s 5m docker run --rm --pull=never
  --platform "linux/${arch}" --network none --read-only --cap-drop ALL
  --security-opt no-new-privileges --user 65534:65534)
"${run[@]}" --entrypoint sha256sum "${inspector_id}" \
  /usr/bin/virt-inspector /usr/bin/qemu-img /usr/bin/guestfish \
  /usr/local/bin/syft /usr/bin/dpkg-deb /usr/local/bin/nvkr-disk-inspect \
  >"${output}/executables.sha256"
"${run[@]}" --entrypoint cat "${inspector_id}" /usr/share/nvkr-disk-inspect/packages.tsv \
  >"${output}/packages.tsv"
[[ "$(sha256sum "bin/nvkr-disk-inspect-${arch}" | cut -d' ' -f1)" == "$(awk '$2 == "/usr/local/bin/nvkr-disk-inspect" {print $1}' "${output}/executables.sha256")" ]]
"${run[@]}" --entrypoint /bin/sh "${inspector_id}" -ec \
  'virt-inspector --version; qemu-img --version; guestfish --version; syft version; dpkg-deb --version' \
  >"${output}/inspector-versions.log"
helper_status=0
"${run[@]}" --entrypoint /usr/local/bin/nvkr-disk-inspect "${inspector_id}" \
  >"${output}/helper.stdout" 2>"${output}/helper-admission.log" || helper_status=$?
[[ "${helper_status}" == 2 && ! -s "${output}/helper.stdout" ]]
grep -F '[NVKR-E-USAGE]' "${output}/helper-admission.log" >/dev/null
# Match the owner's private scratch layout. QEMU redirects exactly /tmp to
# /var/tmp for snapshot overlays, which is read-only in this container.
"${run[@]}" --cpus 2 --memory 4g --memory-swap 4g --pids-limit 512 \
  --tmpfs /tmp:rw,nosuid,nodev,size=2147483648,mode=1777 \
  --env HOME=/tmp/probe-work --env TMPDIR=/tmp/probe-work \
  --env LIBGUESTFS_CACHEDIR=/tmp/probe-work --env LIBGUESTFS_TMPDIR=/tmp/probe-work \
  --env LIBGUESTFS_BACKEND=direct --env LIBGUESTFS_BACKEND_SETTINGS=force_tcg \
  --entrypoint /bin/sh "${inspector_id}" -ec '
    mkdir -m 0700 /tmp/probe-work
    qemu-img create -f qcow2 /tmp/probe.qcow2 64M
    result=$(guestfish --rw -a /tmp/probe.qcow2 run : part-disk /dev/sda mbr : mkfs ext4 /dev/sda1 : mount /dev/sda1 / : write /probe native-inspector : cat /probe)
    test "$result" = native-inspector
    printf "Native libguestfs TCG appliance filesystem round trip passed\n"
  ' >"${output}/appliance-probe.log" 2>&1
# Separate archives permit exact native manifest admission without loading or
# executing either image in the credential-bearing publication job.
timeout --signal=TERM --kill-after=30s 10m docker save "${packer_id}" >"${output}/packer.tar"
timeout --signal=TERM --kill-after=30s 10m docker save "${inspector_id}" >"${output}/inspector.tar"
jq -n --arg arch "${arch}" --arg source "$(git rev-parse HEAD)" \
  --arg packer "${packer_id}" --arg inspector "${inspector_id}" \
  --arg packer_archive "sha256:$(sha256sum "${output}/packer.tar" | cut -d' ' -f1)" \
  --arg inspector_archive "sha256:$(sha256sum "${output}/inspector.tar" | cut -d' ' -f1)" \
  --rawfile hashes "${output}/executables.sha256" \
  '{schemaVersion:"nvkr.dev/native-toolchain-measurement/v2", scope:"unqualified-diagnostic",
    sourceCommit:$source, platform:("linux/"+$arch), packerImageID:$packer,
    inspectorImageID:$inspector, archives:{packer:$packer_archive, inspector:$inspector_archive}, executableMeasurements:$hashes,
    publicationApproved:false}' >"${output}/measurement.json"
printf 'Native measurements: %s/measurement.json\n' "${output}"
