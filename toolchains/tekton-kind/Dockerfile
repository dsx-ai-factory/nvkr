# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# The test builds the native Linux runner from this checkout with .go-version.
# The pinned base provides Docker CLI, Git and TLS roots without package updates.
FROM docker.io/library/docker:29.10.1-cli@sha256:f65e9c50deb9606383e317aabf6ea5336a5e81721ff038de7ec988b998a6336c
COPY nvkr /usr/local/bin/nvkr
WORKDIR /work
ENTRYPOINT ["/usr/local/bin/nvkr"]
