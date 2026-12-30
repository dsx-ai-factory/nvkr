export GOENV=off GOWORK=off GOTOOLCHAIN=local GOFLAGS=
test "$(go env GOVERSION)" = "go$(cat .go-version)"
pins="$(sha256sum .go-version go.mod go.sum demos/nvke/go.mod demos/nvke/go.sum)"
timeout --kill-after=10s 540s go -C demos/nvke mod download
printf '%s\n' "$pins" | sha256sum --quiet -c -
GOPROXY=off timeout --kill-after=10s 60s go -C demos/nvke mod verify
GOPROXY=off timeout --kill-after=10s 180s go -C demos/nvke mod vendor
printf '%s\n' "$pins" | sha256sum --quiet -c -
