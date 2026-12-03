# Management-cluster recipe catalog

This catalog pins AICR v1.4.0 for native Linux AMD64 and ARM64. It is under
construction and declares no supported management bundle yet. The released
executable is an input; its execution toolchain must be built inside the Run.

`management-aicr-runtime` declares that internal OCI producer for both Linux
architectures. It builds an Alpine runtime with the pinned BuildKit builder.
Definitions must select its native platform as an internal tool and recipe
producers must select that tool through `toolchainTool`. No published runtime
image is an execution prerequisite.

The intended shared tree uses AICR role overlays and provider mixins, with Helm
and `--external-only`. Recipes and configs will also work outside NVKR with the
same AICR version and a matching inventory. Such rendering does not establish
signed Release membership or installation acceptance.

## Deferred inputs

- Seed PostgreSQL awaits the NVKE team's chart choice in
  [issue 622](https://github.com/dsx-ai-factory/nvkr/issues/622).
- The pinned Temporal 0.74.0 chart has a temporary image-tag exception described
  below; digest support is tracked in [issue 644](https://github.com/dsx-ai-factory/nvkr/issues/644).
- Provisioned-provider and site-configuration charts are deferred to NVKE.
  Their bundles remain unavailable until those charts supply the required values
  interfaces. A raw-manifest substitution cannot satisfy inventory coverage.

## Rendered-image checks

The [rendered-image check](../../../scripts/check-management-rendered-images.sh)
compares Helm output with an AICR-validated inventory. It rejects image fields
whose repository and digest do not exactly match an inventory reference. A tag
alongside the matching digest is accepted. Images assembled in
ConfigMap strings or scripts also require chart-specific checks.

The [CRD ownership check](../../../scripts/check-management-crds.sh) rejects
duplicate CRD names across chart renders and CRDs with conversion webhooks.
Chart-specific checks must also verify each chart's expected CRD names and
retention settings.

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

NKTP image values are generated from the NVKR producer catalog and image-index
pins. Run `bash scripts/generate-management-image-values.sh --write` after
changing those pins; `--check` detects stale generated values. The chart's
helpers receive `tag@sha256:digest` or their native digest field. Both native
child pins and the parent image-index digest are required. The generated
`pinned-images.yaml` supplies the matching inventory for NKTP render checks.

Controller chart 0.23.0 has a catalog source patch exposing `tests.enabled`.
Management values set it to `false` to omit the hardcoded BusyBox test hook.
Other users of the patched chart retain its default test behavior.

## Ownership and credentials

The prepared site PostgreSQL, Temporal and SPIRE values come from
[NVKE's draft catalog](https://github.com/dsx-ai-factory/nvke/tree/42ce4803d9ce396d875a8ea5e605bb41938a10cd/aicr-catalog),
with credential references and inventory-filled image fields. They target chart
versions 18.5.15, 0.74.0 and 0.30.1 respectively. They do not select a seed database.

Operators create `nvke-postgresql` in namespace `postgres`, with the
`postgres-password` key, and `temporal-postgresql-default` and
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
OIDC issuer address and certificate issuer, and the TPM hashes ConfigMap; the
example domain and addresses in the site values are not installation defaults.

Cert-manager v1.21.1 uses `crds.enabled` and `crds.keep` for its six templated CRDs.
SPIRE CRDs 0.6.1 uses `annotations.helm.sh/resource-policy` for its three CRDs.
Both settings were checked against rendered chart resources. This does not grant
another chart permission to own the same CRDs. Cert-manager's startup API check
remains enabled and its image must also be inventory-bound. The rendered-image
check also checks `--acme-http01-solver-image`, which selects the image for solver
Pods created later by the controller.

CAPNICo 0.0.45 accepts a complete digest reference in
`manager.image.repository`. Its four templated CRDs use `crd.enabled` and
`crd.keep`; all four were checked for retention and exclusive ownership alongside
cert-manager and SPIRE CRDs. Operators supply NICo credentials separately and
configure registry pull Secret references through `manager.imagePullSecrets`.
The chart must be installed only once per management cluster because it owns
fixed cluster-scoped RBAC names.

NVKR maintainers review tool pins, producer layout and checks. NVKE chart owners
review recipe values, bindings and role/provider content; NKTP maintainers review
its values. The path rules in [CODEOWNERS](../../../.github/CODEOWNERS) use the
existing NVKR maintainer roster and NVKE's chart ownership policy.

Never put credentials in recipes, fixture inventories or configs. Values may
name an existing Kubernetes Secret. Operators supply Secret contents and
install-time values separately. Helm needs chart-registry read access and node
container runtimes need image-registry read access. NVKR's registry credentials
remain outside the offline AICR process.
