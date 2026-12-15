# Provisioned-provider chart diagnostic

From the repository root, build the CLI and compile the chart and its image binding for either supported architecture:

```sh
make build
python3 testdata/provisioned-provider-chart/check.py amd64 --dry-run
python3 testdata/provisioned-provider-chart/check.py arm64 --dry-run
```

The diagnostic requires Python 3 and PyYAML. To build the image and its bound chart, run the command for
your native Linux architecture without `--dry-run`, using Docker with the containerd image store.
The script checks the version and appVersion of the source chart archive against the catalog recipe and pin.
It verifies the final OCI chart against the manifest digest recorded by the Run, then checks that
`manager.image.digest` in the packaged values matches the provider image digest observed in the same Run.

The [maintained release Definitions](../../inputs/definitions/nvke/README.md)
describe which artifacts ship. [Catalog maintenance](../../docs/catalog-maintenance.md#bump-a-catalog-family)
documents the chart's source pin.

The diagnostic tests require Python 3.11 or newer and PyYAML. Run them from the repository root:

```sh
python3 -m unittest discover -s testdata/provisioned-provider-chart
```
