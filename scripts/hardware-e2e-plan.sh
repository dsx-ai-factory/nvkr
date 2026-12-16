#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Intake for the hardware E2E workflow's plan job (ADR-18). The NVKR validation plan names every
# target to run and every component each target needs, so this script reads that one document, the
# node image entries, and the subject the dispatch named, checks them against each other, and
# writes what the later jobs read. The plan and the entries are descriptions: this script issues no
# authority, and nothing in it shows that the release the plan names was authenticated. The workflow
# generates the plan inside its own run with `nvkr release validation-plan`, which authenticates the
# release first, and passes the targets it selected here. The script checks the shape and the pins,
# and the result carries qualificationAuthority "none" through the lane.
#
#   hardware-e2e-plan.sh [--allow-node-image-version-skew] [--harness-commit COMMIT] [--producer-run-id ID] \
#       --subject-commit COMMIT --subject-version VERSION PLAN OUTPUTS OUT
#
# PLAN is the plan, schema nvkr.dev/validation-plan/v1: one JSON document with release.reference, the
# release the plan describes, and one target per stream. Each target is self-contained: its suite, its
# test environment, its capabilities, its run settings, the source its tests were checked out from
# (testOrigin) and its components. A component carries a version, a reference pinned by digest, an
# https url, a payloadDigest, and an origin that says who vouches for it: release (read from the
# release), declared (a version a reviewer wrote down), resolved (a value a planner produced) or
# override (a value a person supplied for this run, which nothing vouches for). This script accepts
# exactly the components the suite is given, and refuses any other:
#
#   release origin, version and reference            controller, capi-provisioned, cli-amd64, cli-arm64
#   release origin, version, reference, url and      os-image-amd64, os-image-arm64
#     payloadDigest (the raw bytes' sha256)
#   resolved or override origin, with a version      os-image, kind, clusterctl, nerdctl
#   resolved or override origin, with an https url   os-image-bootloader-amd64, os-image-bootloader-arm64
#   declared or override origin, with a version      kube, cni-ovn
#
# An override is accepted only where nothing in the release backs the value, and is recorded: the
# substitution record lists each one and the run summary repeats the list. It is refused on a release
# component, whose version and reference the release vouches for and a leg pulls by digest.
#
# A target's testOrigin names the source the tests come from, and it is required: the suite runs from the
# harness checkout, so its commit must be the harness commit (the subject commit unless the dispatch named
# another), and its tag, when it has one, the dispatch's subject version, which only a harness at the subject
# commit can carry (exit 22). That binds the plan to the NVKE source the tests run from. The binding is as strong as the plan: a plan a person wrote says
# what that person wrote, and nothing here authenticates the release the plan names.
#
# Each reference is <namespace>/<output>@sha256:DIGEST in the namespace the release.reference repository
# sits in, with <output> the exact release output it names. The per-output releases-<output> repositories
# are internal metadata roots with no payload layers, so a reference to one is refused. A release
# component's version, a node image's included, must be the version the dispatch named: the plan
# describes that subject or none.
#
# SUBJECT is --subject-commit COMMIT, a full lower-case 40-hex commit, and --subject-version VERSION, a
# tag such as v0.24.0-beta.12. Both are required. --harness-commit COMMIT, a full lower-case 40-hex
# commit, names the harness checkout the suite runs from, and is the subject commit when omitted.
#
# OUTPUTS is the node image manifest, or "-" with --producer-run-id ID when the release published the images
# and the lane fetches each itself: the script then writes one entry per node image whose source is the plan's
# own release (nvkr-release, at the version the plan names for that image) and whose verification is the one
# --node-image-check names: http-get, the default, or s3-get. ID is the publication run that produced the
# release, a whole number. --node-image-check is refused with a manifest file, which names its own. A real manifest is still read from a
# file, which is the only way to cite an s3-readback, and --producer-run-id is refused with one. A manifest has
# one entry for each of os-image-amd64 and os-image-arm64. The plan
# says where a node image is served and the sha256 of its bytes (url and payloadDigest), so the entry
# says what the plan does not: where the image came from and the NVKE version it was built at, and how
# its bytes are checked before a machine is taken. An entry may repeat the url and sha256 a publication
# run recorded, and then they must equal the plan's, or the plan and the publication disagree about
# where the object is (exit 49). The source kind says whether NVKR built it: nvkr-release names the
# release's publication root, which must be the plan's release.reference, and ci-run names the https URL
# of another CI run, such as the NVKE run that published a release. Only the first is NVKR-built; the
# stage script and the run summary name the second as not NVKR-built. A node image built at another
# version than the subject's is refused unless --allow-node-image-version-skew is given; the record then
# says the combination is skewed, and the run summary repeats that. The flag permits a combination
# nobody has run before. It does not make it a tested one.
#
# Each node image names its verification: {method: http-get} has the lane fetch the URL from a hosted
# runner, {method: s3-get} has the lane read the same object through the object store with the role the
# check job assumes and hold it to the same digest, and {method: s3-readback, run, bytes, qcow2Version,
# virtualSizeBytes} cites the publication run that read the object back from the object store. The last
# two exist because the HTTPS front end can sit behind an address allowlist that a hosted runner is not
# on; s3-get observes the bytes in this run and s3-readback does not. This script checks the shape only; it does
# not authenticate the cited run, and the summary says this run did not observe it. The two sizes must be
# whole numbers, and a whole number spelled 538.0 is recorded as 538, so the record never carries a
# spelling that the image check, which reads integers, would refuse.
#
# OUT is created fresh and receives:
#   plan.json           the plan, byte for byte
#   harness-plan.json   the targets in the shape NVKE's harness reads, so the harness's own matrix and
#                       stream steps decide what a stream is. It is derived, not authored, and nothing
#                       else reads it
#   substitutions.json  the subject, the digest of the plan, the producer run, whether a node image is
#                       skewed, the overrides a person supplied, and for each node image the reference the
#                       plan names beside the plan's URL and sha256 and the source and verification the
#                       manifest supplies
#
# Exit codes: 0 ok, 2 usage, 13 unsupported input, 22 a release component or a test origin names another
# version or commit than the dispatch asked for, 29 unsupported node image location, 41 a required
# component or node image is missing, 47 output exists, 49 an unpinned input, a reference that is not its
# output's product reference, a node image with no source or no verification, or a manifest that
# disagrees with the plan about a node image's url, sha256 or version.
set -euo pipefail
umask 077

fail() { printf 'nvkr: [%s] %s\n' "$1" "$2" >&2; exit "$3"; }
usage() {
  fail NVKR-E-USAGE 'hardware-e2e-plan.sh [--allow-node-image-version-skew] [--harness-commit COMMIT] [--node-image-check http-get|s3-get] [--producer-run-id ID] --subject-commit COMMIT --subject-version VERSION PLAN OUTPUTS OUT' 2
}

allow_skew=false harness_given=false node_image_check_given=false
subject_commit='' subject_version='' harness_commit='' producer_run_id='' node_image_check=http-get
while [[ ${1:-} == -* ]]; do
  case $1 in
    --allow-node-image-version-skew) [[ $allow_skew == false ]] || usage; allow_skew=true; shift ;;
    --node-image-check) [[ $# -ge 2 && $node_image_check_given == false ]] || usage; node_image_check_given=true; node_image_check=$2; shift 2 ;;
    --subject-commit) [[ $# -ge 2 && -z $subject_commit ]] || usage; subject_commit=$2; shift 2 ;;
    --subject-version) [[ $# -ge 2 && -z $subject_version ]] || usage; subject_version=$2; shift 2 ;;
    --harness-commit) [[ $# -ge 2 && $harness_given == false ]] || usage; harness_given=true; harness_commit=$2; shift 2 ;;
    --producer-run-id) [[ $# -ge 2 && -z $producer_run_id ]] || usage; producer_run_id=$2; shift 2 ;;
    *) usage ;;
  esac
done
[[ -n $subject_commit && -n $subject_version && $# == 3 ]] || usage
plan=$1 outputs=$2 out=$3
[[ $subject_commit =~ ^[0-9a-f]{40}$ ]] ||
  fail NVKR-E-USAGE '--subject-commit must be a full lower-case 40-hex commit' 2
[[ $harness_given == true ]] || harness_commit=$subject_commit
[[ $harness_commit =~ ^[0-9a-f]{40}$ ]] ||
  fail NVKR-E-USAGE '--harness-commit must be a full lower-case 40-hex commit' 2
[[ $subject_version =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.]+)?$ ]] ||
  fail NVKR-E-USAGE '--subject-version must be a version tag such as v0.24.0-beta.12' 2
command -v jq >/dev/null || fail NVKR-E-ENGINE-CAPABILITY 'missing jq' 29
if [[ $outputs == - ]]; then
  [[ $producer_run_id =~ ^[1-9][0-9]{0,19}$ ]] ||
    fail NVKR-E-USAGE '"-" for the node image manifest needs --producer-run-id, the publication run, a whole number' 2
  [[ $node_image_check == http-get || $node_image_check == s3-get ]] ||
    fail NVKR-E-USAGE '--node-image-check must be http-get or s3-get' 2
  inputs_to_check=("$plan")
else
  [[ -z $producer_run_id ]] ||
    fail NVKR-E-USAGE '--producer-run-id goes with "-" for the node image manifest, and a manifest file carries its own producerRunId' 2
  [[ $node_image_check_given == false ]] ||
    fail NVKR-E-USAGE '--node-image-check goes with "-" for the node image manifest, and a manifest file names its own verification' 2
  inputs_to_check=("$plan" "$outputs")
fi
for input in "${inputs_to_check[@]}"; do
  [[ -f $input && ! -L $input ]] || fail NVKR-E-USAGE "input is not a regular file: $input" 2
done

sha256_of() {
  if command -v sha256sum >/dev/null; then sha256sum "$1" | cut -d' ' -f1
  elif command -v shasum >/dev/null; then shasum -a 256 "$1" | cut -d' ' -f1
  else fail NVKR-E-ENGINE-CAPABILITY 'missing sha256sum or shasum' 29; fi
}

# The components the suite is given, and what each one is made of.
components='{
  "controller": "release",
  "capi-provisioned": "release",
  "cli-amd64": "release",
  "cli-arm64": "release",
  "os-image-amd64": "image",
  "os-image-arm64": "image",
  "os-image": "resolved-version",
  "os-image-bootloader-amd64": "resolved-url",
  "os-image-bootloader-arm64": "resolved-url",
  "kube": "declared-version",
  "cni-ovn": "declared-version",
  "kind": "resolved-version",
  "clusterctl": "resolved-version",
  "nerdctl": "resolved-version"
}'
image_slots='["os-image-amd64","os-image-arm64"]'

read -r -d '' defs <<'JQ' || true
def keys_are($want): type == "object" and (keys == ($want | sort));
def keys_within($allowed): type == "object" and (keys | all(. as $k | $allowed | index($k) != null));
def has_all($required): . as $o | $required | all(. as $k | $o | has($k));
def digest: type == "string" and test("^sha256:[0-9a-f]{64}$");
def ref: type == "string" and test("^[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]+)?(/[a-z0-9._-]+)+@sha256:[0-9a-f]{64}$");
def path: sub("@sha256:[0-9a-f]{64}$"; "") | split("/");
def tag: type == "string" and test("^v[0-9]+\\.[0-9]+\\.[0-9]+(-[0-9A-Za-z.]+)?$");
def plain_version: type == "string" and test("^v?[0-9]+(\\.[0-9]+){1,2}([-+][0-9A-Za-z.]+)?$");
def https_url: type == "string" and test("^https://[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]+)?/[A-Za-z0-9._~%+=/-]+$");
JQ

# 1. The plan is one document of the schema this lane understands, with the targets it can run.
jq -e -s 'length == 1 and (.[0] | type == "object")' "$plan" >/dev/null 2>&1 ||
  fail NVKR-E-UNSUPPORTED 'the plan is not exactly one JSON object' 13
jq -e "$defs"'
  . as $p
  | keys_are(["qualificationAuthority","release","schemaVersion","targets"])
  and .schemaVersion == "nvkr.dev/validation-plan/v1"
  and .qualificationAuthority == "none"
  and (.release | keys_are(["reference"]))
  and (.targets | type == "array" and length > 0)
  and (.targets | all(
    keys_are(["executor","id","inputs","source"])
    and (.id | type == "string" and test("^e2e/[A-Za-z0-9._-]+$"))
    and .executor == "nvke-e2e-gotest"
    and (.inputs | keys_within(["capabilities","components","suite","testEnv","testOrigin","testParams"])
         and has_all(["capabilities","components","suite","testEnv","testOrigin"]))
    and .inputs.suite == "nvke/e2e"
    and (.inputs.testOrigin | keys_within(["commit","component","repo","tag","treeHash"]) and has_all(["commit","repo","treeHash"])
         and (.repo | type == "string" and length > 0) and (.commit | type == "string" and test("^[0-9a-f]{40}$"))
         and (.treeHash | type == "string" and test("^[0-9a-f]{40}$"))
         and ((.tag // "x") | type == "string") and ((.component // "x") | type == "string"))
    and (.inputs.testEnv | type == "string" and test("^[A-Za-z0-9._-]+$"))
    and (.inputs.capabilities | keys_are(["arch","gpu","kube","provider","ubuntu"])
         and all(.[]; type == "string" and length > 0) and (.arch == "amd64" or .arch == "arm64"))
    and ((.inputs.testParams // {}) | keys_within(["environment","suiteTimeoutMinutes","tenantWorkers","testGridGroup"])
         and all(.[]; type == "string" and length > 0)
         and ((.tenantWorkers // "1") | test("^[1-9][0-9]*$"))
         and ((.suiteTimeoutMinutes // "1") | test("^[1-9][0-9]*$")))
    and (.source | keys_within(["combination","planner","plannerPlanDigest"]) and .planner == "nvke-qualify"
         and (.combination | type == "string" and test("^[A-Za-z0-9._-]+$"))
         and (if has("plannerPlanDigest") then (.plannerPlanDigest | digest) else true end))))
  and ((.targets | map(.id) | length) == (.targets | map(.id) | unique | length))
  and ((.targets | map([.source.combination, .inputs.testEnv]) | length) == (.targets | map([.source.combination, .inputs.testEnv]) | unique | length))' "$plan" >/dev/null ||
  fail NVKR-E-UNSUPPORTED 'the plan is not a nvkr.dev/validation-plan/v1 document with unique nvke-e2e-gotest targets for the nvke/e2e suite, qualificationAuthority none and only the fields this lane reads' 13

# 2. Each target has exactly the components the suite is given.
unknown=$(jq -r --argjson known "$components" '[.targets[].inputs.components | keys[] | select(in($known) | not)] | unique | join(" ")' "$plan")
[[ -z $unknown ]] || fail NVKR-E-UNSUPPORTED "the plan names components this lane does not stage: $unknown" 13
missing=$(jq -r --argjson known "$components" '[.targets[] | . as $t | $known | keys[] | select(in($t.inputs.components) | not) | "\($t.id): \(.)"] | join(", ")' "$plan")
[[ -z $missing ]] || fail NVKR-E-RELEASE-INCOMPLETE "the plan lacks required components: $missing" 41
jq -e --argjson known "$components" "$defs"'
  .targets | all(.inputs.components | to_entries | all(
    .key as $name | .value as $c | $known[$name] as $kind
    | if $kind == "release" then ($c | keys_within(["origin","payloadDigest","reference","version"]) and has_all(["origin","reference","version"])
        and .origin == "release" and (.reference | type == "string") and (.version | tag) and ((.payloadDigest // "sha256:0000000000000000000000000000000000000000000000000000000000000000") | digest))
      elif $kind == "image" then ($c | keys_are(["origin","payloadDigest","reference","url","version"]) and .origin == "release" and (.reference | type == "string")
        and (.version | tag) and (.payloadDigest | type == "string" and test("^sha256:[0-9a-f]{64}$"))
        and (. as $n | .url | https_url and endswith("/blobs/sha256/" + ($n.payloadDigest | ltrimstr("sha256:")))))
      elif $kind == "resolved-version" then ($c | keys_are(["origin","version"])
        and (if $name == "os-image" then (.origin == "release" or .origin == "resolved" or .origin == "override") else (.origin == "resolved" or .origin == "override") end)
        and (.version | if $name == "os-image" then tag else plain_version end))
      elif $kind == "resolved-url" then ($c | keys_are(["origin","url"]) and (.origin == "resolved" or .origin == "override") and (.url | https_url))
      elif $kind == "declared-version" then ($c | keys_are(["origin","version"]) and (.origin == "declared" or .origin == "resolved" or .origin == "override") and (.version | plain_version))
      else false end))' "$plan" >/dev/null ||
  fail NVKR-E-UNSUPPORTED 'a component has fields, an origin or a value its kind does not allow: release components need origin release with a version and a reference, and may carry a payloadDigest (an override is refused on one), node images also a payloadDigest and a url that ends /blobs/sha256/ and the hex of that digest, bootloaders an https url, os-image a tag from the release, a resolved value or an override, and the other versions their own origin or an override' 13

# A target's test origin may name the component it came from, and that component must be one of the target's.
jq -e '.targets | all(.inputs as $in | ($in.testOrigin.component // null) as $named | $named == null or ($in.components | has($named)))' "$plan" >/dev/null ||
  fail NVKR-E-UNSUPPORTED "a target's testOrigin names a component the target does not list" 13

# 3. Every reference is pinned by digest, in the release's namespace, and names the product, not a metadata root.
jq -e --argjson known "$components" "$defs"'
  [.targets[].inputs.components | to_entries[] | select($known[.key] == "release" or $known[.key] == "image") | .value.reference] + [.release.reference]
  | all(ref)' "$plan" >/dev/null ||
  fail NVKR-E-UNPINNED-INPUT 'every reference, and release.reference, must be a registry reference pinned by @sha256 digest, not a tag' 49
jq -e --argjson known "$components" "$defs"'
  (.release.reference | path | .[:-1]) as $namespace
  | [.targets[].inputs.components | to_entries[] | select($known[.key] == "release" or $known[.key] == "image") | .value.reference | path]
  | all((.[:-1]) == $namespace and (.[-1] | test("^releases(-.*)?$") | not))' "$plan" >/dev/null ||
  fail NVKR-E-UNPINNED-INPUT 'every reference must be <namespace>/<output>@sha256:DIGEST in the namespace of release.reference, with <output> a release output (a releases-<output> repository is an internal metadata root, not the artifact)' 49

# 4. The plan describes the subject the dispatch named. A release component built at another version is not it.
off=$(jq -r --arg version "$subject_version" '
  [.targets[] | . as $t | $t.inputs.components | to_entries[]
   | select(.value.version != null and (.key == "controller" or .key == "capi-provisioned" or .key == "cli-amd64" or .key == "cli-arm64" or .key == "os-image"
            or .key == "os-image-amd64" or .key == "os-image-arm64")
            and .value.version != $version)
   | "\($t.id): \(.key) is \(.value.version)"] | join(", ")' "$plan")
[[ -z $off ]] || fail NVKR-E-VERIFY-FAILED "the plan does not describe $subject_version: $off" 22

# The tests the plan names are the ones the suite runs: the source they were checked out from is the harness
# commit, and the tag, the dispatch's version. A tag names the subject's tagged commit, so it is carried only
# when the harness is at that commit. A plan that takes its tests from another source describes another run.
elsewhere=$(jq -r --arg commit "$harness_commit" --arg version "$subject_version" --arg subject "$subject_commit" '
  [.targets[] | select(.inputs.testOrigin.commit != $commit
        or (((.inputs.testOrigin.tag // $version) | sub("^.*/"; "")) != $version)
        or ((.inputs.testOrigin | has("tag")) and $commit != $subject))
   | "\(.id): \(.inputs.testOrigin.commit) \(.inputs.testOrigin.tag // "")"] | join(", ")' "$plan")
[[ -z $elsewhere ]] || fail NVKR-E-VERIFY-FAILED "the plan's tests do not come from the harness at $harness_commit ($subject_version, subject $subject_commit): $elsewhere" 22

# 5. One manifest entry serves every target, so every target must name the same node image for a slot.
jq -e --argjson slots "$image_slots" '
  . as $p | $slots | all(. as $slot | [$p.targets[].inputs.components[$slot] | [.reference, .url, .payloadDigest, .version]] | unique | length == 1)' "$plan" >/dev/null ||
  fail NVKR-E-UNSUPPORTED 'the targets name different node images (reference, url, payload digest or version) for one slot, and one manifest entry serves them all' 13

# 6. The node image manifest: exact slots, HTTPS images, a source and a verification for each. With "-" the
# manifest is the plan's own release, fetched by the lane, and is derived from the plan that was just checked.
if [[ $outputs == - ]]; then
  derived=$(mktemp)
  trap 'rm -f -- "$derived"' EXIT
  jq -n --argjson slots "$image_slots" --slurpfile p "$plan" --arg run "$producer_run_id" --arg method "$node_image_check" '
    {schema: "nvkr.dev/hardware-e2e-outputs/v1", producerRunId: $run,
     outputs: ($slots | map({key: ., value: {
       source: {kind: "nvkr-release", version: $p[0].targets[0].inputs.components[.].version, reference: ("oci://" + $p[0].release.reference)},
       verification: {method: $method}}}) | from_entries)}' >"$derived"
  outputs=$derived
fi
jq -e -s 'length == 1 and (.[0] | type == "object")' "$outputs" >/dev/null 2>&1 ||
  fail NVKR-E-USAGE 'the node image manifest is not exactly one JSON object' 2
jq -e '.schema == "nvkr.dev/hardware-e2e-outputs/v1" and (.producerRunId | type == "string" and test("^[1-9][0-9]{0,19}$"))
  and (.outputs | type == "object")' "$outputs" >/dev/null ||
  fail NVKR-E-USAGE 'the node image manifest needs schema nvkr.dev/hardware-e2e-outputs/v1, a producerRunId and outputs' 2
unknown=$(jq -r --argjson slots "$image_slots" '.outputs | keys[] | select(. as $k | $slots | index($k) | not)' "$outputs")
[[ -z $unknown ]] || fail NVKR-E-UNSUPPORTED "the node image manifest names slots that are not node images: ${unknown//$'\n'/ }" 13
missing=$(jq -n -r --argjson slots "$image_slots" --slurpfile o "$outputs" '$slots[] | select(in($o[0].outputs) | not)')
[[ -z $missing ]] || fail NVKR-E-RELEASE-INCOMPLETE "the node image manifest lacks slots: ${missing//$'\n'/ }" 41
jq -e '.outputs | to_entries | all(.value | type == "object" and (keys | all(. as $k | ["sha256","source","url","verification"] | index($k) != null)))' "$outputs" >/dev/null ||
  fail NVKR-E-USAGE 'a node image entry holds only a source, a verification and, optionally, the url and sha256 a publication recorded' 2
# The plan supplies the location and the digest. An entry that repeats them is a publication's own record
# of where it put the object, and a difference means the two disagree about where the image is.
jq -e '.outputs | to_entries | all(.value | (has("url") | not) or (.url | test("^https://[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]+)?/[A-Za-z0-9._~%+=/-]+/blobs/sha256/[0-9a-f]{64}$")))' "$outputs" >/dev/null ||
  fail NVKR-E-ENGINE-CAPABILITY 'node images must be plain https URLs to a content-addressed blob (.../blobs/sha256/HEX): iPXE cannot pull an OCI artifact' 29
jq -e '.outputs | to_entries | all(.value | (has("sha256") | not) or (.sha256 | type == "string" and test("^[0-9a-f]{64}$")))' "$outputs" >/dev/null ||
  fail NVKR-E-UNPINNED-INPUT 'a node image sha256, when the entry names one, must be 64 lower-case hex digits' 49
jq -e '
  def source_ok: type == "object" and (keys == ["kind","reference","version"])
    and (.version | type == "string" and test("^v[0-9]+\\.[0-9]+\\.[0-9]+(-[0-9A-Za-z.]+)?$"))
    and (if .kind == "nvkr-release" then (.reference | type == "string" and test("^oci://[^[:space:]@]+@sha256:[0-9a-f]{64}$"))
         elif .kind == "ci-run" then (.reference | type == "string" and test("^https://[^[:space:]@]+$"))
         else false end);
  .outputs | to_entries | all(.value.source | source_ok)' "$outputs" >/dev/null ||
  fail NVKR-E-UNPINNED-INPUT 'node images must name their source: {kind: nvkr-release with an oci:// digest reference, or ci-run with an https reference; version: vX.Y.Z}' 49
jq -e '
  def whole: type == "number" and . >= 1 and . == floor;
  def verification_ok: type == "object" and (
    ((.method == "http-get" or .method == "s3-get") and (keys == ["method"]))
    or (.method == "s3-readback" and (keys == ["bytes","method","qcow2Version","run","virtualSizeBytes"])
        and (.run | type == "string" and test("^https://github\\.com/dsx-ai-factory/nvkr/actions/runs/[1-9][0-9]{0,19}(/attempts/[1-9][0-9]{0,5})?$"))
        and (.bytes | whole) and (.virtualSizeBytes | whole)
        and (.qcow2Version == 2 or .qcow2Version == 3)));
  .outputs | to_entries | all(.value.verification | verification_ok)' "$outputs" >/dev/null ||
  fail NVKR-E-UNPINNED-INPUT 'node images must name their verification: {method: http-get}, {method: s3-get} or {method: s3-readback, run: the https URL of a GitHub Actions run, bytes, qcow2Version: 2|3, virtualSizeBytes}' 49

# An image the release published is cited by the release's publication root. The plan's release is the
# one it came from, or the plan would describe one release and the node image another.
other=$(jq -n -r --slurpfile o "$outputs" --slurpfile p "$plan" '
  [$o[0].outputs | to_entries[] | select(.value.source.kind == "nvkr-release" and .value.source.reference != "oci://" + $p[0].release.reference) | .key] | join(", ")')
[[ -z $other ]] || fail NVKR-E-UNPINNED-INPUT "node images cite a release other than the plan's release.reference: $other" 49

disagree=$(jq -n -r --argjson slots "$image_slots" --slurpfile o "$outputs" --slurpfile p "$plan" '
  [$slots[] as $slot | $p[0].targets[0].inputs.components[$slot] as $c | $o[0].outputs[$slot] as $e
   | (if ($e | has("url")) and $e.url != $c.url then "\($slot) url \($e.url) is not the plan'"'"'s \($c.url)" else empty end),
     (if ($e | has("sha256")) and ("sha256:" + $e.sha256) != $c.payloadDigest then "\($slot) sha256 is not the plan'"'"'s payloadDigest" else empty end),
     (if $e.source.kind == "nvkr-release" and $e.source.version != $c.version then "\($slot) was built at \($e.source.version), not the plan'"'"'s \($c.version)" else empty end)]
  | join("; ")')
[[ -z $disagree ]] || fail NVKR-E-UNPINNED-INPUT "the node image manifest disagrees with the plan: $disagree" 49

# A node image built at another NVKE version than the subject is a combination no run has exercised.
skewed=$(jq -n -r --argjson slots "$image_slots" --slurpfile o "$outputs" --arg version "$subject_version" '
  [$slots[] | select($o[0].outputs[.].source.version != $version) | "\(.) is \($o[0].outputs[.].source.version)"] | join(", ")')
if [[ -n $skewed && $allow_skew != true ]]; then
  fail NVKR-E-UNSUPPORTED "node image version differs from the subject's $subject_version ($skewed); pass --allow-node-image-version-skew to run that combination anyway" 13
fi

# 7. Write what the later jobs read.
have=$(sha256_of "$plan")
record=$(jq -n --indent 2 --argjson slots "$image_slots" --slurpfile o "$outputs" --slurpfile p "$plan" \
  --arg sha "$have" --arg skewed "$skewed" --arg commit "$subject_commit" --arg version "$subject_version" '
  {
    schema: "nvkr.dev/hardware-e2e-substitutions/v1",
    subject: {commit: $commit, version: $version},
    plan: {sha256: $sha, release: $p[0].release.reference},
    producerRunId: $o[0].producerRunId,
    nodeImageVersionSkew: ($skewed != ""),
    overrides: ([$p[0].targets[] | . as $t | $t.inputs.components | to_entries[] | select(.value.origin == "override")
                 | {target: $t.id, component: .key}] | sort_by([.target, .component])),
    replaced: [$slots[] as $name | {
      slot: $name,
      from: $p[0].targets[0].inputs.components[$name].reference,
      to: $p[0].targets[0].inputs.components[$name].url,
      sha256: ($p[0].targets[0].inputs.components[$name].payloadDigest | ltrimstr("sha256:")),
      source: $o[0].outputs[$name].source,
      verification: ($o[0].outputs[$name].verification
        | if .method == "s3-readback" then (.bytes |= floor | .virtualSizeBytes |= floor) else . end)}]
  }')

# The harness's matrix and stream steps read a plan of combinations and streams. Each target is one stream
# in a combination of its own, so the harness derives the same values from it that it would from its own plan.
harness=$(jq -n --indent 2 --slurpfile p "$plan" --arg commit "$subject_commit" '
  def served($slot): $p[0].targets[0].inputs.components[$slot].url;
  {
    commit: $commit,
    combinations: [$p[0].targets[] | . as $t | $t.inputs as $in | $in.components as $c | $in.capabilities.arch as $arch | {
      id: $t.source.combination,
      components: [
        {name: "controller", version: $c.controller.version, versionStrategy: "commitDescribe"},
        {name: "cli", version: $c["cli-" + $arch].version},
        {name: "os-image", version: $c["os-image"].version},
        {name: "capi-provisioned", version: $c["capi-provisioned"].version}],
      dependencies: [
        {name: "cni-ovn", version: $c["cni-ovn"].version},
        {name: "os-image-bootloader-amd64", url: $c["os-image-bootloader-amd64"].url},
        {name: "os-image-bootloader-arm64", url: $c["os-image-bootloader-arm64"].url},
        {name: "cli-amd64", version: $c["cli-amd64"].version, url: ("oci://" + $c["cli-amd64"].reference)},
        {name: "cli-arm64", version: $c["cli-arm64"].version, url: ("oci://" + $c["cli-arm64"].reference)},
        {name: "kind", version: $c.kind.version},
        {name: "clusterctl", version: $c.clusterctl.version},
        {name: "nerdctl", version: $c.nerdctl.version}],
      streams: [{
        name: $in.testEnv,
        capabilities: $in.capabilities,
        parameters: (($in.testParams // {})
          | del(.testGridGroup)
          | with_entries(if .key == "tenantWorkers" or .key == "suiteTimeoutMinutes" then .value |= tonumber else . end)),
        dependencies: [
          {name: "kube", version: $c.kube.version},
          {name: "os-image-amd64", url: served("os-image-amd64")},
          {name: "os-image-arm64", url: served("os-image-arm64")}]
      }]
    }]
  }')

[[ ! -e $out && ! -L $out ]] || fail NVKR-E-IMMUTABLE-VIOLATION 'plan output must be fresh' 47
mkdir -m 700 "$out"
cp -- "$plan" "$out/plan.json"
printf '%s\n' "$harness" >"$out/harness-plan.json"
printf '%s\n' "$record" >"$out/substitutions.json"
printf 'nvkr: read %s targets from %s for %s (%s of %s node images are NVKR releases)\n' \
  "$(jq -r '.targets | length' "$plan")" "$out/plan.json" "$subject_version" \
  "$(jq -r '[.replaced[] | select(.source.kind == "nvkr-release")] | length' <<<"$record")" \
  "$(jq -r '.replaced | length' <<<"$record")"
