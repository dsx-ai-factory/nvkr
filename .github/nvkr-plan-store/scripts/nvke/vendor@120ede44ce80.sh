export GOENV=off GOWORK=off GOTOOLCHAIN=local GOFLAGS=
# The source-owned charts module has no dependencies or go.sum.
test ! -e controller/deploy/charts/go.sum
# Follow the CLI's local replace lines; Go validates the module file during download.
local_modules="$(awk '{ for (i = 1; i <= NF; i++) { if ($i ~ /^\/\//) break; if ($i == "=>") { if (i == NF || $(i+1) !~ /^\.\.\/[A-Za-z0-9._\/-]+$/) { print "unsupported CLI replace target at " FILENAME ":" NR > "/dev/stderr"; exit 1 } print $(i+1) } } }' cli/go.mod)"
test -n "$local_modules" || { echo 'CLI has no local replace targets' >&2; exit 1; }
set -- cli/go.mod cli/go.sum
while IFS= read -r module; do
  set -- "$@" "${module#../}/go.mod"
  if test -e "${module#../}/go.sum"; then
    set -- "$@" "${module#../}/go.sum"
  fi
done <<EOF
$local_modules
EOF
pins="$(sha256sum "$@")"
cd cli
timeout --kill-after=10s 540s go mod download
GOPROXY=off timeout --kill-after=10s 60s go mod verify
GOPROXY=off timeout --kill-after=10s 180s go mod vendor
cd ..
printf '%s\n' "$pins" | sha256sum --quiet -c -
test ! -e controller/deploy/charts/go.sum
