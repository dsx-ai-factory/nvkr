# NVKE deploy example

This nine-output Definition builds nvke-controller, a runnable fixture profiles image, and its controller chart and acquires four of the five external charts
selected by NVKE `v0.25.0-rc.4`; it does not select the acquired NKTP chart. It remains available for local execution. The committed GitHub workflow uses
[the NVKE composite](../../../inputs/definitions/nvke/README.md), which has its own output selection and additional artifacts.

| Output | Selected input |
|---|---|
| `nvkectl-linux-amd64` | Native AMD64 CLI binary bundle |
| `nvkectl-linux-arm64` | Native ARM64 CLI binary bundle |
| `nvke-controller` | Source-built controller image |
| `controller-chart` | Source controller chart, with its `controller` slot bound to the exact `nvke-controller` image |
| `controller-profiles-image` | Runnable source fixture profiles with a pinned Alpine base; one OCI index with AMD64 and ARM64 members |
| `postgresql` | Acquired chart `18.5.15` |
| `spire` | Acquired chart `0.30.1` |
| `spire-crds` | Acquired chart `0.6.1` |
| `temporal` | Acquired chart `0.74.0` |

## Source and package membership

The [shared controller catalog](../../../inputs/catalogs/nvke/registry.yaml) pins the umbrella NVKE tag
`v0.25.0-rc.4`. Its machine-managed lock authenticates the source commit/tree and acquired chart bytes.
The source-owned `deploy/nico/nvke-deploy.yaml` supplies the five external chart versions;
every other deploy member is explicitly accounted for. Re-pinning fails on unreviewed membership,
type, path or chart-identity changes. See the [pin-set adapter guide](../../nvke-pin-set-usage.md).

The CLI, controller, profiles and chart producers share source commit
`1dc843d2da6e18a6357922cbc2d354f5852a2837`, the umbrella `v0.25.0-rc.4` source.
The CLI has a separate preparation source alias at that exact commit so its
Go dependency closure does not change the controller or profiles fetches. It
uses the source-owned Make target for linker symbols and version assertions.
This does not reconstruct the different module-tag composition in NVKE's
release-asset BOM; automatic derivation from that BOM remains unimplemented.
The separate controller Definitions retain their provider-image output, which this example does not select.

The source chart's templates and repository defaults stay unchanged. Installation supplies
`image.repository` for the destination registry. External chart archives retain their pinned upstream
bytes. Their SBOMs inspect chart metadata; they do not scan or acquire referenced container images.
Installation order, deployment values and topology remain with NVKE.

The profiles image supplies `/bin/sh`, `cp`, `/profiles`, and its runbooks for the
chart's `materialize-profiles` init container. The authenticated additive
Dockerfile packages the pinned source fixtures without changing upstream files.
Fixtures contain placeholder deployment URLs and do not establish usable fleet
profiles or boot acceptance. Supply the exact image reference through NVKE's
profiles image setting; the chart's profile defaults are not enabled by this
Definition. The local demo uses its separately defined native diagnostic profiles image.

## Execute locally

Use Docker with support for both selected Linux platforms, the pinned Go toolchain and source access. Run from the repository root.
To use an existing NVKE clone, scope a Git transport override to this shell; the canonical catalog stays unchanged:

```sh
export GIT_CONFIG_COUNT=1
export GIT_CONFIG_KEY_0="url./absolute/path/to/nvke/.insteadOf"
export GIT_CONFIG_VALUE_0=https://github.com/dsx-ai-factory/nvke

# Admission and planning only; no build or attempt workspace.
go run ./cmd/nvkr run local \
  --definition docs/examples/nvke-deploy/definition.yaml \
  --environment docs/examples/nvke-deploy/environment-local.yaml \
  --attempt nvke-deploy-preview --dry-run

# Execute all nine outputs; use a new attempt name for every Run.
go run ./cmd/nvkr run local \
  --definition docs/examples/nvke-deploy/definition.yaml \
  --environment docs/examples/nvke-deploy/environment-local.yaml \
  --attempt nvke-deploy-001 --jobs 1
```

The executed record is `.nvkr/runs/nvke-deploy-001/lifecycle.json`. Local execution has no publication or
signing. nvke-controller uses upstream Dockerfile network dependencies; it is a wrapped, unqualified build.

## Hosted workflow ownership

Use [the NVKE README](../../../inputs/definitions/nvke/README.md#generate-and-check-the-maintained-workflow) for the maintained bundle
and its source, runner, registry and signing requirements. Generating this deploy example into the repository
root would introduce an unenrolled default bundle and fail maintained-closure checks. A dispatch of the committed `nvkr-run-nvke.yml` executes the NVKE composite; dispatch does not select a different Definition.
This is the checked-in candidate configuration, not a ratified canonical-product/path or namespace decision.
No parallel generated deploy workflow is maintained at that fixed path.

Historical static validation checked the earlier six-output Definition and both controller Definitions with the
repository gate, workflow lint and dry-runs. Those dry-runs observed zero artifacts and remained
`static-unqualified`; no complete six-output build or hosted publication was exercised at that revision.
The current nine-output Definition has separate native-route and profiles producer contract coverage;
those checks do not extend the historical record or establish a complete nine-output build.
Current NVKE candidate publication is separate evidence with its own exact inputs and limits.

This example does not package an installer/deploy bundle, build NKTP or the provider image, mirror all
runtime images, or establish release qualification.
