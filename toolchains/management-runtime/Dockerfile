# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# This compiler is a construction input, not the consumer runtime.
FROM docker.io/library/golang@sha256:957861185dbf29d93668ace41e011d091c6e779953d47f0316ef2cc58e28fe2b AS compiler
WORKDIR /build
COPY toolchains/management-runtime/main.go ./main.go
RUN CGO_ENABLED=0 GOTOOLCHAIN=local go build -trimpath -buildvcs=false -ldflags='-s -w -buildid=' -o /runtime main.go

FROM scratch
COPY --from=compiler /runtime /nvkr-runtime
ENTRYPOINT ["/nvkr-runtime"]
