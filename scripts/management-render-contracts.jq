# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Preserve resource identity, cardinality and ownership in fixture comparisons.
# Sorting only removes document order; it never deduplicates records.
def identity: {apiVersion, kind, name: .metadata.name, namespace: .metadata.namespace};
def ordered: sort_by(.kind, .namespace, .name);
def configs($key):
  [.[] | select(.kind == "ConfigMap" and (.data | has($key))) |
    identity + {documents: .decoded[$key]}] | ordered;
def namespaces: [.[] | select(.kind == "Namespace") | identity] | ordered;
def hook: identity + {hook: .metadata.annotations["helm.sh/hook"]};
def hooks: [.[] | select(.metadata.annotations["helm.sh/hook"] != null) | hook] | ordered;
def auth:
  [.[] | select(.kind == "Deployment") | identity + {
    serviceAccount: .spec.template.spec.serviceAccountName,
    volumes: .spec.template.spec.volumes,
    containers: [.spec.template.spec.containers[] | {
      name,
      env: [.env[]? | select(.name == "AUTH_CONFIG_PATH" or .name == "PERMISSIVE_MODE" or .name == "CONTROLLER_CONFIG_PATH")],
      # All mounts are retained: another mount must not hide the auth directory.
      volumeMounts
    }]
  }] | ordered;
def cluster_env: [.[]? | select(.name == "K8S_CLUSTER_NAME")];
def exporters: .exporters | map_values(.endpoint);
# Only project site overrides on receivers used by the intended pipeline.
def active_receiver($pipeline; $receiver; settings):
  .spec.config as $config |
  $config.service.pipelines[$pipeline].receivers | select(type == "array") |
  .[] | select(. == $receiver) |
  {pipeline: $pipeline, receiver: ., settings: ($config.receivers[.] | settings)};
def receiver_overrides:
  if .metadata.name == "nktp-daemonset" then
    {receiverOverrides: [active_receiver("logs"; "file_log/kube-api-audit"; {include: .include})]}
  elif .metadata.name == "nktp-large-target-metrics" then
    {receiverOverrides: [active_receiver("metrics"; "prometheus"; {body_size_limit: .config.global.body_size_limit})]}
  else {} end;
# Resolve exact rendered references back to inventory names. Keep arrays so
# missing or repeated operator flags cannot match a single expected binding.
def image_args($flag; $images):
  [.args[]? | select(. == $flag or startswith($flag + "=")) | $images[ltrimstr($flag + "=")]];
($inventory[0].artifacts | map(select(.type == "image")) |
  INDEX((.reference | ltrimstr("oci://")) + "@" + .manifestDigest) | map_values(.name)) as $images |
{
  controller: {
    namespaces: (.controller | namespaces),
    authentication: (.controller | auth),
    settings: (.controller | configs("config.yaml") | map(.documents |= map({apiAuth, apiAuthz, rbacConfigMapName, managementNamespace}))),
    tenantRBAC: (.controller | configs("manifest.yaml") | map(.documents |= (map(identity + {roleRef, subjects, rules}) | ordered))),
    hooks: (.controller | hooks)
  },
  # Clearing only explicit subjects in a second Helm render exposes the chart's
  # effective trust domain after cluster-values.yaml. No source-value merge is
  # used to approximate Helm's behavior.
  controllerDefaults: {
    tenantRBAC: (.controller_defaults | configs("manifest.yaml") | map(.documents |= (map(identity + {roleRef, subjects, rules}) | ordered))),
    hooks: (.controller_defaults | hooks)
  },
  spire: {
    namespaces: (.spire | namespaces),
    identities: ([.spire[] | select(.kind == "ClusterSPIFFEID") | identity + {spec}] | ordered),
    server: (.spire | configs("server.conf") | map(.documents |= map(.server | {trust_domain, admin_ids}))),
    agent: (.spire | configs("agent.conf") | map(.documents |= map(.agent | {trust_domain}))),
    manager: (.spire | configs("controller-manager-config.yaml") | map(.documents |= map({trustDomain, className, watchClassless, filterByClassName}))),
    oidc: (.spire | configs("oidc-discovery-provider.conf") | map(.documents |= map(.workload_api | {trust_domain})))
  },
  nktpOperatorImages: [.nktp[] | select(.kind == "Deployment" and .metadata.name == "nktp-operator") |
    identity as $id | .spec.template.spec.containers[] | select(.name == "manager") | $id + {
      image: $images[.image],
      collector: image_args("--collector-image"; $images),
      targetAllocator: image_args("--target-allocator-image"; $images)
    }],
  # A chart-wide tests/ ignore rule can silently drop the unpacked operator's hooks.
  nktpTestHooks: [.nktp[] | select(.metadata.annotations["helm.sh/hook"] == "test") |
    hook + {images: [.spec.containers[] | $images[.image]]}] | ordered,
  nktp: [.nktp[] | select(.kind == "OpenTelemetryCollector") | identity + {
    image: $images[.spec.image],
    targetAllocatorImage: (if .spec.targetAllocator then $images[.spec.targetAllocator.image] else null end),
    clusterEnv: (.spec.env | cluster_env),
    exporters: (.spec.config | exporters),
    sidecars: [.spec.initContainers[]? | {
      name,
      image: $images[.image],
      clusterEnv: (.env | cluster_env),
      exporters: [.args[]? | select(startswith("--config=yaml:")) | ltrimstr("--config=yaml:") | fromjson | exporters]
    }]
  } + receiver_overrides] | ordered
}
