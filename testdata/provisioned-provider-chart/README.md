# Provisioned-provider chart diagnostic

From the repository root, build the CLI and compile the chart selection for either supported architecture:

```sh
make build
python3 testdata/provisioned-provider-chart/check.py amd64 --dry-run
python3 testdata/provisioned-provider-chart/check.py arm64 --dry-run
```

The diagnostic requires Python 3 and PyYAML. To build the chart, run the command for
your native Linux architecture without `--dry-run`, using Docker with the containerd
image store. The script selects the corresponding local Environment and uses the
[Definition](definition.yaml) to run the packaging target at the catalog's locked
NVKE commit. It checks the archive's chart version and appVersion and prints the
retained archive path under `.nvkr/`.

The [maintained release Definitions](../../inputs/definitions/nvke/README.md)
describe which artifacts ship. [Catalog maintenance](../../docs/catalog-maintenance.md)
documents the chart's source pin.
