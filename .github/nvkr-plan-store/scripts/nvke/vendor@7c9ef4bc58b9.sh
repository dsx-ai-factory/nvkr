export GOENV=off GOWORK=off GOTOOLCHAIN=local GOFLAGS=
# The source-owned charts module has no dependencies or go.sum.
test ! -e controller/deploy/charts/go.sum
# NVKE #2683 moved management-engine to cluster-service; accept either layout.
svc=cluster-service
test -e cluster-service/go.mod || svc=management-engine
pins="$(sha256sum cli/go.mod cli/go.sum controller/api/go.mod controller/api/go.sum controller/deploy/charts/go.mod $svc/go.mod $svc/go.sum)"
cd cli
timeout --kill-after=10s 540s go mod download
GOPROXY=off timeout --kill-after=10s 60s go mod verify
GOPROXY=off timeout --kill-after=10s 180s go mod vendor
cd ..
printf '%s\n' "$pins" | sha256sum --quiet -c -
test ! -e controller/deploy/charts/go.sum
