# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# qcow-imager EFI, built inside the nested rootless BuildKit service.
# BuildKit pulls the base image by digest. After that, only the acquire step
# has network access. Every later step runs with no network and reads only the
# packages that step checked against the committed inventory. Only the final
# mkosi step asks for the insecure entitlement.
# No stage is pushed, tagged or reused by another Run.
ARG BASE_IMAGE

FROM ${BASE_IMAGE} AS acquire
ARG TARGETARCH
ARG UBUNTU_SNAPSHOT
RUN --mount=type=bind,source=ca-certificates.crt,target=/etc/ssl/certs/ca-certificates.crt \
    --mount=type=bind,source=imager.sh,target=/nvkr/imager.sh \
    --mount=type=bind,source=inventory.lock,target=/nvkr/inventory.lock \
    sh /nvkr/imager.sh acquire "${UBUNTU_SNAPSHOT}" "${TARGETARCH}"

FROM ${BASE_IMAGE} AS runtime
RUN --network=none \
    --mount=type=bind,from=acquire,source=/nvkr/packages,target=/nvkr/packages \
    --mount=type=bind,source=imager.sh,target=/nvkr/imager.sh \
    sh /nvkr/imager.sh runtime

FROM runtime AS build
ARG PROFILE
# Upstream runs this check before it stages the script.
RUN --network=none \
    --mount=type=bind,from=source,target=/nvkr/source/pxe \
    bash /nvkr/source/pxe/common_files/disk_imaging_test.sh
RUN --network=none --security=insecure \
    --mount=type=bind,from=acquire,source=/nvkr/packages,target=/nvkr/packages \
    --mount=type=bind,from=source,target=/nvkr/source/pxe \
    --mount=type=bind,source=imager.sh,target=/nvkr/imager.sh \
    sh /nvkr/imager.sh build "${PROFILE}"

FROM scratch
COPY --from=build /nvkr/out/qcow-imager.efi /qcow-imager.efi
COPY --from=build /nvkr/out/qcow-imager.efi.manifest /qcow-imager.efi.manifest
