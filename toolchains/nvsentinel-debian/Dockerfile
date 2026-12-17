# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Both inputs are locked references from toolchain.lock.json, passed as a
# repository and the 64 hex digits of its digest, so each stage can only start
# from a digest. The Go SDK is the only compiler copied from the donor; dpkg
# and the runtime come from the selected Ubuntu image. This component uses
# CGO_ENABLED=0.
ARG GO_REPOSITORY
ARG GO_IMAGE_SHA256
ARG UBUNTU_REPOSITORY
ARG UBUNTU_IMAGE_SHA256
FROM ${GO_REPOSITORY}@sha256:${GO_IMAGE_SHA256} AS go_sdk
FROM ${UBUNTU_REPOSITORY}@sha256:${UBUNTU_IMAGE_SHA256}
ARG UBUNTU_VERSION
ARG TARGETARCH
COPY --from=go_sdk /usr/local/go /usr/local/go
COPY --from=go_sdk /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
ENV PATH=/usr/local/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
RUN set -eu; \
    . /etc/os-release; \
    test "$ID" = ubuntu; test "$VERSION_ID" = "$UBUNTU_VERSION"; \
    test "$(go env GOVERSION)" = go1.27.0; \
    test "$(go env GOARCH)" = "$TARGETARCH"; \
    test "$(dpkg --print-architecture)" = "$TARGETARCH"; \
    dpkg-deb --version; \
    command -v install; command -v find; command -v touch; \
    command -v tar; command -v gzip
