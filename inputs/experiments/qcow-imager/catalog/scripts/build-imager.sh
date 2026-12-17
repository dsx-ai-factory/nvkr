#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Runs in the rootless BuildKit service container. Arguments: architecture,
# then the Dockerfile, step script and package inventory as text.
set -eu
arch=$1
case "$arch" in
  amd64) profile=qcow-imager ;;
  arm64) profile=qcow-imager-aarch64 ;;
  *) echo 'unsupported imager architecture' >&2; exit 1 ;;
esac

context=$(mktemp -d)
printf '%s' "$2" >"$context/Dockerfile"
printf '%s' "$3" >"$context/imager.sh"
printf '%s' "$4" >"$context/inventory.lock"
# The acquire step reaches the snapshot service over TLS; the Ubuntu base has no CA bundle.
cp /etc/ssl/certs/ca-certificates.crt "$context/ca-certificates.crt"

exec buildctl-daemonless.sh build \
  --frontend dockerfile.v0 \
  --local context="$context" \
  --local dockerfile="$context" \
  --local source=/src/pxe \
  --opt context:source=local:source \
  --opt "platform=linux/$arch" \
  --opt build-arg:BASE_IMAGE=ubuntu@sha256:6a06111c3b0a8600feadb270aec771dc239bf407b25625f93f44ab00e11f4d3c \
  --opt build-arg:UBUNTU_SNAPSHOT=20261215T000000Z \
  --opt "build-arg:PROFILE=$profile" \
  --allow security.insecure \
  --output type=local,dest=/src/nvkr-output
