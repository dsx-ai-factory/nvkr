# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# The ADR-18 §3 pinned helper image: rootless podman + the reproducibly-built nvkr-exec helper,
# so a Model-B job can run every node on ONE digest-pinned image (nvkr-exec on PATH) with no
# from-source bootstrap. Assembled by build-nvkr-exec.sh; the build context is ./out.
#
# Trust note: this image is only as trustworthy as (a) RUNTIME_REPOSITORY pinned by RUNTIME_SHA256, and
# (b) the nvkr-exec bytes reproducing to the profile RunnerDigest in helper-image.lock.json.
# Publish it through nvkr's own signed/SBOM'd release path, not a hand build.

# The operator selects the rootless Podman index in the Environment.
ARG RUNTIME_REPOSITORY
ARG RUNTIME_SHA256
FROM ${RUNTIME_REPOSITORY}@sha256:${RUNTIME_SHA256}

# Set automatically for `podman/docker build --platform linux/<arch>`.
ARG TARGETARCH

# The reproducibly-built helper (== nvkr). Its sha256 must equal the profile RunnerDigest
# so the image and the from-source bootstrap deliver byte-identical bytes (ADR-18 §3).
COPY nvkr-exec-${TARGETARCH} /usr/local/bin/nvkr-exec
RUN chmod 0755 /usr/local/bin/nvkr-exec

# The podman base already ships podman, crun, and fuse-overlayfs. Fetch nodes need git and
# TLS roots. NOTE: `dnf install` is NOT byte-reproducible (it resolves live repo state); pin
# exact package versions (or use a lockfile/pinned base that already includes them) before
# claiming a reproducible image digest.
RUN (command -v git >/dev/null 2>&1 || (command -v dnf >/dev/null 2>&1 && dnf -y install git ca-certificates)) || true

# nvkr-exec is on PATH; ADR-18 image-mode jobs invoke it directly (no ./ prefix, no re-hash).
# No ENTRYPOINT/USER is forced: the CI engine supplies the job command, and the runner tier
# (VM vs container executor) decides the rootless-podman user/nesting posture (ADR-18 §3).
