# Management-cluster recipe catalog

This catalog declares the `seed-provisioned` and `site-capnico` Helm configs and pins AICR v1.5.0 for
native Linux AMD64 and ARM64. The released executable is an input; its execution
toolchain must be built inside the Run.

`management-aicr-runtime` declares that internal OCI producer for both Linux
architectures. It builds the static `/nvkr-runtime` launcher from a pinned NVKR
source revision with the pinned BuildKit builder and Go construction image.
Definitions must select its native platform as an internal tool and recipe
producers must select that tool through `toolchainTool`. No published runtime
image is an execution prerequisite.

Both roles extend `nvke-core` and select Helm content with `--external-only`.
`nvke-seed` uses the `provider-provisioned` mixin and NVKE PostgreSQL.
`nvke-site` uses `provider-capnico`, Bitnami PostgreSQL and NKTP. The shared
controller, SPIRE and Temporal values bind images in one place. Seed overrides
disable site monitoring, tracing, SPIRE OIDC discovery and NICo controllers.
The `management-inventory`, `<config>-recipe` and `<config>` producers
support both native platforms. The output platform
selects the exact executable from the shared `management-aicr` pin set.
Recipe and bundle producers select `management-runtime`; the containing
Definition binds that name to `management-aicr-runtime` on the same platform.
Producer names remain unchanged in Release membership and content identity.
Inventory material names refer to sibling output names.

Management NKTP uses the
`management-nktp-chart` producer and the eight `management-nktp-*-image` producers
in the NVKE catalog, pinned independently to 0.4.0. Bind their sibling outputs as
`management-nktp` and `management-nktp-*-image`. Release and demo NKTP is the
NGC 0.4.0 chart that NVKE `v0.25.0-rc.6` installs.

The resulting OCI bundle has no platform field. Its image references use
two-platform indexes; choosing a native resolver does not narrow those indexes.
Recipe and bundle producers consume captured catalog files and staged inventory.
Standalone AICR callers must stage a matching inventory at
`recipes/artifacts/inventory.yaml` before resolving either config. Include all
chart and image bindings, even those only selected by the other role.

## Config checks

On native Linux, run `make management-catalog-check`. It verifies the pinned
AICR and Helm archive and executable hashes, checks out pinned chart sources,
checks vendor archives and renders every config against fixture inventory.
Merge Gate runs the same target on AMD64 and ARM64 when catalog content, bound
chart pins, tool pins or check scripts change.

To use already prepared diagnostic inputs on another host:

```sh
make management-catalog-check MANAGEMENT_AICR=/absolute/path/aicr \
  MANAGEMENT_CHARTS=/absolute/path/charts
```

The chart directory contains `COMPONENT.tgz` for each component in
`recipes/registry.yaml`, including `seed-postgres.tgz` and `provisioned.tgz`.
Before checking any catalog config, the script renders `seed-postgres.tgz` with
a synthetic image reference and Secret name, without site values. It checks the
Service and its target port, Secret keys, image, writable `PGDATA` mount and
default `emptyDir`. A second render with persistence enabled checks the claim,
that `PGDATA` is its mount point, and the init scripts that create the seed
databases.
Use AICR v1.5.0 and Helm v4.2.4; both versions are checked.
Only the prepared Linux path verifies archive and executable hashes. The check resolves,
bundles and verifies the exact OCI layer, then checks chart versions, binding
coverage, dynamic paths, rendered images and each chart's CRD contract. The
resolved recipe and bundle must contain exactly the components for that role.
The check compares chart coordinates and versions with the inventory and
rejects extra payloads such as vendored charts. Negative cases exercise invalid
versions, mismatched roles and providers, missing and invalid bindings, a site
image on the seed provider and conflicting CRD ownership.

`testdata/site-capnico-render-contract.json` records the reviewed fixture's
resource identities, tenant roles and bindings, SPIRE selectors and effective
configuration, authentication projection, and collector settings. The seed
shares the identity and authentication checks but expects no OIDC discovery
or NKTP resources. The check compares these structures without deduplicating them. A second controller
render clears explicit subjects so Helm exposes the effective trust domain
after applying `cluster-values.yaml`. Negative cases mutate individual contracts,
including a one-sided domain override through Helm. Update the fixture only
when the corresponding pinned-chart behavior has been reviewed; it is not
a description of arbitrary operator-supplied values.

Fixture inventory has synthetic OCI identities. Chart archive hashes are filled
from the supplied diagnostic archives before rendering. These checks establish
neither signed Release membership nor installation acceptance. Native CI
resolver runs and production Run evidence must be recorded separately.
The scripts print their temporary diagnostic directories and retain them for
failure analysis.
CI discards runner scratch after the job; local callers manage retained diagnostics.

## Seed PostgreSQL

NVKE chose its [local chart](https://github.com/dsx-ai-factory/nvke/tree/b3a5d1721227e55843417fd172f32b8da1b1dfb5/controller/deploy/charts/postgresql)
for the seed in [issue 622](https://github.com/dsx-ai-factory/nvkr/issues/622).
Only the Service address is shared: `postgres-postgresql.postgres.svc.cluster.local:5432`.

| | Seed (`seed-postgres`) | Site (`postgres`) |
|---|---|---|
| Chart inventory name | `seed-postgresql` (NVKE 0.1.2) | `postgresql` (Bitnami 18.5.15) |
| Image inventory name | `seed-postgresql-image` (`library/postgres` 18.6) | `postgresql-image` (`bitnami/postgresql`) |
| Workload | Deployment | StatefulSet |
| Secret keys | `username`, `password` | `postgres-password` |
| Storage | `emptyDir` only | 40Gi PVC |

The [packaging diagnostic](../../../testdata/seed-postgresql-chart/README.md)
uses the same in-Run Helm runtime as the provisioned provider. The catalog check
compares the chart's default digest with the acquired parent index before any
image binding. [NVKE later labeled this digest `19.0`](https://github.com/dsx-ai-factory/nvke/blob/f3c5fd6235bb10112db8aa5ad9148d580f742f3e/controller/deploy/charts/postgresql/values.yaml),
but it still selects PostgreSQL 18.6 on both architectures.
Seed operators supply `seed-postgres:auth.existingSecret` in namespace `postgres`
(`nvke-seed-postgresql` in the fixture). Set `username` to the user configured
for Temporal and the controller (`postgres` in the fixture). Supply the matching
password through the Secret, the two Temporal Secrets and the controller's
connection string. The seed chart initializes `cloud-workflow`, `temporal` and
`temporal_visibility` on fresh storage. The seed exports no PostgreSQL storage
values, so its data lives in an `emptyDir` and deleting the Pod loses the
databases. Do not set `seed-postgres` `persistence.enabled` by hand: the pinned
chart sets `PGDATA` to the volume mount point, and PostgreSQL refuses a fresh
volume root that holds `lost+found`. A PVC option waits for an NVKE chart that
keeps `PGDATA` below the mount. NVKR's scope ends at bundle generation.
Bootstrap acceptance is pending. It requires NVKE to run `bootstrap-with-manifest` against the Release
seed bundle on AMD64 and ARM64 and link both results on
[issue 622](https://github.com/dsx-ai-factory/nvkr/issues/622).

## Deferred inputs

- The pinned Temporal 0.74.0 chart has a temporary image-tag exception described
  below; digest support is tracked in [issue 644](https://github.com/dsx-ai-factory/nvkr/issues/644).
- The site-configuration chart remains deferred to NVKE.

## Rendered-image checks

The [rendered-image check](../../../scripts/check-management-rendered-images.sh)
compares Helm output with an AICR-validated inventory. It rejects image fields
whose repository and digest do not exactly match an inventory reference. A tag
alongside the matching digest is accepted. Images assembled in
ConfigMap strings or scripts also require chart-specific checks.

The [CRD ownership check](../../../scripts/check-management-crds.sh) rejects
duplicate CRD names across chart renders, CRDs with conversion webhooks and
Kubernetes List documents.
The catalog check compares each chart with `testdata/crd-contracts.yaml`,
including its exact CRD names and retention mechanism.

The [chart version check](../../../scripts/check-management-chart-versions.sh)
requires inventory and overlay versions to match the checked component registry
versions. AICR's inventory composition otherwise replaces chart versions without
validating whether the existing values still fit the chart.

The [dynamic path check](../../../scripts/check-management-dynamic-paths.sh)
rejects exports that do not exist in the selected component's authored values.
AICR checks inventory-owned fields separately. Both checks are needed: AICR
otherwise permits a missing path to become a new install-time parameter.

`--allow-temporal-0.74.0-tags` permits only `temporalio/server:1.30.3`,
`temporalio/admin-tools:1.30.3` and `temporalio/ui:2.48.1`. It requires the exact
Temporal 0.74.0 chart archive in the inventory and the matching Helm chart label
on each resource using the exception. Every other image still needs an inventory
digest reference. This exception permits mutable tags; it does not authenticate
the deployed Temporal image bytes. Remove it when issue 644 supplies digest support.

NKTP uses the same Release inventory as the other components. AICR writes one
published image-index reference per image for both Linux architectures. The
collector and target allocator bindings also set the operator's image arguments.
The operator's three Helm test Pods share SPIRE's BusyBox image. The bundle
does not use the OpAMP bridge or auto-instrumentation, so the operator keeps
its compiled-in image defaults for those features.

The catalog patch lets NKTP, `metrics-server`, `prometheus-node-exporter` and
the operator in `opentelemetry-kube-stack` accept `repository@sha256:digest`
in their `repository` fields without adding a registry or tag. The patch does
not cover `prometheus-blackbox-exporter`, which is disabled by default.
For full digest references the patched helpers ignore `global.imageRegistry`;
change the Release publication prefix to relocate the images.

The OpenTelemetry cleanup job uses its native repository and digest fields.
NKTP's certificate cleanup and optional namespace labeling jobs use the same
kubectl index through `namespace.labeling.image`. The catalog check renders
the bundle and rejects an upstream repository even when its digest matches.

Controller chart 0.25.0-rc.6 has a catalog source patch exposing `tests.enabled`.
Management values set it to `false` to omit the hardcoded BusyBox test hook.
Other users of the patched chart retain its default test behavior. The controller's
three templated CRDs already carry keep annotations; NKTP's eight CRDs use Helm's
`crds/` directory and need no added annotation.

## Ownership and credentials

The site PostgreSQL and shared Temporal and SPIRE values come from
[NVKE's draft catalog](https://github.com/dsx-ai-factory/nvke/tree/42ce4803d9ce396d875a8ea5e605bb41938a10cd/aicr-catalog),
with credential references and inventory-filled image fields. They target chart
versions 18.5.15, 0.74.0 and 0.30.1 respectively. Only the site selects Bitnami PostgreSQL.

Controller API authentication is enforced (`apiAuth.enabled: true`,
`permissive: false`). Controller 0.25.0-rc.6 embeds authentication in the mounted
`nvke-controller-config` settings file; the separate `nvke-auth-config` and
`AUTH_CONFIG_PATH` mechanism is removed upstream. Operators supply
`controller:apiAuth.config` with their accepted audiences, issuers and JWKS
settings. The committed policy uses `.invalid` issuer and JWKS hosts and contains
no trusted keys or pod credential paths, so it cannot authenticate callers until
replaced. The controller refuses to start with this placeholder policy and
restarts until operators replace `controller:apiAuth.config` with a valid policy.
Helm rejects enabled authentication without a configuration; the controller
validates the issuer policy at startup. API
authorization retains the chart's disabled default and requires a separate
operator policy to enable.

Site operators supply `nktp:global.clusterName` at installation. The chart injects
`K8S_CLUSTER_NAME` directly into its collectors; no `nktp-cluster` ConfigMap is
required. `management-site` is a fixture name.

Site operators create `nvke-postgresql` in namespace `postgres`, with the
`postgres-password` key. For both roles, supply `controller:secrets.dbSecretName`
(`nvke-controller-db` in the fixture) in `nke-controller` with the
`database-connection-string` key, and configure
`controller:imagePullSecrets` for private images. Create `temporal-postgresql-default` and
`temporal-postgresql-visibility` in namespace `temporal`, each with a `password`
key. The Temporal credentials must match PostgreSQL's configured user. The empty
Temporal password fields suppress chart defaults; no credential value is authored.

PostgreSQL's `global.security.allowInsecureImages` permits the image repository
relocation performed by inventory bindings. The rendered-image check still
requires the inventory's exact digest reference. The placeholder image fields
must be filled before these values can be used.

SPIRE reads digest values from its image `tag` fields. Bindings must write those
fields as digests and keep each image `registry` empty, because the bound
repository already includes its registry. Helm test hooks remain enabled and
their images are part of the coverage check. Operators supply the trust domain,
JWT issuer and TPM hashes ConfigMap. Site operators also supply the OIDC issuer
address, certificate issuer and DNS names. Example addresses are not installation defaults.
Set `controller:spiffe.trustDomain` to the same trust domain, and supply all five
`controller:spiffe.*Subject` exports with the corresponding namespace-qualified
SPIFFE IDs. The controller, CAPI managers and CAPD manager use
`spiffe://DOMAIN/nvke-service/NAMESPACE/SERVICEACCOUNT`; the controller's ID must
also match `spire:spire-server.adminIDs`. The render check compares these issued
IDs with the controller chart's tenant RBAC subjects. The controller chart creates
`nvke-system` for the tenant RBAC ConfigMap.

Cert-manager v1.21.1 uses `crds.enabled` and `crds.keep` for its six templated CRDs.
SPIRE CRDs 0.6.1 uses `annotations.helm.sh/resource-policy` for its three CRDs.
Both settings were checked against rendered chart resources. This does not grant
another chart permission to own the same CRDs. Cert-manager's startup API check
remains enabled and its image must also be inventory-bound. The rendered-image
check also checks `--acme-http01-solver-image`, which selects the image for solver
Pods created later by the controller.

CAPNICo 0.3.0 accepts a complete digest reference in
`manager.image.repository`. Its five templated CRDs, including NicoIdentity, use
`crd.enabled` and `crd.keep`; all five were checked for retention and exclusive
ownership alongside cert-manager and SPIRE CRDs. Operators supply NICo credentials separately and
configure registry pull Secret references through `manager.imagePullSecrets`.
The chart must be installed only once per management cluster because it owns
fixed cluster-scoped RBAC names.

The seed selects `provisioned-provider-chart` 0.1.0 and binds the
`cluster-api-provider-provisioned` index to `manager.image.repository` and
`manager.image.digest`. It accepts `infra` requests only. Supply
`provisioned:manager.imagePullSecrets` in `provisioned-system`. Install the
provider once, after cert-manager, Cluster API core and both kubeadm providers
are ready. The latter three are downstream prerequisites, not installed by
this bundle. The provider retains its four CRDs on uninstall.

Ask NVKR maintainers about tool pins, producer layout and checks. Ask NVKE chart
owners (listed in [`dsx-ai-factory/nvke` `CODEOWNERS`](https://github.com/dsx-ai-factory/nvke/blob/main/.github/CODEOWNERS) for `/controller/deploy/` and
`/deploy/`) about recipe values, bindings and role/provider content. The repository
write team reviews NKTP values until the upstream NKTP team has repository access.
[CODEOWNERS](../../../.github/CODEOWNERS) requests review from
`@dsx-ai-factory/nvke-write` for every path in this catalog.

Never put credentials in recipes, fixture inventories or configs. Values may
name an existing Kubernetes Secret. Operators supply Secret contents and
install-time values separately. Helm needs chart-registry read access and node
container runtimes need image-registry read access. NVKR's registry credentials
remain outside the offline AICR process.
