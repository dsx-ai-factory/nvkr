# Build the NVKE provisioned-provider chart

This example packages the chart by running NVKE's `chart-package` target
from an exact source pin. The packaging runtime is built inside the Run.
The Definition selects the Helm OCI chart and an inventory that references
its observed OCI manifest. The provider image remains a separate release
output.

## Run on Linux ARM64

Use the NVKE commit containing the provider chart and its packaging target.
Run the example from a native Linux ARM64 host with Docker's containerd image
store and the pinned Go toolchain. Keep the checkout and Run workspace on a
filesystem that supports atomic moves without replacing the destination.

```sh
mkdir -p .nvkr
scratch=$(mktemp -d .nvkr/provisioned-chart.XXXXXX)
cp docs/examples/provisioned-provider-chart/registry.yaml \
  docs/examples/provisioned-provider-chart/definition.yaml "$scratch/"
bin/nvkr catalog pin --catalog "$scratch" \
  --commit "${NVKE_COMMIT:?set a full NVKE commit SHA that contains the provider chart}" \
  nvke-provisioned-provider
bin/nvkr catalog validate --catalog "$scratch"
bin/nvkr run local --definition "$scratch/definition.yaml" \
  --environment docs/examples/nvke-tutorial/environment-local-arm64.yaml \
  --runner-source . --attempt provisioned-chart-01
```

Commit pins use chart version `0.1.0` and record the commit SHA as the app version.
For an AMD64 diagnostic, use `linux/amd64` for the runtime and output platforms
and select the matching local AMD64 Environment.

To push the Run outputs to an OCI registry, use `--publish` with a
publication-enabled Environment and a new attempt name:

```sh
bin/nvkr run local --definition "$scratch/definition.yaml" \
  --environment "${NVKR_PUBLICATION_ENV:?set the publication Environment path}" \
  --runner-source . --attempt provisioned-chart-publish-01 --publish
```

The inventory records the chart's observed OCI manifest digest. The publishing
Run sends that manifest to the configured registry.
An unsigned loopback Run tests registry transport. For release publication, use
an Environment with the release signing and verification policy.
The provider manager image repository and digest are install values and must
refer to the separately published image. See [publication options](../../publication-architecture.md).

The example has no shared pin and does not select any production or nightly
outputs. The maintained Definition can adopt the producer once it selects an
NVKE source pin with the provider chart.
