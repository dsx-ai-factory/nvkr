#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Stage what one hardware E2E leg's node runs, from the artifacts the validation plan's target names
# (ADR-18). It replaces the NVKE harness steps `controller-image` and `site-inputs`, which pull by tag
# from the registry NVKE publishes to.
#
#   hardware-e2e-stage-inputs.sh --harness DIR --plan FILE --target ID --substitutions FILE --nvkr FILE \
#       --inputs DIR --staged FILE [--image-prefix localhost/NAME] [--step-env FILE]
#
# FILE for --plan is the plan the intake script wrote, and --substitutions its record; the record names the
# digest of that plan, and a plan that does not match it is refused, so the leg runs what the intake checked.
# ID is the target this leg runs. The architecture, the three versions and the three references come from
# that target and from nowhere else.
#
# What it does, in order, before any machine exists:
#   - pulls the controller and capi-provisioned images by the digest the target names and refuses
#     an image that does not report that digest or the leg's architecture;
#   - retags them under a localhost/ name and saves them as the archives the suite loads onto
#     the node. No registry answers to a localhost/ name, so a node that tried to pull instead of
#     using the archive would fail loudly rather than run NVKE's own image of the same tag;
#   - pulls nvkectl from the NVKR Release the plan names, with `nvkr release pull` (--nvkr), by the
#     output the target's cli reference is the product artifact of, and installs it as nvkectl-linux-ARCH. NVKR's executable bundle is not the file layout
#     NVKE's own nvkectl artifact has, so NVKE's hack/fetch-nvkectl.sh cannot stage it. The pull
#     checks the payload against the Release's metadata and nothing more: signatures, provenance and
#     consumer policy are not checked. The result must name the output, kind and digest the target
#     names. The output is a native executable of the leg's platform holding exactly one file, nvkectl, or an
#     executable index that requires the leg's platform and holds one file for each platform, at
#     linux-ARCH/FILE, of which the leg takes its own. The bytes of that file hash to what the result reports.
#     The version check is NVKE's: when the host is Linux of the leg's architecture, `nvkectl version`
#     must report "nvkectl VERSION ", and on any other host the digest is the whole check;
#   - builds the site profiles fixture from the harness checkout. That fixture is NVKE's, not
#     NVKR's, and the staged record says so.
#
# The staged record's notNvkrBuilt names what this leg runs that NVKR did not build. The node image
# is named there unless the substitution record gives it an NVKR release as its source: an image from
# another CI run, such as a published NVKE release, and a record with no source at all both count
# as not NVKR-built, so nothing is claimed that the record does not show.
#
# DIR for --inputs and the --staged FILE must not exist. --staged is written last, only on success;
# a failure removes --inputs, so nothing a later suite run could mistake for staged inputs remains.
# --step-env receives the two harness variables the replaced steps would have emitted
# (SITE_IMAGES and SITE_NVKE_CONTROLLER_REPOSITORY) in the harness's NAME=value form.
#
# The controller version check compares the image's org.opencontainers.image.version label with the
# target's controller version. An image with no such label is recorded as "not-determined", which says the
# check could not be made, not that it passed. The version the running controller reports is
# compared by the suite itself later.
#
# Exit codes: 0 ok, 2 usage, 13 unsupported input, 20 a pull failed, 21 the profiles build failed,
# 22 the plan is not the one the record names, or an image or nvkectl is not what the plan names,
# 29 missing tool, 41 the plan lacks the target or one of its artifacts, 47 an output exists, 49 an
# artifact, or the Release root, is not pinned by digest, or an artifact is not a product reference of
# the Release's namespace.
set -euo pipefail
umask 077

fail() { printf 'nvkr: [%s] %s\n' "$1" "$2" >&2; exit "$3"; }
usage() {
  fail NVKR-E-USAGE 'hardware-e2e-stage-inputs.sh --harness DIR --plan FILE --target ID --substitutions FILE --nvkr FILE --inputs DIR --staged FILE [--image-prefix localhost/NAME] [--step-env FILE]' 2
}

readonly VERSION_RE='^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$'
readonly PINNED_RE='^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]+)?(/[a-z0-9._-]+)+@sha256:[0-9a-f]{64}$'
readonly PREFIX_RE='^localhost/[a-z0-9]([a-z0-9._/-]*[a-z0-9])?$'
readonly PULL_TIMEOUT=30m SAVE_TIMEOUT=15m BUILD_TIMEOUT=30m INSPECT_TIMEOUT=2m NVKR_PULL_TIMEOUT=25m

harness='' plan='' target='' subs='' nvkr='' inputs='' staged_out=''
prefix=localhost/nvke step_env=''
while [[ $# -gt 0 ]]; do
  [[ $# -ge 2 ]] || fail NVKR-E-USAGE "$1 needs a value" 2
  case $1 in
    --harness) harness=$2 ;;
    --plan) plan=$2 ;;
    --target) target=$2 ;;
    --substitutions) subs=$2 ;;
    --nvkr) nvkr=$2 ;;
    --inputs) inputs=$2 ;;
    --staged) staged_out=$2 ;;
    --image-prefix) prefix=$2 ;;
    --step-env) step_env=$2 ;;
    *) fail NVKR-E-USAGE "unknown argument: $1" 2 ;;
  esac
  shift 2
done
[[ -n $harness && -n $plan && -n $target && -n $subs && -n $nvkr && -n $inputs && -n $staged_out ]] || usage

# Admit everything that can be refused before any pull, build or write.
[[ $prefix =~ $PREFIX_RE ]] ||
  fail NVKR-E-UNSUPPORTED "the image prefix must be a localhost/ name, so that the node cannot pull what it should load from the archive: $prefix" 13
for tool in jq docker timeout; do
  command -v "$tool" >/dev/null || fail NVKR-E-ENGINE-CAPABILITY "missing $tool" 29
done
sha256_of() {
  if command -v sha256sum >/dev/null; then sha256sum "$1" | cut -d' ' -f1
  elif command -v shasum >/dev/null; then shasum -a 256 "$1" | cut -d' ' -f1
  else fail NVKR-E-ENGINE-CAPABILITY 'missing sha256sum or shasum' 29; fi
}
command -v sha256sum >/dev/null || command -v shasum >/dev/null || fail NVKR-E-ENGINE-CAPABILITY 'missing sha256sum or shasum' 29

for input in "$plan" "$subs"; do
  [[ -f $input && ! -L $input ]] || fail NVKR-E-USAGE "not a regular file: $input" 2
done
fixtures=$harness/controller/test/fixtures
[[ -d $harness && ! -L $harness && -d $fixtures ]] ||
  fail NVKR-E-USAGE "--harness is not an NVKE checkout with the profiles fixture: $harness" 2
[[ -f $nvkr && ! -L $nvkr && -x $nvkr ]] ||
  fail NVKR-E-USAGE "--nvkr is not an executable regular file: $nvkr" 2
[[ ! -e $inputs && ! -L $inputs ]] || fail NVKR-E-IMMUTABLE-VIOLATION "refusing to replace $inputs" 47
[[ ! -e $staged_out && ! -L $staged_out ]] || fail NVKR-E-IMMUTABLE-VIOLATION "refusing to replace $staged_out" 47
[[ -z $step_env || -f $step_env ]] || fail NVKR-E-USAGE "--step-env is not a file: $step_env" 2

jq -e '.schema == "nvkr.dev/hardware-e2e-substitutions/v1"' "$subs" >/dev/null ||
  fail NVKR-E-UNSUPPORTED 'substitution record has an unsupported schema' 13
[[ $(jq -r '.plan.sha256 // ""' "$subs") == "$(sha256_of "$plan")" ]] ||
  fail NVKR-E-VERIFY-FAILED "the plan is not the one the substitution record names: $plan" 22

# Everything below reads one target of the plan. The intake script checked the shape, but this script is
# the one that pulls, so it checks what it is about to pull by.
jq -e --arg id "$target" '[.targets[]? | select(.id == $id)] | length == 1' "$plan" >/dev/null ||
  fail NVKR-E-RELEASE-INCOMPLETE "the plan has no single target $target" 41
arch=$(jq -r --arg id "$target" '.targets[] | select(.id == $id) | .inputs.capabilities.arch // ""' "$plan")
[[ $arch == amd64 || $arch == arm64 ]] || fail NVKR-E-UNSUPPORTED "unsupported architecture: $arch" 13
component() { # component NAME FIELD: a field of one of the target's components
  jq -r --arg id "$target" --arg name "$1" --arg field "$2" '.targets[] | select(.id == $id) | .inputs.components[$name][$field] // ""' "$plan"
}
controller_version=$(component controller version)
capi_version=$(component capi-provisioned version)
cli_version=$(component "cli-$arch" version)
for version in "$controller_version" "$capi_version" "$cli_version"; do
  [[ $version =~ $VERSION_RE ]] || fail NVKR-E-UNSUPPORTED "not a release version: $version" 13
done
artifact_ref() { # artifact_ref SLOT: the reference the target carries for it, pinned by digest
  local slot=$1 ref
  ref=$(component "$slot" reference)
  [[ -n $ref ]] || fail NVKR-E-RELEASE-INCOMPLETE "target $target carries no $slot reference" 41
  [[ $ref =~ $PINNED_RE ]] || fail NVKR-E-UNPINNED-INPUT "$slot is not a reference pinned by digest: $ref" 49
  printf '%s' "$ref"
}
controller_ref=$(artifact_ref controller)
capi_ref=$(artifact_ref capi-provisioned)
cli_ref=$(artifact_ref "cli-$arch")

# nvkectl is pulled from the Release, not from the reference alone, so the plan must name the Release's
# publication root, and the reference must be a product artifact of the Release's namespace: the output
# the pull asks for is the reference's own name.
release_ref=$(jq -r '.release.reference // ""' "$plan")
[[ -n $release_ref ]] || fail NVKR-E-RELEASE-INCOMPLETE 'the plan names no Release publication root to pull nvkectl from' 41
[[ $release_ref =~ $PINNED_RE ]] ||
  fail NVKR-E-UNPINNED-INPUT "the Release publication root is not a reference pinned by digest: $release_ref" 49
cli_repository=${cli_ref%@sha256:*}
cli_digest=sha256:${cli_ref##*@sha256:}
cli_output=${cli_repository##*/}
release_repository=${release_ref%@sha256:*}
for reference in "$controller_ref" "$capi_ref" "$cli_ref"; do
  repository=${reference%@sha256:*}
  [[ ${repository%/*} == "${release_repository%/*}" && ! ${repository##*/} =~ ^releases(-.*)?$ ]] ||
    fail NVKR-E-UNPINNED-INPUT "$reference is not a product artifact beside the Release root $release_ref" 49
done

# Only an NVKR release is claimed as NVKR-built; any other kind, or none, is not.
node_source_kind=$(jq -r --arg slot "os-image-$arch" '[.replaced[] | select(.slot == $slot) | .source.kind] | if length == 1 then (.[0] // "") else "" end' "$subs")

mkdir -m 700 "$inputs"
cleanup() {
  local status=$?
  [[ $status -eq 0 ]] || rm -rf -- "$inputs"
}
trap cleanup EXIT

stage_image() { # stage_image SLOT REFERENCE NAME VERSION ARCHIVE
  local slot=$1 pinned=$2 name=$3 version=$4 archive=$5 digests platform tagged
  timeout --kill-after=30s "$PULL_TIMEOUT" docker pull --quiet --platform "linux/$arch" "$pinned" >/dev/null ||
    fail NVKR-E-FETCH-FAILED "could not pull $slot $pinned" 20
  digests=$(timeout "$INSPECT_TIMEOUT" docker image inspect --format '{{json .RepoDigests}}' "$pinned") ||
    fail NVKR-E-VERIFY-FAILED "could not inspect $slot $pinned" 22
  jq -e --arg want "$pinned" 'type == "array" and any(.[]; . == $want)' <<<"$digests" >/dev/null ||
    fail NVKR-E-VERIFY-FAILED "$slot was pulled as $digests, which does not include the pinned $pinned" 22
  platform=$(timeout "$INSPECT_TIMEOUT" docker image inspect --format '{{.Os}}/{{.Architecture}}' "$pinned") ||
    fail NVKR-E-VERIFY-FAILED "could not inspect the platform of $slot $pinned" 22
  [[ $platform == "linux/$arch" ]] || fail NVKR-E-VERIFY-FAILED "$slot is $platform, not linux/$arch" 22
  tagged=$prefix/$name:$version
  timeout "$INSPECT_TIMEOUT" docker tag "$pinned" "$tagged" || fail NVKR-E-VERIFY-FAILED "could not tag $slot as $tagged" 22
  timeout --kill-after=30s "$SAVE_TIMEOUT" docker save --platform "linux/$arch" -o "$archive" "$tagged" ||
    fail NVKR-E-FETCH-FAILED "could not save $tagged" 20
  [[ -s $archive ]] || fail NVKR-E-VERIFY-FAILED "saving $tagged wrote nothing to $archive" 22
}

stage_image controller "$controller_ref" nvke-controller "$controller_version" "$inputs/controller.tar"
stage_image capi-provisioned "$capi_ref" cluster-api-provider-provisioned "$capi_version" "$inputs/capi-provisioned.tar"

# The controller is a server the suite deploys and then asks for its version, so a label that
# disagrees with the plan is worth refusing now, forty minutes sooner than the suite would.
label=$(timeout "$INSPECT_TIMEOUT" docker image inspect \
  --format '{{if .Config.Labels}}{{index .Config.Labels "org.opencontainers.image.version"}}{{end}}' "$controller_ref") ||
  fail NVKR-E-VERIFY-FAILED 'could not read the controller image labels' 22
case $label in
  '') controller_check=not-determined ;;
  "$controller_version" | "${controller_version#v}") controller_check=matched ;;
  *) fail NVKR-E-VERIFY-FAILED "the controller image reports version $label, but the plan names $controller_version" 22 ;;
esac

# The fixture the profiles archive holds is NVKE's: nothing NVKR builds stands behind it.
timeout --kill-after=30s "$BUILD_TIMEOUT" docker buildx build --platform "linux/$arch" --load -t nke-e2e-profiles:local "$fixtures" >&2 ||
  fail NVKR-E-BUILD-FAILED "could not build the site profiles fixture from $fixtures" 21
timeout --kill-after=30s "$SAVE_TIMEOUT" docker save --platform "linux/$arch" -o "$inputs/profiles.tar" nke-e2e-profiles:local ||
  fail NVKR-E-FETCH-FAILED 'could not save the site profiles image' 20
[[ -s $inputs/profiles.tar ]] || fail NVKR-E-VERIFY-FAILED 'saving the site profiles image wrote nothing' 22

# nvkectl comes from the Release by the output's name, because NVKR's executable bundle is not the layout
# NVKE's fetch script expects. The pull is bounded twice: by its own timeout and by the one around it. It
# writes into a directory that does not exist yet, and uses a workspace inside the inputs, so a failure
# leaves nothing behind once the inputs are removed.
pull_root=$inputs/nvkectl-pull
pull_out=$pull_root/out
mkdir -m 700 "$pull_root" "$pull_root/workspace" "$inputs/nvkectl"
pulled=$(timeout --kill-after=30s "$PULL_TIMEOUT" "$nvkr" release pull --reference "$release_ref" --output "$cli_output" \
  --out "$pull_out" --workspace "$pull_root/workspace" --timeout "$NVKR_PULL_TIMEOUT" --format json --ui plain --no-color) ||
  fail NVKR-E-FETCH-FAILED "could not pull $cli_output from $release_ref" 20

# The pull's own account of what it wrote must match what the plan asked for: the output, its kind and the
# digest in the reference, and the leg's platform. The output is one of two shapes. A native output names the
# leg's platform and holds one file, nvkectl. An executable index (every platform's native executable under one
# digest) names no platform of its own, lists the platforms it requires and holds one file for each at
# linux-ARCH/FILE, and the leg takes the file of its own architecture. Either way the leg ends with exactly one
# file whose bytes it hashes itself.
jq -e --arg reference "$release_ref" --arg output "$cli_output" --arg arch "$arch" --arg digest "$cli_digest" --arg out "$pull_out" '
  def typed: .sha256 | type == "string" and test("^sha256:[0-9a-f]{64}$");
  type == "object"
  and .schemaVersion == "nvkr.dev/release-pull-result/v1"
  and .reference == $reference and .destination == $out
  and .payload == "files"
  and (.output | type == "object" and .name == $output and .kind == "executable" and .digest == $digest)
  and (
    (.output.os == "linux" and .output.arch == $arch
      and (.files | type == "array" and length == 1 and (.[0] | .path == "nvkectl" and typed)))
    or
    (((.output.os // null) == null and (.output.arch // null) == null)
      and (.output.executableIndex.requiredPlatforms | type == "array" and any(.[]; . == "linux/" + $arch))
      and ((.output.executableIndex.requiredPlatforms | length) as $platforms
           | .files | type == "array"
           and length == $platforms
           and all(.[]; typed and (.path | type == "string" and test("^linux-(amd64|arm64)/[A-Za-z0-9._-]+$")))
           and ([.[] | select(.path | startswith("linux-" + $arch + "/"))] | length == 1)))
  )' <<<"$pulled" >/dev/null ||
  fail NVKR-E-VERIFY-FAILED "the pull of $cli_output from $release_ref did not report the linux/$arch executable $cli_digest as one nvkectl file or as one file for linux-$arch in an executable index" 22
pulled_path=$(jq -r --arg arch "$arch" '[.files[] | select(.path == "nvkectl" or (.path | startswith("linux-" + $arch + "/")))][0].path' <<<"$pulled")
pulled_sha=$(jq -r --arg path "$pulled_path" '.files[] | select(.path == $path) | .sha256 | ltrimstr("sha256:")' <<<"$pulled")
pulled_file=$pull_out/$pulled_path
[[ -f $pulled_file && ! -L $pulled_file ]] ||
  fail NVKR-E-VERIFY-FAILED "pulling $cli_output left no regular file at $pulled_file" 22
[[ $(sha256_of "$pulled_file") == "$pulled_sha" ]] ||
  fail NVKR-E-VERIFY-FAILED "the nvkectl pulled from $cli_output does not hash to the sha256 the pull reported" 22
nvkectl=$inputs/nvkectl/nvkectl-linux-$arch
mv -- "$pulled_file" "$nvkectl"
chmod 0755 "$nvkectl"
rm -rf -- "$pull_root"
[[ -f $nvkectl && ! -L $nvkectl ]] || fail NVKR-E-VERIFY-FAILED "staging nvkectl left no regular file at $nvkectl" 22

# NVKE's own check: only a binary for this host can be run. For any other the digest is the whole check, and
# the bootstrap is the first thing to execute it. The trailing space stops v0.1.0 accepting v0.1.0-rc.1.
host_arch=$(uname -m)
case $host_arch in
  x86_64) host_arch=amd64 ;;
  aarch64 | arm64) host_arch=arm64 ;;
  *) ;;
esac
if [[ $(uname -s) == Linux && $host_arch == "$arch" ]]; then
  reported=$(timeout --kill-after=30s "$INSPECT_TIMEOUT" "$nvkectl" version 2>&1) ||
    fail NVKR-E-VERIFY-FAILED "nvkectl version exited non-zero: $reported" 22
  case $reported in
    "nvkectl $cli_version "*) cli_check=matched ;;
    *) fail NVKR-E-VERIFY-FAILED "asked for nvkectl $cli_version, and the pulled nvkectl reports: $reported" 22 ;;
  esac
else
  cli_check=not-determined
fi

record=$(jq -n -S --indent 2 --arg arch "$arch" --arg target "$target" --arg check "$controller_check" --arg cli_check "$cli_check" --arg node_source_kind "$node_source_kind" \
  --arg controller "$controller_ref" --arg capi "$capi_ref" --arg cli "$cli_ref" --arg prefix "$prefix" \
  --arg controller_sha "$(sha256_of "$inputs/controller.tar")" --arg capi_sha "$(sha256_of "$inputs/capi-provisioned.tar")" \
  --arg profiles_sha "$(sha256_of "$inputs/profiles.tar")" --arg nvkectl_sha "$(sha256_of "$nvkectl")" '
  {
    schema: "nvkr.dev/hardware-e2e-staged/v1",
    arch: $arch,
    target: $target,
    controllerVersionCheck: $check,
    cliVersionCheck: $cli_check,
    files: {"controller.tar": $controller_sha, "capi-provisioned.tar": $capi_sha, "profiles.tar": $profiles_sha,
            ("nvkectl-linux-" + $arch): $nvkectl_sha},
    imagePrefix: $prefix,
    pulledByDigest: {controller: $controller, "capi-provisioned": $capi, ("cli-" + $arch): $cli},
    notNvkrBuilt: ((["deploy-path", "imager-efi", "site-profiles"] + (if $node_source_kind == "nvkr-release" then [] else ["node-image"] end)) | sort)
  }')

if [[ -n $step_env ]]; then
  printf 'SITE_IMAGES=%s\nSITE_NVKE_CONTROLLER_REPOSITORY=nvke-controller\n' "$prefix" >>"$step_env"
fi
(set -o noclobber; printf '%s\n' "$record" >"$staged_out") || fail NVKR-E-IMMUTABLE-VIOLATION "could not create $staged_out" 47
printf 'nvkr: staged %s inputs in %s (controller version check: %s, nvkectl version check: %s)\n' "$arch" "$inputs" "$controller_check" "$cli_check"
