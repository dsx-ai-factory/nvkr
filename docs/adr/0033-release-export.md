# ADR-33 — Release export

- **Decision status:** Proposed
- **Implementation maturity:** Not implemented. [Reconciliation](reconciliation/adr-33.md) tracks progress.
- **Acceptance-test maturity:** None. No test or Run exercises it.
- **Deciders:** depohmel, njhensley
- **Index:** ADR-33 in the consolidated NVKR ADR set. It is tracked in #605.
- **Relates to:** ADR-01 (digest families), ADR-03 (coded errors), ADR-04 §5 (keyless signing and
  verification), ADR-17 (lifecycle and CLI), ADR-18 §8 (generated jobs and credentials), ADR-19 §3 (consumer
  ownership of installer formats), ADR-22 (catalog pins).
- **Scope:** Writing one file, in a format the consumer defines, from a verified Release. NVKE's install
  manifest is the first consumer.

## Context

NVKE installs a site from an install manifest. nvkectl reads it to find the seed bundle and the optional site
bundle, and checks each bundle against the digest written in it. Today someone writes that file by hand after
a Release. It can point at the wrong bundle, copy a digest from another Run, or go stale when the Release
changes.

NVKR already knows where every output was published and its digest. It should write the file.

## Decision

The consumer gives NVKR a template and a schema, both pinned from the consumer's own repository. NVKR fills
the template from a verified Release, checks the result against the schema and writes it. In CI, a job after
publish also signs it. NVKR supplies only the Release facts, the checks and the signature. The consumer owns
the shape, the values and what each field means, so ADR-19 §3 holds. The lifecycle stays
Definition → Run → Release, and no public object is added.

### 1. A template with two directives

An export spec is a YAML file that the deployer owns and keeps in its own repository. NVKR reads it through a
pin (see section 3). This one writes NVKE's manifest.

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

`{$from: <path>}` is replaced by a value from the Release. `{$literal: <value>}` is copied as written and
marks a deliberate constant. Everything else is also copied as written. There are no other directives, and the
CLI takes no values. To change a value, edit the template and get it reviewed.

Before filling, NVKR checks every plain string value in the template. A value that is an `oci://` location or
a `sha256:` digest and is not an output of the Release is refused. A value counts as an output only if it
equals that output's `ociURL` or `digest` from the table below. `{$from: ...}` values are not checked.
Wrapping a matching value in `$literal` is the only way to keep it, so every deliberate constant is visible
in review.

The template is read node by node. Each scalar keeps its tag and style, so `1.10`, `on` and `0755` are
written as they were. Keys keep the template's order. Anchors, aliases, merge keys and custom tags are
refused. A key that must start with `$`, such as `$schema`, is written as `$$schema` and comes out as
`$schema`.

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
| `/outputs/<name>/digest` | The release description's `digest` field, the OCI manifest digest |

### 2. The root Definition picks the export

```yaml
exports:
  - name: nvke-install
    spec: {pin: nvke-install-spec}
```

Only the root Definition of a Run may list exports, and each `/outputs/<name>` must be one of its outputs. A
template has no conditions, so a seed-only manifest and a seed-plus-site manifest are two specs, and each
`siteNodeProvider` value needs its own spec. The Plan records each spec and its schema pin, so
`run generate --check` catches a change to either.

### 3. The consumer owns the spec and the schema

The consumer publishes the spec and the schema in its own repository. One new lock entry type,
`export-file/v1`, records a file's source, commit, path and SHA-256 in `pins.lock.yaml`. The spec and the
schema each get an entry. The lock entry for the schema records its dialect. Only one dialect is admitted in
v1, chosen to match what NVKE publishes. Resolution is offline, and a remote `$ref` is refused. NVKE
publishing a pinnable schema is a dependency for acceptance.

Tests and local work may name a schema file next to the spec with its SHA-256 instead. A hosted export job
accepts only the pinned lock entry and refuses the local form with `NVKR-E-INVALID-CATALOG`.

NVKR writes nothing unless all of these pass.

- The spec has no unknown fields, duplicate keys or extra YAML documents. No key starts with a single `$`
  other than `$from` and `$literal`. A key starting with `$$` is the escape.
- No plain string is an `oci://` location or `sha256:` digest that isn't a Release output.
- Every `$from` resolves. A Release without the seed bundle is refused.
- The schema bytes match the pinned SHA-256.
- The filled file passes the schema.

The same Release and spec always give the same bytes. Errors use existing codes. A bad spec, an unknown path,
a literal location or digest that isn't a Release output, or a schema failure is `NVKR-E-INVALID-CATALOG`.
That code is documented as a failed schema or consistency check, which covers both the spec and the filled
file. A missing output is `NVKR-E-RELEASE-INCOMPLETE`. Schema bytes that don't match the pin are
`NVKR-E-FETCH-FAILED`.

### 4. CI signs the file after publish

The generated pipeline runs each export in its own job after the Release is published and verified. The job
checks the Release again, fills the file, validates it and signs it with the Run's GitHub keyless signer. It
uploads the file and its Sigstore bundle as a Run artifact. If the job fails, the GitHub workflow run fails,
but the Release stays published.

This is a release job under ADR-18 §8. It runs in the protected `nvkr-release` environment and gets OIDC
minting permission at job scope. Its only other access is the registry read access that `release verify`
uses. It gets no publication or write credentials. The NVKR Run record is finalized before this job, and
`run finalize` does not wait for it. So an export is not part of completeness. A re-run of the job signs
under the new attempt, and verify prints it.

The signature is an in-toto statement. Its subject is the file and its SHA-256. Its predicate,
`https://nvkr.dev/release-export/v1`, records the Release reference, the Run and attempt, and the SHA-256 of
the spec and schema. It is encoded with the canonical codec under a new digest family, `nvkr.release-export`.
The statement goes to the public transparency log, so a template must never hold a secret.

### 5. The operator verifies before using the file

```text
nvkr release export verify --reference REF --identity ID --issuer ISS --file F --bundle B [--out PATH]
```

This command grants no Release authority. The operator first runs `nvkr release verify` for the same
reference under their own trust and policy options. Then `release export verify` checks the signature, that
the signer matches `--identity` and `--issuer`, that the file's SHA-256 matches the statement, and that the
signed Release is `--reference`. Then it writes the file to stdout or `--out`, and prints the Run and
attempt on stderr. A failed check writes nothing. A bad signature is `NVKR-E-SIGNATURE-INVALID`, a wrong
signer is `NVKR-E-UNTRUSTED-SIGNER`, and a wrong file or Release is `NVKR-E-VERIFY-FAILED`.

The operator then gives the file to nvkectl, which checks each bundle against the digest in it. NVKE must
confirm that nvkectl checks the pulled manifest against that digest. The Run artifact is kept for 7 days by
the generated workflow, so the operator archives the file and its bundle with the deployment.

### 6. Local preview

```text
nvkr release export --spec FILE --reference REF --lane L --scope S --identity ID --issuer ISS [--out PATH]
nvkr release export --spec FILE --dry-run --description FILE [--reference REF] [--out PATH]
```

The first form reads a live Release with the usual `release verify` trust and policy options, shown here as
`--lane`, `--scope`, `--identity` and `--issuer`, and needs Linux. The `--dry-run` form reads a Release
description offline, takes `--reference` only as an option, also works on macOS and says on stderr that its
output is unverified. Neither signs. `release export` without `--spec` keeps today's behavior and output.

## Not in v1

- Environment values, values files and per-value flags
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

- The version in `metadata.name` is template text, so each release needs a spec edit in the deployer's
  repository and a pin update in NVKR.
- Each `siteNodeProvider` value, and seed-only against seed-plus-site, needs its own spec in NVKE's
  repository.
- The Plan records the spec and schema pins, and the Plan digest is in the release metadata. A pin change
  changes the Release identity even when every output is byte-identical. A Release that already exists can
  never get a CI-signed export later. Specs are not in build identity, so build reuse is unaffected.
- A hard-coded location or digest that is not a Release output is refused unless it is wrapped in `$literal`.
  Review still has to judge each `$literal`.
- The signed file lives with the Run, not in the registry, and expires with the Run artifact.

## Alternatives considered

- **The consumer converts `release export` output with its own script.** The consumer can tie the result to
  the Release through its own `release verify`. It is rejected because every consumer would write, review and
  sign its own converter.
- **A built-in format for NVKE's manifest, like `--format aicr-inventory`.** NVKR would carry NVKE-specific
  code, against the rule that NVKR has none.
- **A general template language such as Go templates.** Conditions and loops make templates hard to review,
  and the output shape is no longer obvious from the template.
- **Template values from flags or a values file.** The command line and the spec could disagree.

## Follow-ups

Tracked in #605, in order: render and validate, local preview, Definition and pins, signing and verify, and
the CI job.

At acceptance, update ADR-01 (the `nvkr.release-export` family and predicate row), ADR-17 (the
`release export verify` leaf), ADR-22 (the `export-file/v1` lock entry type) and ADR-18 §8 (the export job
profile).
