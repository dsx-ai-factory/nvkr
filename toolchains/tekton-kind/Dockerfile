# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# The test builds the native Linux runner from this checkout with .go-version.
# The pinned base provides Docker CLI, Git and TLS roots without package updates.
FROM docker.io/library/docker:29.10.2-cli@sha256:cc8dfc3346c62e18fef4a763004e6a4a09edbe23c2796b5a531bc416fea27439
COPY nvkr /usr/local/bin/nvkr
WORKDIR /work
ENTRYPOINT ["/usr/local/bin/nvkr"]
