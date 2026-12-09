# ADR-33 — Release export

- **Decision status:** Proposed
- **Implementation maturity:** Items #1–#6 and #8 are implemented: rendering from Release facts, offline schema
  validation, local previews, export-file declaration, pinning and Plan capture, canonical statements, an
  unexported lifecycle signing call and local-file signature verification, the generated hosted export job,
  and effective push Plan capture, the hosted push operation and internal CLI leaf, and OCI inputs and bounded
  referrer discovery for verification. The generated export job and the separate push job are contract-tested.
- **Acceptance-test maturity:** Contract-tested only, including the root and bootstrap forms of NVKE's
  proposed InstallManifest schema against its example and an export fixture. Tests use fake runners and
  verifiers and an in-process registry for push, bearer authentication, subject binding, referrers, redirects and tag fallback. Opt-in
  pinned-cosign tests cover statement preservation and verification against a recorded upstream bundle. No
  external hosted Run has exercised the generated export or push jobs yet, and no end-to-end export
  acceptance Run has been recorded.
- **Deciders:** depohmel, njhensley
- **Index:** ADR-33 in the consolidated NVKR ADR set. It is tracked in #605.
- **Relates to:** ADR-01 (digest families), ADR-03 (coded errors), ADR-04 §5 (keyless signing and
  verification), ADR-17 (lifecycle and CLI), ADR-18 §8 (generated jobs and credentials), ADR-19 §3 (consumer
  ownership of installer formats), ADR-20 §2 (publication repositories), ADR-22 (catalog pins).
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
publish also signs it and pushes it to the registry by default. NVKR supplies only the
Release facts, the checks and the signature. The consumer owns the shape, the values and what each field
means, so ADR-19 §3 holds. The lifecycle stays Definition → Run → Release, and no public object is added.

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
    name: nvke
  siteNodeProvider: provisioned
  seed:
    deploymentTool: helmfile
    location: {$from: /outputs/nvke-seed-bundle/ociURL}
    digest: {$from: /outputs/nvke-seed-bundle/digest}
    installTimeSettings:
      - from: sitespec.clusterName
        to: {component: nvke-controller, path: cluster.name}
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
  name: nvke
siteNodeProvider: provisioned
seed:
  deploymentTool: helmfile
  location: oci://registry.example.com/nvke/seed-bundle
  digest: sha256:<seed-bundle-hex>
  installTimeSettings: [...]  # copied unchanged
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

`push` is optional. It defaults on only for a GitHub production publication with cosign keyless signing
under the GitHub Actions OIDC issuer, no local publication profile, and a supported registry from section 4. GitLab and Tekton execution,
development, unsigned and dry-run signing, and Plans without publication default off. An explicit
`push: true` outside the supported route fails with `NVKR-E-ENGINE-CAPABILITY` before export files are
fetched. Set `push: false` to opt out. Only an enabled push checks the complete export repository name,
including the OCI client's 255-character repository path limit.

Development and build-only GitHub Plans retain the captures but emit no export signing or push jobs.
`run generate` reports this in both write and check modes. Hosted development export signing remains
unsupported. Generation admission in section 4 also applies when push is off.

When push is on, the CI job pushes the signed file and its bundle to `<repositoryPrefix>/exports/<name>`,
under the Environment's publication prefix from ADR-20 §2. The deployer owns that repository like the output
repositories, so no registry setting is added. A publishing Definition may not name an output `exports`, just
as it may not name one `release` or `releases`.

Only the root Definition of a Run may list exports, and each `/outputs/<name>` must be one of its outputs. A
template has no conditions, so a seed-only manifest and a seed-plus-site manifest are two specs, and each
`siteNodeProvider` value needs its own spec. The Plan records each spec, its schema pin and the effective
`push` value, so for Plans where push defaults on, the default and explicit `true` record the same value.
`run generate --check` catches a change to any of them.

### 3. The consumer owns the spec and the schema

The consumer publishes the spec and the schema in its own repository and declares both in the root catalog's
`registry.yaml`. Catalog pin and bump resolve each file at its source's pinned commit and record an
`export-file/v1` entry in `pins.lock.yaml` (ADR-22). The schema declares its dialect in `$schema`; the lock
has no dialect field. The schema may be JSON or YAML. Compilation admits only JSON Schema 2020-12 in v1.
Documents beginning with `{` after whitespace must be strict JSON; a UTF-8 BOM is refused. YAML schemas
use the same strict decoder as export specs, with a maximum depth of 64 and 65,536 nodes. Duplicate keys,
anchors, aliases, merge keys, custom tags, non-string keys and extra documents are refused before conversion
to JSON. YAML numbers must use JSON decimal syntax; plain strings recognized as numbers by Go's float
parser must be quoted. JSON and YAML schemas are limited to 4 MiB.
The pin covers the exact source bytes before decoding. Schema resolution is offline, and a remote `$ref`
is refused. NVKE publishing a pinnable schema is a dependency for acceptance.

The Plan records each file's metadata and bytes. A writing `run generate`, including one using
`--qualification-policy`, fetches the files; `--check` and every other compile reuse committed captures
without fetching. A Definition with `exports` under the built-in local build-only policy is refused with
`NVKR-E-ENGINE-CAPABILITY` because that policy has no generated bundle to reuse.

Schema validation uses `github.com/santhosh-tekuri/jsonschema/v6` v6.0.3 (Apache-2.0) with its default
Go `regexp` engine and a deny-all loader for external schemas.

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
file. A missing output is `NVKR-E-RELEASE-INCOMPLETE`. Committed capture bytes that no longer match the lock
are `NVKR-E-PIPELINE-DRIFT`; fetched source bytes that do not match the pinned SHA-256 are
`NVKR-E-FETCH-FAILED`.

### 4. CI signs the file after publish and pushes it by default

Generation admits exports only on GitHub. GitLab and Tekton generation refuse them, even on build-only
Plans. Local-publication generation is also refused. These route checks run before fetching export files,
and check mode applies the same admission before reading the committed captures or bundle.
Development and build-only GitHub Plans capture exports without signing or push jobs, and generation reports
that limit. A production publishing Plan requires cosign keyless signing with the GitHub issuer and an
anonymous, platform-token or fixed production read/write credential profile. Other signing modes, issuers
and credential profiles fail with `NVKR-E-ENGINE-CAPABILITY`. A hosted export name containing a dot is
refused with the same code because it cannot form the literal GitHub job ID. The signer also requires the
Release reference, both input digests, a pinned schema and per-output publication references for every
`ociURL` fact in the template.

For an admitted production Plan, the generated pipeline runs each export in its own job after the Release
is published and verified. The job checks the Release again, fills the file, validates it and signs it with
the Run's GitHub keyless signer. It
uploads the file and its Sigstore bundle as a Run artifact. If the job fails, the GitHub workflow run fails,
but the Release stays published.

This is a release job under ADR-18 §8. It runs in the protected `nvkr-release` environment and gets OIDC
minting permission at job scope. When push is off, its only other access is the registry read access that
`release verify` uses, and it gets no publication or write credentials. The NVKR Run record is finalized
before this job, and `run finalize` does not wait for it. The finalizer uploads the Run record and, when
enabled, the complete qualification handoff before exposing the Release reference for exports. So an export
is not part of completeness. A re-run
of the signing job signs under the new attempt, and verify prints it. Only the platform-token profile has a
separate push job: a push-only retry reuses the successful signer's retained artifact and preserves its
original signing attempt without signing again. Scoped production and anonymous profiles push in the
signing job; retrying that job after a push failure signs again under the new attempt.

The signature is an in-toto statement. Its subject is the file and its SHA-256. Its predicate,
`https://nvkr.dev/release-export/v1`, records the Release reference, the Run and attempt, and the SHA-256 of
the spec and schema. The attempt is the one that ran the export job, not the one that published the Release.
It is encoded with the canonical codec under a new digest family, `nvkr.release-export`. The statement goes to
the public transparency log, so a template must never hold a secret. An existing output path, including a
symlink, is refused before signing with `NVKR-E-IMMUTABLE-VIOLATION`. A final no-replace publish still
refuses a path created concurrently.

When push is on, publication after the upload pushes the two files unchanged, each as one OCI artifact through
`delivery.PushDocumentArtifact` (`pkg/nvkr/delivery/document_registry.go`). NVKR already pushes local
evidence this way. Each artifact is one untagged manifest pushed by digest, with one layer whose media type is
also the config media type, which OCI reads as the artifact type. The file uses
`application/vnd.nvkr.release-export.v1+yaml`. The bundle uses the Sigstore bundle type NVKR already uses for
SBOM attestations, `application/vnd.dev.sigstore.bundle.v0.3+json`. The file's artifact digest depends only on
the file bytes, so a re-run pushes the same file reference.

The bundle's manifest also has an OCI `subject` that points at the file's manifest. NVKR already binds signed
SBOM attachments to their output this way (`pkg/nvkr/delivery/layout.go`). The registry then lists the bundle
as a referrer of the file, so the file reference alone finds it. Each signing re-run adds another bundle for the same
file. The push keeps go-containerregistry's referrers tag fallback on. The `sha256-<hex>` fallback tag is
only an index. Verify selects by the file digest and trusts only a bundle that passes the signer check.
Before any fallback-tag PUT, NVKR bounds the actual outgoing index to 4 MiB and 256 descriptors,
including the pinned client's initial merge. A merge from 255 to 256 is admitted; a missing bundle in an
already full index is refused before that index is written. This checks the outgoing body rather than a
prior read, so a concurrent change before the client's merge cannot authorize a 257-entry PUT. Repair
also refuses a full index without dropping other descriptors. An index made oversized by another writer
fails closed on read; NVKR does not prune it.
Fallback publication is verified by reading that subject's index back and requiring exactly one descriptor
for the pushed bundle digest, with its expected artifact type, media type and size. The bundle digest binds
the exact manifest, including its subject. If the descriptor is missing, NVKR makes at most three repair
attempts, with cancellation-aware backoffs of 20, 40 and 60 milliseconds. Each attempt re-reads the index,
merges the bundle descriptor while retaining every existing descriptor, writes it and verifies again.
Exhaustion fails closed with `NVKR-E-UNAVAILABLE`, naming the subject and bundle digests. The Referrers API
path is unchanged. This is last-writer-safe read-back verification, not a lock: a later concurrent writer can
still overwrite the index after a successful check; no atomic merge or permanent retention is claimed.
A GHCR acceptance run must confirm that the push and lookup work.

The step prints both references as `oci://<repository>@sha256:<hex>` and writes them to the Run's job summary.
The NVKR Run record is already final, so they are not added to it. NVKE's `manifestRef` points at the file
reference, and nothing else has to be kept.

The supported production registries for export push are `ghcr.io` and `registry.gitlab.com`, with exact
HTTPS token realms `https://ghcr.io/token` and `https://gitlab.com/jwt/auth`. Registry selection does not
change the GitHub execution requirement. Other registries default off and reject an explicit enabled push
until their authentication route is reviewed. Anonymous loopback HTTP is retained for diagnostic rehearsals.
The isolated HTTPS transport refuses ambient `SSL_CERT_FILE` or `SSL_CERT_DIR` overrides. Transport options
are validated before GHCR package admission, which may create a private package.

Only the push step gets the writer credential. It is the release target's writer, the one
`githubRegistryEnvironment` (`pkg/nvkr/factory/github.go`) already gives publish and sign steps. NVKR writes
only to the export repository and admits it before the push the same way it admits every other GHCR
destination under ADR-20 (`cistore.AdmitPublication`). That admission needs the workflow token, which today
only publish steps get, so the push step gets it too. Each credential profile behaves differently.

- Platform token: when a root export's effective `push` is on, it needs the
  `<repositoryPrefix>/exports/<name>` package created in advance. Signing and verification stay in the
  export job with `packages: read`. A separate push job depends on that job succeeding, downloads the artifact
  selected by the successful signer job's exact exported artifact ID, and gets `packages: write` without OIDC minting permission.
  Both jobs retain the protected `nvkr-release` environment, runner admission and bounded timeout.
  Only the push step receives the writer credential; bootstrap and download steps receive no explicit writer.
  GitHub retains successful jobs' outputs during failed-job retries, so a push-only retry downloads the
  original artifact even when its own attempt has advanced. A fresh signing job exports its new upload ID.
  Missing or expired artifacts fail the download; no latest-artifact search or cross-Run fallback is used.
  The Environment owner creates it, links it to the repository and keeps it private unless
  `allowPublicPackages` is set. NVKR refuses a missing export package, so the first Run's export job fails if
  it was not created. Set `push: false` to opt out.
- Scoped production (`NVKR_REGISTRY_WRITE`): the writer is a separate secret, and the job has no `packages`
  permission. The push step runs after the artifact upload in the signing job, so retrying that job after a
  push failure signs again. NVKR creates a missing export package as private.
- Anonymous registry access needs no registry credential or `packages` permission. Other secret profiles
  are refused because they do not establish a separate registry reader for signing and verification.
- Development: no export job is generated, even with signed publication. Captures remain in the Plan and
  push defaults off. An explicit `push: true` is refused with `NVKR-E-ENGINE-CAPABILITY`.

For every admitted credential profile, the two named non-hidden export files use a public Run-artifact
exemption from private transfer lowering. A separate push job downloads only the signer-selected artifact.
Runtime Plan inputs retain their normal private transfer admission. The export artifact is kept for seven
days and is itself the record, rather than a locator for private blobs. It can name private export and output
packages; anyone who can read a public repository can download it during retention. Templates must not
contain secrets, and package-reference visibility must be acceptable before dispatch.

OIDC stays at job scope. The proposed ADR-18 §8 release export profile records these grants.

If the push fails, the job fails with the coded error the existing registry path returns, such as
`NVKR-E-UNAVAILABLE` or `NVKR-E-TIMEOUT`. The signed file and its bundle are already in the Run artifact. No
reference is printed, so nothing is claimed, even when the file reached the registry and the bundle did not.
The Release stays published.

The registry write and read are existing code on go-containerregistry, with their auth, bounds and errors. The
new code is the export job's push step, setting `subject` on the bundle push and checking it on pull, and in
`release export verify` the reference input and the referrers lookup. No dependency is added.

### 5. The operator verifies before using the file

The implemented command accepts local files and digest-pinned `oci://` references. With an OCI file,
`--bundle` may be omitted for bounded referrer discovery. Stock verification requires Linux and an
exact cosign executable digest. For offline verification, the operator supplies an independently trusted
Sigstore root with `--trusted-root PATH --trusted-root-digest sha256:<hex>`. Both are required together;
a missing or mismatched pin, unreadable root, or root above the 8 MiB limit fails with
`NVKR-E-UNPINNED-INPUT` before cosign runs. NVKR reads a held snapshot, checks its pin, passes a private
copy to cosign with `--offline`, and rechecks that copy before accepting verification. The root's schema
and cryptographic material are validated by cosign. The bundle never selects its own trusted root.
Without these flags, cosign bootstraps public-good Sigstore trust over the network in a private home.
The SDK also retains the existing TUF-authenticated bounded verification context; callers cannot replace
that context's trust snapshot with the local-root option.

The command is:

```text
nvkr release export verify --reference REF --identity ID --issuer ISS --file F --cosign-digest SHA256 [--bundle B] [--out PATH] [--trusted-root ROOT --trusted-root-digest SHA256]
```

Registry reads use the same ambient keychain as `release verify`, or `--anonymous` to opt out.
`--plain-http` selects an explicit development registry.

This command grants no Release authority. The operator first runs `nvkr release verify` for the same
reference under their own trust and policy options. Then `release export verify` checks the signature, that
the signer matches `--identity` and `--issuer`, that the file's SHA-256 matches the statement, and that the
signed Release is `--reference`. Then it writes the file to stdout or `--out`, and prints the Run and
attempt on stderr. A failed check writes nothing. With `--out`, the parent directory is opened before
replacement. A directory sync or close failure after replacement returns an error stating that the output
was replaced but its durability could not be confirmed; provenance is still printed when stderr permits.
A bad signature is `NVKR-E-SIGNATURE-INVALID`, a wrong
signer detected by the post-verification certificate check is `NVKR-E-UNTRUSTED-SIGNER`, and a wrong
file or Release is `NVKR-E-VERIFY-FAILED`. Cosign itself enforces the operator's identity expression and
exact OIDC issuer; its rejections, including signer-policy mismatches, return
`NVKR-E-SIGNATURE-INVALID`. Missing or blank `--identity` or `--issuer` fails with `NVKR-E-USAGE`;
a malformed nonempty identity expression fails with `NVKR-E-TRUST-POLICY-MISSING` before cosign runs.
Strict Sigstore v0.3 decoding rejects unknown and
legacy bundle fields before dispatch, so certificate and payload inspection cannot select another
bundle format from the one cosign authenticates.

`--file` and `--bundle` each take a local path or a pushed `oci://...@sha256:...` reference. A reference is
read with `delivery.PullDocumentArtifact`, which checks the media type, the layer digest and the manifest
digest, with the registry read options of `release verify`. A reference without a digest is
`NVKR-E-UNPINNED-SOURCE`. A pushed bundle must have the file's manifest as its `subject`. The checks after
that are the same, and the command still grants no Release authority.

`--bundle` may be left out only when `--file` is a reference, and otherwise the command fails with
`NVKR-E-USAGE`. Verify then lists the file's referrers of the bundle artifact type, with the standard OCI
referrers tag fallback on. It follows ADR-04 §5's discovery bounds, admitting at most 256 descriptors and
searching at most 32 candidates for the predicate. Predicate annotations prioritize candidates without
excluding them, and digest order normalizes the registry's ordering. Verify checks each candidate under
`--identity`, `--issuer` and `--reference`, and succeeds on the first that passes every check. It prints that
bundle's reference, Run and attempt. A candidate's signature, subject or signer rejection does not block a
later one, because only a bundle from the trusted signer for this file and Release can pass. Tool, policy and deadline failures stop discovery:
`UNPINNED-INPUT`, `ENGINE-CAPABILITY`, `TRUST-POLICY-MISSING`, `TIMEOUT`, `INTERNAL` and `USAGE`.
If no candidate passes and no stop failure occurs, the last candidate failure determines the code. A file
with no bundle is `NVKR-E-VERIFY-FAILED`. After the job summary expires, the operator can
list the file's referrers with any OCI client to find a bundle reference for `--bundle`.

The operator then gives the file to nvkectl, which checks each bundle against the digest in it. NVKE must
confirm that nvkectl checks the pulled manifest against that digest. The Run artifact is always produced and
the generated workflow keeps it for 7 days. With `push: false`, the operator archives the file and its bundle
with the deployment. When push is on, the file reference alone finds the file and its bundles after the
Run artifact expires, for as long as the Environment owner keeps the repository, within the 32-candidate
search budget. For a bundle beyond that budget, the operator passes `--bundle`.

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
- Human-readable tags for a pushed export
- Signing outside GitHub keyless

## Consequences

**Positive**

- NVKE's manifest takes its bundle locations and digests from the Release, and the operator can check who
  signed it.
- Any consumer can use it. NVKR has no NVKE-specific code.
- No public object, no CLI values and no change to today's `release export`.
- By default on the supported GitHub keyless production push route, NVKE's `manifestRef` alone is enough to find and
  verify the file after the Run artifact expires within the 32-candidate search budget. For a bundle beyond
  that budget, the operator passes `--bundle`.

**Negative**

- Each `siteNodeProvider` value, and seed-only against seed-plus-site, needs its own spec in NVKE's
  repository.
- The Plan records the spec and schema pins, and the Plan digest is in the release metadata. A pin change
  changes the Release identity even when every output is byte-identical. A Release that already exists can
  never get a CI-signed export later. Specs are not in build identity, so build reuse is unaffected.
- A hard-coded location or digest that is not a Release output is refused unless it is wrapped in `$literal`.
  Review still has to judge each `$literal`.
- With `push: false`, the signed file lives only with the Run and expires with the Run artifact.
- When a root export's effective `push` is on under the platform-token profile, the separate push job's
  `packages: write` covers every package the repository can write, and the Environment owner must create the
  export package first. Scoped production has no such job-wide grant.
- When push is enabled, every successful signing and push re-run leaves another bundle for the same file.
  A bundle beyond the 32-candidate search budget needs `--bundle`.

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

Tracked in #605: the generated hosted signing and push jobs, push operation and registry
verification are contract-tested; real GHCR admission, push and lookup still need acceptance evidence.
The Plan refuses the output name `exports` alongside the existing publication-reserved names. Compile-time
push defaults and hosted admission share the supported route check. OIDC capability is checked before
staging a signing statement. Response bounds follow the original request across redirects. Regression tables
cover discovery budgets and stop errors, registry validation and fallback repair limits. These are local
contracts; they do not establish hosted or external-registry acceptance.

- Show the required export repository in the Plan or `run generate` output so the deployer can create the
  package before the first Run.

ADR-22 already owns the registry declaration and `export-file/v1` lock entry. The proposed ADR-18 §8 export
job profile records the implemented credential and transport rules. At acceptance, update ADR-01 (the `nvkr.release-export` family and predicate row), ADR-17 (the
`release export verify` leaf) and ADR-20 §2 (the `exports/<name>` repository).
