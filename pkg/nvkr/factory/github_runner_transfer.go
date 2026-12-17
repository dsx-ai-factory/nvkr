// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"fmt"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/cistore"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// ci-upload already writes the runner by digest. Read its local locator before
// leaving the bootstrap job, never a locator supplied by another job.
const githubRecordRunnerPin = `set -euo pipefail
test -f nvkr-exec && test ! -L nvkr-exec && test -s nvkr-exec || exit 1
reference=$(jq -er 'select(.request.repository == env.GITHUB_REPOSITORY and
  .request.runId == env.GITHUB_RUN_ID and .request.attempt == env.GITHUB_RUN_ATTEMPT and
  .request.name == env.NVKR_CI_NAME) | .reference' "$NVKR_CI_LOCATOR")
package=$(printf '%s' "$GITHUB_REPOSITORY" | tr '[:upper:]' '[:lower:]')
digest=${reference##*@sha256:}
[[ "$reference" == "ghcr.io/$package/ci-artifacts@sha256:$digest" && "$digest" =~ ^[0-9a-f]{64}$ ]]
binary=$(sha256sum nvkr-exec)
printf 'runner-pin=%s:%s\n' "$digest" "${binary%% *}" >> "$GITHUB_OUTPUT"`

// Before nvkr-exec exists we can consume only the fixed, single-chunk runner
// subset of the private v2 carrier. The bootstrap job's manifest digest pins
// the config and raw TAR. Extract only fixed file names to stdout; never let a
// TAR member supply a destination, permission or executable bit.
func githubPullRunnerCommand(plan *Plan) string {
	var command strings.Builder
	fmt.Fprintf(&command, `set +x +v
set -Eeuo pipefail
umask 077
trap 'printf "%%s\n" "%s: private runner verification failed" >&2; exit %d' ERR
[[ "$GITHUB_ACTIONS" == true && "$GITHUB_SERVER_URL" == https://github.com ]]
[[ "${NVKR_RUNNER_PIN:-}" =~ ^([0-9a-f]{64}):([0-9a-f]{64})$ ]]
manifest=sha256:${BASH_REMATCH[1]}
binary=${BASH_REMATCH[2]}
tmp=$(mktemp -d "$RUNNER_TEMP/nvkr-runner.XXXXXXXX")
trap 'rm -rf -- "$tmp"' EXIT
repo=$(printf '%%s' "$GITHUB_REPOSITORY" | tr '[:upper:]' '[:lower:]')
package=${repo#*/}/ci-artifacts
owner=${GITHUB_REPOSITORY%%/*}
`, e.CodeVerifyFailed, e.ExitCode(e.New(e.CodeVerifyFailed, "")))
	if plan.Environment.GitHubCarrier == "" {
		command.WriteString(`user=$NVKR_CI_STORAGE_USER
token=$NVKR_CI_STORAGE_TOKEN
platform=false
`)
	} else {
		command.WriteString(`user=$NVKR_CI_CARRIER_USER
token=$NVKR_CI_CARRIER_TOKEN
[[ "$token" == "$NVKR_CI_REPOSITORY_TOKEN" ]]
platform=true
`)
	}
	command.WriteString(`[[ -n "$user" && ${#user} -le 256 && ! "$user" =~ [:[:space:][:cntrl:]] ]]
for credential in "$token" "$NVKR_CI_REPOSITORY_TOKEN"; do
  [[ -n "$credential" && ${#credential} -le 16384 && ! "$credential" =~ [[:space:][:cntrl:]] ]]
done
get() {
  local auth=$1
  shift
  printf 'Authorization: %s\n' "$auth" | curl -q --fail --silent --show-error --proto '=https' \
    --connect-timeout 10 --max-time 120 --header @- "$@"
}
get "Bearer $NVKR_CI_REPOSITORY_TOKEN" --max-filesize 1048576 "https://api.github.com/repos/$GITHUB_REPOSITORY" > "$tmp/source"
kind=$(jq -er --arg owner "$owner" --argjson platform "$platform" '
  def private: .private == true and ((has("visibility") | not) or .visibility == "private" or .visibility == "internal");
  select((.id | tostring) == env.GITHUB_REPOSITORY_ID and .full_name == env.GITHUB_REPOSITORY and
    .owner.login == $owner and ($platform == false or private)) |
  if .owner.type == "Organization" then "orgs" elif .owner.type == "User" then "users" else empty end' "$tmp/source")
get "Bearer $token" --max-filesize 1048576 "https://api.github.com/$kind/$owner/packages/container/${package%/*}%2Fci-artifacts" > "$tmp/package"
jq -e --arg name "$package" --arg owner "$owner" --argjson platform "$platform" '
  .name == $name and .package_type == "container" and (.owner.login | ascii_downcase) == ($owner | ascii_downcase) and
  (.visibility == "private" or .visibility == "internal") and
  (.repository == null or ($platform and (.repository |
    (.id | type == "number" and . > 0 and . == floor) and (.full_name | test("^[a-zA-Z0-9._-]+/[a-zA-Z0-9._-]+$")) and
    .private == true and ((has("visibility") | not) or .visibility == "private" or .visibility == "internal"))))' "$tmp/package" >/dev/null
basic=$(printf '%s:%s' "$user" "$token" | base64 | tr -d '\n')
bearer=$(get "Basic $basic" --max-filesize 65536 "https://ghcr.io/token?service=ghcr.io&scope=repository:$repo/ci-artifacts:pull" |
  jq -er '.token | select(type == "string" and length > 0 and (test("[[:cntrl:]]") | not))')
registry="https://ghcr.io/v2/$repo/ci-artifacts"
fetch() {
  local digest=$1 output=$2 limit=$3 endpoint=$4
  [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]]
  get "Bearer $bearer" --location --max-redirs 3 --max-filesize "$limit" \
    --header 'Accept: application/vnd.oci.image.manifest.v1+json, application/octet-stream' \
    "$registry/$endpoint/$digest" > "$tmp/$output"
  printf '%s  %s\n' "${digest#sha256:}" "$tmp/$output" | sha256sum -c - >/dev/null
}
fetch "$manifest" manifest 1048576 manifests
layer=$(jq -er 'select(.schemaVersion == 2 and .mediaType == "application/vnd.oci.image.manifest.v1+json" and
  .config.mediaType == "application/vnd.oci.image.config.v1+json" and (.layers | length) == 1 and
  .layers[0].mediaType == "application/vnd.nvkr.ci-carrier.chunk.v1+octet-stream") | .layers[0].digest' "$tmp/manifest")
config=$(jq -er '.config.digest' "$tmp/manifest")
fetch "$config" config 1048576 blobs
size=$(jq -er --argjson bytes "$(wc -c < "$tmp/config")" 'select(.config.size == $bytes) |
  .layers[0].size | select(type == "number" and . > 0 and . <= 1073741824 and . == floor)' "$tmp/manifest")
`)
	members := []string{"nvkr-exec"}
	if plan.Environment.GitHubRuntimePlan {
		members = append(members, githubRuntimeInputPaths()...)
	}
	fmt.Fprintf(&command, `jq -e --arg digest "$layer" --argjson size "$size" --args '
  (.config.Labels["%s"] | fromjson) |
  .schemaVersion == "%s" and .archiveDigest == $digest and .archiveSize == $size and .paths == ($ARGS.positional | sort) and
  .request.repository == env.GITHUB_REPOSITORY and .request.runId == env.GITHUB_RUN_ID and
  .request.name == env.NVKR_CI_NAME and (.request.attempt | test("^[1-9][0-9]*$")) and
  (.request.attempt | tonumber) <= (env.GITHUB_RUN_ATTEMPT | tonumber)' %s < "$tmp/config" >/dev/null
fetch "$layer" runner.tar "$size" blobs
test "$(wc -c < "$tmp/runner.tar")" -eq "$size"
tar -xOf "$tmp/runner.tar" nvkr-exec > "$tmp/nvkr-exec"
test -s "$tmp/nvkr-exec"
printf '%%s  %%s\n' "$binary" "$tmp/nvkr-exec" | sha256sum -c - >/dev/null
`, cistore.BindingLabel, cistore.SchemaVersion, strings.Join(members, " "))
	destination := githubHelperDownloadPath(plan)
	if plan.Environment.GitHubRuntimePlan {
		command.WriteString("test ! -L .nvkr\nmkdir -p .nvkr\n")
		fmt.Fprintf(&command, "mkdir -- %s\nmkdir -p -- %s/%s\n", destination, destination, githubRuntimeExportDirectory)
		for _, member := range githubRuntimeInputPaths() {
			fmt.Fprintf(&command, "tar -xOf \"$tmp/runner.tar\" %s > %s/%s\n", member, destination, member)
		}
	}
	fmt.Fprintf(&command, `test ! -e nvkr-exec
test ! -L nvkr-exec
set -C
cat "$tmp/nvkr-exec" > %[1]s/nvkr-exec
printf '%%s  %[1]s/nvkr-exec\n' "$binary" | sha256sum -c - >/dev/null`, destination)
	return command.String()
}
