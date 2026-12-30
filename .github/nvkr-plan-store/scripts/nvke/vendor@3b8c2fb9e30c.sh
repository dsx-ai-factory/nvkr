# Retain the source-required compiler; the Packer image owns VM tools.
export GOENV=off GOWORK=off GOTOOLCHAIN=local GOFLAGS=
case "$(uname -m)" in
  x86_64) go_arch=amd64; go_sha=174b28eaedab04ef98bf14ee72d24122d14f66fcde618c76028b61d9f88fff91 ;;
  aarch64) go_arch=arm64; go_sha=6646f0fca41f88090aef3ebbfc2b93a80b33c329f16f8a140302809eea0ebbdb ;;
  *) echo 'Unsupported Go execution architecture' >&2; exit 1 ;;
esac
mkdir -p .nvkr-tools
curl --fail --location --max-time 120 --output .nvkr-tools/go.tar.gz \
  "https://go.dev/dl/go1.27.5.linux-${go_arch}.tar.gz"
printf '%s  .nvkr-tools/go.tar.gz\n' "$go_sha" | sha256sum --quiet -c -
tar --no-same-owner -xzf .nvkr-tools/go.tar.gz -C .nvkr-tools
export PATH="${PWD}/.nvkr-tools/go/bin:$PATH"
test "$(go version)" = "go version go1.27.5 linux/${go_arch}"
cd agent
export GOENV=off GOWORK=off GOTOOLCHAIN=local GOFLAGS=
pins="$(sha256sum go.mod go.sum)"
# Distinct equivalent URLs avoid Go's per-proxy cached metadata errors.
# Go owns transport fallback; checksum failures never select another proxy.
# Keep direct fallback limited to a missing proxy module (404/410).
proxy=https://proxy.golang.org
GOPROXY="${proxy}|${proxy}/|${proxy}//,direct" \
  timeout --kill-after=10s 540s go mod download || {
    status=$?; echo 'agent module download failed or exceeded 540s' >&2; exit "$status";
  }
printf '%s\n' "$pins" | sha256sum --quiet -c - || {
  echo 'agent module pins changed during download' >&2; exit 1;
}
# Offline verification and vendoring run once, after acquisition succeeds.
GOPROXY=off timeout --kill-after=10s 60s go mod verify || {
  status=$?; echo 'agent module cache verification failed or exceeded 60s' >&2; exit "$status";
}
GOPROXY=off timeout --kill-after=10s 180s go mod vendor || {
  status=$?; echo 'agent offline vendoring failed or exceeded 180s' >&2; exit "$status";
}
printf '%s\n' "$pins" | sha256sum --quiet -c - || {
  echo 'agent module pins changed during vendoring' >&2; exit 1;
}
# nvke-os publish owns the signed suite. Its module replaces ../agent;
# protect both modules' source pins while capturing its offline vendor tree.
cd ../os-image
pins="$(sha256sum go.mod go.sum ../agent/go.mod ../agent/go.sum)"
GOPROXY="${proxy}|${proxy}/|${proxy}//,direct" \
  timeout --kill-after=10s 540s go mod download || {
    status=$?; echo 'os-image module download failed or exceeded 540s' >&2; exit "$status";
  }
printf '%s\n' "$pins" | sha256sum --quiet -c - || {
  status=$?; echo 'os-image module pins changed during download' >&2; exit "$status";
}
GOPROXY=off timeout --kill-after=10s 60s go mod verify || {
  status=$?; echo 'os-image module cache verification failed or exceeded 60s' >&2; exit "$status";
}
GOPROXY=off timeout --kill-after=10s 180s go mod vendor || {
  status=$?; echo 'os-image offline vendoring failed or exceeded 180s' >&2; exit "$status";
}
printf '%s\n' "$pins" | sha256sum --quiet -c - || {
  status=$?; echo 'os-image module pins changed during vendoring' >&2; exit "$status";
}
