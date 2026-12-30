# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Match the multi-platform indexes in toolchain.lock.json and the runtime catalog.
# curlimages/curl:8.23.0
ARG DOWNLOAD_IMAGE=curlimages/curl@sha256:3fb7e13e5d179a845c97d78204f3f1064d1907037f26a3ebf91710571151fd93
# ubuntu:resolute-20261024.1 (26.04)
ARG BASE_IMAGE=ubuntu@sha256:6a06111c3b0a8600feadb270aec771dc239bf407b25625f93f44ab00e11f4d3c
FROM scratch AS nvkr_archives
FROM ${DOWNLOAD_IMAGE} AS download

ARG TARGETARCH
ARG PACKER_VERSION
ARG PACKER_ARCHIVE_SHA256
ARG PACKER_BINARY_SHA256
ARG QEMU_PLUGIN_VERSION
ARG QEMU_PLUGIN_ARCHIVE_SHA256
ARG QEMU_PLUGIN_BINARY_SHA256
ARG GO_VERSION
ARG GO_ARCHIVE_SHA256
ARG CRANE_VERSION
ARG CRANE_ARCHIVE_SHA256
ARG CRANE_BINARY_SHA256
ARG NFPM_VERSION
ARG NFPM_ARCHIVE_SHA256
ARG NFPM_BINARY_SHA256
ARG NVKR_ARCHIVE_MODE=download
ARG HELM_VERSION
ARG HELM_ARCHIVE_SHA256
ARG ORAS_VERSION
ARG ORAS_ARCHIVE_SHA256

RUN --mount=type=secret,id=nvkr_ca_bundle,mode=0444 --mount=type=bind,from=nvkr_archives,target=/nvkr/archives set -eux; \
    if [ -r /run/secrets/nvkr_ca_bundle ]; then export CURL_CA_BUNDLE=/run/secrets/nvkr_ca_bundle; fi; \
    helm_archive="helm-v${HELM_VERSION}-linux-${TARGETARCH}.tar.gz"; \
    oras_archive="oras_${ORAS_VERSION}_linux_${TARGETARCH}.tar.gz"; \
    case "${NVKR_ARCHIVE_MODE}" in \
    local) cp "/nvkr/archives/${helm_archive}" "/tmp/${helm_archive}"; cp "/nvkr/archives/${oras_archive}" "/tmp/${oras_archive}" ;; \
    download) curl --fail --location --max-time 300 --retry 2 \
      "https://get.helm.sh/${helm_archive}" --output "/tmp/${helm_archive}"; \
      curl --fail --location --max-time 300 --retry 2 \
      "https://github.com/oras-project/oras/releases/download/v${ORAS_VERSION}/${oras_archive}" --output "/tmp/${oras_archive}" ;; \
    *) echo 'unsupported archive mode' >&2; exit 1 ;; esac; \
    printf '%s  %s\n' "${HELM_ARCHIVE_SHA256}" "/tmp/${helm_archive}" | sha256sum -c; \
    printf '%s  %s\n' "${ORAS_ARCHIVE_SHA256}" "/tmp/${oras_archive}" | sha256sum -c

RUN --mount=type=secret,id=nvkr_ca_bundle,mode=0444 --mount=type=bind,from=nvkr_archives,target=/nvkr/archives set -eux; \
    if [ -r /run/secrets/nvkr_ca_bundle ]; then export CURL_CA_BUNDLE=/run/secrets/nvkr_ca_bundle; fi; \
    packer_archive="packer_${PACKER_VERSION}_linux_${TARGETARCH}.zip"; \
    plugin_archive="packer-plugin-qemu_${QEMU_PLUGIN_VERSION}_linux_${TARGETARCH}.zip"; \
    case "${NVKR_ARCHIVE_MODE}" in \
    local) cp "/nvkr/archives/${packer_archive}" "/tmp/${packer_archive}"; cp "/nvkr/archives/${plugin_archive}" "/tmp/${plugin_archive}" ;; \
    download) curl --fail --location --max-time 300 --retry 2 \
      "https://releases.hashicorp.com/packer/${PACKER_VERSION}/${packer_archive}" \
      --output "/tmp/${packer_archive}"; \
    curl --fail --location --max-time 300 --retry 2 \
      "https://releases.hashicorp.com/packer-plugin-qemu/${QEMU_PLUGIN_VERSION}/${plugin_archive}" \
      --output "/tmp/${plugin_archive}" ;; \
    *) echo 'unsupported archive mode' >&2; exit 1 ;; esac; \
    printf '%s  %s\n' "${PACKER_ARCHIVE_SHA256}" "/tmp/${packer_archive}" | sha256sum -c; \
    printf '%s  %s\n' "${QEMU_PLUGIN_ARCHIVE_SHA256}" "/tmp/${plugin_archive}" | sha256sum -c

RUN --mount=type=secret,id=nvkr_ca_bundle,mode=0444 --mount=type=bind,from=nvkr_archives,target=/nvkr/archives set -eux; \
    if [ -r /run/secrets/nvkr_ca_bundle ]; then export CURL_CA_BUNDLE=/run/secrets/nvkr_ca_bundle; fi; \
    go_archive="go${GO_VERSION}.linux-${TARGETARCH}.tar.gz"; \
    case "${TARGETARCH}" in \
      amd64) release_arch=x86_64 ;; \
      arm64) release_arch=arm64 ;; \
      *) echo "unsupported target architecture: ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    crane_archive="go-containerregistry_Linux_${release_arch}.tar.gz"; \
    nfpm_archive="nfpm_${NFPM_VERSION}_Linux_${release_arch}.tar.gz"; \
    case "${NVKR_ARCHIVE_MODE}" in \
    local) for archive in "${go_archive}" "${crane_archive}" "${nfpm_archive}"; do cp "/nvkr/archives/${archive}" "/tmp/${archive}"; done ;; \
    download) curl --fail --location --max-time 300 --retry 2 \
      "https://go.dev/dl/${go_archive}" --output "/tmp/${go_archive}"; \
    curl --fail --location --max-time 300 --retry 2 \
      "https://github.com/google/go-containerregistry/releases/download/v${CRANE_VERSION}/${crane_archive}" \
      --output "/tmp/${crane_archive}"; \
    curl --fail --location --max-time 300 --retry 2 \
      "https://github.com/goreleaser/nfpm/releases/download/v${NFPM_VERSION}/${nfpm_archive}" \
      --output "/tmp/${nfpm_archive}" ;; \
    *) echo 'unsupported archive mode' >&2; exit 1 ;; esac; \
    printf '%s  %s\n' "${GO_ARCHIVE_SHA256}" "/tmp/${go_archive}" | sha256sum -c; \
    printf '%s  %s\n' "${CRANE_ARCHIVE_SHA256}" "/tmp/${crane_archive}" | sha256sum -c; \
    printf '%s  %s\n' "${NFPM_ARCHIVE_SHA256}" "/tmp/${nfpm_archive}" | sha256sum -c

# Extraction and checksum verification run on the builder; target binaries are
# copied without execution. Native validation remains a separate build step.
FROM --platform=$BUILDPLATFORM ${BASE_IMAGE} AS fetch

ARG TARGETARCH
ARG UBUNTU_SNAPSHOT
ARG UBUNTU_SOURCE=snapshot
ARG PACKER_VERSION
ARG PACKER_ARCHIVE_SHA256
ARG PACKER_BINARY_SHA256
ARG QEMU_PLUGIN_VERSION
ARG QEMU_PLUGIN_ARCHIVE_SHA256
ARG QEMU_PLUGIN_BINARY_SHA256
ARG GO_VERSION
ARG GO_ARCHIVE_SHA256
ARG CRANE_VERSION
ARG CRANE_ARCHIVE_SHA256
ARG CRANE_BINARY_SHA256
ARG NFPM_VERSION
ARG NFPM_ARCHIVE_SHA256
ARG NFPM_BINARY_SHA256

COPY --from=download /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=download /tmp/packer_*.zip /tmp/
COPY --from=download /tmp/packer-plugin-qemu_*.zip /tmp/
COPY --from=download /tmp/go*.linux-*.tar.gz /tmp/
COPY --from=download /tmp/go-containerregistry_Linux_*.tar.gz /tmp/
COPY --from=download /tmp/nfpm_*_Linux_*.tar.gz /tmp/
COPY --from=download /tmp/helm-*.tar.gz /tmp/
COPY --from=download /tmp/oras_*.tar.gz /tmp/

ARG HELM_VERSION
ARG HELM_ARCHIVE_SHA256
ARG HELM_BINARY_SHA256
ARG ORAS_VERSION
ARG ORAS_ARCHIVE_SHA256
ARG ORAS_BINARY_SHA256

# Retry the whole APT command; nvkr_ubuntu_apt redacts diagnostics only for mirror secrets.
RUN --mount=type=secret,id=nvkr_ca_bundle,mode=0444 --mount=type=secret,id=nvkr_ubuntu_snapshot_base,mode=0444 --mount=type=bind,source=ubuntu-sources.sh,target=/tmp/nvkr-ubuntu-sources.sh set -eu; \
    . /tmp/nvkr-ubuntu-sources.sh; \
    apt_get() { attempt=1; until DEBIAN_FRONTEND=noninteractive /usr/bin/apt-get -o Acquire::Retries=3 -o Acquire::http::Timeout=30 -o Acquire::https::Timeout=30 "$@"; do status=$?; [ "$attempt" -lt 3 ] || return "$status"; printf 'apt-get failed (exit %s); retry %s/3 in %ss\n' "$status" "$((attempt + 1))" "$((attempt * 15))" >&2; sleep "$((attempt * 15))"; attempt=$((attempt + 1)); done; }; \
    printf '%s\n' 'Acquire::https::CaInfo "/etc/ssl/certs/ca-certificates.crt";' \
      >/etc/apt/apt.conf.d/99bootstrap-ca \
    && if [ -r /run/secrets/nvkr_ca_bundle ]; then printf '%s\n' 'Acquire::https::CaInfo "/run/secrets/nvkr_ca_bundle";' >/etc/apt/apt.conf.d/99bootstrap-ca; fi \
    && nvkr_ubuntu_sources "${UBUNTU_SOURCE}" "$(dpkg --print-architecture)" resolute "${UBUNTU_SNAPSHOT}" >/etc/apt/sources.list.d/ubuntu.sources \
    && nvkr_ubuntu_apt update --error-on=any \
    && DEBIAN_FRONTEND=noninteractive nvkr_ubuntu_apt install --yes --no-install-recommends \
        ca-certificates gzip tar unzip \
    && rm -rf /var/lib/apt/lists/* /etc/apt/apt.conf.d/99bootstrap-ca /etc/apt/sources.list.d/ubuntu.sources

RUN set -eux; \
    packer_archive="packer_${PACKER_VERSION}_linux_${TARGETARCH}.zip"; \
    plugin_archive="packer-plugin-qemu_${QEMU_PLUGIN_VERSION}_linux_${TARGETARCH}.zip"; \
    printf '%s  %s\n' "${PACKER_ARCHIVE_SHA256}" "/tmp/${packer_archive}" | sha256sum -c; \
    mkdir -p /out/packer /out/plugin /out/plugins /out/licenses/packer /out/licenses/packer-plugin-qemu; \
    unzip -q "/tmp/${packer_archive}" -d /out/packer; \
    printf '%s  %s\n' "${PACKER_BINARY_SHA256}" /out/packer/packer | sha256sum -c; \
    install -m 0755 /out/packer/packer /out/packer/packer.bin; \
    install -m 0644 /out/packer/LICENSE.txt /out/licenses/packer/LICENSE.txt; \
    printf '%s  %s\n' "${QEMU_PLUGIN_ARCHIVE_SHA256}" "/tmp/${plugin_archive}" | sha256sum -c; \
    unzip -q "/tmp/${plugin_archive}" -d /out/plugin; \
    plugin="/out/plugin/packer-plugin-qemu_v${QEMU_PLUGIN_VERSION}_x5.0_linux_${TARGETARCH}"; \
    test -x "${plugin}"; \
    printf '%s  %s\n' "${QEMU_PLUGIN_BINARY_SHA256}" "${plugin}" | sha256sum -c; \
    install -m 0644 /out/plugin/LICENSE.txt /out/licenses/packer-plugin-qemu/LICENSE.txt; \
    plugin_directory=/out/plugins/github.com/hashicorp/qemu; \
    plugin_name="packer-plugin-qemu_v${QEMU_PLUGIN_VERSION}_x5.0_linux_${TARGETARCH}"; \
    install -d -m 0755 "${plugin_directory}"; \
    install -m 0755 "${plugin}" "${plugin_directory}/${plugin_name}"; \
    printf '%s' "${QEMU_PLUGIN_BINARY_SHA256}" >"${plugin_directory}/${plugin_name}_SHA256SUM"

RUN set -eux; \
    go_archive="go${GO_VERSION}.linux-${TARGETARCH}.tar.gz"; \
    case "${TARGETARCH}" in \
      amd64) release_arch=x86_64 ;; \
      arm64) release_arch=arm64 ;; \
      *) echo "unsupported target architecture: ${TARGETARCH}" >&2; exit 1 ;; \
    esac; \
    crane_archive="go-containerregistry_Linux_${release_arch}.tar.gz"; \
    nfpm_archive="nfpm_${NFPM_VERSION}_Linux_${release_arch}.tar.gz"; \
    printf '%s  %s\n' "${GO_ARCHIVE_SHA256}" "/tmp/${go_archive}" | sha256sum -c; \
    tar -xzf "/tmp/${go_archive}" -C /out; \
    test -x /out/go/bin/go; \
    install -d -m 0755 /out/tools /out/licenses/go /out/licenses/crane /out/licenses/nfpm; \
    install -m 0644 /out/go/LICENSE /out/licenses/go/LICENSE; \
    printf '%s  %s\n' "${CRANE_ARCHIVE_SHA256}" "/tmp/${crane_archive}" | sha256sum -c; \
    tar -xzf "/tmp/${crane_archive}" -C /out/tools crane LICENSE; \
    printf '%s  %s\n' "${CRANE_BINARY_SHA256}" /out/tools/crane | sha256sum -c; \
    install -m 0644 /out/tools/LICENSE /out/licenses/crane/LICENSE; \
    rm /out/tools/LICENSE; \
    printf '%s  %s\n' "${NFPM_ARCHIVE_SHA256}" "/tmp/${nfpm_archive}" | sha256sum -c; \
    tar -xzf "/tmp/${nfpm_archive}" -C /out/tools nfpm LICENSE.md; \
    printf '%s  %s\n' "${NFPM_BINARY_SHA256}" /out/tools/nfpm | sha256sum -c; \
    install -m 0644 /out/tools/LICENSE.md /out/licenses/nfpm/LICENSE.md; \
    rm /out/tools/LICENSE.md

RUN set -eux; \
    helm_archive="helm-v${HELM_VERSION}-linux-${TARGETARCH}.tar.gz"; \
    oras_archive="oras_${ORAS_VERSION}_linux_${TARGETARCH}.tar.gz"; \
    printf '%s  %s\n' "${HELM_ARCHIVE_SHA256}" "/tmp/${helm_archive}" | sha256sum -c; \
    printf '%s  %s\n' "${ORAS_ARCHIVE_SHA256}" "/tmp/${oras_archive}" | sha256sum -c; \
    mkdir -p /out/helm /out/oras /out/licenses/helm /out/licenses/oras; \
    tar -xzf "/tmp/${helm_archive}" -C /out/helm "linux-${TARGETARCH}/helm" "linux-${TARGETARCH}/LICENSE"; \
    tar -xzf "/tmp/${oras_archive}" -C /out/oras oras LICENSE; \
    printf '%s  %s\n' "${HELM_BINARY_SHA256}" "/out/helm/linux-${TARGETARCH}/helm" | sha256sum -c; \
    printf '%s  %s\n' "${ORAS_BINARY_SHA256}" /out/oras/oras | sha256sum -c; \
    install -m 0755 "/out/helm/linux-${TARGETARCH}/helm" /out/tools/helm; \
    install -m 0755 /out/oras/oras /out/tools/oras; \
    install -m 0644 "/out/helm/linux-${TARGETARCH}/LICENSE" /out/licenses/helm/LICENSE; \
    install -m 0644 /out/oras/LICENSE /out/licenses/oras/LICENSE

# Inherit only Ubuntu's PATH because NVKR rejects ambient image settings.
FROM ${BASE_IMAGE}

ARG TARGETARCH
ARG UBUNTU_SNAPSHOT
ARG UBUNTU_SOURCE=snapshot
ARG QEMU_PLUGIN_VERSION
LABEL dev.nvkr.toolchain.ubuntu-source=${UBUNTU_SOURCE}
COPY --from=download /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
# Retry the whole APT command; nvkr_ubuntu_apt redacts diagnostics only for mirror secrets.
RUN --mount=type=secret,id=nvkr_ca_bundle,mode=0444 --mount=type=secret,id=nvkr_ubuntu_snapshot_base,mode=0444 --mount=type=bind,source=ubuntu-sources.sh,target=/tmp/nvkr-ubuntu-sources.sh set -eu; \
    . /tmp/nvkr-ubuntu-sources.sh; \
    apt_get() { attempt=1; until DEBIAN_FRONTEND=noninteractive /usr/bin/apt-get -o Acquire::Retries=3 -o Acquire::http::Timeout=30 -o Acquire::https::Timeout=30 "$@"; do status=$?; [ "$attempt" -lt 3 ] || return "$status"; printf 'apt-get failed (exit %s); retry %s/3 in %ss\n' "$status" "$((attempt + 1))" "$((attempt * 15))" >&2; sleep "$((attempt * 15))"; attempt=$((attempt + 1)); done; }; \
	case "${TARGETARCH}" in \
	  amd64|arm64) ;; \
	  *) echo "unsupported target architecture: ${TARGETARCH}" >&2; exit 1 ;; \
	esac; \
    printf '%s\n' 'Acquire::https::CaInfo "/etc/ssl/certs/ca-certificates.crt";' \
      >/etc/apt/apt.conf.d/99bootstrap-ca \
    && if [ -r /run/secrets/nvkr_ca_bundle ]; then printf '%s\n' 'Acquire::https::CaInfo "/run/secrets/nvkr_ca_bundle";' >/etc/apt/apt.conf.d/99bootstrap-ca; fi \
    && nvkr_ubuntu_sources "${UBUNTU_SOURCE}" "$(dpkg --print-architecture)" resolute "${UBUNTU_SNAPSHOT}" >/etc/apt/sources.list.d/ubuntu.sources \
    && nvkr_ubuntu_apt update --error-on=any \
    && DEBIAN_FRONTEND=noninteractive nvkr_ubuntu_apt install --yes --no-install-recommends \
        bash \
        ca-certificates \
        cloud-image-utils \
        coreutils \
        curl \
        dash \
        dpkg-dev \
        file \
        gcc \
        genisoimage \
        git \
        gnupg \
        gzip \
        libc6-dev \
        make \
        openssh-client \
        p7zip-full \
        python3 \
        qemu-utils \
        ovmf \
        qemu-efi-aarch64 \
        qemu-system-arm \
        qemu-system-x86 \
        tar \
		unzip \
		xorriso \
	&& rm -rf /var/lib/apt/lists/* /etc/apt/apt.conf.d/99bootstrap-ca /etc/apt/sources.list.d/ubuntu.sources

COPY --from=fetch /out/packer/packer.bin /usr/local/bin/packer
COPY --from=fetch /out/plugins/ /nvkr/toolchain/packer/plugins/
COPY --from=fetch /out/go/ /usr/local/go/
COPY --from=fetch /out/tools/crane /usr/local/bin/crane
COPY --from=fetch /out/tools/nfpm /usr/local/bin/nfpm
COPY --from=fetch /out/tools/helm /usr/local/bin/helm
COPY --from=fetch /out/tools/oras /usr/local/bin/oras
COPY --from=fetch /out/licenses/ /usr/share/doc/nvkr-packer-toolchain/licenses/

RUN set -eux; \
    ln -s /usr/local/go/bin/go /usr/local/bin/go; \
    ln -s /usr/local/go/bin/gofmt /usr/local/bin/gofmt; \
    test -x /usr/local/bin/packer; \
	test -x "/nvkr/toolchain/packer/plugins/github.com/hashicorp/qemu/packer-plugin-qemu_v${QEMU_PLUGIN_VERSION}_x5.0_linux_${TARGETARCH}"; \
	test -f "/nvkr/toolchain/packer/plugins/github.com/hashicorp/qemu/packer-plugin-qemu_v${QEMU_PLUGIN_VERSION}_x5.0_linux_${TARGETARCH}_SHA256SUM"; \
	command -v qemu-img; \
	command -v qemu-system-aarch64; \
	command -v qemu-system-x86_64; \
    command -v ssh-keygen; \
    command -v bash; \
    command -v sh; \
    command -v install; \
    command -v mktemp; \
    command -v stat; \
    command -v chown; \
    command -v dirname; \
    command -v python3; \
    command -v tar; \
    command -v sha256sum; \
	command -v curl; \
	command -v cloud-localds; \
	command -v dpkg-scanpackages; \
	command -v file; \
	command -v gcc; \
	command -v git; \
	command -v go; \
	command -v gpg; \
	command -v gzip; \
	command -v make; \
	command -v crane; \
	command -v nfpm; \
	command -v helm; \
	command -v oras; \
	command -v 7z; \
	command -v unzip; \
	command -v xorriso; \
	test -f /usr/share/OVMF/OVMF_CODE_4M.fd; \
	test -f /usr/share/OVMF/OVMF_VARS_4M.fd; \
	test -f /usr/share/AAVMF/AAVMF_CODE.fd; \
	test -f /usr/share/AAVMF/AAVMF_VARS.fd
