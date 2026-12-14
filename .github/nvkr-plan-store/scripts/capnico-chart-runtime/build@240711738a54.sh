mkdir -p out/runtime
printf '%s\n' \
  'FROM alpine@sha256:294b683cb724975bec92580e1e685676bd4b50bda910ddb8c51d4cabeaec77e6' \
  'LABEL org.opencontainers.image.title="NVKR chart packaging runtime"' \
  > out/runtime/Dockerfile
buildctl-daemonless.sh build --frontend dockerfile.v0 \
  --local context=/src/out/runtime --local dockerfile=/src/out/runtime \
  --opt platform=linux/{{.Arch}} \
  --output type=oci,dest=/src/out/chart-runtime.oci.tar,oci-mediatypes=true
