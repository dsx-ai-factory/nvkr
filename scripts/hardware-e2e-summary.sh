#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Record what a hardware E2E run covered, and refuse a summary that claims more.
# The summary is a description of the run, not a verdict on it: it always says
# qualificationAuthority "none", and `assert` rejects any summary that adds a field
# or changes that value (ADR-18).
#
# The run is keyed by the validation plan's targets: a leg is one target, its evidence and its result
# are recorded under the target's id, and the summary says whether every target of the plan ran.
#
#   hardware-e2e-summary.sh leg DIR TARGET ARCH
#       Stamp when the leg for plan target TARGET started into DIR/leg.json. Set HARDWARE_E2E_NOW to an
#       RFC 3339 UTC time to fix the clock in tests.
#   hardware-e2e-summary.sh write OUT --stage STAGE --harness-commit SHA --orchestrator-commit SHA \
#       --orchestrator-run ID --plan PLAN --substitutions FILE --matrix FILE [--node-user USER] \
#       --node-image-check FILE [--node-image-check FILE ...] \
#       {--leg DIR [--leg DIR ...] | --legs-root DIR}
#       Build OUT (created fresh) from the validation plan, the substitution record the intake script
#       wrote for it, the matrix the run was dispatched with, one `hwe2e check-node-image` record per
#       node image and one directory per leg. The plan must be the one the substitution record digests,
#       and every dispatched entry must be a target of the plan on the architecture the plan gives it,
#       so a target the plan lacks can never stand in for one it has; a run that dispatched fewer
#       targets than the plan names is incomplete. Each node image record must name the exact URL and
#       sha256 the substitution record carries and the method it names. The summary says how the image
#       was checked, whether this run observed that (http-get and s3-get did; s3-readback repeats what a
#       publication run reported and this run did not see), what the check saw, where the image came
#       from and whether its NVKE version differs from the subject's, computed here and rechecked by
#       `assert`.
#       A leg directory holds leg.json, coverage.json (`hwe2e check-junit`) and staged.json
#       (hardware-e2e-stage-inputs.sh). Each leg's staged record must name its own target and the
#       controller, capi-provisioned and CLI references the plan's target names.
#       --legs-root DIR names the leg directories from where the workflow downloaded the legs' artifacts,
#       and cannot be combined with --leg. actions/download-artifact extracts one matching artifact
#       straight into DIR and several into one directory each, so DIR is itself the leg when it holds
#       leg.json and otherwise each of its directories, hidden ones included, is a leg. A DIR that holds
#       both, or neither, that is missing, empty or a symbolic link (with or without a trailing slash) is
#       refused, so a layout it does not know is never guessed at.
#       The summary must pass `assert` before it is written. --node-user is the login the suite was given
#       for the node image (empty is the harness's default for the OSS image); an image whose baked user
#       differs fails as a publickey rejection late in the run.
#   hardware-e2e-summary.sh assert FILE
#       Check FILE against the summary contract; the workflow runs this before the
#       run is allowed to pass.
#
# Exit codes: 0 ok, 2 usage, 13 malformed input, 22 contract violation, a dispatched target the plan
# does not name, a plan other than the one the substitution record digests, staged evidence for other
# artifacts than the plan's target, or a node image record that names other bytes, or another
# verification, than the substitution record, 29 missing tool, 41 a dispatched leg or a node image has
# no evidence, 47 output exists.
set -euo pipefail
umask 077

fail() { printf 'nvkr: [%s] %s\n' "$1" "$2" >&2; exit "$3"; }
usage() {
  fail NVKR-E-USAGE 'hardware-e2e-summary.sh {leg DIR TARGET ARCH | write OUT --stage S --harness-commit SHA --orchestrator-commit SHA --orchestrator-run ID --plan PLAN --substitutions FILE --matrix FILE [--node-user USER] --node-image-check FILE... {--leg DIR... | --legs-root DIR} | assert FILE}' 2
}
command -v jq >/dev/null || fail NVKR-E-ENGINE-CAPABILITY 'missing jq' 29

readonly STAGES='["provision","bootstrap","deployment","full"]'
readonly TARGET_RE='^e2e/[A-Za-z0-9._-]+$'
readonly TIME_RE='^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$'

sha256_of() {
  if command -v sha256sum >/dev/null; then sha256sum "$1" | cut -d' ' -f1
  elif command -v shasum >/dev/null; then shasum -a 256 "$1" | cut -d' ' -f1
  else fail NVKR-E-ENGINE-CAPABILITY 'missing sha256sum or shasum' 29; fi
}

regular() { [[ -f $1 && ! -L $1 ]] || fail NVKR-E-USAGE "not a regular file: $1" 2; }

# The summary contract. Every rule is evaluated even when an earlier one fails, and a
# malformed value fails its rule instead of aborting the check.
read -r -d '' contract <<'JQ' || true
def hex($n): type == "string" and test("^[0-9a-f]{" + ($n | tostring) + "}$");
def digits: type == "string" and test("^[1-9][0-9]{0,19}$");
def ts: type == "string" and test("^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$");
def keys_are($want): type == "object" and (keys == ($want | sort));
def pinned: type == "string" and test("^[^[:space:]@]+@sha256:[0-9a-f]{64}$");
def rule($message; test): try (if test then empty else $message end) catch $message;
. as $s
| [
    rule("not a JSON object"; type == "object"),
    rule("unexpected or missing top-level fields"; keys_are(["armStartedAfterAmd","complete","harness","legs","nodeImageVersionSkew","nodeImages","nodeUser","orchestrator","overrides","plan","plannedTargets","producer","qualificationAuthority","release","schema","stage","subject"])),
    rule("nodeUser must be empty or a plain account name"; .nodeUser | type == "string" and test("^([a-z_][a-z0-9_-]{0,31})?$")),
    rule("schema is not nvkr.dev/hardware-e2e-summary/v1"; .schema == "nvkr.dev/hardware-e2e-summary/v1"),
    rule("qualificationAuthority is not none"; .qualificationAuthority == "none"),
    rule("stage is not one of the harness stages"; .stage | IN($stages[])),
    rule("harness must name exactly a 40-hex commit"; .harness | keys_are(["commit"]) and (.commit | hex(40))),
    rule("subject must name a 40-hex commit and a version"; .subject | keys_are(["commit","version"]) and (.commit | hex(40)) and (.version | type == "string" and length > 0)),
    rule("orchestrator must name a 40-hex commit and a run id"; .orchestrator | keys_are(["commit","runId"]) and (.commit | hex(40)) and (.runId | digits)),
    rule("producer must name the run id of the run that published the node images"; .producer | keys_are(["runId"]) and (.runId | digits)),
    rule("release must name the Release's publication root, pinned by digest"; .release | keys_are(["reference"]) and (.reference | pinned)),
    rule("plan must carry the sha256 of the validation plan the legs ran"; .plan | keys_are(["sha256"]) and (.sha256 | hex(64))),
    rule("nodeImages must be nonempty https locations with a sha256"; .nodeImages | type == "array" and length > 0 and all(keys_are(["checked","sha256","slot","source","url"]) and (.sha256 | hex(64)) and (.slot | startswith("os-image-")) and (.url | test("^https://[^/@?#]+/[^?#]+$")))),
    rule("each node image slot must appear once"; ([.nodeImages[].slot] | length) == ([.nodeImages[].slot] | unique | length)),
    rule("every leg architecture must have its node image"; ([.legs[].arch] | unique | all(. as $a | $s.nodeImages | any(.slot == "os-image-\($a)")))),
    rule("each node image must name its source: a release digest or a CI run, and an NVKE version"; .nodeImages | all(.source | keys_are(["kind","reference","version"]) and (.version | test("^v[0-9]+\\.[0-9]+\\.[0-9]+(-[0-9A-Za-z.]+)?$")) and (if .kind == "nvkr-release" then (.reference | test("^oci://[^[:space:]@]+@sha256:[0-9a-f]{64}$")) elif .kind == "ci-run" then (.reference | test("^https://[^[:space:]@]+$")) else false end))),
    rule("each node image must record how it was checked, whether this run observed that, and what the check saw"; .nodeImages | all(.checked | type == "object" and (.bytes | type == "number" and . >= 1 and . == floor) and (.qcow2Version == 2 or .qcow2Version == 3) and (.virtualSizeBytes | type == "number" and . >= 1 and . == floor) and (if .method == "http-get" then (keys_are(["bytes","method","observedByThisRun","qcow2Version","rangeSupported","virtualSizeBytes"]) and .observedByThisRun == true and (.rangeSupported | type == "boolean")) elif .method == "s3-get" then (keys_are(["bytes","method","observedByThisRun","qcow2Version","virtualSizeBytes"]) and .observedByThisRun == true) elif .method == "s3-readback" then (keys_are(["bytes","method","observedByThisRun","qcow2Version","run","virtualSizeBytes"]) and .observedByThisRun == false and (.run | type == "string" and test("^https://github\\.com/[A-Za-z0-9._-]+/[A-Za-z0-9._-]+/actions/runs/[1-9][0-9]{0,19}(/attempts/[1-9][0-9]{0,5})?$"))) else false end))),
    rule("nodeImageVersionSkew must say whether any node image version differs from the subject version"; (.nodeImageVersionSkew | type == "boolean") and .nodeImageVersionSkew == ([.nodeImages[].source.version] | any(. != $s.subject.version))),
    rule("overrides must list, sorted and once, the plan components a person supplied for this run"; .overrides | type == "array" and all(keys_are(["component","target"]) and (.target | type == "string" and test("^e2e/[A-Za-z0-9._-]+$")) and (.component | type == "string" and test("^[a-z0-9-]+$"))) and . == (sort_by([.target, .component]) | unique)),
    rule("plannedTargets must be at least 1"; .plannedTargets | type == "number" and . >= 1 and . == floor),
    rule("legs must be nonempty with exactly the leg fields"; .legs | type == "array" and length > 0 and all(keys_are(["arch","coverage","staged","startedAt","target"]) and (.startedAt | ts) and (.arch == "amd64" or .arch == "arm64") and (.target | type == "string" and test("^e2e/[A-Za-z0-9._-]+$")))),
    rule("legs must be ordered by start time"; [.legs[].startedAt] == ([.legs[].startedAt] | sort)),
    rule("a target appears in more than one leg"; ([.legs[].target] | length) == ([.legs[].target] | unique | length)),
    rule("every leg coverage must match the summary stage and be complete exactly at the full stage"; .legs | all(.coverage | keys_are(["categories","complete","dryRunSha256","labelFilter","passed","reportSha256","schema","selected","specsInSuite","stage","tenantLabel"]) and .schema == "nvkr.dev/hardware-e2e-coverage/v1" and .stage == $s.stage and .complete == ($s.stage == "full") and .selected >= 1 and .passed >= 1 and (if .complete then .passed == .selected else true end))),
    rule("every leg coverage must count its groups, the groups must add up to the totals, and each group the stage registers must be selected and, at the full stage, passed"; .legs | all(.coverage as $c | $c.categories | (type == "object" and keys == ["provisioning","site-checks","tenant"] and all(.[]; keys_are(["passed","selected"]) and (.selected | type == "number" and . >= 0 and . == floor) and (.passed | type == "number" and . >= 0 and . == floor) and .passed <= .selected) and ([.[].selected] | add) == $c.selected and ([.[].passed] | add) == $c.passed and (if $c.complete then all(.[]; .passed == .selected) else true end) and (({"provision":["provisioning"],"bootstrap":["provisioning"],"deployment":["provisioning","site-checks"],"full":["provisioning","site-checks","tenant"]}[$s.stage]) as $need | $need != null and ($need | all(. as $g | $c.categories[$g].selected >= 1)))))),
    rule("every leg must record what it staged, by digest, and what is not NVKR-built"; .legs | all(.staged | keys_are(["cliVersionCheck","controllerVersionCheck","files","notNvkrBuilt","pulledByDigest"]) and (.controllerVersionCheck == "matched" or .controllerVersionCheck == "not-determined") and (.cliVersionCheck == "matched" or .cliVersionCheck == "not-determined") and (.files | type == "object" and length > 0 and all(.[]; hex(64))) and (.pulledByDigest | type == "object" and length == 3 and all(.[]; pinned)) and (.notNvkrBuilt | type == "array" and all(type == "string")))),
    rule("every leg must record the hash of the controller, capi-provisioned and profiles archives and of the nvkectl of its own architecture"; .legs | all(. as $l | .staged.files | keys == (["controller.tar","capi-provisioned.tar","profiles.tar","nvkectl-linux-\($l.arch)"] | sort))),
    rule("every leg must have pulled the controller, capi-provisioned and the CLI of its own architecture"; .legs | all(. as $l | .staged.pulledByDigest | keys == (["controller","capi-provisioned","cli-\($l.arch)"] | sort))),
    rule("every leg must say that the deploy path, the imager EFI and the site profiles are not NVKR-built"; .legs | all((["deploy-path","imager-efi","site-profiles"] - .staged.notNvkrBuilt) == [])),
    rule("a node image whose source is not an NVKR release must be named as not NVKR-built, and an NVKR release must not be"; .legs | all(. as $leg | ($s.nodeImages | map(select(.slot == "os-image-\($leg.arch)")) | first) as $img | (($img.source.kind == "nvkr-release") == (($leg.staged.notNvkrBuilt | any(. == "node-image")) | not)))),
    rule("armStartedAfterAmd must be true and match the leg start times"; (([.legs[] | select(.arch == "amd64") | .startedAt] | max) as $amd | ([.legs[] | select(.arch == "arm64") | .startedAt] | min) as $arm | (if $amd == null or $arm == null then true else $amd < $arm end) as $computed | .armStartedAfterAmd == true and $computed == true)),
    rule("complete must be true exactly for a full-stage run whose legs cover every planned target"; .complete == (.stage == "full" and (.legs | length) == .plannedTargets and (.legs | all(.coverage.complete))))
  ] | .[]
JQ

check_summary() { # check_summary JSON-TEXT
  local problems
  # An empty file or a second document would evaluate no rule, and so pass.
  jq -e -s 'length == 1' <<<"$1" >/dev/null 2>&1 ||
    fail NVKR-E-VERIFY-FAILED 'the summary is not exactly one JSON document' 22
  problems=$(jq -r --argjson stages "$STAGES" "$contract" <<<"$1" 2>&1) ||
    fail NVKR-E-VERIFY-FAILED "the summary could not be evaluated: $problems" 22
  [[ -z $problems ]] || fail NVKR-E-VERIFY-FAILED "summary contract violated: ${problems//$'\n'/; }" 22
}

timestamp() {
  local now=${HARDWARE_E2E_NOW:-}
  [[ -n $now ]] || now=$(date -u +%Y-%m-%dT%H:%M:%SZ)
  [[ $now =~ $TIME_RE ]] || fail NVKR-E-USAGE "HARDWARE_E2E_NOW is not an RFC 3339 UTC time: $now" 2
  printf '%s' "$now"
}

create() { # create PATH CONTENT: write a new file, never replacing one
  [[ ! -e $1 && ! -L $1 ]] || fail NVKR-E-IMMUTABLE-VIOLATION "refusing to replace $1" 47
  (set -o noclobber; printf '%s\n' "$2" >"$1") || fail NVKR-E-IMMUTABLE-VIOLATION "could not create $1" 47
}

# one_object FILE WHAT: the file is exactly one JSON object. jq reads a stream, and `jq -e` answers for the
# last document, so a file with a second document could pass a check while the writer reads the first.
one_object() {
  jq -e -s 'length == 1 and (.[0] | type == "object")' "$1" >/dev/null 2>&1 ||
    fail NVKR-E-UNSUPPORTED "$2 is not exactly one JSON object: $1" 13
}

cmd_leg() {
  [[ $# == 3 ]] || usage
  local dir=$1 target=$2 arch=$3
  [[ -d $dir && ! -L $dir ]] || fail NVKR-E-USAGE "leg directory does not exist: $dir" 2
  [[ $target =~ $TARGET_RE ]] || fail NVKR-E-UNSUPPORTED "not a plan target id: $target" 13
  [[ $arch == amd64 || $arch == arm64 ]] || fail NVKR-E-UNSUPPORTED "unsupported architecture: $arch" 13
  local started
  started=$(timestamp)
  create "$dir/leg.json" "$(jq -n -S --indent 2 --arg t "$target" --arg a "$arch" --arg s "$started" \
    '{schema: "nvkr.dev/hardware-e2e-leg/v1", target: $t, arch: $a, startedAt: $s}')"
}

# add_legs_under ROOT appends the leg directories under ROOT to legs, which cmd_write declares. One artifact
# downloaded by pattern lands in ROOT itself, several land in a directory each, so a run of one target, the
# usual hardware run, has no directory to find. A ROOT that holds a leg and directories, or neither, is
# refused: the leg directories are checked for their records afterwards.
add_legs_under() {
  local root=$1 candidate found=()
  [[ -n $root ]] || fail NVKR-E-USAGE '--legs-root needs a path' 2
  # A trailing slash makes the link test below look through the link, so the slashes go first. The filesystem
  # root keeps its one.
  while [[ $root == */ && $root != / ]]; do root=${root%/}; done
  [[ ! -L $root ]] || fail NVKR-E-USAGE "legs root is a symbolic link: $root" 2
  [[ -d $root ]] || fail NVKR-E-USAGE "legs root does not exist: $root" 2
  # The scan sets the glob options it depends on and puts the caller's back, because the environment can
  # hand a shell its options (BASHOPTS): dotglob takes in names that begin with a dot, which this scan must
  # see once each, and nullglob or failglob change what a pattern that matches nothing does. With dotglob a
  # glob still leaves out . and .., and what it matches is checked to be a directory.
  local restore
  restore=$(shopt -p dotglob nullglob failglob) || true
  shopt -s dotglob
  shopt -u nullglob failglob
  for candidate in "$root"/*/; do
    [[ -d $candidate ]] && found+=("${candidate%/}")
  done
  eval "$restore"
  if [[ -e $root/leg.json || -L $root/leg.json ]]; then
    [[ ${#found[@]} -eq 0 ]] || fail NVKR-E-USAGE "legs root holds a leg and directories, and which are legs is not guessed: $root" 2
    legs+=("$root")
    return
  fi
  [[ ${#found[@]} -gt 0 ]] || fail NVKR-E-USAGE "legs root holds no leg: $root" 2
  legs+=("${found[@]}")
}

cmd_write() {
  [[ $# -ge 1 ]] || usage
  local out=$1 stage='' harness='' orch_commit='' orch_run='' plan='' subs='' matrix='' node_user='' legs=() legs_root='' legs_root_given='' node_checks=()
  shift
  while [[ $# -gt 0 ]]; do
    [[ $# -ge 2 ]] || fail NVKR-E-USAGE "$1 needs a value" 2
    case $1 in
      --stage) stage=$2 ;;
      --harness-commit) harness=$2 ;;
      --orchestrator-commit) orch_commit=$2 ;;
      --orchestrator-run) orch_run=$2 ;;
      --plan) plan=$2 ;;
      --substitutions) subs=$2 ;;
      --matrix) matrix=$2 ;;
      --node-user) node_user=$2 ;;
      --node-image-check) node_checks+=("$2") ;;
      --leg) legs+=("$2") ;;
      --legs-root)
        # Whether it was given is tracked apart from its value, so an empty value is still a given option.
        [[ -z $legs_root_given ]] || fail NVKR-E-USAGE '--legs-root is given once' 2
        legs_root_given=1
        legs_root=$2 ;;
      *) fail NVKR-E-USAGE "unknown argument: $1" 2 ;;
    esac
    shift 2
  done
  if [[ -n $legs_root_given ]]; then
    [[ ${#legs[@]} -eq 0 ]] || fail NVKR-E-USAGE '--legs-root and --leg cannot be combined' 2
    add_legs_under "$legs_root"
  fi
  [[ -n $stage && -n $harness && -n $orch_commit && -n $orch_run && -n $plan && -n $subs && -n $matrix && ${#node_checks[@]} -gt 0 && ${#legs[@]} -gt 0 ]] || usage
  [[ ! -e $out && ! -L $out ]] || fail NVKR-E-IMMUTABLE-VIOLATION "refusing to replace $out" 47
  regular "$plan"; regular "$subs"; regular "$matrix"
  one_object "$subs" 'the substitution record'; one_object "$matrix" 'the matrix'

  jq -e '.schema == "nvkr.dev/hardware-e2e-substitutions/v1"' "$subs" >/dev/null ||
    fail NVKR-E-UNSUPPORTED 'substitution record has an unsupported schema' 13
  # The record digests the plan the intake script read. A plan edited since then would carry targets the
  # legs did not run.
  local plan_sha
  plan_sha=$(sha256_of "$plan")
  jq -e --arg sha "$plan_sha" '.plan.sha256 == $sha' "$subs" >/dev/null ||
    fail NVKR-E-VERIFY-FAILED 'the plan is not the one the substitution record digests' 22
  one_object "$plan" 'the plan'
  jq -e '(.include | type == "array") and (.include | length > 0)' "$matrix" >/dev/null ||
    fail NVKR-E-UNSUPPORTED 'the matrix names no targets' 13

  # Every dispatched entry must be a target of the plan, on the architecture the plan gives it. Without
  # this a matrix that names a target the plan lacks would pass the checks below with equal counts, and the
  # target the plan does name would have no evidence.
  local foreign
  foreign=$(jq -n -r --slurpfile p "$plan" --slurpfile m "$matrix" '
    [$p[0].targets[] | {target: .id, arch: .inputs.capabilities.arch}] as $planned
    | [$m[0].include[] as $e
        | select([$planned[] | select(. == {target: $e.target, arch: $e.arch})] | length != 1)
        | "\($e.target // "none")"] | join(", ")') ||
    fail NVKR-E-UNSUPPORTED 'the plan could not be read for its targets' 13
  [[ -z $foreign ]] || fail NVKR-E-VERIFY-FAILED "the matrix names targets the plan does not: $foreign" 22

  # The substitution record carries the node images the plan names, and the checks below are matched to the
  # record. A record that names another image than every target of the plan would carry another image's
  # verification under this plan's digest.
  local astray
  astray=$(jq -n -r --slurpfile p "$plan" --slurpfile s "$subs" '
    [$s[0].replaced[] | select(.slot | startswith("os-image-")) | . as $r
      | select([$p[0].targets[].inputs.components[$r.slot]
                | select(. == null or .url != $r.to or (.payloadDigest | ltrimstr("sha256:")) != $r.sha256)] | length > 0)
      | .slot] | join(", ")') ||
    fail NVKR-E-UNSUPPORTED 'the substitution record could not be read for its node images' 13
  [[ -z $astray ]] || fail NVKR-E-VERIFY-FAILED "the substitution record names another node image than the plan's for: $astray" 22

  # One check record per node image, naming the exact URL and bytes the substitution record carries.
  local node_images=() check node_array mismatch absent
  for check in "${node_checks[@]}"; do
    regular "$check"
    one_object "$check" 'a node image check'
    node_images+=("$(jq -n -e --slurpfile c "$check" --slurpfile s "$subs" '
      $c[0] as $chk
      | select($chk.schema == "nvkr.dev/hardware-e2e-node-image-check/v1")
      | select((($chk.method == "http-get" or $chk.method == "s3-get") and $chk.observedByThisRun == true)
               or ($chk.method == "s3-readback" and $chk.observedByThisRun == false))
      | [$s[0].replaced[] | select(.slot == $chk.slot and (.slot | startswith("os-image-")))] as $named
      | select($named | length == 1)
      | $named[0] as $n
      | {slot: $n.slot, url: $n.to, sha256: $n.sha256, source: $n.source, urlChecked: $chk.url, sha256Checked: $chk.sha256,
         agrees: ($n.verification.method == $chk.method
                  and (if $chk.method == "s3-readback"
                       then ($n.verification.run == $chk.run and $n.verification.bytes == $chk.bytes
                             and $n.verification.qcow2Version == $chk.qcow2.version
                             and $n.verification.virtualSizeBytes == $chk.qcow2.virtualSizeBytes)
                       else true end)),
         checked: (if $chk.method == "http-get" then
                     {method: "http-get", observedByThisRun: true, bytes: $chk.bytes, qcow2Version: $chk.qcow2.version,
                      rangeSupported: $chk.rangeSupported, virtualSizeBytes: $chk.qcow2.virtualSizeBytes}
                   elif $chk.method == "s3-get" then
                     {method: "s3-get", observedByThisRun: true, bytes: $chk.bytes, qcow2Version: $chk.qcow2.version,
                      virtualSizeBytes: $chk.qcow2.virtualSizeBytes}
                   elif $chk.method == "s3-readback" then
                     {method: "s3-readback", observedByThisRun: false, run: $chk.run, bytes: $chk.bytes,
                      qcow2Version: $chk.qcow2.version, virtualSizeBytes: $chk.qcow2.virtualSizeBytes}
                   else error("unknown node image check method") end)}')") ||
      fail NVKR-E-UNSUPPORTED "node image check $check has an unsupported schema or method, an observation flag that does not fit its method (http-get and s3-get were observed by this run, s3-readback was not), or names a slot the substitution record does not carry" 13
  done
  node_array=$(printf '%s\n' "${node_images[@]}" | jq -s -c 'sort_by(.slot)')
  mismatch=$(jq -n -r --argjson n "$node_array" '[$n[] | select(.url != .urlChecked or .sha256 != .sha256Checked) | .slot] | join(", ")')
  [[ -z $mismatch ]] || fail NVKR-E-VERIFY-FAILED "node image check names other bytes than the substitution record for: $mismatch" 22
  mismatch=$(jq -n -r --argjson n "$node_array" '[$n[] | select(.agrees | not) | .slot] | join(", ")')
  [[ -z $mismatch ]] || fail NVKR-E-VERIFY-FAILED "node image check disagrees with the verification the substitution record names for: $mismatch" 22
  absent=$(jq -n -r --argjson n "$node_array" --slurpfile s "$subs" '
    [$s[0].replaced[] | select(.slot | startswith("os-image-")) | .slot | select(. as $slot | [$n[] | select(.slot == $slot)] | length != 1)] | join(", ")')
  [[ -z $absent ]] || fail NVKR-E-RELEASE-INCOMPLETE "node image slots without exactly one check: $absent" 41

  local built=() dir stale part
  for dir in "${legs[@]}"; do
    [[ -d $dir && ! -L $dir ]] || fail NVKR-E-USAGE "leg directory does not exist: $dir" 2
    for part in leg coverage staged; do regular "$dir/$part.json"; one_object "$dir/$part.json" "the leg's $part record"; done
    # The coverage record names the dry run it compared the run with, and the leg keeps that dry run. A coverage
    # record taken from another leg names another report, or the same one only if the two legs selected the same.
    regular "$dir/dry-run.junit.xml"
    jq -e --arg sha "$(sha256_of "$dir/dry-run.junit.xml")" '.dryRunSha256 == $sha' "$dir/coverage.json" >/dev/null ||
      fail NVKR-E-VERIFY-FAILED "the coverage in $dir does not name the dry run the leg kept" 22
    built+=("$(jq -n -e --slurpfile l "$dir/leg.json" --slurpfile c "$dir/coverage.json" --slurpfile s "$dir/staged.json" '
      $l[0] as $leg | $c[0] as $cov | $s[0] as $st
      | select($leg.schema == "nvkr.dev/hardware-e2e-leg/v1"
          and $cov.schema == "nvkr.dev/hardware-e2e-coverage/v1"
          and $st.schema == "nvkr.dev/hardware-e2e-staged/v1"
          and $st.arch == $leg.arch
          and $st.target == $leg.target)
      | {target: $leg.target, arch: $leg.arch, startedAt: $leg.startedAt,
         coverage: $cov, staged: ($st | {cliVersionCheck, controllerVersionCheck, files, notNvkrBuilt, pulledByDigest})}')") ||
      fail NVKR-E-UNSUPPORTED "leg evidence in $dir has an unsupported schema, mixes architectures, or was staged for another target than the leg ran" 13
    # What was staged must be what the plan's target names: a staged record from another run or target
    # passes every other check, and its archive hashes would be reported as evidence for this one.
    stale=$(jq -n -r --slurpfile st "$dir/staged.json" --slurpfile p "$plan" '
      $st[0] as $staged
      | ([$p[0].targets[] | select(.id == $staged.target)] | first) as $t
      | ["controller", "capi-provisioned", "cli-\($staged.arch)"] as $slots
      | def named($slot): $t.inputs.components[$slot].reference;
        [$slots[] | select($staged.pulledByDigest[.] == null or $staged.pulledByDigest[.] != named(.))] as $differ
      | (if ($staged.pulledByDigest | type) == "object" and ($staged.pulledByDigest | keys) != ($slots | sort)
         then ["the set of pulled references"] else [] end) + $differ | join(", ")') ||
      fail NVKR-E-UNSUPPORTED "staged evidence in $dir has no readable pulledByDigest or names no target of the plan" 13
    [[ -z $stale ]] || fail NVKR-E-VERIFY-FAILED "staged evidence in $dir names other artifacts than the plan's target for: $stale" 22
  done
  local leg_array
  leg_array=$(printf '%s\n' "${built[@]}" | jq -s -c 'sort_by(.startedAt, .arch, .target)')

  # Every dispatched leg must have evidence, on the architecture it was dispatched for.
  local shortfall
  shortfall=$(jq -n -r --argjson legs "$leg_array" --slurpfile m "$matrix" '
    [$m[0].include[] as $e
      | select([$legs[] | select(.target == $e.target and .arch == $e.arch)] | length != 1)
      | $e.target] | join(", ")')
  [[ -z $shortfall ]] || fail NVKR-E-RELEASE-INCOMPLETE "no evidence for dispatched legs: $shortfall" 41
  local extra
  extra=$(jq -n -r --argjson legs "$leg_array" --slurpfile m "$matrix" '
    [$legs[] | . as $l | select([$m[0].include[] | select(.target == $l.target)] | length == 0) | .target] | join(", ")')
  [[ -z $extra ]] || fail NVKR-E-UNSUPPORTED "evidence for legs that were not dispatched: $extra" 13

  local summary
  summary=$(jq -n -S --indent 2 --arg stage "$stage" --arg harness "$harness" --arg oc "$orch_commit" --arg orun "$orch_run" \
    --arg nodeuser "$node_user" --arg plansha "$plan_sha" --argjson legs "$leg_array" --argjson nodes "$node_array" \
    --slurpfile p "$plan" --slurpfile s "$subs" '
    $s[0] as $sub
    | {
        schema: "nvkr.dev/hardware-e2e-summary/v1",
        qualificationAuthority: "none",
        stage: $stage,
        nodeUser: $nodeuser,
        harness: {commit: $harness},
        subject: $sub.subject,
        orchestrator: {commit: $oc, runId: $orun},
        producer: {runId: $sub.producerRunId},
        release: {reference: $sub.plan.release},
        plan: {sha256: $plansha},
        plannedTargets: ($p[0].targets | length),
        nodeImages: ([$nodes[] | {slot, url, sha256, source, checked}] | sort_by(.slot)),
        nodeImageVersionSkew: $sub.nodeImageVersionSkew,
        overrides: $sub.overrides,
        legs: $legs,
        armStartedAfterAmd: (([$legs[] | select(.arch == "amd64") | .startedAt] | max) as $amd
          | ([$legs[] | select(.arch == "arm64") | .startedAt] | min) as $arm
          | if $amd == null or $arm == null then true else $amd < $arm end),
        complete: ($stage == "full" and ($legs | length) == ($p[0].targets | length)
          and ($legs | all(.coverage.complete)))
      }') || fail NVKR-E-UNSUPPORTED 'the summary could not be assembled from its inputs' 13

  check_summary "$summary"
  create "$out" "$summary"
  printf 'nvkr: wrote %s (stage %s, %s legs, qualificationAuthority none)\n' "$out" "$stage" "${#legs[@]}"
}

cmd_assert() {
  [[ $# == 1 ]] || usage
  regular "$1"
  local text
  text=$(<"$1")
  check_summary "$text"
  printf 'nvkr: summary ok: qualificationAuthority none, stage %s, %s legs\n' \
    "$(jq -r .stage <<<"$text")" "$(jq -r '.legs | length' <<<"$text")"
}

[[ $# -ge 1 ]] || usage
command=$1
shift
case $command in
  leg) cmd_leg "$@" ;;
  write) cmd_write "$@" ;;
  assert) cmd_assert "$@" ;;
  *) usage ;;
esac
