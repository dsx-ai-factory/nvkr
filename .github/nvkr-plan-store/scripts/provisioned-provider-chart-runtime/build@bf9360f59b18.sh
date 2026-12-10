mkdir -p out/runtime
cat > out/runtime/Dockerfile <<'EOF'
FROM docker.io/alpine/helm:4.2.4@sha256:76c375eed56144c68d6197c55bc5a4552fb42002190b796729901cbab3ae6e51 AS helm
FROM docker.io/library/golang:1.27.4@sha256:6c84d962396dfb090cedb41e7ec9e9f979888641bb159a317a2bcb11c4f99bd5 AS tools
# Keep the Run-built runtime inside NVKR's OCI archive size limit.
FROM docker.io/library/debian:trixie-slim@sha256:8aa5a7bf5a1955bddbe7d74fcdd0b91ab30e74362a8b73af672b0481b35b44a0
COPY --from=helm /usr/bin/helm /usr/local/bin/helm
COPY --from=tools /usr/bin/make /usr/local/bin/make
RUN command -v bash && make --version && helm version
EOF
buildctl-daemonless.sh build --frontend dockerfile.v0 \
  --local context=/src/out/runtime --local dockerfile=/src/out/runtime \
  --opt platform=linux/{{.Arch}} \
  --opt "build-arg:SOURCE_DATE_EPOCH=$SOURCE_DATE_EPOCH" \
  --output type=oci,dest=/src/out/provisioned-provider-chart-runtime.oci.tar,oci-mediatypes=true,rewrite-timestamp=true
