# Custom-formatted release metadata output (ReleaseExport)

**Status:** proposed. Nothing here is implemented or accepted yet.

**Updated:** 2026-12-01 (design baseline `main@03c2974e`)

NVKR will add a way to extract information from a Release into a custom provided output template.

This page explains the `Proposed: ReleaseExport` subsections listed under [ADR changes](#adr-changes). It is
for review. The commands and fields below don't exist yet, and NVKR can't load the examples. Current support
is tracked in [reconciliation](adr/reconciliation/README.md).

## Goal and problem

A deployer needs a file that names exactly what a Run published. NVKE calls its file the NVKE Install
Manifest. nvkectl reads it to find the seed bundle and the optional site bundle, and checks each bundle
against the digest written in it. Today that file is written by hand. It can point at the wrong bundle, copy a
digest from another Run, or go stale when the Release changes.

With ReleaseExport the deployer describes its file with a template and a schema. NVKR fills the template from
a verified Release, checks the result against the schema and writes the file. In CI, a step after publish
signs the file. The operator checks the signature before giving the file to nvkectl.

NVKR doesn't know what any field means. The deployer owns the schema, the field names and how the file is
used. The lifecycle stays Definition → Run → Release, and the export adds no public object.

## How it works

### The export spec

An export spec is a YAML file stored with the Definition. It holds the template, names the deployer's schema
and picks YAML or JSON output. This example uses the manifest sketch from NVKE's install design. Component
names are illustrative.

```yaml
apiVersion: nvkr.dev/release-export/v1
kind: ReleaseExport
name: nvke-install
schema: {pin: nvke-install-schema}
output: {format: yaml}
template:
  apiVersion: nvke.nvidia.com/v1alpha1
  kind: NVKEInstallManifest
  metadata:
    name: nvke-v0.24.0-from-provisioned
  siteNodeProvider: provisioned
  seed:
    deploymentTool: helmfile
    location: {$from: /outputs/nvke-seed-bundle/ociURL}
    digest: {$from: /outputs/nvke-seed-bundle/digest}
    installTimeSettings:
      - from: sitespec.clusterName
        to: {component: nvke-controller, path: cluster.name}
    components:
      nvke-controller: chart
```

The template has the shape of the output file. Only one thing in it is special. An object of the form
`{$from: <path>}` is replaced by a value read from the Release. Everything else is copied as written,
including `deploymentTool`, `siteNodeProvider`, the `installTimeSettings` list and the `components` map. Keys
like `from` and `to` are ordinary text because they don't start with `$`. There is no other directive and no
way to pass values on the command line. Changing a value means editing the template, which is reviewed like
any other input.

The `installTimeSettings` list names the settings a bundle leaves open, such as the cluster name. NVKR copies
the list as written. nvkectl takes the values from the site spec at install time, and NVKR fills in none.

With a Release that has the seed bundle, NVKR writes this file. The digest stands for a full SHA-256 value.

```yaml
apiVersion: nvke.nvidia.com/v1alpha1
kind: NVKEInstallManifest
metadata:
  name: nvke-v0.24.0-from-provisioned
siteNodeProvider: provisioned
seed:
  deploymentTool: helmfile
  location: oci://registry.example.com/nvke/seed-bundle
  digest: sha256:<seed-bundle-hex>
  installTimeSettings: [...]  # copied from the template unchanged
  components: {...}           # copied from the template unchanged
```

### Release facts

A `$from` path reads one fact. `O` below means `/outputs/<output name>`.

| Path | Value |
|---|---|
| `/release/reference` | The Release's full `registry/repository@sha256:<hex>` reference |
| `/release/rootDigest` | The Release's root digest |
| `O/reference` | The output's digest-pinned reference |
| `O/digest` | The output's published digest |
| `O/ociURL` | `oci://registry/repository` for the output |

A fact is added only when a deployer's file needs it. NVKE's manifest needs `ociURL` and `digest`.

### Seed only, or seed plus site

NVKE's manifest has an optional `managementPlane` section for the site bundle. A template has no conditions,
so this takes two specs. One holds only `seed`. The other also holds `managementPlane`, filled from the site
bundle output in the same way. The Definition picks one.

```yaml
exports:            # in the root Definition
  - name: nvke-install
    spec: exports/nvke-install-seed-and-site.yaml
    ociReferrer: true
```

Only the root Definition of a Run may list exports, and each `/outputs/<name>` path must name one of its
outputs. [OCI delivery](#oci-delivery) explains `ociReferrer`.

### Where the schema comes from

The deployer publishes its schema in its own repository. The spec names it with a catalog pin that records
the source, commit, path and file SHA-256 in `pins.lock.yaml`. Offline, a missing or changed schema is refused
rather than fetched. For tests and local work a spec may instead name a schema file stored next to it, with its
SHA-256, as in `schema: {file: nvke-install.schema.json, sha256: <hex>}`.

## What NVKR checks

NVKR writes nothing unless every check passes.

- The spec is read strictly. Unknown fields, duplicate keys and more than one YAML document are refused.
- Any key starting with `$` other than a lone `$from` is refused.
- Every `$from` must resolve. A Release without the seed bundle, for example, is refused.
- The schema bytes must match the pinned SHA-256 before NVKR parses them.
- The filled file must pass the schema. A `$ref` that points outside the schema file is refused. The
  validation library is picked in the first issue to match the format NVKE publishes its schema in.
- The same Release and the same spec give the same bytes. Golden tests fix the output.

Errors use existing codes with a message that names the field or path. A bad spec, an unknown fact path or a
file that fails the schema is `NVKR-E-INVALID-CATALOG`. A missing output is `NVKR-E-RELEASE-INCOMPLETE`.
Schema bytes that don't match the pin are `NVKR-E-FETCH-FAILED`. In `verify`, a bad signature is
`NVKR-E-SIGNATURE-INVALID`, a signer other than the one given is `NVKR-E-UNTRUSTED-SIGNER`, and a file hash or
Release that differs from the signed record is `NVKR-E-VERIFY-FAILED`. A live preview or `verify` on macOS is
`NVKR-E-ENGINE-CAPABILITY`.

## Signing and verification

The CI step signs the file with GitHub hosted keyless signing, the same signer the Run already uses. The
signature is an in-toto statement in a Sigstore bundle. Its subject is the file name and SHA-256. Its
predicate, `https://nvkr.dev/release-export/v1`, records the Release reference, the Run and attempt IDs, and
the SHA-256 of the spec and the schema. The template and the signed record are public, and the record goes to
the transparency log, so a template must never hold a secret.

### How an operator verifies

```text
nvkr release export verify --reference REF --identity ID --issuer ISS [--file F --bundle B]
```

These are the flags `release verify` already uses. The operator names the Release and the signer they accept,
the same way they do for `release verify`. The command checks these in order.

1. The bundle's signature and transparency log entry are valid under the pinned cosign.
2. The signer identity and issuer equal `--identity` and `--issuer`.
3. The file's SHA-256 equals the statement subject.
4. The Release reference in the signed record equals `--reference`.

Then it prints the export name and the Run and attempt IDs from the signed record, and writes the file to
stdout or `--out`. It writes nothing if a check fails. Like `release verify`, it runs on Linux.

This matches NVKE's trust flow. The operator verifies the Run's outputs with NVKR tooling under their own policy
and takes the manifest from them. nvkectl then checks each bundle against the digest in the manifest.

### OCI delivery

By default the file and its bundle stay with the Run as a Run artifact, and nothing is pushed.
With `ociReferrer: true`, the CI step also pushes the file and its bundle as referrers of the Release root. It
uses the referrer push path in `pkg/nvkr/delivery` that SBOM attestations use.
Without `--file`, `verify` finds the bundle on `--reference` with the existing referrer discovery in
`pkg/nvkr/sign` and reads the file by the SHA-256 the statement names. Neither piece of code changes.

## CI step

The compiler puts each export's spec and schema pin into the Plan, so `run generate --check` reports a
changed spec or schema. The generated pipeline runs the export in its own job after the Release is published
and verified. That job authenticates the Release again, fills and validates the file, signs it and uploads the
file and bundle as a Run artifact. With `ociReferrer` on, it also pushes the referrers. If
the job fails, the Run fails and the Release stays published. Signing, SBOMs and verification of each output
don't depend on the job.

## CLI

```text
nvkr release export --spec FILE --reference REGISTRY/REPO@sha256:HEX [--out PATH] [TRUST] [IO]
nvkr release export --spec FILE --dry-run --description FILE [--out PATH]
nvkr release export verify --reference REF --identity ID --issuer ISS [--file F --bundle B] [--out PATH]
    [--cosign PATH --cosign-digest DIGEST] [IO]
```

`TRUST` and `IO` are the existing policy, timeout and registry options of `release verify`. The first form is
a local preview. It authenticates the Release, so it needs Linux. The `--dry-run` form reads a Release
description offline, works on macOS too and labels its output as unverified on stderr. Neither form signs or
publishes. The CLI takes no values for the template. Everything lives in the spec file, so a command
line and a file can't disagree.

`verify` is a subcommand. NVKR doesn't search the arguments for the word, so `--output verify` still names an
output called `verify`. Without `--spec` or `verify`, `release export` behaves as today, including the
`--format aicr-inventory --output <name>` bytes. `release verify --export-layout` and the exact-input
operations don't change.

## Not in v1

- Constants by name (`$const`), values from the Environment (`$env`), values files, and `--param` or other
  per-value flags
- Conditionals, loops, expressions and lists whose length depends on the Release
- Schema keywords for NVKR (`x-nvkr-*` markers), output groups, and producer properties that would prove a
  bundle was built for the `deploymentTool` in the template
- Descriptor probes at export time, delivery under a standalone tag, `--paths` and `--explain`
- Signing outside GitHub hosted keyless, and signed Run-outcome records
- Rendering deploy bundles, Helm values files, and schemas shipped inside artifacts

Some work belongs to NVKE and is outside this design and its issues. NVKE publishes the NVKE Install Manifest
schema at a commit NVKR can pin. nvkectl reads the manifest, supplies install-time settings and checks each
bundle. The seed and site deploy bundles must exist as Release outputs.

## ADR changes

Each ADR gets a short `Proposed: ReleaseExport` subsection, and its file under
[reconciliation](adr/reconciliation/README.md) gets a matching proposed row. Accepted text is unchanged.

| ADR | Proposed change |
|---|---|
| [01](adr/0001-canonical-serialization-and-digest-addressing.md) | One digest family, `nvkr.release-export`, for the signed record. The optional `exports` field changes no bytes when absent. |
| [04](adr/0004-signing-and-verification-architecture.md) | The CI step signs the file. `release export verify` and the opt-in OCI referrers. |
| [17](adr/0017-cli-sdk-foundation-and-package-topology.md) | The export spec as root Definition data, `ExportInput`, `VerifyExport` and the CLI. |
| [18](adr/0018-pipeline-ir-and-ci-adapter-emission.md) | The export job after publish. A failed job fails the Run. `run generate --check` covers the spec and schema. |
| [19](adr/0019-clusterdefinition-and-provisioning-adapter-boundary.md) | The deployer owns the schema and what each field means. |
| [22](adr/0022-catalog-pinning-and-the-lock-contract.md) | The `export-schema-file/v1` pin kind. |

## Plan of work

The epic is "custom-formatted release metadata output". The first two items are the prototype.

1. Render and validate. Fill a template from Release facts and validate it with a local schema file.
2. Local preview. `nvkr release export --spec` and `--dry-run`.
3. Definition wiring. The `exports` list, the schema pin and the Plan.
4. Signing and verify. The signed statement, `verify` and OCI referrers.
5. CI step. The generated export job.

Reconciliation records a step only when it has tests. A claim about a real Run needs its permalink, source
commit and full Release reference in [external run references](adr/reconciliation/external-run-references.md).
NVKE is the first intended consumer and has not accepted this yet.
