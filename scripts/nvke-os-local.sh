#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd -P)"
cd "${repo_root}"

usage() {
  cat <<'EOF'
Usage: scripts/nvke-os-local.sh ATTEMPT [JOBS]

Build the NVKR runner with the Go version in .go-version, then execute one local
non-FDE NVKE OS build on native Linux with Docker and KVM. The Run freezes its
authored inputs and builds its Packer runtime before using it.

CONTAINER_RUNTIME defaults to docker; this launcher requires Docker.
Set NVKE_OS_ARCH=amd64 or NVKE_OS_ARCH=arm64. ARM64 is the compatibility default.
Set NVKE_OS_UBUNTU_VERSION=24.04 to select Ubuntu 24.04.5; 26.04 is the default.
Set NVKE_LOCAL_CLONE to a local NVKE Git checkout when replacing the pinned
repository fetch.
EOF
}

if [[ $# -lt 1 || $# -gt 2 ]]; then
  usage >&2
  exit 2
fi
attempt="$1"
jobs="${2:-1}"
if [[ ! "${attempt}" =~ ^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$ ]]; then
  echo "invalid attempt name: ${attempt}" >&2
  exit 2
fi
if [[ ! "${jobs}" =~ ^[1-9][0-9]*$ ]]; then
  echo "JOBS must be a positive integer" >&2
  exit 2
fi
runtime="${CONTAINER_RUNTIME:-docker}"
arch="${NVKE_OS_ARCH:-arm64}"
ubuntu_version="${NVKE_OS_UBUNTU_VERSION:-26.04}"
case "${runtime}" in
  docker) ;;
  *) echo "CONTAINER_RUNTIME must be docker" >&2; exit 2 ;;
esac
case "${arch}" in
  amd64|arm64) ;;
  *) echo "NVKE_OS_ARCH must be amd64 or arm64" >&2; exit 2 ;;
esac
case "${ubuntu_version}" in
  24.04|26.04) ;;
  *) echo "NVKE_OS_UBUNTU_VERSION must be 24.04 or 26.04" >&2; exit 2 ;;
esac
command -v "${runtime}" >/dev/null 2>&1 || {
  echo "container runtime not found: ${runtime}" >&2
  exit 1
}

host_os="$(uname -s)"
if [[ "${host_os}" != Linux ]]; then
  echo "the NVKE image build requires native Linux with Docker and KVM" >&2
  exit 1
fi
case "$(uname -m)" in
  x86_64) host_arch=amd64 ;;
  aarch64|arm64) host_arch=arm64 ;;
  *) echo "unsupported Linux host architecture: $(uname -m)" >&2; exit 1 ;;
esac
if [[ "${arch}" != "${host_arch}" ]]; then
  echo "the OS bootstrap requires a native ${arch} host, found: ${host_arch}" >&2
  exit 1
fi
if [[ -n "${NVKE_LOCAL_CLONE:-}" ]]; then
  if [[ ! -e "${NVKE_LOCAL_CLONE}/.git" ]]; then
    echo "NVKE_LOCAL_CLONE is not a Git checkout: ${NVKE_LOCAL_CLONE}" >&2
    exit 1
  fi
  nvke_local_clone="$(cd "${NVKE_LOCAL_CLONE}" && pwd -P)"
  export GIT_CONFIG_COUNT=1
  export GIT_CONFIG_KEY_0="url.${nvke_local_clone}.insteadOf"
  # Use the catalog's canonical .git URL, not a prefix shared by nvke-* repos.
  export GIT_CONFIG_VALUE_0="https://github.com/dsx-ai-factory/nvke.git"
fi
definition_source="inputs/definitions/diagnostics/os-${arch}.yaml"
environment_source="inputs/environments/local-linux-${arch}-kvm.yaml"
if [[ "${ubuntu_version}" == 24.04 ]]; then
  definition_source="inputs/definitions/diagnostics/ubuntu24/definition-${arch}.yaml"
fi
for required_input in "${definition_source}" "${environment_source}"; do
  if [[ ! -f "${required_input}" ]]; then
    echo "maintained ${arch} OS input is unavailable: ${required_input}" >&2
    exit 1
  fi
done
command -v go >/dev/null 2>&1 || {
  echo "the Go version in .go-version is required to build the NVKR runner" >&2
  exit 1
}
bootstrap_root=".nvkr/bootstrap/${attempt}"
mkdir -p .nvkr/bootstrap
if ! mkdir -m 700 "${bootstrap_root}"; then
  echo "bootstrap attempt already exists or cannot be reserved: ${bootstrap_root}" >&2
  exit 1
fi
mkdir -m 700 "${bootstrap_root}/tmp"
export TMPDIR="${repo_root}/${bootstrap_root}/tmp"
# Bootstrap only the orchestrator from this checkout. The Definition builds the
# Packer runtime inside the Run and binds its observed image to each consumer.
# The host compiler, environment and checkout are bootstrap trust inputs;
# Makefile checks the compiler version. Disable user Go configuration,
# workspace selection and inherited GOFLAGS for this build.
runner="${repo_root}/${bootstrap_root}/nvkr"
GOENV=off GOWORK=off GOFLAGS='' GOTOOLCHAIN=local make build BIN="${runner}" VERSION=dev COMMIT=unknown
exec "${runner}" run local \
  --definition "${definition_source}" \
  --environment "${environment_source}" \
  --attempt "${attempt}" \
  --attempts-root .nvkr/runs \
  --runner-source . \
  --jobs "${jobs}" \
  --runtime "${runtime}" --ui=plain
