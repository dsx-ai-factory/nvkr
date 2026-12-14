# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# The test builds the native Linux runner from this checkout with .go-version.
# The pinned base provides Docker CLI, Git and TLS roots without package updates.
FROM docker.io/library/docker:29.10.2-cli@sha256:7033d6e9290fd5ef08d3844decb87257ec87670a62865d5be57f8fa10bbb3a08
COPY nvkr /usr/local/bin/nvkr
WORKDIR /work
ENTRYPOINT ["/usr/local/bin/nvkr"]
