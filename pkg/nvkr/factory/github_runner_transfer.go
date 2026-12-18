// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package factory

import (
	"fmt"
	"strings"

	"github.com/dsx-ai-factory/nvkr/pkg/nvkr/cistore"
	e "github.com/dsx-ai-factory/nvkr/pkg/nvkr/errors"
)

// Bash 3.2 does not invoke ERR for a failed [[ ... ]] compound command.
// Keep an explicit failure branch on every guard, even with errexit enabled.
var githubRunnerGuards = fmt.Sprintf(`set +x +v
set -Eeuo pipefail
umask 077
fail() { printf '%%s\n' '%s: private runner verification failed' >&2; exit %d; }
unavailable() { printf '%s: %%s\n' "$1" >&2; exit %d; }
require_tools() {
  local tool
  for tool in "$@"; do
    command -v "$tool" >/dev/null || unavailable "missing runner tool: $tool"
  done
}
trap fail ERR
[[ "${GITHUB_ACTIONS:-}" == true && "${GITHUB_SERVER_URL:-}" == https://github.com ]] || unavailable "expected GitHub.com Actions"
[[ -n "${GITHUB_REPOSITORY:-}" && -n "${NVKR_CI_NAME:-}" ]] || unavailable "missing repository or runner name"
[[ "${GITHUB_RUN_ID:-}" =~ ^[1-9][0-9]*$ && "${GITHUB_RUN_ATTEMPT:-}" =~ ^[1-9][0-9]*$ ]] || unavailable "invalid Run context"
require_tools jq sha256sum tr
`, e.CodeVerifyFailed, e.ExitCode(e.New(e.CodeVerifyFailed, "")), e.CodeEngineCapability, e.ExitCode(e.New(e.CodeEngineCapability, "")))

// ci-upload already writes the runner by digest. Read its local locator before
// leaving the bootstrap job, never a locator supplied by another job.
var githubRecordRunnerPin = githubRunnerGuards + `[[ -n "${NVKR_CI_LOCATOR:-}" && -n "${GITHUB_OUTPUT:-}" ]] || fail
[[ -f nvkr-exec && ! -L nvkr-exec && -s nvkr-exec ]] || fail
reference=$(jq -er 'select(.request.repository == env.GITHUB_REPOSITORY and
  .request.runId == env.GITHUB_RUN_ID and .request.attempt == env.GITHUB_RUN_ATTEMPT and
  .request.name == env.NVKR_CI_NAME) | .reference' "$NVKR_CI_LOCATOR")
` + fmt.Sprintf(`jq -e '.archiveSize | type == "number" and . > 0 and . <= %[1]d and . == floor' "$NVKR_CI_LOCATOR" >/dev/null ||
  unavailable "private runner archive exceeds the %[1]d-byte single-layer pull limit"
`, cistore.MaxChunkBytes) + `package=$(printf '%s' "$GITHUB_REPOSITORY" | tr '[:upper:]' '[:lower:]')
digest=${reference##*@sha256:}
[[ "$reference" == "ghcr.io/$package/ci-artifacts@sha256:$digest" && "$digest" =~ ^[0-9a-f]{64}$ ]] || fail
binary=$(sha256sum nvkr-exec)
printf 'runner-pin=%s:%s\n' "$digest" "${binary%% *}" >> "$GITHUB_OUTPUT"`

// Support jobs have the shortest fixed timeout among jobs that pull the runner.
// A Definition may give a producer a shorter timeout; that job timeout then
// bounds its pull, and the step still fails instead of waiting past it.
const githubRunnerRetryBudgetSeconds = githubSupportJobTimeoutMinutes * 60 / 3

// Before nvkr-exec exists we can consume only the fixed, single-chunk runner
// subset of the private v2 carrier. The bootstrap job's manifest digest pins
// the config and raw TAR. Extract only fixed file names to stdout; never let a
// TAR member supply a destination, permission or executable bit.
func githubPullRunnerCommand(plan *Plan) string {
	var command strings.Builder
	command.WriteString(githubRunnerGuards)
	fmt.Fprintf(&command, `fetch_failed() { printf '%%s\n' '%s: private runner download failed' >&2; exit %d; }
untrusted() { printf '%%s\n' '%s: private runner access policy not satisfied' >&2; exit %d; }
require_tools curl tar base64 mktemp rm awk sleep wc cat ln mv
[[ -n "${RUNNER_TEMP:-}" && -n "${GITHUB_REPOSITORY_ID:-}" ]] || unavailable "missing GitHub runner context"
[[ "${NVKR_CI_PATH:-}" == %[5]s ]] || unavailable "runner destination must be "%[5]s
[[ -n "${NVKR_CI_REPOSITORY_TOKEN:-}" ]] || untrusted
[[ "${NVKR_RUNNER_PIN:-}" =~ ^([0-9a-f]{64}):([0-9a-f]{64})$ ]] || fail
manifest=sha256:${BASH_REMATCH[1]}
binary=${BASH_REMATCH[2]}
tmp=$(mktemp -d "$RUNNER_TEMP/nvkr-runner.XXXXXXXX")
stage=
trap 'rm -rf -- "$tmp" ${stage:+"$stage"}' EXIT
repo=$(printf '%%s' "$GITHUB_REPOSITORY" | tr '[:upper:]' '[:lower:]')
package=${repo#*/}/ci-artifacts
owner=${GITHUB_REPOSITORY%%/*}
`, e.CodeFetchFailed, e.ExitCode(e.New(e.CodeFetchFailed, "")), e.CodeTrustPolicyMissing, e.ExitCode(e.New(e.CodeTrustPolicyMissing, "")),
		shellQuote(githubHelperDownloadPath(plan)))
	if plan.Environment.GitHubCarrier == "" {
		command.WriteString(`user=${NVKR_CI_STORAGE_USER:-}
token=${NVKR_CI_STORAGE_TOKEN:-}
platform=false
`)
	} else {
		command.WriteString(`user=${NVKR_CI_CARRIER_USER:-}
token=${NVKR_CI_CARRIER_TOKEN:-}
[[ "$token" == "$NVKR_CI_REPOSITORY_TOKEN" ]] || untrusted
platform=true
`)
	}
	// All retry sleeps in one pull share a budget of a third of the support job
	// timeout, leaving the rest for request time, transfers and the job.
	fmt.Fprintf(&command, "retry_budget=%d\nslept=0\n", githubRunnerRetryBudgetSeconds)
	command.WriteString(`[[ -n "$user" && ${#user} -le 256 && ! "$user" =~ [:[:space:][:cntrl:]] ]] || untrusted
for credential in "$token" "$NVKR_CI_REPOSITORY_TOKEN"; do
  [[ -n "$credential" && ${#credential} -le 16384 && ! "$credential" =~ [[:space:][:cntrl:]] ]] || untrusted
done
# Read a header from the final response only; --location dumps every hop.
# A repeated header yields a value that no caller accepts.
header() {
  awk -v name="$1" '/^HTTP\// {value = ""; count = 0}
    {colon = index($0, ":")}
    colon > 1 && tolower(substr($0, 1, colon - 1)) == name {
      value = substr($0, colon + 1); sub(/^[ \t]+/, "", value); sub(/[ \t\r]+$/, "", value); count++
    }
    END {print (count > 1 ? "repeated" : value)}' "$tmp/headers"
}
# RFC 9110 Retry-After is delay seconds or an HTTP-date. Measure a date
# against the same response's Date header, falling back to the local clock.
# Collect the parses: jq 1.6 lets a streamed try swallow a later error.
retry_date() {
  LC_ALL=C jq -nr --arg at "$1" --arg date "$(header date)" '
    def epoch: . as $value |
      [("%a, %d %b %Y %H:%M:%S GMT", "%A, %d-%b-%y %H:%M:%S GMT", "%a %b %e %H:%M:%S %Y") as $format |
        try ($value | strptime($format) | mktime)] | if length == 0 then error("invalid HTTP date") else .[0] end;
    ($at | epoch) - (if $date == "" then now | floor else $date | epoch end) | if . < 0 then 0 else . end'
}
# The first argument names the refusal for a 404: fetch_failed or untrusted.
get() {
  local missing=$1 auth=$2 output=$3 status delay wait
  shift 3
  for delay in 2 4 8 0; do
    if status=$(printf 'Authorization: %s\n' "$auth" | curl -q --fail --silent --proto '=https' \
        --connect-timeout 10 --max-time 120 --header @- --output "$tmp/$output" \
        --dump-header "$tmp/headers" --write-out '%{http_code}' "$@"); then
      [[ "$status" == 200 ]] || fetch_failed
      return 0
    else
      [[ $? == 22 ]] || fetch_failed
      [[ "$status" != 404 ]] || "$missing"
      [[ $delay != 0 ]] || fetch_failed
    fi
    case "$status" in
      429) delay=$((delay * 30)) ;;
      500|502|503|504) ;;
      *) fetch_failed ;;
    esac
    wait=$(header retry-after)
    if [[ -n "$wait" && ! "$wait" =~ ^[0-9]+$ ]]; then
      wait=$(retry_date "$wait") || fetch_failed
    fi
    if [[ -n "$wait" ]]; then
      # Bound the digits after leading zeros, so 0007 is 7 and 0121 still exceeds the cap.
      [[ "$wait" =~ ^0*([0-9]{1,3})$ ]] || fetch_failed
      wait=$((10#${BASH_REMATCH[1]}))
      if (( wait > delay )); then delay=$wait; fi
    fi
    [[ $delay -le 120 ]] && (( slept + delay <= retry_budget )) || fetch_failed
    slept=$((slept + delay))
    sleep "$delay"
  done
}
api() {
  get "$1" "Bearer $2" "$3" --max-time 30 --max-filesize 1048576 \
    --header 'Accept: application/vnd.github+json' --header 'X-GitHub-Api-Version: 2022-11-28' "https://api.github.com/$4"
}
api fetch_failed "$NVKR_CI_REPOSITORY_TOKEN" source "repos/$GITHUB_REPOSITORY"
kind=$(jq -er --arg owner "$owner" --argjson platform "$platform" '
  def private: .private == true and ((has("visibility") | not) or .visibility == "private" or .visibility == "internal");
  select((.id | tostring) == env.GITHUB_REPOSITORY_ID and .full_name == env.GITHUB_REPOSITORY and
    .owner.login == $owner and ($platform == false or private)) |
  if .owner.type == "Organization" then "orgs" elif .owner.type == "User" then "users" else empty end' "$tmp/source") || untrusted
# ADR-18: a package the storage credential cannot see is an access refusal, not a transport failure.
api untrusted "$token" package "$kind/$owner/packages/container/${package%/*}%2Fci-artifacts"
jq -e --arg name "$package" --arg owner "$owner" --argjson platform "$platform" '
  .name == $name and .package_type == "container" and (.owner.login | ascii_downcase) == ($owner | ascii_downcase) and
  (.visibility == "private" or .visibility == "internal") and
  (.repository == null or ($platform and (.repository |
    (.id | type == "number" and . > 0 and . == floor) and (.full_name | test("^[a-zA-Z0-9._-]+/[a-zA-Z0-9._-]+$")) and
    .private == true and ((has("visibility") | not) or .visibility == "private" or .visibility == "internal"))))' "$tmp/package" >/dev/null || untrusted
basic=$(printf '%s:%s' "$user" "$token" | base64 | tr -d '\n')
get fetch_failed "Basic $basic" token --max-filesize 65536 "https://ghcr.io/token?service=ghcr.io&scope=repository:$repo/ci-artifacts:pull"
bearer=$(jq -er '.token | select(type == "string" and length > 0 and (test("[[:cntrl:]]") | not))' "$tmp/token")
registry="https://ghcr.io/v2/$repo/ci-artifacts"
fetch() {
  local digest=$1 output=$2 limit=$3 endpoint=$4
  [[ "$digest" =~ ^sha256:[0-9a-f]{64}$ ]] || fail
  get fetch_failed "Bearer $bearer" "$output" --location --max-redirs 3 --max-filesize "$limit" \
    --header 'Accept: application/vnd.oci.image.manifest.v1+json, application/octet-stream' \
    "$registry/$endpoint/$digest"
  printf '%s  %s\n' "${digest#sha256:}" "$tmp/$output" | sha256sum -c - >/dev/null
}
fetch "$manifest" manifest 1048576 manifests
layer=$(jq -er 'select(.schemaVersion == 2 and .mediaType == "application/vnd.oci.image.manifest.v1+json" and
  .config.mediaType == "application/vnd.oci.image.config.v1+json" and (.layers | length) == 1 and
  .layers[0].mediaType == "application/vnd.nvkr.ci-carrier.chunk.v1+octet-stream") | .layers[0].digest' "$tmp/manifest")
config=$(jq -er '.config.digest' "$tmp/manifest")
fetch "$config" config 1048576 blobs
`)
	fmt.Fprintf(&command, `size=$(jq -er --argjson bytes "$(wc -c < "$tmp/config")" 'select(.config.size == $bytes) |
  .layers[0].size | select(type == "number" and . > 0 and . <= %d and . == floor)' "$tmp/manifest")
`, cistore.MaxChunkBytes)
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
[[ ! -e nvkr-exec && ! -L nvkr-exec ]] || fail
`, cistore.BindingLabel, cistore.SchemaVersion, strings.Join(members, " "))
	// Stage and verify beside the destination, then publish with one
	// same-filesystem link or rename. The EXIT trap removes an unpublished stage.
	runtime := plan.Environment.GitHubRuntimePlan
	parent := "."
	if runtime {
		parent = ".nvkr"
		command.WriteString("test ! -L .nvkr\nmkdir -p .nvkr\n")
	}
	fmt.Fprintf(&command, "stage=$(mktemp -d %s/.nvkr-runner.XXXXXXXX)\n", parent)
	if runtime {
		fmt.Fprintf(&command, "mkdir -p -- \"$stage/%s\"\n", githubRuntimeExportDirectory)
		for _, member := range githubRuntimeInputPaths() {
			fmt.Fprintf(&command, "tar -xOf \"$tmp/runner.tar\" %[1]s > \"$stage/%[1]s\"\n", member)
		}
	}
	command.WriteString(`cat "$tmp/nvkr-exec" > "$stage/nvkr-exec"
printf '%s  %s\n' "$binary" "$stage/nvkr-exec" | sha256sum -c - >/dev/null
`)
	if runtime {
		// mv moves the stage into an existing directory, so refuse one first. If
		// one appeared before the rename, point the EXIT trap at the moved stage,
		// whose mktemp name is ours alone, and fail.
		fmt.Fprintf(&command, `[[ ! -e %[1]s && ! -L %[1]s ]] || fail
mv -- "$stage" %[1]s
if [[ -e "%[1]s/${stage##*/}" ]]; then
  stage="%[1]s/${stage##*/}"
  fail
fi`, githubHelperDownloadPath(plan))
	} else {
		// ln never replaces an existing file, and -n never follows a symlink.
		// It links inside a directory that appeared after the check; remove that
		// link only when it is the staged inode, then fail.
		command.WriteString(`ln -n -- "$stage/nvkr-exec" nvkr-exec || fail
if [[ ! -f nvkr-exec || -L nvkr-exec ]]; then
  [[ ! nvkr-exec/nvkr-exec -ef "$stage/nvkr-exec" ]] || rm -f -- nvkr-exec/nvkr-exec
  fail
fi`)
	}
	return command.String()
}
