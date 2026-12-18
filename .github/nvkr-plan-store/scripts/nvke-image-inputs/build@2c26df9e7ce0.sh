mkdir -p /src/nvkr-output/bin
export PATH="/src/nvkr-output/bin:/src/.nvkr-tools/go/bin:$PATH"
(
  cd /src/os-image
  GOENV=off GOWORK=off GOTOOLCHAIN=local GOFLAGS=-mod=vendor GOPROXY=off CGO_ENABLED=0 \
    go build -trimpath -o /src/nvkr-output/bin/nvke-os ./cmd/nvke-os
)
exec python3 /src/os-image/packer/scripts/compose-image-inputs.py \
  --version "${NVKR_SOURCE_TAG:?}" \
  --architecture {{.Arch}} \
  --materials-dir /nvkr/inputs/materials \
  --source-files-dir /src/os-image/files \
  --output /src/nvkr-output/image-inputs.tar \
  --source-date-epoch "$SOURCE_DATE_EPOCH"
