#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Offline fixture diagnostics. Native CI prepares tools/charts from catalog pins.
# These checks do not authenticate a Release or establish installation acceptance.
set -Eeuo pipefail
fail() { printf 'NVKR-E-INVALID-CATALOG: %s\n' "$*" >&2; exit 16; }
trap 'fail "management catalog check failed at line $LINENO"' ERR
[[ $# -ge 2 && $# -le 3 ]] || fail 'usage: check-management-catalog.sh AICR CHARTS_DIRECTORY [CATALOG_ROOT]'
script_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd -P)
aicr=$(cd -- "$(dirname -- "$1")" && printf '%s/%s' "$PWD" "$(basename -- "$1")")
charts=$(cd -- "$2" && pwd -P)
catalog_root=${3:-"$script_dir/../inputs/catalogs"}
catalog_root=$(cd -- "$catalog_root" && pwd -P)
root="$catalog_root/management-clusters"
for tool in helm jq yq sha256sum tar; do command -v "$tool" >/dev/null || fail "required tool is missing: $tool"; done
expected_version=$(yq -r '.pins."management-aicr".tag' "$root/pins.lock.yaml")
[[ $("$aicr" --version) == "aicr version ${expected_version#v} "* ]] || fail 'AICR release differs from the catalog pin'
expected_helm=$(yq -r '.pins.helm.tag' "$catalog_root/tools/pins.lock.yaml")
[[ $(helm version --template '{{.Version}}') == "$expected_helm" ]] || fail 'Helm release differs from the catalog pin'
bash "$script_dir/generate-management-image-values.sh" --check "$catalog_root"
scratch=$(mktemp -d "${TMPDIR:-/tmp}/nvkr-management-check.XXXXXXXX")
printf 'management check diagnostics: %s\n' "$scratch"
export KUBECONFIG=/dev/null
shopt -s nullglob
configs=("$root"/configs/*.yaml)
[[ ${#configs[@]} -gt 0 ]] || fail 'no supported management configs'
expect_failure() {
  local pattern=$1 label=$2
  shift 2
  if ( "$@" ) > "$scratch/negative.log" 2>&1; then fail "negative check was accepted: $label"; fi
  grep -Eq "$pattern" "$scratch/negative.log" || { cat "$scratch/negative.log" >&2; fail "unexpected failure: $label"; }
}
check_component_set() {
  cmp "$work/expected-components" "$1" || fail "$2 component set differs: $name"
}
check_component_images() {
  local component=$1 output=$2 inventory options
  inventory="$work/data/artifacts/inventory.yaml"
  [[ $component != nktp ]] || inventory="$work/data/components/nktp/pinned-images.yaml"
  options=()
  [[ $component != temporal ]] || options=(--allow-temporal-0.74.0-tags)
  bash "$script_dir/check-management-rendered-images.sh" ${options[@]+"${options[@]}"} "$inventory" "$output"
}
check_controller_auth_mount() {
  yq -o=json -I=0 '.' "$1" | jq -se '
    any(.[] | select(.kind == "Deployment"); .spec.template.spec as $pod |
      [$pod.volumes[] | select(.configMap.name == "nvke-auth-config" and (.configMap.optional // false) == false) | .name] as $volumes |
      any($pod.containers[]; .name == "nke-controller" and
        any(.env[]; .name == "AUTH_CONFIG_PATH" and .value == "/etc/nke/auth/auth.yaml") and
        any(.volumeMounts[]; .mountPath == "/etc/nke/auth" and (.name as $name | $volumes | index($name)) != null)))
  ' >/dev/null || fail 'controller must mount its required authentication configuration'
}
check_spiffe_subjects() {
  local trust_domain
  trust_domain=$(yq -r '.global.spire.trustDomain' "$work/data/components/spire/site-values.yaml")
  [[ $(yq -r '.spiffe.trustDomain' "$work/data/components/controller/site-values.yaml") == "$trust_domain" ]] || fail 'controller and SPIRE trust domains differ'
  yq -o=json -I=0 '.' "$work/rendered/spire.yaml" | jq -ser --arg domain "$trust_domain" '
    [.[] | select(.kind == "ClusterSPIFFEID" and (.metadata.name | endswith("-nvke-service")))] |
    if length != 1 then error("expected one service identity") else .[0].spec end |
    . as $spec |
    if .spiffeIDTemplate != "spiffe://{{.TrustDomain}}/nvke-service/{{.PodMeta.Namespace}}/{{.PodSpec.ServiceAccountName}}"
      then error("unexpected service identity template") else . end |
    [["nke-controller", "nke-controller"], ["capi-system", "capi-manager"],
     ["capi-kubeadm-control-plane-system", "capi-kubeadm-control-plane-manager"],
     ["capi-kubeadm-bootstrap-system", "capi-kubeadm-bootstrap-manager"], ["capd-system", "capd-manager"]][] |
    . as $identity |
    if any($spec.namespaceSelector.matchExpressions[]; .key == "kubernetes.io/metadata.name" and .operator == "In" and (.values | index($identity[0])) != null)
      then "spiffe://" + $domain + "/nvke-service/" + (join("/"))
      else error("service namespace is not selected") end
  ' | LC_ALL=C sort > "$work/issued-subjects" || fail 'invalid SPIRE service identity'
  yq -r 'select(.kind == "ConfigMap" and .data."manifest.yaml" != null) | .data."manifest.yaml"' "$1" |
    yq -o=json -I=0 '.' | jq -sr '[.[] | .subjects[]? | select(.kind == "User") | .name] | unique[]' |
    LC_ALL=C sort > "$work/tenant-subjects"
  cmp "$work/issued-subjects" "$work/tenant-subjects" || fail 'tenant RBAC subjects differ from issued SPIFFE identities'
}
for config in "${configs[@]}"; do
  name=$(basename "$config" .yaml)
  work="$scratch/$name"
  mkdir -p "$work/rendered"
  cp -R "$root/recipes" "$work/data"
  cp "$root/testdata/inventory.yaml" "$work/data/artifacts/inventory.yaml"
  # Source-built chart archives can have fresh packaging timestamps. Keep the
  # fixture's synthetic OCI subjects, but bind each render to its actual archive.
  yq -o=json -I=0 '.' "$work/data/artifacts/inventory.yaml" > "$work/inventory.json"
  yq -o=json -I=0 '.' "$work/data/artifacts/bindings.yaml" | jq -r '.charts | to_entries[] | [.key, .value.component] | @tsv' > "$work/chart-map.tsv"
  while IFS=$'\t' read -r artifact component; do
    chart="$charts/$component.tgz"
    [[ -f $chart ]] || fail "missing chart archive for $component"
    version=$(helm show chart "$chart" | yq -r '.version')
    expected=$(jq -r --arg name "$artifact" '.artifacts[] | select(.name == $name) | .version' "$work/inventory.json")
    [[ $version == "$expected" ]] || fail "chart version differs from fixture: $component"
    digest="sha256:$(sha256sum "$chart" | cut -d ' ' -f 1)"
    jq --arg name "$artifact" --arg digest "$digest" '(.artifacts[] | select(.name == $name) | .archiveDigest) = $digest' "$work/inventory.json" > "$work/updated.json"
    cp "$work/updated.json" "$work/inventory.json"
  done < "$work/chart-map.tsv"
  yq -o=yaml -P '.' "$work/inventory.json" > "$work/data/artifacts/inventory.yaml"
  bash "$script_dir/check-management-chart-versions.sh" "$work/data" "$work/data/artifacts/inventory.yaml"
  "$aicr" recipe --config "$config" --data "$work/data" --external-only --output "$work/recipe.yaml"
  # Each supported config currently selects the entire reviewed registry.
  yq -r '.components[].name' "$work/data/registry.yaml" | LC_ALL=C sort > "$work/expected-components"
  yq -r '.componentRefs[].name' "$work/recipe.yaml" | LC_ALL=C sort > "$work/resolved-components"
  check_component_set "$work/resolved-components" resolved
  bash "$script_dir/check-management-dynamic-paths.sh" "$config" "$work/data" "$work/recipe.yaml"
  (
    cd "$work"
    "$aicr" bundle --config "$config" --data "$work/data" --external-only --recipe "$work/recipe.yaml" --output "oci-layout:$work/layout"
  )
  # Verify the exact layer emitted into the OCI layout, not only the staging tree.
  manifest=$(jq -er 'if (.manifests | length) == 1 and (.manifests[0] | has("platform") | not) then .manifests[0].digest else error("bundle must have one architecture-neutral manifest") end' "$work/layout/index.json")
  [[ $manifest =~ ^sha256:[a-f0-9]{64}$ ]] || fail 'invalid OCI manifest digest'
  manifest_file="$work/layout/blobs/sha256/${manifest#sha256:}"
  printf '%s  %s\n' "${manifest#sha256:}" "$manifest_file" | sha256sum -c - >/dev/null
  layer=$(jq -er 'if (.layers | length) == 1 then .layers[0].digest else error("expected one bundle layer") end' "$manifest_file")
  [[ $layer =~ ^sha256:[a-f0-9]{64}$ ]] || fail 'invalid OCI layer digest'
  layer_file="$work/layout/blobs/sha256/${layer#sha256:}"
  printf '%s  %s\n' "${layer#sha256:}" "$layer_file" | sha256sum -c - >/dev/null
  mkdir "$work/verified"
  tar -xzf "$layer_file" -C "$work/verified"
  "$aicr" verify "$work/verified"
  : > "$work/bundled-components"
  for values in "$work"/verified/[0-9][0-9][0-9]-*/values.yaml; do
    folder=${values%/values.yaml}
    component=${folder##*/}
    printf '%s\n' "${component#???-}" >> "$work/bundled-components"
  done
  LC_ALL=C sort "$work/bundled-components" > "$work/sorted-bundled-components"
  check_component_set "$work/sorted-bundled-components" bundled
  rendered=()
  for values in "$work"/verified/[0-9][0-9][0-9]-*/values.yaml; do
    folder=${values%/values.yaml}
    component=${folder##*/}
    component=${component#???-}
    namespace=$(COMPONENT="$component" yq -r '.components[] | select(.name == strenv(COMPONENT)) | .helm.defaultNamespace' "$work/data/registry.yaml")
    output="$work/rendered/$component.yaml"
    # cluster-values.yaml restores exported fixture values for this render only.
    helm template "$component" "$charts/$component.tgz" --namespace "$namespace" --include-crds -f "$values" -f "$folder/cluster-values.yaml" > "$output"
    check_component_images "$component" "$output"
    if [[ $component == nktp ]]; then
      cluster_name=$(yq -r '.global.clusterName' "$work/data/components/nktp/site-values.yaml")
      yq -o=json -I=0 '.' "$output" | jq -se --arg cluster "$cluster_name" '
        [.. | objects | select(.name? == "K8S_CLUSTER_NAME")] as $env |
        ($env | length == 5 and all(.[]; .value == $cluster and .valueFrom == null)) and
        all(.[] | select(.kind == "OpenTelemetryCollector") | .spec.config.exporters | to_entries[];
          if (.key | startswith("otlp")) then
            (.key | startswith("otlp_grpc")) and (.value.endpoint | type == "string" and length > 0)
          else true end)' >/dev/null || fail 'NKTP cluster-name or exporter contract differs'
    fi
    if [[ $component == spire ]]; then
      yq -o=json -I=0 '.' "$output" | jq -se '
        [.[] | select(.kind == "Namespace") | .metadata.name] == ["spire-system"]
      ' >/dev/null || fail 'SPIRE must create only its system namespace'
    fi
    if [[ $component == controller ]]; then
      check_controller_auth_mount "$output"
      yq 'del(.spec.template.spec.containers[].volumeMounts[] | select(.mountPath == "/etc/nke/auth"))' "$output" > "$work/controller-without-auth-mount.yaml"
      expect_failure 'controller must mount' 'missing controller auth mount' check_controller_auth_mount "$work/controller-without-auth-mount.yaml"
      yq -r 'select(.kind == "ConfigMap" and .metadata.name == "nvke-controller-config") | .data."config.yaml"' "$output" |
        yq -e '.apiAuth.permissive == false' >/dev/null || fail 'controller authentication must not be permissive'
      yq -o=json -I=0 '.' "$output" | jq -se 'all(.[]; .metadata.annotations["helm.sh/hook"] != "test")' >/dev/null || fail 'controller test hook was not disabled'
      # The same patched archive must preserve the upstream default for callers
      # that omit tests.enabled. Remove our override before the control render.
      yq 'del(.tests)' "$values" > "$work/controller-default-test-values.yaml"
      helm template "$component" "$charts/$component.tgz" --namespace "$namespace" -f "$work/controller-default-test-values.yaml" -f "$folder/cluster-values.yaml" > "$work/controller-default-tests.yaml"
      yq -o=json -I=0 '.' "$work/controller-default-tests.yaml" | jq -se 'any(.[]; .kind == "Pod" and .metadata.annotations["helm.sh/hook"] == "test")' >/dev/null || fail 'controller patch changed the default test hook behavior'
    fi
    rendered+=("$output")
  done
  check_spiffe_subjects "$work/rendered/controller.yaml"
  sed 's@nvke-service/nke-controller/nke-controller@nvke-service/nke-controller@g' "$work/rendered/controller.yaml" > "$work/controller-old-subject.yaml"
  expect_failure 'tenant RBAC subjects differ' 'old controller subject path' check_spiffe_subjects "$work/controller-old-subject.yaml"
  [[ ${#rendered[@]} -gt 0 ]] || fail 'bundle has no rendered components'
  bash "$script_dir/check-management-crds.sh" "${rendered[@]}"
  # Check the reviewed CRD set and each chart's own retention mechanism.
  for output in "${rendered[@]}"; do
    component=$(basename "$output" .yaml)
    contract=$(COMPONENT="$component" yq -o=json -I=0 '.[strenv(COMPONENT)]' "$root/testdata/crd-contracts.yaml")
    yq -o=json -I=0 '.' "$output" | jq -s --argjson contract "$contract" -e '
      [.[] | select(.kind == "CustomResourceDefinition")] as $crds |
      ($contract | type == "object") and
      (($crds | map(.metadata.name) | sort) == ($contract.names | sort)) and
      (if $contract.retention == "keep-annotation" then
         all($crds[]; .metadata.annotations["helm.sh/resource-policy"] == "keep")
       elif $contract.retention == "none" then ($crds | length) == 0
       else $contract.retention == "crds-directory" end)' >/dev/null || fail "CRD contract differs: $component"
    if [[ $(jq -r '.retention' <<< "$contract") == crds-directory ]]; then
      # Helm emits a Source comment per file, possibly before a preserved YAML
      # separator. All documents in that file share its path. CRDs in crds/
      # are retained automatically; template CRDs are not.
      awk '
        /^# Source: / { source = $0 }
        /^kind: CustomResourceDefinition$/ {
          if (source !~ /\/crds\//) exit 1
          count++
        }
        END { if (count == 0) exit 1 }
      ' "$output" || fail "CRDs moved out of Helm crds directory: $component"
    fi
  done
  # An inventory alongside another chart must not grant NKTP's exception.
  cp "$work/data/components/nktp/pinned-images.yaml" "$work/data/components/controller/pinned-images.yaml"
  image=$(yq -r '[.artifacts[] | select(.type == "image")][0] | .reference + "@" + .manifestDigest' "$work/data/components/controller/pinned-images.yaml")
  image=${image#oci://}
  printf 'apiVersion: v1\nkind: Pod\nspec:\n  containers:\n  - name: negative\n    image: %s\n' "$image" > "$work/sidecar-only-image.yaml"
  expect_failure 'rendered image fields are not inventory-bound' 'non-NKTP sidecar inventory' check_component_images controller "$work/sidecar-only-image.yaml"
  sed '$d' "$work/resolved-components" > "$work/missing-component"
  expect_failure 'resolved component set differs' 'missing resolved component' check_component_set "$work/missing-component" resolved
  expect_failure 'CRD ownership conflict' 'duplicate CRD owner' bash "$script_dir/check-management-crds.sh" "${rendered[@]}" "$work/rendered/cert-manager.yaml"
  cp "$work/data/artifacts/inventory.yaml" "$work/wrong-version.yaml"
  yq -i '(.artifacts[] | select(.name == "postgresql") | .version) = "99.0.0"' "$work/wrong-version.yaml"
  expect_failure 'inventory chart version differs' 'wrong chart version' bash "$script_dir/check-management-chart-versions.sh" "$work/data" "$work/wrong-version.yaml"
  cp "$config" "$work/unsupported.yaml"
  yq -i '.spec.recipe.criteria.platform = "unsupported-provider"' "$work/unsupported.yaml"
  expect_failure '\[INVALID_REQUEST\] invalid platform type: unsupported-provider exitCode=2' 'unknown provider name' "$aicr" recipe --config "$work/unsupported.yaml" --data "$work/data" --external-only --output "$work/negative-recipe.yaml"
  cp -R "$work/data" "$work/missing-binding"
  yq -i 'del(.charts."capnico-chart", .images."capnico-controller")' "$work/missing-binding/artifacts/bindings.yaml"
  yq -i '.artifacts |= map(select(.name != "capnico-chart" and .name != "capnico-controller"))' "$work/missing-binding/artifacts/inventory.yaml"
  expect_failure 'artifact-coverage-required' 'selected component without bindings' "$aicr" recipe --config "$config" --data "$work/missing-binding" --external-only --output "$work/negative-recipe.yaml"
  cp -R "$work/data" "$work/invalid-binding"
  yq -i '.charts."unselected-chart" = {"component": "missing-component", "crdOwnership": "retain"}' "$work/invalid-binding/artifacts/bindings.yaml"
  expect_failure 'artifact-target-invalid: crdOwnership requires an external binding and external registry entry: missing-component exitCode=2' 'invalid whole-tree binding' "$aicr" recipe --config "$config" --data "$work/invalid-binding" --external-only --output "$work/negative-recipe.yaml"
  printf 'management catalog check passed: %s (%s/%s), fixture rendering only\n' "$name" "$(uname -s)" "$(uname -m)"
done
