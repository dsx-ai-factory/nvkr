# ADR-32 — Release export

- **Decision status:** Proposed
- **Implementation maturity:** Not implemented. [Reconciliation](reconciliation/adr-32.md) tracks progress.
- **Acceptance-test maturity:** None. No test or Run exercises it.
- **Deciders:** depohmel, njhensley
- **Index:** ADR-32 in the consolidated NVKR ADR set. It is tracked in #605.
- **Relates to:** ADR-01 (digest families), ADR-03 (coded errors), ADR-04 §5 (keyless signing and
  verification), ADR-17 (lifecycle and CLI), ADR-18 (generated jobs), ADR-19 (consumer ownership), ADR-22
  (catalog pins).
- **Scope:** Writing one file, in a format the consumer defines, from a verified Release. NVKE's install
  manifest is the first consumer.

## Context

NVKE installs a site from an install manifest. nvkectl reads it to find the seed bundle and the optional site
bundle, and checks each bundle against the digest written in it. Today someone writes that file by hand after
a Release. It can point at the wrong bundle, copy a digest from another Run, or go stale when the Release
changes.

NVKR already knows where every output was published and its digest. It should write the file.

## Decision

The consumer gives NVKR a template and a schema. NVKR fills the template from a verified Release, checks the
result against the schema and writes it. In CI, a job after publish also signs it. NVKR doesn't know what any
field means. The lifecycle stays Definition → Run → Release, and no public object is added.

### 1. A template with one directive

An export spec is a YAML file stored with the Definition. This one writes NVKE's manifest.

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

`{$from: <path>}` is replaced by a value from the Release. Everything else is copied as written. There is no
other directive, and the CLI takes no values. To change a value, edit the template and get it reviewed.

The result for a Release that has the seed bundle:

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
  installTimeSettings: [...]  # copied unchanged
  components: {...}           # copied unchanged
```

`$from` can read two facts about each output. A fact is added only when a consumer's file needs it.

| Path | Value |
|---|---|
| `/outputs/<name>/ociURL` | `oci://registry/repository` where the output was published |
| `/outputs/<name>/digest` | The output's published digest |

### 2. The root Definition picks the export

```yaml
exports:
  - name: nvke-install
    spec: exports/nvke-install-seed-and-site.yaml
```

Only the root Definition of a Run may list exports, and each `/outputs/<name>` must be one of its outputs. A
template has no conditions, so a seed-only manifest and a seed-plus-site manifest are two specs. The Plan
records each spec and its schema pin, so `run generate --check` catches a change to either.

### 3. The consumer owns the schema

The consumer publishes its schema in its own repository. A new catalog pin kind, `export-schema-file/v1`,
records its source, commit, path and SHA-256 in `pins.lock.yaml`. Tests and local work may name a schema file
next to the spec with its SHA-256 instead. The validation library is chosen to match the format NVKE publishes
its schema in.

NVKR writes nothing unless all of these pass.

- The spec has no unknown fields, duplicate keys or extra YAML documents, and no `$` key other than `$from`.
- Every `$from` resolves. A Release without the seed bundle is refused.
- The schema bytes match the pinned SHA-256.
- The filled file passes the schema.

The same Release and spec always give the same bytes. Errors use existing codes. A bad spec, an unknown path
or a schema failure is `NVKR-E-INVALID-CATALOG`. A missing output is `NVKR-E-RELEASE-INCOMPLETE`. Schema bytes
that don't match the pin are `NVKR-E-FETCH-FAILED`.

### 4. CI signs the file after publish

The generated pipeline runs each export in its own job after the Release is published and verified. The job
checks the Release again, fills the file, validates it and signs it with the Run's GitHub keyless signer. It
uploads the file and its Sigstore bundle as a Run artifact. If the job fails, the Run fails, but the Release
stays published.

The signature is an in-toto statement. Its subject is the file and its SHA-256. Its predicate,
`https://nvkr.dev/release-export/v1`, records the Release reference, the Run and attempt, and the SHA-256 of
the spec and schema. It is encoded with the canonical codec under a new digest family, `nvkr.release-export`.
The statement goes to the public transparency log, so a template must never hold a secret.

### 5. The operator verifies before using the file

```text
nvkr release export verify --reference REF --identity ID --issuer ISS --file F --bundle B [--out PATH]
```

`--reference`, `--identity` and `--issuer` work as in `release verify`. The command checks the signature,
that the signer matches `--identity` and `--issuer`, that the file's SHA-256 matches the statement, and that
the signed Release is `--reference`. Then it writes the file to stdout or `--out`, and prints the Run and
attempt on stderr. A failed check writes nothing. A bad signature is `NVKR-E-SIGNATURE-INVALID`, a wrong
signer is `NVKR-E-UNTRUSTED-SIGNER`, and a wrong file or Release is `NVKR-E-VERIFY-FAILED`.

The operator then gives the file to nvkectl, which checks each bundle against the digest in it.

### 6. Local preview

```text
nvkr release export --spec FILE --reference REF [--out PATH]
nvkr release export --spec FILE --dry-run --description FILE [--out PATH]
```

The first form reads a live Release with the usual `release verify` trust options and needs Linux. The
`--dry-run` form reads a Release description offline, also works on macOS and marks its output as unverified.
Neither signs. `release export` without `--spec` keeps today's behavior and output.

## Not in v1

- Constants, Environment values, values files and per-value flags
- Conditions, loops and expressions in templates
- Pushing the file to a registry. SBOM attestation and referrer discovery can't carry it unchanged, so it
  needs new code
- Signing outside GitHub keyless

## Consequences

**Positive**

- NVKE's manifest takes its bundle locations and digests from the Release, and the operator can check who
  signed it.
- Any consumer can use it. NVKR has no NVKE-specific code.
- No public object, no CLI values and no change to today's `release export`.

**Negative**

- Each manifest variant is its own spec. Seed-only versus seed-plus-site and each `siteNodeProvider` need
  separate specs.
- The version in `metadata.name` is template text, so each release needs a template edit.
- NVKR doesn't stop a template from hard-coding a location or digest. Template review has to catch that.
- The signed file lives with the Run, not in the registry.

## Alternatives considered

- **Keep writing the manifest by hand.** This is what goes wrong today.
- **The consumer converts `release export` output with its own script.** Every consumer would build and sign
  its own converter, and nothing ties the result to the Release.
- **A general template language such as Go templates.** Conditions and loops make templates hard to review,
  and the output shape is no longer obvious from the template.
- **Template values from flags or a values file.** The command line and the spec could disagree.

## Outside this ADR

NVKE publishes the install manifest schema at a commit NVKR can pin. nvkectl reads the manifest and checks
each bundle. The seed and site bundles must be Release outputs.

## Follow-ups

Tracked in #605, in order: render and validate, local preview, Definition and schema pin, signing and verify,
and the CI job.
