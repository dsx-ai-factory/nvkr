# Management-cluster recipe catalog

This catalog pins AICR v1.4.0 for native Linux AMD64 and ARM64. It is under
construction and declares no supported management bundle yet. The released
executable is an input; its execution toolchain must be built inside the Run.

The intended shared tree uses AICR role overlays and provider mixins, with Helm
and `--external-only`. Recipes and configs will also work outside NVKR with the
same AICR version and a matching inventory. Such rendering does not establish
signed Release membership or installation acceptance.

## Deferred inputs

- Seed PostgreSQL awaits the NVKE team's chart choice in
  [issue 622](https://github.com/dsx-ai-factory/nvkr/issues/622).
- The pinned Temporal 0.74.0 chart renders image references as `repository:tag`.
  It needs a chart change before it can consume AICR's digest bindings.
- Provisioned-provider and site-configuration charts are deferred to NVKE.
  Their bundles remain unavailable until those charts supply the required values
  interfaces. A raw-manifest substitution cannot satisfy inventory coverage.

## Ownership and credentials

The [rendered-image check](../../../scripts/check-management-rendered-images.sh)
compares Helm output with an AICR-validated inventory. It rejects image fields
that do not exactly match an inventory digest reference. Images assembled in
ConfigMap strings or scripts also require chart-specific checks.

NVKR maintainers review tool pins, producer layout and checks. NVKE chart owners
review recipe values, bindings and role/provider content; NKTP maintainers review
its values. The path rules in [CODEOWNERS](../../../.github/CODEOWNERS) use the
existing NVKR maintainer roster and NVKE's chart ownership policy.

Never put credentials in recipes, fixture inventories or configs. Values may
name an existing Kubernetes Secret. Operators supply Secret contents and
install-time values separately. Helm needs chart-registry read access and node
container runtimes need image-registry read access. NVKR's registry credentials
remain outside the offline AICR process.
