# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# This compiler is a construction input, not the consumer runtime.
ARG GOLANG_IMAGE
FROM ${GOLANG_IMAGE} AS compiler
WORKDIR /build
COPY toolchains/management-runtime/main.go ./main.go
RUN CGO_ENABLED=0 GOTOOLCHAIN=local go build -trimpath -buildvcs=false -ldflags='-s -w -buildid=' -o /runtime main.go

FROM scratch
COPY --from=compiler /runtime /nvkr-runtime
ENTRYPOINT ["/nvkr-runtime"]
