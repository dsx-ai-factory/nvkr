#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Throwaway S3-compatible service for selective boot-asset publication tests.
#
#   boot-s3-harness.sh test      start a service, run the exported publish and
#                                S3-only verify round trip against it, stop it
#   boot-s3-harness.sh up DIR    start a service; DIR must be empty and receives
#                                its CA, config, container id and env file
#   boot-s3-harness.sh down DIR  stop the service started in DIR
#
# The service is a loopback-only SeaweedFS with a fresh self-signed TLS CA and
# no persisted data. Its writer key pair is a fixed public test value, and the
# bucket allows anonymous reads, like the S3 -> CDN -> anonymous serving path.
# It needs no secret and grants nothing outside the container.
set -euo pipefail

repo=$(git -C "$(dirname "${BASH_SOURCE[0]}")" rev-parse --show-toplevel)
# SeaweedFS 4.53, multi-arch index including linux/amd64 and linux/arm64.
image='docker.io/chrislusf/seaweedfs@sha256:ccad23e18639c8b98cee17e7100b95830a06077b56d8e5b006d6dcf8ec5e94a0'
bucket=nvkr-boot
access_key=nvkr-boot-test
secret_key=nvkr-boot-test-secret

up() {
  local dir port code
  if [[ ! -d "$1" || -n "$(ls -A "$1")" ]]; then
    echo "boot-s3-harness: up needs an existing empty directory" >&2
    return 2
  fi
  # Docker mounts and the Go test need an absolute path.
  dir=$(cd "$1" && pwd -P)
  if ! {
    openssl req -x509 -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes -days 1 \
      -subj '/CN=nvkr boot S3 test CA' -keyout "$dir/ca.key" -out "$dir/ca.pem" &&
      openssl req -newkey ec -pkeyopt ec_paramgen_curve:P-256 -nodes \
        -subj '/CN=127.0.0.1' -keyout "$dir/server.key" -out "$dir/server.csr" &&
      printf 'subjectAltName=IP:127.0.0.1\nextendedKeyUsage=serverAuth\n' >"$dir/server.ext" &&
      openssl x509 -req -in "$dir/server.csr" -CA "$dir/ca.pem" -CAkey "$dir/ca.key" -CAcreateserial \
        -days 1 -extfile "$dir/server.ext" -out "$dir/server.pem"
  } 2>"$dir/openssl.log"; then
    cat "$dir/openssl.log" >&2
    return 1
  fi
  # The container reads the mounted key; it is a one-day key for a discarded service.
  chmod 0755 "$dir"
  chmod 0644 "$dir/server.key"
  cat >"$dir/s3.json" <<JSON
{"identities":[
  {"name":"nvkr-boot-writer","credentials":[{"accessKey":"$access_key","secretKey":"$secret_key"}],"actions":["Admin","Read","Write","List"]},
  {"name":"anonymous","actions":["Read:$bucket"]}
]}
JSON
  docker run --detach --rm --cpus=1 --memory=512m --publish 127.0.0.1::8333 \
    --volume "$dir:/etc/nvkr-boot-s3:ro" "$image" mini -dir=/data \
    -s3.config=/etc/nvkr-boot-s3/s3.json -s3.cert.file=/etc/nvkr-boot-s3/server.pem \
    -s3.key.file=/etc/nvkr-boot-s3/server.key -bucket="$bucket" -master.telemetry=false \
    -volume.max=2 -master.volumeSizeLimitMB=128 -webdav=false -admin.ui=false \
    -s3.port.iceberg=0 -s3.port.lance=0 >"$dir/container"
  port=$(docker port "$(cat "$dir/container")" 8333/tcp | head -n 1)
  port=${port##*:}
  for ((attempt = 0; attempt < 60; attempt++)); do
    code=$(curl --silent --max-time 2 --cacert "$dir/ca.pem" --output /dev/null \
      --write-out '%{http_code}' "https://127.0.0.1:$port/$bucket/" || true)
    if [[ "$code" == 200 || "$code" == 403 ]]; then
      # Shell-quoted, so a directory with spaces still sources cleanly.
      printf '%s=%q\n' NVKR_TEST_BOOT_S3_ENDPOINT "https://127.0.0.1:$port" \
        NVKR_TEST_BOOT_S3_CA "$dir/ca.pem" NVKR_TEST_BOOT_S3_BUCKET "$bucket" \
        NVKR_TEST_BOOT_S3_ACCESS_KEY "$access_key" NVKR_TEST_BOOT_S3_SECRET_KEY "$secret_key" >"$dir/env"
      echo "boot-s3-harness: S3 at https://127.0.0.1:$port, environment in $dir/env"
      return 0
    fi
    sleep 1
  done
  docker logs "$(cat "$dir/container")" >&2 || true
  down "$dir"
  echo "boot-s3-harness: service did not become ready" >&2
  return 1
}

down() {
  if [[ -s "$1/container" ]]; then
    docker stop "$(cat "$1/container")" >/dev/null || true
  fi
}

run_test() {
  local status=0
  # Global, so the EXIT trap still sees it after this function returns.
  dir=$(mktemp -d)
  # Stop the service on any exit, including an interrupted or cancelled test.
  trap 'down "$dir"' EXIT
  trap 'exit 130' INT TERM
  up "$dir"
  set -a
  # shellcheck source=/dev/null
  . "$dir/env"
  set +a
  (
    cd "$repo"
    GOTOOLCHAIN=local go test ./pkg/nvkr/lifecycle -run '^TestBootSelectionAgainstS3Service$' -count=1 -v -timeout=10m
  ) | tee "$dir/test.log" || status=$?
  if ((status == 0)) && ! grep -q -- '--- PASS: TestBootSelectionAgainstS3Service' "$dir/test.log"; then
    echo "boot-s3-harness: the S3 service test did not run" >&2
    status=1
  fi
  if ((status != 0)); then
    docker logs "$(cat "$dir/container")" 2>&1 | tail -n 50 >&2 || true
  fi
  return "$status"
}

case "${1:-}" in
test) run_test ;;
up) up "${2:?up needs a directory}" ;;
down) down "${2:?down needs a directory}" ;;
*)
  echo "usage: $0 test | up DIR | down DIR" >&2
  exit 2
  ;;
esac
