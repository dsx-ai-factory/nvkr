# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# This compiler is a construction input, not the consumer runtime.
# Match the management catalog's golang:1.27.5 index for standalone builds.
ARG GOLANG_IMAGE=docker.io/library/golang:1.27.5@sha256:6db9523eb7ed8157357b9730693b4f860d7b087b22b3beda68c31f222a90f3c4
FROM ${GOLANG_IMAGE} AS compiler
WORKDIR /build
COPY toolchains/management-runtime/main.go ./main.go
RUN CGO_ENABLED=0 GOTOOLCHAIN=local go build -trimpath -buildvcs=false -ldflags='-s -w -buildid=' -o /runtime main.go

FROM scratch
COPY --from=compiler /runtime /nvkr-runtime
ENTRYPOINT ["/nvkr-runtime"]
