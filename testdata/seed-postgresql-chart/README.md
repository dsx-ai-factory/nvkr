# Seed PostgreSQL chart diagnostic

This [Definition](definition.yaml) selects only `seed-postgresql` and its internal
`provisioned-provider-chart-runtime`. Both use the `nvke-provisioned-provider`
commit in the NVKE catalog. The chart must be dependency-free `postgresql` 0.1.2.
Packaging preserves the chart's version and appVersion instead of stamping an NVKE version.

From the repository root, compile the Definition for both platforms:

```sh
go test ./pkg/nvkr/lifecycle -run 'TestProvisionedChartDiagnosticCompiles/seed-postgresql-chart' -count=1
```

For a local Run, use a native Linux host with Docker's containerd image store,
Mike Farah's `yq` and a fresh attempt name. Set `arch` to `amd64` or `arm64`
to match the host. The temporary copy stays beside the Definition so its catalog
path still resolves. Omit `--dry-run` to execute the producers.

```sh
make build
arch=amd64
attempt="seed-postgresql-$arch-$(date -u +%Y%m%d-%H%M%S)-$(od -An -N4 -tx4 /dev/urandom | tr -d ' ')"
(
  set -eu
  def=$(mktemp testdata/seed-postgresql-chart/native.XXXXXXXX)
  trap 'unlink "$def"' EXIT
  PLATFORM=linux/$arch yq -o=yaml '(.internalTools[], .outputs[]).platform = strenv(PLATFORM)' \
    testdata/seed-postgresql-chart/definition.yaml > "$def"
  bin/nvkr run local --definition "$def" --attempt "$attempt" \
    --environment "docs/examples/nvke-tutorial/environment-local-$arch.yaml" --dry-run
)
```

Inspect the retained archive with `helm show chart` and `helm show values`.
The `image.digest` must equal `seed-postgresql-image`'s `imageParentDigest` in
the runtime-dependencies lock. The upstream index selects PostgreSQL 18.6 on
both architectures. NVKE later labeled the same digest `19.0` in error.
The management catalog check compares the packaged default before binding.

This diagnostic does not publish a Release or test bootstrap. Bootstrap acceptance
is pending NVKE's `bootstrap-with-manifest` smoke results for the Release seed
bundle on both architectures in [issue 622](https://github.com/dsx-ai-factory/nvkr/issues/622).
