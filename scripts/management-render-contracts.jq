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
def hooks:
  [.[] | select(.metadata.annotations["helm.sh/hook"] != null) |
    identity + {hook: .metadata.annotations["helm.sh/hook"]}] | ordered;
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
  # A chart-wide tests/ ignore rule can silently drop the unpacked operator's hooks.
  nktpTestHooks: (.nktp | hooks | map(select(.hook == "test"))),
  nktp: [.nktp[] | select(.kind == "OpenTelemetryCollector") | identity + {
    clusterEnv: (.spec.env | cluster_env),
    exporters: (.spec.config | exporters),
    sidecars: [.spec.initContainers[]? | {
      name,
      clusterEnv: (.env | cluster_env),
      exporters: [.args[]? | select(startswith("--config=yaml:")) | ltrimstr("--config=yaml:") | fromjson | exporters]
    }]
  }] | ordered
}
