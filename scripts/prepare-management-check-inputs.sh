#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Prepare diagnostic chart archives, not publishable NVKR outputs. Production
# recipes use the catalog's authenticated inventory and Run-built runtime.
set -Eeuo pipefail
fail() { printf 'NVKR-E-INVALID-CATALOG: %s\n' "$*" >&2; exit 16; }
trap 'fail "management catalog check failed at line $LINENO"' ERR
[[ $# -ge 1 && $# -le 3 ]] || fail 'usage: prepare-management-check-inputs.sh EMPTY_OUTPUT_DIRECTORY [CATALOG_ROOT] [AICR_PIN]'
[[ $(uname -s) == Linux ]] || fail 'native management CI checks require Linux'
case $(uname -m) in x86_64) arch=amd64 ;; aarch64|arm64) arch=arm64 ;; *) fail 'unsupported native architecture' ;; esac
for tool in jq yq curl git sha256sum tar timeout patch mktemp; do command -v "$tool" >/dev/null || fail "required tool is missing: $tool"; done
script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
# shellcheck source=scripts/ci-retry-fetch.sh
source "$script_dir/ci-retry-fetch.sh"
catalog_root=${2:-"$script_dir/../inputs/catalogs"}
catalog_root=$(cd -- "$catalog_root" && pwd -P)
[[ ! -e $1 || ( -d $1 && -z $(ls -A "$1") ) ]] || fail 'output directory must be empty'
mkdir -p "$1"
out=$(cd -- "$1" && pwd -P)
mkdir -p "$out/bin" "$out/charts" "$out/sources" "$out/downloads"
export KUBECONFIG=/dev/null GIT_TERMINAL_PROMPT=0 GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1 GIT_LFS_SKIP_SMUDGE=1
export HELM_REPOSITORY_CONFIG="$out/helm-repositories.yaml" HELM_REPOSITORY_CACHE="$out/helm-cache"
fetch() { curl --fail --location --retry 2 --max-time 120 --output "$2" "$1"; }
check_hash() {
  [[ $1 =~ ^sha256:[a-f0-9]{64}$ ]] || fail 'invalid declared SHA-256 digest'
  printf '%s  %s\n' "${1#sha256:}" "$2" | sha256sum -c - >/dev/null || fail "digest mismatch: $2"
}
fetch_tool() {
  local name=$1 catalog=$2 source=$3 pin url member
  pin=$(SOURCE="$source" PLATFORM="linux/$arch" yq -o=json -I=0 '.pins[strenv(SOURCE)].tools | map(select(.platform == strenv(PLATFORM)))' "$catalog_root/$catalog/pins.lock.yaml" | jq -ce 'if length == 1 then .[0] else error("expected one native executable pin") end')
  url=$(jq -r '.url' <<< "$pin")
  member=$(jq -r '.executablePath' <<< "$pin")
  [[ $url == https://* && $member != /* && $member != *..* && $member =~ ^[a-zA-Z0-9_./-]+$ ]] || fail 'unsafe tool archive selection'
  [[ $(jq -r '.format' <<< "$pin") == tar-gzip ]] || fail 'unsupported tool archive format'
  fetch "$url" "$out/downloads/$name.tgz"
  check_hash "$(jq -r '.archiveDigest' <<< "$pin")" "$out/downloads/$name.tgz"
  mkdir "$out/downloads/$name"
  tar --no-same-owner -xzf "$out/downloads/$name.tgz" -C "$out/downloads/$name" "$member"
  [[ -f $out/downloads/$name/$member && ! -L $out/downloads/$name/$member ]] || fail 'tool archive did not contain a regular executable'
  check_hash "$(jq -r '.executableDigest' <<< "$pin")" "$out/downloads/$name/$member"
  cp "$out/downloads/$name/$member" "$out/bin/$name"
  chmod 700 "$out/bin/$name"
  printf 'verified native tool: %s linux/%s %s\n' "$name" "$arch" "$(jq -r '.executableDigest' <<< "$pin")"
}
fetch_tool aicr management-clusters "${3:-management-aicr}"
fetch_tool helm tools helm
export PATH="$out/bin:$PATH"
for pair in 'postgres postgresql-chart' 'spire spire-chart' 'spire-crds spire-crds-chart' 'temporal temporal-chart' 'cert-manager cert-manager-chart'; do
  read -r component producer <<< "$pair"
  pin=$(PRODUCER="$producer" yq -o=json -I=0 '.artifacts[strenv(PRODUCER)]' "$catalog_root/nvke/pins.lock.yaml")
  jq -e '.digests.amd64 == .digests.arm64 and (.digests.amd64 | type == "string")' <<< "$pin" >/dev/null || fail 'chart archive pins must match across native platforms'
  tag=$(jq -r '.tag' <<< "$pin")
  repository=$(jq -r '.chart.repository // ""' <<< "$pin")
  if [[ $repository == oci://* ]]; then
    chart_name=$(jq -r '.chart.name' <<< "$pin")
    retry_fetch once "$producer" timeout --kill-after=10s 180s helm pull "$repository/$chart_name" --version "$tag" --destination "$out/downloads" || exit $?
    cp "$out/downloads/$chart_name-$tag.tgz" "$out/charts/$component.tgz"
  else
    url=$(jq -r '.url // ""' <<< "$pin")
    if [[ -z $url ]]; then
      url=$(PRODUCER="$producer" yq -r '.components[strenv(PRODUCER)].prebuilt.url' "$catalog_root/nvke/registry.yaml")
      url=${url//'{{.Tag}}'/$tag}
    fi
    [[ $url == https://* && $url != *'{{'* ]] || fail 'unsupported chart acquisition URL'
    fetch "$url" "$out/charts/$component.tgz"
  fi
  check_hash "$(jq -r '.digests.amd64' <<< "$pin")" "$out/charts/$component.tgz"
done

# Give fetch and lazy checkout one budget. Monitor Git directly so a shell
# exiting on TERM cannot prevent timeout from escalating to KILL.
timed_git() {
  local remaining=$(( $1 - SECONDS ))
  shift
  (( remaining > 0 )) || return 124
  # Only the selected directory belongs on the substitution pipe. Keep Git
  # descendants from holding it open after the monitored process exits.
  LC_ALL=C timeout --kill-after=10s "${remaining}s" git "$@" >/dev/null
}
fetch_git_tree() (
  local dir deadline=$((SECONDS + 180))
  dir=$(mktemp -d "$1.XXXXXXXX") || return 1
  cd "$dir" || return 1
  git init -q &&
    git remote add origin "$2" &&
    git config remote.origin.promisor true &&
    git config remote.origin.partialclonefilter blob:none &&
    timed_git "$deadline" fetch -q --filter=blob:none --depth 1 origin "$3" &&
    timed_git "$deadline" sparse-checkout set --cone "${@:4}" &&
    timed_git "$deadline" -c core.hooksPath=/dev/null checkout -q --detach FETCH_HEAD &&
    printf '%s\n' "$dir"
)
fetch_source() {
  local catalog=$1 source=$2 source_registry=$3
  shift 3
  local repo commit tree prefix tag
  repo=$(SOURCE="$source" yq -r '.sources[strenv(SOURCE)].repo' "$catalog_root/$source_registry")
  commit=$(SOURCE="$source" yq -r '.pins[strenv(SOURCE)].commit' "$catalog_root/$catalog/pins.lock.yaml")
  tree=$(SOURCE="$source" yq -r '.pins[strenv(SOURCE)].treeHash' "$catalog_root/$catalog/pins.lock.yaml")
  tag=$(SOURCE="$source" yq -r '.pins[strenv(SOURCE)].tag' "$catalog_root/$catalog/pins.lock.yaml")
  prefix=$(SOURCE="$source" yq -r '.sources[strenv(SOURCE)].tagPrefix // ""' "$catalog_root/$source_registry")
  [[ $repo == https://github.com/* && $commit =~ ^[a-f0-9]{40}$ && $tree =~ ^[a-f0-9]{40}$ ]] || fail 'invalid chart source identity'
  # Bash 3.2 inherits ERR inside substitutions even on the left of ||.
  source_dir=$(trap - ERR; retry_fetch git "$source" fetch_git_tree "$out/sources/$source" "$repo" "$commit" "$@") || exit $?
  [[ $(git -C "$source_dir" rev-parse 'HEAD^{tree}') == "$tree" ]] || fail 'source tree differs from lock'
  if [[ $source == nvke-provisioned-provider ]]; then
    [[ $tag == "$commit" && -z $prefix ]] || fail 'expected the reviewed NVKE commit pin'
    # Each chart at this commit owns its own packaging version.
    unset source_version
  else
    source_version=${tag#"$prefix"}
    source_version=${source_version#v}
    [[ $source_version =~ ^[0-9]+\.[0-9]+\.[0-9]+([+-][a-zA-Z0-9.-]+)?$ ]] || fail 'diagnostic chart preparation requires an exact version'
  fi
  source_tag=$tag
  printf 'verified chart source: %s %s %s\n' "$source" "$commit" "$tree"
}
package_chart() {
  local component=$1 path=$2
  timeout --kill-after=10s 120s helm package "$path" --version "$source_version" --app-version "$source_tag" --destination "$out/downloads"
  local chart_name
  chart_name=$(yq -r '.name' "$path/Chart.yaml")
  cp "$out/downloads/$chart_name-$source_version.tgz" "$out/charts/$component.tgz"
}
fetch_source capnico capnico shared/capnico.yaml chart
[[ $(yq '.dependencies // [] | length' "$source_dir/chart/Chart.yaml") == 0 ]] || fail 'new CAPNICo chart dependencies require review'
package_chart capnico "$source_dir/chart"
apply_chart_patches() {
  local name digest
  yq -o=json -I=0 '.' "$catalog_root/nvke/registry.yaml" |
    jq -er --arg producer "$1" '.components[$producer].patches[] | [.name, .sha256] | @tsv' > "$out/patches.tsv"
  while IFS=$'\t' read -r name digest; do
    [[ $name != /* && $name != *..* ]] || fail 'unsafe catalog patch path'
    check_hash "$digest" "$catalog_root/nvke/$name"
    patch --batch --fuzz=0 -p1 -d "$source_dir" < "$catalog_root/nvke/$name"
  done < "$out/patches.tsv"
}
fetch_source nvke nvke-helm nvke/registry.yaml controller/deploy/charts/controller
apply_chart_patches nvke-controller-chart
[[ $(yq '.dependencies // [] | length' "$source_dir/controller/deploy/charts/controller/Chart.yaml") == 0 ]] || fail 'new controller chart dependencies require review'
package_chart controller "$source_dir/controller/deploy/charts/controller"
fetch_source nvke nvke-provisioned-provider nvke/registry.yaml controller/deploy/charts/postgresql \
  cluster-api-provider-provisioned/deploy/chart cluster-api-provider-provisioned/config cluster-api-provider-provisioned/hack
provider="$source_dir/cluster-api-provider-provisioned"
provider_version=$(yq -er '.components."cluster-api-provider-provisioned-chart".sourceRecipe.commitVersion' "$catalog_root/nvke/registry.yaml")
[[ $provider_version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ &&
   $(yq -r '.name' "$provider/deploy/chart/Chart.yaml") == cluster-api-provider-provisioned &&
   $(yq '.dependencies // [] | length' "$provider/deploy/chart/Chart.yaml") == 0 ]] || fail 'unexpected provisioned provider chart'
# The upstream packager stages CRDs, RBAC and the manager from config/.
CHART_VERSION="$provider_version" CHART_APP_VERSION="$source_tag" \
  timeout --kill-after=10s 120s bash "$provider/hack/package-chart.sh" "$out/downloads"
cp "$out/downloads/cluster-api-provider-provisioned-$provider_version.tgz" "$out/charts/provisioned.tgz"
seed_chart="$source_dir/controller/deploy/charts/postgresql"
seed_version=$(yq -er '.components."seed-postgresql-chart".sourceRecipe.commitVersion' "$catalog_root/nvke/registry.yaml")
[[ $seed_version =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || fail 'expected an exact seed PostgreSQL commitVersion'
[[ $(yq -r '.name' "$seed_chart/Chart.yaml") == postgresql &&
   $(yq -r '.version' "$seed_chart/Chart.yaml") == "$seed_version" ]] || fail 'seed PostgreSQL chart differs from commitVersion'
[[ $(yq '.dependencies // [] | length' "$seed_chart/Chart.yaml") == 0 &&
   ! -e $seed_chart/Chart.lock && ! -e $seed_chart/charts ]] || fail 'new seed PostgreSQL chart dependencies require review'
# Preserve the upstream version and appVersion, including on commit-only pins.
timeout --kill-after=10s 120s helm package "$seed_chart" --destination "$out/downloads"
cp "$out/downloads/postgresql-$seed_version.tgz" "$out/charts/seed-postgres.tgz"
fetch_nktp_dependencies() (
  local dir
  dir=$(mktemp -d "$1/dependencies.XXXXXXXX") || return 1
  cd "$dir" &&
    cp -R "$1/nktp" "$1/nvcb" . &&
    timeout --kill-after=10s 180s helm dependency build nktp --skip-refresh >&3 &&
    printf '%s\n' "$dir"
)
fetch_source nvke management-nktp nvke/registry.yaml nktp nvcb/chart
index=0
while IFS= read -r repository; do
  [[ $repository == https://* ]] || fail 'unsupported remote chart repository'
  retry_fetch once "$repository" timeout --kill-after=10s 120s helm repo add "management-$index" "$repository" || exit $?
  index=$((index + 1))
done < <(yq -o=json -I=0 '.' "$source_dir/nktp/Chart.lock" | jq -r '[.dependencies[].repository | select(startswith("file://") | not)] | unique[]')
(
  cd "$source_dir"
  sha256sum nktp/Chart.yaml nktp/Chart.lock > "$out/nktp-input-checksums.txt"
)
source_dir=$(trap - ERR; retry_fetch helm 'management-nktp dependencies' fetch_nktp_dependencies "$source_dir" 3>&2) || exit $?
(
  cd "$source_dir"
  sha256sum -c "$out/nktp-input-checksums.txt"
  # Reuse the remote archive checks owned by the production vendor command.
  yq -r '.sources."management-nktp".vendorCommand[2]' "$catalog_root/nvke/registry.yaml" | grep -Eo '[0-9a-f]{64}  nktp/charts/[A-Za-z0-9._-]+\.tgz' > "$out/nktp-dependency-checksums.txt"
  yq -o=json -I=0 '.' nktp/Chart.lock | jq -r '.dependencies[] | select(.repository | startswith("file://") | not) | "nktp/charts/" + .name + "-" + .version + ".tgz"' | LC_ALL=C sort > "$out/nktp-remote-archives.txt"
  awk '{ print $2 }' "$out/nktp-dependency-checksums.txt" | LC_ALL=C sort > "$out/nktp-checked-archives.txt"
  cmp "$out/nktp-remote-archives.txt" "$out/nktp-checked-archives.txt" || fail 'vendor checks do not cover exactly the locked remote charts'
  yq -o=json -I=0 '.' nktp/Chart.lock | jq -r '.dependencies[] | "nktp/charts/" + .name + "-" + .version + ".tgz"' | LC_ALL=C sort > "$out/nktp-locked-archives.txt"
  printf '%s\n' nktp/charts/*.tgz | LC_ALL=C sort > "$out/nktp-vendored-archives.txt"
  cmp "$out/nktp-locked-archives.txt" "$out/nktp-vendored-archives.txt" || fail 'vendored archives differ from the lock'
  sha256sum -c "$out/nktp-dependency-checksums.txt"
  for chart in metrics-server opentelemetry-kube-stack prometheus-node-exporter; do
    archives=(nktp/charts/"$chart"-*.tgz)
    [[ ${#archives[@]} == 1 ]] || fail "ambiguous chart archive: $chart"
    tar --no-same-owner -xzf "${archives[0]}" -C nktp/charts "$chart"
    mv "${archives[0]}" "$out/downloads/"
  done
)
apply_chart_patches management-nktp-chart
package_chart nktp "$source_dir/nktp"
sha256sum "$out/charts/"*.tgz > "$out/chart-checksums.txt"
printf 'prepared management check inputs: %s (linux/%s)\n' "$out" "$arch"
