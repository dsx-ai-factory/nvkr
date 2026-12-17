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
scratch=$(mktemp -d "${TMPDIR:-/tmp}/nvkr-management-check.XXXXXXXX")
printf 'management check diagnostics: %s\n' "$scratch"
export KUBECONFIG=/dev/null
expect_failure() {
  local pattern=$1 label=$2
  shift 2
  if ( "$@" ) > "$scratch/negative.log" 2>&1; then fail "negative check was accepted: $label"; fi
  grep -Eq "$pattern" "$scratch/negative.log" || { cat "$scratch/negative.log" >&2; fail "unexpected failure: $label"; }
}
# Check the packaged defaults before any inventory binding can replace them.
seed_chart="$charts/seed-postgres.tgz"
[[ -f $seed_chart ]] || fail 'missing chart archive for seed-postgres'
seed_version=$(yq -er '.components."seed-postgresql-chart".sourceRecipe.commitVersion' "$catalog_root/nvke/registry.yaml")
helm show chart "$seed_chart" | yq -o=json '.' | jq -e --arg version "$seed_version" '
  .name == "postgresql" and .version == $version and ((.dependencies // []) == [])
' >/dev/null || fail "expected dependency-free postgresql $seed_version"
seed_parent=$(yq -er '.artifacts."seed-postgresql-image".imageParentDigest' "$catalog_root/runtime-dependencies/pins.lock.yaml")
seed_digest=$(helm show values "$seed_chart" --jsonpath '{.image.digest}')
[[ $seed_parent =~ ^sha256:[a-f0-9]{64}$ && $seed_digest == "$seed_parent" ]] ||
  fail 'seed PostgreSQL chart default differs from the locked seed-postgresql-image parent'
# Probe the packaged NVKE chart directly, without the site's Bitnami values.
# Distinct synthetic coordinates catch a chart that ignores either image override.
seed_probe_digest="sha256:$(printf '%064d' 1)"
helm template seed-postgres "$seed_chart" --namespace postgres \
  --set-string auth.existingSecret=seed-probe,image.repository=registry.invalid/seed,image.digest="$seed_probe_digest",image.tag= |
  yq -o=json -I=0 '.' | jq -s '.' > "$scratch/seed.json" ||
  fail 'cannot render or decode the seed PostgreSQL chart'
check_seed_render() {
  jq -e --arg image "registry.invalid/seed@$seed_probe_digest" '
    def only: if length == 1 then .[0] else error("expected exactly one match") end;
    def env($name): [.env[] | select(.name == $name)] | only;
    def tcp: .protocol == null or .protocol == "TCP";
    ([.[] | select(.kind == "Service")] | only) as $service |
    ($service.spec.ports | only) as $port |
    ([.[] | select(.kind == "Deployment")] | only) as $deployment |
    $deployment.spec.template.spec as $pod |
    all(.[]; .kind != "Secret" and .kind != "StatefulSet" and .kind != "PersistentVolumeClaim") and
    $service.metadata.namespace == "postgres" and $service.metadata.name == "postgres-postgresql" and
    ($port | .port == 5432 and .targetPort == "postgresql" and tcp) and
    $deployment.metadata.namespace == "postgres" and
    ($service.spec.selector | type == "object" and length > 0 and
      all(to_entries[]; $deployment.spec.template.metadata.labels[.key] == .value)) and
    ([$pod.volumes[] | select(.name == "data")] | only | . == {name:"data", emptyDir:{sizeLimit:"1Gi"}}) and
    ($pod.containers | only |
      .image == $image and
      ([.ports[] | select(.name == $port.targetPort)] | only | .containerPort == 5432 and tcp) and
      (env("POSTGRES_USER").valueFrom.secretKeyRef == {name:"seed-probe", key:"username"}) and
      (env("POSTGRES_PASSWORD").valueFrom.secretKeyRef == {name:"seed-probe", key:"password"}) and
      (env("PGDATA").value == "/var/lib/postgresql/data") and
      ([.volumeMounts[] | select(.name == "data")] | only |
        .mountPath == "/var/lib/postgresql/data" and (.readOnly == null or .readOnly == false)))
  ' "$1" >/dev/null || fail 'seed PostgreSQL render differs from the NVKE chart contract'
}
mutate_seed_render() {
  jq -e '
    def service_port: .[] | select(.kind == "Service") | .spec.ports[];
    def container: .[] | select(.kind == "Deployment") | .spec.template.spec.containers[];
    def pg_port: container | .ports[] | select(.name == "postgresql");
    def data_mount: container | .volumeMounts[] | select(.name == "data");
  '"$1" "$scratch/seed.json"
}
reject_seed_mutation() {
  mutate_seed_render "$2" > "$scratch/seed-negative.json"
  expect_failure 'seed PostgreSQL render differs' "$1" check_seed_render "$scratch/seed-negative.json"
}
# Check the real render first, then change one contract at a time on fresh copies.
check_seed_render "$scratch/seed.json"
mutate_seed_render '(service_port.protocol) = "TCP" | (pg_port.protocol) = "TCP" | (data_mount.readOnly) = false' \
  > "$scratch/seed-explicit.json"
check_seed_render "$scratch/seed-explicit.json"
mutate_seed_render 'del(service_port.protocol, pg_port.protocol, data_mount.readOnly)' > "$scratch/seed-defaults.json"
check_seed_render "$scratch/seed-defaults.json"
reject_seed_mutation 'renamed seed target and matching port' \
  '(service_port.targetPort) = "other" | (pg_port.name) = "other"'
reject_seed_mutation 'missing seed target port' 'del(service_port.targetPort)'
reject_seed_mutation 'UDP seed Service' '(service_port.protocol) = "UDP"'
reject_seed_mutation 'SCTP seed Service' '(service_port.protocol) = "SCTP"'
reject_seed_mutation 'unresolved seed port name' '(pg_port.name) = "other"'
reject_seed_mutation 'wrong seed container port' '(pg_port.containerPort) = 5433'
reject_seed_mutation 'UDP seed container' '(pg_port.protocol) = "UDP"'
reject_seed_mutation 'SCTP seed container' '(pg_port.protocol) = "SCTP"'
reject_seed_mutation 'read-only seed data' '(data_mount.readOnly) = true'
shopt -s nullglob
configs=("$root"/configs/*.yaml)
[[ ${#configs[@]} -gt 0 ]] || fail 'no supported management configs'
check_component_set() {
  cmp "$work/expected-components" "$1" || fail "$2 component set differs: $name"
}
check_component_images() {
  local component=$1 output=$2 options
  # Every component uses the same publication set. Only Temporal's three
  # chart-bound tags are exempt until https://github.com/dsx-ai-factory/nvkr/issues/644.
  options=()
  [[ $component != temporal ]] || options=(--allow-temporal-0.74.0-tags)
  bash "$script_dir/check-management-rendered-images.sh" ${options[@]+"${options[@]}"} "$work/data/artifacts/inventory.yaml" "$output"
}
check_crd_directory() {
  # Source comments can cover several YAML documents. Require every CRD to be
  # accounted for; unrecognized kind-line formatting must not evade this check.
  awk -v expected="$2" '
    /^# Source: / { source = $0 }
    /^kind: CustomResourceDefinition$/ {
      if (source !~ /\/crds\//) exit 1
      count++
    }
    END { if (count != expected) exit 1 }
  ' "$1" || fail 'CRD source-directory coverage differs'
}
normalize_render() {
  local source=$1 output=$2 index key
  yq -o=json -I=0 '.' "$source" | jq -s 'map(select(. != null))' > "$output"
  jq -r 'to_entries[] | select(.value.kind == "ConfigMap") | .key as $index |
    .value.data | keys[] | select(. == "manifest.yaml" or . == "config.yaml" or
      . == "server.conf" or . == "agent.conf" or . == "controller-manager-config.yaml" or
      . == "oidc-discovery-provider.conf") | [$index, .] | @tsv' "$output" > "$work/payloads.tsv"
  while IFS=$'\t' read -r index key; do
    jq -r --argjson index "$index" --arg key "$key" '.[$index].data[$key]' "$output" |
      yq -o=json -I=0 '.' | jq -s 'map(select(. != null))' > "$work/payload.json"
    jq --argjson index "$index" --arg key "$key" --slurpfile payload "$work/payload.json" \
      '.[$index].decoded[$key] = $payload[0]' "$output" > "$work/normalized.json"
    cp "$work/normalized.json" "$output"
  done < "$work/payloads.tsv"
}
check_render_contract() {
  jq -S --slurpfile inventory "$work/inventory.json" -f "$script_dir/management-render-contracts.jq" \
    "$1" > "$work/actual-contract.json" || fail 'cannot project rendered contract'
  cmp "$work/expected-contract.json" "$work/actual-contract.json" || fail 'rendered fixture contract differs'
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
  # Derive the allowed fixture repositories from the published output names,
  # not the inventory aliases. Neither native route may admit an upstream copy.
  yq -o=json -I=0 '.components' "$root/registry.yaml" |
    jq -e --slurpfile inventory "$work/inventory.json" '
      .["management-inventory-amd64"].materials as $outputs |
      ($outputs == .["management-inventory-arm64"].materials) and
      (($outputs | keys) == ($inventory[0].artifacts | map(.name) | sort)) and
      all($inventory[0].artifacts[] | select(.type == "image");
        .reference == ("oci://registry.invalid/images/" + $outputs[.name]))' >/dev/null ||
    fail 'fixture images must match the Release publication set'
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
    if [[ $component == controller ]]; then
      controller_cluster_values="$folder/cluster-values.yaml"
      controller_namespace=$namespace
      # The same patched archive must preserve the upstream default for callers
      # that omit tests.enabled. Remove our override before the control render.
      yq 'del(.tests)' "$values" > "$work/controller-default-test-values.yaml"
      controller_helm_args=(template "$component" "$charts/$component.tgz" --namespace "$controller_namespace"
        -f "$work/controller-default-test-values.yaml" -f "$controller_cluster_values"
        --set-string 'spiffe.controllerSubject=,spiffe.cweSubject=,spiffe.capiManagerSubject=,spiffe.capiKubeadmControlPlaneManagerSubject=,spiffe.capiKubeadmBootstrapManagerSubject=,spiffe.capdManagerSubject=')
      helm "${controller_helm_args[@]}" > "$work/controller-default-tests.yaml"
      normalize_render "$work/controller-default-tests.yaml" "$work/controller-defaults.json"
      # Values without tests.enabled must retain the default hook.
      for tests_override in 'tests=true' 'tests=false' 'tests[0]=legacy' 'tests.other=true'; do
        helm "${controller_helm_args[@]}" --set "$tests_override" > "$work/controller-scalar-tests.yaml"
        normalize_render "$work/controller-scalar-tests.yaml" "$work/controller-scalar-tests.json"
        cmp "$work/controller-defaults.json" "$work/controller-scalar-tests.json" || fail "$tests_override changed the default controller render"
      done
    fi
    rendered+=("$output")
  done
  for component in controller spire nktp; do
    normalize_render "$work/rendered/$component.yaml" "$work/$component.json"
  done
  jq -n --slurpfile controller "$work/controller.json" --slurpfile spire "$work/spire.json" \
    --slurpfile nktp "$work/nktp.json" --slurpfile defaults "$work/controller-defaults.json" \
    '{controller: $controller[0], spire: $spire[0], nktp: $nktp[0], controller_defaults: $defaults[0]}' > "$work/renders.json"
  jq -S '.' "$root/testdata/$name-render-contract.json" > "$work/expected-contract.json"
  check_render_contract "$work/renders.json"
  jq -ec 'if type == "array" and length > 0 and
    all(.[]; (keys == ["label", "mutation"]) and
      (.label | type == "string" and length > 0) and (.mutation | type == "string" and length > 0)) and
    (map(.label) | length == (unique | length)) then .[] else error("invalid negative cases") end' \
    "$root/testdata/render-negative-cases.json" > "$work/negative-cases.jsonl"
  while IFS= read -r test_case; do
    label=$(jq -r '.label' <<< "$test_case")
    mutation=$(jq -r '.mutation' <<< "$test_case")
    jq "$mutation" "$work/renders.json" > "$work/negative-renders.json"
    expect_failure 'rendered fixture contract differs' "$label" check_render_contract "$work/negative-renders.json"
  done < "$work/negative-cases.jsonl"
  # Probe a real Helm merge with a one-sided cluster-values override. Explicit
  # subjects are cleared only in this diagnostic render, so the chart exposes
  # the effective controller trust domain rather than the authored source value.
  cp "$controller_cluster_values" "$work/wrong-domain-values.yaml"
  yq -i '.spiffe.trustDomain = "other.example"' "$work/wrong-domain-values.yaml"
  helm "${controller_helm_args[@]}" -f "$work/wrong-domain-values.yaml" > "$work/wrong-domain-render.yaml"
  normalize_render "$work/wrong-domain-render.yaml" "$work/wrong-domain-render.json"
  jq --slurpfile defaults "$work/wrong-domain-render.json" '.controller_defaults = $defaults[0]' "$work/renders.json" > "$work/negative-renders.json"
  expect_failure 'rendered fixture contract differs' 'effective controller domain differs' check_render_contract "$work/negative-renders.json"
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
      expected_crds=$(jq '.names | length' <<< "$contract")
      check_crd_directory "$output" "$expected_crds"
      awk '/^kind: CustomResourceDefinition$/ && !changed { print "kind: \"CustomResourceDefinition\""; changed=1; next } { print }' "$output" > "$work/partial-crd-match.yaml"
      yq -o=json -I=0 '.' "$work/partial-crd-match.yaml" | jq -se --argjson count "$expected_crds" '[.[] | select(.kind == "CustomResourceDefinition")] | length == $count' >/dev/null
      expect_failure 'CRD source-directory coverage differs' 'partial CRD source match' check_crd_directory "$work/partial-crd-match.yaml" "$expected_crds"
    fi
  done
  # Keep the exact index digest but point the bundled collector back upstream.
  jq -e 'first(.[] | select(.kind == "OpenTelemetryCollector")) |
    .spec.image |= sub("^[^@]+"; "ghcr.io/open-telemetry/opentelemetry-collector-releases/opentelemetry-collector-k8s")' \
    "$work/nktp.json" > "$work/upstream-collector.yaml"
  expect_failure 'rendered image fields are not inventory-bound' 'upstream NKTP repository' check_component_images nktp "$work/upstream-collector.yaml"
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
