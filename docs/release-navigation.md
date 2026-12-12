# Browse, export, and pull release outputs

`nvkr release browse` reads the bounded metadata and evidence of an exact release publication root and
shows its declared artifacts and memberships. `release export` writes that complete description as versioned
JSON for other tools. Both validate the complete metadata closure before writing a completed result, without downloading
or reading artifact payload layers. They can read a registry or an existing local OCI layout, and run on
macOS as well as Linux. Metadata inspection does not verify payload bytes, signatures or consumer policy;
use `release verify` for authenticated consumption.

Use `nvkr release export --reference "$RELEASE_REF" --format aicr-inventory` for AICR chart/image identities (metadata only); image versions are `sha256-<digest>` labels, not published tags.

## Start with the publication root

Use the release index reference emitted by publication, including its `@sha256:…` digest. Supply the full
registry and repository name. A tag, URL scheme, implicit registry, or an individual output manifest is not a
release publication root.

```sh
bin/nvkr release browse --reference "$RELEASE_REF"
```

The default text view shows the exact root and content identities, the recorded Definition and Environment
identities, and each named output's type, derived payload reference, Build Digest, components and evidence.
Executable, native-image and disk platforms come from their checked config metadata. They describe the
declared artifact platform, without observing payload bytes. Platform is omitted where the metadata provides
no platform declaration; it is never inferred from an output name.

The displayed qualification is the publication's declared value. Every format labels the result as metadata
inspection and states that payloads, signatures and policy are unverified. Successful browsing does not
establish an accepted Release, independent reproduction, or operational qualification.

Registry access uses the existing local credential keychain by default. Add `--anonymous` for a public
registry. `--plain-http` explicitly enables HTTP for a local test registry. Browse and export have a one-hour default
deadline; `--timeout 2h` changes it. Authenticity verification also permits one hour. A caller's earlier cancellation still wins. With caching disabled, registry downloads use a
private system temporary directory that is removed on success, failure, or cancellation. By default, browsing
does not write to the current working directory. With `--workspace` and caching disabled, only the private inspection child is removed; the
caller-owned workspace remains. With caching enabled, staging stays in the cache directory so publication can
use an atomic rename on the same filesystem; select that directory with `NVKR_METADATA_CACHE`. Registry browsing fetches the release index, then up to 16 member objects concurrently: metadata manifests and configs,
and bounded evidence documents from their derived sibling repositories. It checks exact metadata digests,
sizes, schemas and memberships. Artifact payload layers, including container layers, executable archives and
disk images, are not downloaded.

## Metadata cache and progress

Browse, export and authenticity verification reuse metadata in the OS user cache directory under
`nvkr/release-metadata/v1/<release-root-sha256>`. On macOS this is normally
`~/Library/Caches/nvkr/release-metadata/v1`; on Linux it is
`${XDG_CACHE_HOME:-$HOME/.cache}/nvkr/release-metadata/v1`. Set `NVKR_METADATA_CACHE` to an explicit
cache directory, or `NVKR_METADATA_CACHE=off` to disable it. `--no-cache` disables reads and writes for
one browse, export or verify operation. `--layout` continues to inspect only the supplied layout.

Each hit rechecks blob hashes, sizes, schemas and complete metadata membership before use. Inspection
holds the per-root cache lock while it reads those bytes, avoiding another copy of the metadata closure. Corrupt entries are rejected and refetched. Per-root kernel locks
serialize readers and replacement; only a completely checked staged layout is renamed into the cache.
The empty per-root `.lock` files persist as cache bookkeeping to preserve a stable lock inode.
Closing an inspection releases the kernel lock; the persistent file is not an active or leaked lock.
The cache is expendable and carries no signature, policy, payload-integrity or registry-availability result.
Authenticity verification still performs its signature and policy checks on every invocation. The cache has
no automatic eviction: to clear it, close active inspections and remove the `release-metadata/v1` directory
(or the explicit directory you selected), including its `.lock` files. The next invocation downloads fresh metadata.

Plain mode reports metadata objects done/total on stderr, leaving JSON stdout unchanged. On a cache hit,
these updates follow the per-member integrity checks. One object is a release member, including its config, evidence layer or native-image children. Downloaded counts do not
establish closure completeness; final integrity and composition checks still run after acquisition.

## Browse interactively

Opt into the read-only terminal browser from an interactive terminal:

```sh
bin/nvkr release browse --reference "$RELEASE_REF" --ui=tui
```

The registry browser opens immediately in a loading state. Once the root arrives, it reports the total
member count and adds outputs and evidence as their metadata downloads finish. Partial rows stay labeled
loading, including at 100% downloaded while closure and composition checks are pending. A failed check
leaves a failed, incomplete view. After successful inspection it becomes a read-only result browser. Rows show the
artifact kind, recorded platforms or chart version when space permits. Details retain the complete values,
including component build subjects, aggregate image children and declared disk metadata. The metadata-only
scope stays visible; publisher declarations are not verification results.

- Use Up/Down to select an output and Enter to open Details.
- Press `/`, type a name, kind, platform, component, version or digest, then Enter to search the supplied
  outputs and evidence. Search is case-insensitive and matches a substring; for example, `linux/arm64`.
- Press `g` to switch between the output overview and all supplied entries when evidence is present.
- In Details, use Up/Down to select an evidence link and Enter to follow it. Esc returns to the previous
  selection. Shared evidence lists every bound output; links target only outputs included in the view.
- Press `?` for help, `q` then `y` to close, or Ctrl+C to close immediately. Closing preserves the command's
  result. During loading, closing cancels the acquisition and joins its workers before restoring the terminal.

`--output` can restrict the supplied view to one exact output and its evidence. Interactive search and
navigation cannot widen that selection. While loading a selected output, evidence links appear only after
the complete closure has passed inspection. `--layout` works with the same browser for a local OCI layout.
At least 40 columns and 12 rows are needed; smaller terminals pause browsing until resized. Add `--no-color`
or set `NO_COLOR` to disable colors.

Plain output remains the default. `--ui=auto` selects the browser only with eligible interactive input/output
and an empty `CI` environment variable. Explicit `--format json` or `--format mermaid` keeps its output in
auto mode and conflicts with `--ui=tui`. Unsupported terminal or conflicting explicit TUI requests fail
before inspection. See [command result navigation](lifecycle.md#browse-public-command-results) for shared keys.

## Focus on one output

```sh
bin/nvkr release browse --reference "$RELEASE_REF" --output nvkectl
```

Selection is an exact output name. Unknown names fail with a coded usage error. Selection changes the display
after all release metadata and evidence memberships have been checked; it cannot hide invalid sibling
metadata or missing evidence. Payload integrity remains outside browsing's scope.
Shared evidence keeps its complete list of output memberships in text and JSON even when only one output is
shown. Evidence references identify the exact manifest under the derived owning output repository.

## Filter by output format and platform

```sh
bin/nvkr release browse --reference "$RELEASE_REF" --output-format oci --platform linux/arm64
```

`--kind` remains a deprecated alias of `--output-format`.
`--output-format` takes one exact output format (`apt-repository`, `bundle-oci`, `debian-package`, `disk-image`,
`executable`, `helm-oci` or `oci`). `--platform` takes one exact supported `OS/ARCH`. Filters intersect with
each other and with `--output`; an exact name that does not satisfy the filters fails instead of being dropped.
A native output matches its recorded platform. An aggregate OCI image or executable index matches when it
contains a child for the platform and is still shown whole, with every child. Pulling an executable index
then writes every platform directory. Outputs without platform metadata, such as most charts,
never match a platform filter. Like `--output`, filters apply only after the complete metadata closure has
been checked, keep the original output total and the complete membership of shared evidence, and work with
`--layout`. JSON records the filters in `selectedKind` and `selectedPlatform`. A filter that matches nothing
fails with a coded usage error; it does not mean the release is empty.

## Pull an output

Choose an exact output name from `release browse` and an explicit new destination directory:

```sh
bin/nvkr release pull --reference "$RELEASE_REF" \
  --output nvkectl --out ./nvkectl
```

The selected output's format determines what appears directly beneath `--out`:

| Output format | Destination contents |
|---|---|
| Native `executable` | The bundle's named files with recorded permission modes, such as `nvkectl` |
| Indexed `executable` | Every native bundle under its platform directory, such as `linux-amd64/nvkectl-module-tags` and `linux-arm64/nvkectl-module-tags`, with recorded permission modes |
| `disk-image` | `<output-name>.qcow2`, preserving the exact plain or declared LUKS2-encrypted disk payload bytes without decryption |
| `helm-oci` | `<output-name>.tgz`, preserving the unchanged chart archive |
| `bundle-oci` | `<output-name>.tar.gz`, preserving the validated generic bundle archive without extraction or execution |
| `oci` | A standard OCI layout with `oci-layout`, `index.json`, and `blobs/`; native OCI and Docker schema-2 images retain their exact manifests, configs, and layers; aggregate OCI indexes include every declared platform |
| `apt-repository` | The checked APT repository tree of regular files and directories, directly beneath the destination directory |

For the indexed output above, the executables are `./nvkectl/linux-amd64/nvkectl-module-tags` and
`./nvkectl/linux-arm64/nvkectl-module-tags`; the member name is the selected component, not the output name.
The destination's parent must exist; the destination itself must not already exist, and it is exposed only
after successful integrity checks.
Bundle installation suggestions do not choose destination paths. Pulling neither installs nor executes a
file and does not import images into a runtime. It does not infer a platform from the host or output name or
reduce an aggregate image to the current host's platform. Inspect the declared platform before choosing an output.
Failure before the directory is committed leaves no destination. If the final parent-directory sync fails,
the command reports failure even though the complete destination may already exist.

The operation validates the complete bounded release metadata and evidence closure before selecting the
payload. It checks the selected output's exact payload closure and format-specific integrity, including
descriptor digests and sizes, archive membership where applicable, and executable file digests and modes.
An aggregate image or executable index's closure includes all its declared native children. Payloads belonging
only to other outputs are not downloaded. An unknown output is a coded usage error. Malformed or unsupported format metadata
fails with a coded error before payload or destination work. APT archives reject links and special files;
directories must be readable and searchable by their owner. Every file, including repository indexes, is bound
to the downloaded archive by its digest.

Add `--format json` for a script-readable result; `--format text` is the default and keeps its current text.
The command writes exactly one JSON value to stdout after success. An unknown format, `--format json` with
`--ui=tui`, or a failed pull emits no result. If writing the result to stdout itself fails, for example a closed
pipe, the command exits with `NVKR-E-UNAVAILABLE` after the output was already written to `--out` and stdout may
hold partial bytes; scripts must check the exit status and discard stdout on any failure. An unknown format or
`--format json` with `--ui=tui` is a usage error before any download. The result is not a verification receipt
and is not written to disk. Its `schemaVersion` is `nvkr.dev/release-pull-result/v1`:

| Field | Meaning |
|---|---|
| `reference` | The `--reference` value as supplied |
| `destination` | The `--out` value as supplied, not an absolute path |
| `output.name`, `output.kind` | The selected output and its format |
| `output.digest`, `output.buildDigest` | The same digests `release browse` reports for the output |
| `output.os`, `output.arch` | Native platform, as in `release browse`; omitted when none is declared |
| `output.imageIndex.requiredPlatforms` | Every platform an aggregate image declares, as in `release browse`; present only for such images |
| `output.executableIndex.requiredPlatforms` | Every platform an executable index declares; all are returned in separate platform directories |
| `payload` | `files` when `files` lists the returned files, or `directory` for an `oci` or `apt-repository` output |
| `files[].path`, `files[].sha256`, `files[].size` | Each file actually returned, relative to `destination`, in the order the pull produced them; always a list, empty for a directory payload |
| `inspectionDetails.checks` | The same six checks `release browse` reports: `metadataIntegrity` and `payloadIntegrity` are `checked`; `signatures`, `consumerPolicy`, `registryAvailability` and `installationCompatibility` are `not-checked` |

The `output.executableIndex` pull-result field and `executableIndex` description field are additive;
both schema versions remain v1. Readers that reject unknown JSON fields must accept them.

Every `files[].sha256` is an OCI-style `sha256:<hex>` string, never bare hex; strip the prefix before comparing
with `sha256sum` output. A directory output has an empty `files` list and no invented checksum. For a
`disk-image`, `output.digest` names the observed deliverable (the wrapping manifest when wrapped) while
`files[0].sha256` is the digest of the raw QCOW2 file written. `inspectionDetails.checks` uses the same
`checked` and `not-checked` values as browsing; pull validates the complete metadata and evidence closure before it
downloads the payload, then binds the payload bytes to it. It authenticates no signature, applies no consumer
policy, and establishes neither registry availability nor installation compatibility.

`release pull` accepts only a registry reference. Use `publish extract` for an executable bundle already in a
local layout. Registry credentials, `--anonymous`, `--plain-http`, `--workspace`, follow the browsing transport rules above. Pull retains its ten-minute default
`--timeout` and does not use the metadata cache. `--workspace` selects the parent for private temporary registry
data; `--out` selects the new directory containing the downloaded output. Temporary data is removed on success,
failure, or cancellation; a caller-owned workspace remains.

The default result is plain text. `--ui=tui` opens the [read-only result browser](lifecycle.md#browse-public-command-results)
after a successful pull, showing the format, declared platforms and written file identities. Closing the browser
does not repeat the download or undo the written files. Presentation admission precedes acquisition.

Successful pulling establishes byte integrity against the supplied release metadata. Its result grants no
signature, consumer-policy, qualification, installation, or runtime acceptance. Apply `release verify` to the
same exact root under an independently accepted policy before treating the downloaded output as trusted.

## Verify a signed export file

`release export verify` grants no Release authority. Local file and bundle inputs read no registry. First run
`nvkr release verify` for the same reference under your own trust and policy options.
Stock verification requires Linux and an exact cosign executable digest (`--cosign-digest`).
For offline verification, add `--trusted-root trusted_root.json --trusted-root-digest "$TRUSTED_ROOT_DIGEST"`.
Obtain the root and its exact SHA-256 pin independently of the export bundle. Both flags are required
together; the root is snapshotted with an 8 MiB limit and a wrong pin fails before cosign runs.
Without these flags, cosign may need network access to bootstrap public-good Sigstore trust roots.
Then verify the local export file and its local Sigstore bundle:

```sh
bin/nvkr release export verify --reference "$RELEASE_REF" \
  --identity "$ACCEPTED_BUILD_IDENTITY_REGEXP" --issuer "$ACCEPTED_OIDC_ISSUER" \
  --file export.yaml --bundle export.sigstore.json \
  --cosign "$COSIGN_PATH" --cosign-digest "$COSIGN_DIGEST" --out verified-export.yaml
```

`--reference`, `--identity`, `--issuer` and `--file` are required
after `verify`; flags set on the parent `export` command are rejected. `--timeout` defaults
to one hour and must be positive. Output writes may block beyond that deadline. Output is plain:
success writes the verified file bytes
to stdout, or atomically to `--out` with no stdout, then prints `Run: <url>` and
`Attempt: <n>` on stderr, plus `Bundle: <ref>` whenever the bundle came from OCI, whether explicit or
discovered. Failed verification writes no file bytes and preserves an existing output file.

`--file` and `--bundle` also accept digest-pinned `oci://repository@sha256:...` references.
`--bundle` is required for a local file. With an OCI file, omit it to discover subject-linked
Sigstore bundles within ADR-04's bounds.
Registry inputs use the ambient keychain, or `--anonymous` to opt out; `--plain-http` selects
an explicit development registry. These inputs and discovery read the registry even with offline
Sigstore trust configured.

## Export a complete release description

Supply the immutable publication reference as the only metadata input:

```sh
bin/nvkr release export --reference "$RELEASE_REF" > release-description.json
```

The result uses `schemaVersion: nvkr.dev/release-description/v1`. It preserves every named output and every
platform in the publication, including components unfamiliar to a particular consumer. Export needs no Plan,
mapping file, platform selection, producer checkout or build workspace. It does not accept an unpublished
workspace as a release. An optional `--layout` supplies a cached copy of the exact referenced publication;
the local-layout integrity and reference rules below still apply.

Unfiltered `release browse --format json` and `release export` use the same versioned wire description. A
browse selection remains a filtered view of that schema; JSON export always emits the complete description.
The [checked-in JSON example](https://github.com/dsx-ai-factory/nvkr/blob/main/pkg/nvkr/releaseview/testdata/release-description-v1.json) illustrates all
supported artifact kinds and multiple source revisions with synthetic identities.

Consumers must require an exact supported `schemaVersion` before interpreting the description. Incompatible
changes to field shape or meaning require a new schema version. The naming cutover is a breaking namespace
change: current readers reject historical `nkd.dev` publication records and digest families. Old signed
records cannot be renamed into an NVKR release or used to validate the renamed reader.
Output and evidence names, component and output memberships, build subjects, required platforms and image
children are sorted deterministically.
Stable ordering makes comparisons repeatable; the JSON bytes still do not define release identity.

| Field | Meaning |
| --- | --- |
| `schemaVersion` | `nvkr.dev/release-description/v1`, the version of this descriptive JSON contract |
| `reference`, `rootDigest` | Supplied immutable publication locator and its exact root digest |
| `referenceScope` | Locators derive from the supplied root reference; availability is not established |
| `declaredQualification` | Publisher-declared qualification, separate from this inspection's result |
| `inspection`, `inspectionDetails` | Human-readable inspection scope and explicit machine-readable checks |
| `totalOutputs`, optional `selectedOutput`, `selectedKind`, `selectedPlatform` | Complete publication output count and any browse-only selection or filters |
| `metadata` | Recorded Definition, Environment, Plan and content identities, with invocation ID when present |
| `outputs` | Every named artifact's exact kind, digest, reference, Build Digest, components and kind-specific metadata |
| `evidence` | Exact evidence references/digests, output/component/stage/subject bindings and available source descriptions |

`inspectionDetails.scope` is `metadata-only`, `metadataClosure` is `complete`, and `outputSelection` is
`all` for export or an unfiltered browse. A selected browse uses `filtered` after checking the complete
metadata closure. Under `inspectionDetails.checks`, `metadataIntegrity` is `checked`; `payloadIntegrity`,
`signatures`, `consumerPolicy`, `registryAvailability` and `installationCompatibility` are `not-checked`.
These values report the work this operation performed; they do not downgrade or authenticate the publisher's
declared qualification.

Native artifact `os` and `arch` fields describe checked config metadata where available. An aggregate
image's `imageIndex` retains its exact required platform set, child manifests and build subjects. An
executable index's `executableIndex` also lists the selected executable members and native Build Digests.
Both retain the published index digest as the output digest. Helm `chartVersion` comes from the exact chart
config and is distinct from `appVersion`. A chart package's version or platform label does not establish the compatibility
of its rendered workloads.

Helm outputs also carry `helm.defaultDigest`, the SHA-256 of the final compressed `.tgz` archive,
written as `sha256:<64 lowercase hex>`. It comes from the recorded Helm content-layer binding
(`application/vnd.cncf.helm.chart.content.v1.tar+gzip`). The existing output `digest` and `reference`
still identify the OCI manifest. Source-build subjects can identify an earlier archive before chart
packaging or image binding; use `helm.defaultDigest` for the published chart bytes.
Non-Helm outputs omit `helm`. Existing releases need no rebuild or migration: the digest is already
stored in their publication metadata and checked against their chart manifest during inspection.
The field is additive, so `schemaVersion` stays v1. Readers that reject unknown JSON fields must accept
`helm` before reading descriptions from this version of NVKR.

To obtain the value for a selected chart:

```sh
jq -er '.outputs[] | select(.name == "controller-chart") | .helm.defaultDigest' release-description.json
```

Copy that value to the matching AICR component registry entry's `components[].helm.defaultDigest`,
alongside its `defaultRepository`, `defaultChart` and `defaultVersion`. AICR's
[Helm registry contract](https://github.com/NVIDIA/aicr/blob/9522cd0227e35196f53e2d5cd587296d81f34fac/pkg/recipe/components.go#L352)
uses this archive digest for `aicr bundle --vendor-charts`. The check applies when the recipe still
uses that registry entry's exact repository, chart and version; overriding those coordinates removes
that registry digest from the vendoring check. The field is a registry input, not a recipe Helm values
override. Export still checks metadata only; it does not hash downloaded payloads or authenticate the
publisher. Authenticate the accepted release under your policy separately.

Source-built evidence may carry `source.repo`, `source.tag`, `source.commit` and `source.treeHash` alongside its
exact `binding`. The fields are additive, so `schemaVersion` stays v1. Readers that reject unknown JSON fields must
accept `source.tag` and `source.treeHash` before reading descriptions from this version of NVKR. The tag is the exact Git tag the pin resolved, module prefix included. Source metadata is not
collapsed into one release-wide repository or revision, and uses of one repository at different commits remain
distinct records. Missing or redacted properties remain absent or partial, and evidence from a release built
before the tag was recorded has no `source.tag`. A normalized component version does not reconstruct an original
Git tag. Consumers join sources to outputs through evidence bindings and decide which revisions are compatible
with their own use.

NVKR does not rename components into installer roles or create consumer-specific installation formats.
Consumers own role mapping, target selection, deployment topology, compatibility and complete offline
dependency inventories. JSON export does not create a new lifecycle input or canonical identity, and a
description cannot restore a held verification capability.

## Export selected AICR inventory entries

```sh
bin/nvkr release export --reference "$RELEASE_REF" --format aicr-inventory \
  --output controller-chart --output controller-image > artifact-inventory.yaml
```

Repeat `--output` (or pass comma-separated names) to select exact release output names that your AICR catalog binds. Without it,
AICR export includes every chart and image. Selected entries retain the same bytes and sorted order
as in the full inventory; repeated names emit one entry. Unknown names fail with a usage error,
and explicitly selected outputs other than charts or images fail as incompatible. `--output` is
available only with `--format aicr-inventory`. Selection follows complete release metadata inspection
and also works with `--layout`; it does not narrow verification or grant consumer-policy trust.
Consumers own catalog bindings and ignore dispositions; NVKR writes no ignore dispositions.

A Definition may also require this projection as a signed `bundle-oci` member using
`derived.encoding: aicr-inventory-v1` and a sorted, explicit `derived.outputs` list. The
[maintained NVKE inputs](https://github.com/dsx-ai-factory/nvkr/blob/main/inputs/definitions/nvke/README.md#nvke-composite-release-inputs) show the selection
and publication requirements. That member contains `artifacts/inventory.yaml`; exporting a description remains
a separate read-only operation. Qualification checks that the signed inventory agrees with final sibling
metadata. Changing publication namespace requires re-derivation, not a rewrite of the signed file.

## Export a filtered view or diagram

```sh
bin/nvkr release browse --reference "$RELEASE_REF" --format json > release-view.json
bin/nvkr release browse --reference "$RELEASE_REF" --format mermaid > release-graph.mmd
```

JSON retains full artifact, manifest, blob, evidence-document and subject identities. It includes the total
output count and optional selected output, making a filtered view explicit. `referenceScope` labels locators as
derived from the supplied root reference, without claiming registry availability. Empty component build-subject
collections are arrays. Nonprinting Unicode, including bidirectional controls, is escaped for terminal display;
decoding the JSON preserves the exact string values. The versioned JSON description is indented for
readability; its serialized bytes are not a canonical identity document or a verification receipt.

The Mermaid diagram shows release membership, output components, and evidence-to-output and evidence-to-subject
relationships. It abbreviates digest labels for readability; use text or JSON for exact locators. This is the
published artifact/evidence graph. It does not reconstruct build ordering or claim relationships absent from
the publication metadata. Registry-provided labels are escaped before rendering. A filtered diagram names the
output count and each active selection in its root node (for example `outputs 1 of 6 | kind executable`), so a
partial view is not mistaken for the whole Release.

## Inspect a local layout

```sh
bin/nvkr release browse --reference "$RELEASE_REF" --layout /path/to/release-layout
bin/nvkr release export --reference "$RELEASE_REF" --layout /path/to/release-layout
```

The layout may contain the complete publication or only its metadata and evidence; browsing does not open
artifact payload layers in either case. The root digest must match the local index exactly. The repository namespace in the reference determines the
descriptive sibling references; a local view neither contacts that host nor proves those repositories contain
the artifacts. Text explicitly labels artifact/evidence locators as derived, and the detached description
makes no registry-availability claim in either acquisition mode. Registry and workspace flags cannot be combined
with `--layout`. The existing `release inspect --reference … --layout …`
continues to return its compact artifact array.

## Compare two releases

```sh
bin/nvkr release diff --before "$OLD_RELEASE_REF" --after "$RELEASE_REF"
bin/nvkr release diff --before "$OLD_RELEASE_REF" --after "$RELEASE_REF" --format json --exit-code
```

`release diff` checks the complete metadata closure of both pinned references with the same bounded inspector
as browsing, then compares their artifact inventories. Outputs are matched by exact name; two outputs with
equal Build Digests but different names are reported as one removed and one added. Each changed output names
its changed fields (such as `digest`, `os`/`arch`, `chartVersion` or `imageIndex`) and carries its complete
before and after description. A change to the derived artifact reference alone is marked `referenceOnly`, so
moving a release to another repository is never reported as changed payload digests.

This is an artifact-inventory comparison only. Evidence documents, signatures, policy acceptance and deployment
compatibility are not compared or established; the JSON `notCompared` field says so explicitly. Both sides
must inspect successfully: malformed metadata or an unpinned reference on either side returns its coded error
and no comparison. The command exits 0 whether or not the inventories differ; with `--exit-code` it exits 3
when they differ, following `run diff`. `--timeout` bounds both inspections together.
`--before-layout` and `--after-layout` read either side from a local OCI layout. Registry and workspace flags
apply only to a side read from the registry. No artifact payload layers are fetched.

## Apply a verification policy separately

For authenticated consumption, follow [the lifecycle verification guide](lifecycle.md#run-and-verify) and pass
the same pinned reference to `release verify` with the consumer's accepted identity, issuer and evidence scope.
Browsing invokes neither cosign nor a signer, and does not treat a raw preparation SBOM as a signed attestation.
The existing Linux and capability requirements for policy verification still apply. `release verify --timeout` bounds the
whole verification operation (default `1h`). Authenticity reuses the verified metadata cache,
then authenticates up to 16 output subjects concurrently. Results and failure selection retain
canonical output order; a failed subject cancels and joins the remaining active checks. Its TUI
shows provisional metadata while loading and marks the result complete only after policy checks pass.
Select `--scope authenticity` to authenticate signatures, provenance and required signed evidence without
artifact payload downloads, or `--scope artifact-publication` to include payload integrity checks.

## Implementation and validation scope

For browsing, delivery owns the bounded metadata reader and the output/evidence projection. Lifecycle admits
the reference and options, bounds the operation, reads or pulls the metadata, obtains its detached description and removes
temporary resources. Presentation owns the explicit versioned wire description and filters and formats only
that description. No new release identity or publication format is introduced. Artifact-publication verification
retains its full payload and policy checks. The pre-cutover exporter passed targeted tests, the full local
completion gate with uncached tests, and the uncached race suite on pinned Go 1.27.2 on 2026-10-10. That
validation and the existing inspection evidence below retain their original namespace and scope; they do
not establish external acceptance of the renamed reader.

For pulling, delivery owns admission, complete metadata validation, retrieval and integrity of the selected
payload closure, destination publication, and private temporary cleanup. Lifecycle supplies the overall deadline.

Contract tests cover anonymous and authenticated loopback registries, identical local/remote descriptions,
exact sibling references and evidence subjects, config-declared platforms, zero artifact payload-layer
downloads including disk images, failed admission before filesystem/network work, temporary-workspace cleanup
in a read-only current directory, rejection of evidence without output membership, empty Helm build-subject
arrays, filtered shared membership, Unicode-safe JSON round trips and CLI option admission. Those fixtures
establish contracts, not GHCR, signing-service or production acceptance. Pulling contracts cover exact output
selection, supported formats, complete aggregate-platform membership, exclusion of unrelated payloads,
integrity failures, existing-destination refusal, and cleanup. They do not establish registry-service,
installation, image-runtime, or production acceptance.

The [recorded loopback replay](https://github.com/dsx-ai-factory/nvkr/blob/e8bc47af0bc4c4017cf3dad1f13b03b1468f3643/docs/evidence/2026-10-03-release-navigation.md) exercised the earlier full-closure CLI
against a Docker registry carrying actual AMD64/ARM64 NVKE CLI bundles and their dependency SBOMs. It is
unsigned diagnostic evidence, separate from signed release consumption and the current metadata-only path.
The [historical v3 metadata browsing validation record](https://github.com/dsx-ai-factory/nvkr/blob/a00a6b11ddf711268bc10a7ea2baa33f839ccec9/docs/evidence/2026-10-06-release-browse-metadata.md) records
the scope and outcome of browsing the release published by Run `37533806963`. Current readers require
publication-root v4 and reject that earlier v3 release; the dated record does not establish current-schema
external acceptance.

That record identifies the missing consumer source snapshots and distinguishes the original live observations
from later local replays. Its [retained transport guard](https://github.com/dsx-ai-factory/nvkr/blob/a00a6b11ddf711268bc10a7ea2baa33f839ccec9/docs/evidence/2026-10-06-release-browse-metadata/inspect_transport.go.txt)
is historical evidence with fixed local paths, not a maintained executable or a compiled repository test.
The original guard bytes remain unchanged in Git history. It replaced the package-global
`remote.DefaultTransport`; its request and byte counts describe that single execution through that transport,
not later consumers or code using a different transport. The guard imports unretained local package sources,
so it supplies only partial source provenance.
