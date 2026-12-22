# Generate a CI pipeline

Turn a Definition and Environment into a reviewable pipeline bundle. A **Definition** selects the named
outputs to build; an **Environment** supplies execution, publication, and signing settings. This walkthrough
uses the three-output NVKE tutorial: a CLI executable, a container image, and a Helm chart.
The walkthrough uses GitHub Actions. [Native GitLab execution](#native-gitlab-execution) uses the bounded
unsigned profile; [Tekton cluster execution](#tekton-cluster-execution) uses explicit cluster trust.
Both retain the same Plan and shared execution owners.

This walkthrough's GitHub Environment selects `github:GITHUB_TOKEN` for publication. Before dispatch,
complete the [platform-token destination setup](#platform-token-destination-setup) for its release packages.

Start at the repository root with `bin/nvkr` built as described in the [quickstart](quickstart.md#build-only-the-cli).
Run these commands in the same terminal. They write to a temporary directory, leaving the repository's
generated pipeline untouched.

## Inspect the intended work

Create a canonical Plan, then read its output list and build instructions:

```sh
NVKR_PIPELINE_DIR=$(mktemp -d "${TMPDIR:-/tmp}/nvkr-pipeline.XXXXXX")
bin/nvkr run plan \
  --definition docs/examples/nvke-module-tags/definition.yaml \
  --environment docs/examples/nvke-module-tags/environment-github.yaml \
  --format json > "$NVKR_PIPELINE_DIR/plan.json"
bin/nvkr run plan --plan "$NVKR_PIPELINE_DIR/plan.json"
```

The Plan freezes the selected inputs and describes the work. It is generated from your authored files,
not another configuration file to maintain. `--format json` preserves its exact canonical bytes; `--pretty` is
only a display format and cannot replace that saved Plan.

Export a diagram to trace producer instructions, artifacts, evidence, and publication dependencies:

```sh
bin/nvkr run graph --plan "$NVKR_PIPELINE_DIR/plan.json" \
  --view complete --format mermaid > "$NVKR_PIPELINE_DIR/plan.mmd"
```

Open the `.mmd` file in a Mermaid-compatible viewer. A planned signing or verification step describes
intended work; it does not establish that the step succeeded.

## Declare execution image access

Each GitHub Environment declares image access independently of its publication prefix:

```yaml
toolchainAccess:
  privateRoots:
    - ghcr.io/example/private-build-tools
  publicRoots:
    - docker.io/library/golang
    - docker.io/moby/buildkit
  reader:
    credentialRef: github:NVKR_REGISTRY_READ
    usernameRef: github:NVKR_REGISTRY_READ_USER
```

These example roots must be replaced or extended for the Plan's selected images. Roots are sorted,
unique registry/repository paths without trailing slashes; each covers the repository and descendants
at a slash boundary. Roots cannot overlap, including across classes, and at most 128 are admitted.
Every selected registry execution image (producer, vendor, utility, startup container or service)
must be digest-pinned and classified. Public roots select anonymous pulls; they do not prove visibility.
Private roots currently support GHCR with `native-kvm-v1`; private ordinary-hosted and startup routes
remain unavailable. Missing classification or a required reader fails before bundle output.

The reader secret and username variable are confined to manifest preflight and per-job image preparation.
They must not reuse publication credentials or the fixed production/development writer references;
comparison is case-insensitive. There is no repository-token fallback for this reader. Operators own
actual account grants: a root declaration does not constrain the token's provider permissions.
Preflight checks manifests and configs without layers; it does not replace fresh runtime verification.

Replace the former `runtime.toolchainRegistry` with explicit source-to-destination bindings when needed:

```yaml
runtime:
  imageLocations:
    mirror.invalid/compiler: ghcr.io/example/build-tools/compiler
```

The catalog pins the source key with its exact digest; compilation preserves that digest at the destination.
Declare access for the destination separately. Direct public references need no relocation. Measured
local image IDs, in-Run produced images and native bundle digests are not registry references and are
never relocated. Location changes preserve logical Build identity but change the complete Plan.
Access changes alter Environment and Plan digests. Regenerate maintained bundles with
`make workflows-generate` and check them with `make workflows-check`.

## Generate and check the bundle

Before generation, declare `toolchainAccess.publicRoots` for selected producer, vendor,
utility and startup images. A private image route also requires its explicit private root
and scoped reader; private ordinary-hosted and startup routes are refused. Packer
runtime images are built and admitted inside each disk job and need no private registry reader.

For one Definition whose generated workflow is too large, the Environment can permit a fallback with
`githubExecutionPartitions: true`. Generation renders the flat workflow first. Only when that workflow
exceeds a provider size limit does it emit an entry workflow and bounded sibling workers;
all belong to one generated manifest, use one complete Plan and feed one Run finalizer and Release.
Jobs requiring an OIDC token stay in the entry workflow to preserve their signing identity policy.
Do not edit or dispatch workers independently. The default is the flat workflow, and every maintained
bundle currently fits it. The fallback has local generation contracts and a hosted
development Run; hosted release execution, including failure and cancellation reporting, is unrecorded.

```sh
mkdir "$NVKR_PIPELINE_DIR/generated"
bin/nvkr run generate \
  --definition docs/examples/nvke-module-tags/definition.yaml \
  --environment docs/examples/nvke-module-tags/environment-github.yaml \
  --engine github --root "$NVKR_PIPELINE_DIR/generated"
bin/nvkr run generate \
  --definition docs/examples/nvke-module-tags/definition.yaml \
  --environment docs/examples/nvke-module-tags/environment-github.yaml \
  --engine github --root "$NVKR_PIPELINE_DIR/generated" --check
```

Under that scratch root, inspect:

- `.github/workflows/nvkr-run.yml`: named GitHub Actions jobs, dependencies, runners and credential policies.
- `.github/nvkr-run/actions/`: shared actions with fixed interfaces for execution, preparation and transport.
- `.github/nvkr-run/plan.json`: the per-bundle Plan index.
- `.github/nvkr-plan-store/`: frozen Plan records and command files shared by generated bundles; [ADR-21](https://github.com/dsx-ai-factory/nvkr/blob/main/docs/adr/0021-generated-pipeline-maintenance-and-lifecycle.md#1-the-emitted-pipeline-is-a-generated-artifact-not-an-owned-scaffold) owns the storage contract.
- `bin/nvkr run index --root "$NVKR_PIPELINE_DIR/generated"`: on-demand navigation grouped by logical name, with full digests and the bundles that use each variant; no navigation index is committed.
- `.github/nvkr-run/manifest.json`: the generated bundle's owned paths and modes.

Those are the default production paths when the Environment omits `githubBundle`
or sets it to an empty string and leaves `githubDevelopment` false. To generate
a separate production project bundle, author `githubBundle` in that Environment.
A name contains at most 48 lowercase letters, digits and
hyphens, with alphanumeric ends. Its paths are derived by the generator:

| Environment selection | Workflow | Generated records directory |
|---|---|---|
| Production, omitted or empty `githubBundle` | `.github/workflows/nvkr-run.yml` | `.github/nvkr-run/` |
| Production, `githubBundle: <name>` | `.github/workflows/nvkr-run-<name>.yml` | `.github/nvkr-run-<name>/` |
| `githubDevelopment: true`, empty `githubBundle` | `.github/workflows/nvkr-dev.yml` | `.github/nvkr-dev/` |

Named production workflows display as `nvkr-project-<name>`. Default production
retains `nvkr-run-<Definition name>` and development retains
`nvkr-dev-<Definition name>`. These distinct names separate workflow-based concurrency
and keep named producers outside the default qualifier's display-name trigger, even
when the bundles select the same Definition. File paths remain as listed above.

Each records directory contains its own `plan.json` and `manifest.json`. Default
and named bundles can coexist; each owns only its files and retirement. The
selection changes Environment and Plan identity without changing component Build
identity. Set the signing policy for the chosen workflow explicitly; selecting a
bundle name never rewrites that policy or permits authored generated paths.
Development uses its separate branch, signing, publication and retention policy;
it does not authorize production acceptance. Combining `githubDevelopment: true`
with a nonempty `githubBundle` returns `CodeEngineCapability` before catalog
resolution or generated-output work. See the [feature-branch development loop](https://github.com/dsx-ai-factory/nvkr/blob/98ef3ec595d86d017345a0e2d635b388d1429b49/DEVELOPMENT.md#test-pipeline-changes-on-a-feature-branch).

`--check` regenerates in memory and compares exact bytes without writing files. Use the same CLI build
and inputs for both commands; the generator version contributes to generated content. Change authored
inputs and regenerate instead of editing generated files.

The old boolean `run generate --runtime` remains a deprecated alias for `--runtime-plan`
for two minor releases after the rename ships. Explicit use prints one stderr notice;
both spellings produce the same content with the same CLI build. After upgrading the generator,
run ordinary generation without `--check` once and commit the regenerated workflow and manifest together.

Named production Environments can opt into `githubRuntimePlan: true`. Generate their initial complete
bundle normally. On each dispatch the first bootstrap compiles the repository's current catalog pins
with `run generate --runtime-plan`, freezes the resulting Plan, and carries that exact data to every job.
Secondary helper bootstraps restore the Plan and manifest JSON files into fresh staging, validate them against the
committed bundle and current authored inputs, then install them through the generated-file writer.
Routine source-version updates therefore do not require a regenerated bundle commit. CI uses the same
inputs with `--runtime-plan --check`: it checks baseline integrity and unchanged workflow/action bytes,
membership and Environment policy without writing files. Changes outside that contract require normal
regeneration and review. Plain runtime refresh uses reviewed pins; upstream main selection requires an
explicit runtime source policy. The [full GPU-site candidate](https://github.com/dsx-ai-factory/nvkr/blob/main/docs/nvke-nightly.md#dispatch-a-complete-floating-gpu-site-candidate)
uses `githubRuntimeSources` to freeze its approved repositories once, preserve complete-composite replay,
and retain every generated upload for 14 days. Default and development bundle contracts remain unchanged;
ordinary `--check` remains a complete byte comparison.

Generated GitHub transfers keep validated metadata in Actions artifacts using the workflow identity.
Provenance, SBOMs, signing/verification records and control layouts must pass their exact schemas and
complete file inventories; metadata layouts cannot contain output payload blobs. Their exact bytes and
Run bindings remain verified. Binaries, tools, source archives, unknown/mixed contents and raw diagnostics
use private/internal `ghcr.io/<owner>/<repository>/ci-artifacts` storage. By default, configure separate repository secrets
`NVKR_CI_STORAGE_READ_TOKEN` and `NVKR_CI_STORAGE_WRITE_TOKEN` with access only to that private/internal
storage package, plus repository variables `NVKR_CI_STORAGE_READ_USER` and `NVKR_CI_STORAGE_WRITE_USER`
for the corresponding token owners. The package must have no linked repository; public, unknown, inaccessible or linked
policy fails closed. A missing package can receive a metadata-only seed before the same checks are repeated.
There is no repository-token or public Actions payload fallback. The repository token separately authenticates
repository metadata; storage credentials belong only to transfer operations and do not add package permissions
to build jobs. Producer commands do not receive them.

To opt into job-token carrier access, set `githubCarrier: platform-token-v1` in the GitHub Environment.
Hosted support is unproven; the contract requires a private/internal publishing repository (the repository
that runs the workflow) and the exact private/internal `ghcr.io/<owner>/<repository>/ci-artifacts` package
readable by its job token under the [platform-token destination policy](#platform-token-destination-setup)
(private job-token reads are treated as grant evidence under the assumed `GITHUB_TOKEN` isolation; internal
packages remain admitted on ADR-20's enterprise-wide-read basis with no grant claim; absent or `null`
`repository` link fields and valid links to any private/internal repository stay admitted, while any
malformed, invalid-identity, or non-private present link fails closed).
Generated workflows pass `${{ github.token }}` to the generated composite transfer action as its credential input,
which the transfer step binds to `NVKR_CI_CARRIER_TOKEN`, and bind `NVKR_CI_REPOSITORY_TOKEN` to the step's own
`${{ github.token }}`. NVKR refuses missing or unequal values (which relies on the caller-supplied and step
`github.token` values being identical). See ADR-18 for what NVKR does and does not verify about that token.
Uploads can initialize this package with fixed metadata alone, then confirm package identity, private/internal
visibility, and link policy with the job token before accessing payloads. Downloads never
initialize a package. See [platform-token destination setup](#platform-token-destination-setup) for the
verification sequence. ADR-20 proposes accepting package-admin authority for private/internal publishing
repositories. NVKR does not require inheritance changes or a Write-only Actions role for those repositories.

This opt-in emits no `NVKR_CI_STORAGE_*` secrets or variables. Upload jobs receive `packages: write` and
download-only jobs receive `packages: read` unless another admitted operation requires write. The token
is passed only to transfer steps, but its package grant lasts for the whole job and includes every package
that grants the repository access. Repository package readers can read carrier payloads. Public publishing
repositories are refused even when publication permits public destinations. Use this profile without
publication or with `publication.credentialRef: github:GITHUB_TOKEN`; independent publication credentials
and non-GitHub engines are refused. Qualification generation is unsupported with this carrier profile
and fails admission before output because its reader requires the dedicated unlinked carrier.
Destination staging remains a separate migration.

Both carrier profiles use the same `ghcr.io/<owner>/<repository>/ci-artifacts` package with opposing
Actions-access setup (the dedicated carrier refuses repository linkage and administrators must separately
remove Actions access, while `platform-token-v1` requires job-token package access for the publishing
repository), so a publishing repository runs one carrier profile at a time. To migrate an existing dedicated
carrier, first inventory the workflows. Signed development requires an independent publication writer and
cannot use this carrier profile. Retire those workflows or, where supported, convert them to unsigned
development builds. Also retire or convert other workflows that require independent publication
credentials. If any must remain, keep the dedicated carrier and do not link the package or grant Actions access. Retire
qualification workflows before cutover too; once the package reports a repository link, their dedicated-carrier
readers refuse it, and removing workflow Actions access is an administrator step that NVKR cannot detect.

Once every remaining workflow can migrate, finish or drain in-flight Runs and audit retained payloads:
the repository's package readers gain access to those payloads too. Follow the
[package setup](#platform-token-destination-setup) to grant workflow access to the existing carrier (and
connect the repository only if using inherited access). ADR-20 proposes accepting inherited access and package-admin workflow authority for this profile.
Set `githubCarrier: platform-token-v1` in each remaining authored
Environment using that carrier, including unsigned development Environments, then regenerate each
workflow bundle. Each Environment must satisfy the publication restrictions above.

The Go transport stores ordered chunks no larger than 1 GiB. Single-file uploads stream deterministic archive
framing around the held carrier, without another full archive on disk. Downloads extract directly from the
ordered chunks into private staging and verify each chunk, the complete archive, exact size and source EOF
before exposing restored files. The v2 locator format replaces the unshipped single-layer draft; old v1
locators require a new run. Final hosted GHCR publication separately checks every destination package with
its publication credential and binds the push to the inspected metadata root. Provider locator retention
does not expire private carrier blobs; configure registry retention separately.

Downloads can restart an incomplete extraction for a narrowly identified transient body-read failure,
with at most three attempts under the original deadline. Each retry closes the failed response, removes
its private staging and rechecks the entire archive from fresh responses; it adds no archive copy.
Invalid bytes, unsafe archive entries, filesystem or cleanup failures stop immediately. Publication and
destination replacement are outside the retry boundary. Error reports include only a fixed category,
chunk number and byte counts, keeping provider URLs and response bodies out of logs.

The maintained independent-credential publication profile uses registry credentials separate from CI storage. Configure repository secret
`NVKR_REGISTRY_READ` and variable `NVKR_REGISTRY_READ_USER` for a package reader covering private release,
smoke-image and other selected private execution-image packages. Configure secret `NVKR_REGISTRY_WRITE` and variable
`NVKR_REGISTRY_WRITE_USER` in the protected `nvkr-release` environment for publication, signing and
qualification. Use separate accounts and tokens with read-only versus write package scopes; copying a
write-capable PAT into the reader secret does not narrow its authority. The existing CI storage secrets
remain unchanged. Private execution-image access scopes its reader to manifest preflight and per-job preparation.

The repository-level `NVKR_REGISTRY_READ` secret and `NVKR_REGISTRY_READ_USER` variable are also
required for private smoke-image and other selected private execution-image pulls in development and
`github:GITHUB_TOKEN` output-publication profiles. Development output credentials do not replace this
shared image reader. Packer runtimes built inside disk jobs need no private runtime-package reader.
A missing reader refuses a selected private pull; there is no workflow-token fallback.
The entry workflow passes both reader values explicitly into composite actions, scoped to preflight
and preparation. After final Plan validation or refresh, separate jobs check exact manifests and image
configs on each selected runner placement before producers can start. These point-in-time observations
download no layers and do not replace per-job pulls or runtime byte/platform checks. A failed reader
check stops producer fan-out; source and publication credentials are never fallback readers.

The following checklist applies to the default dedicated-credential CI-storage package, private execution-image
and smoke-image packages, and release destinations using the independent-credential publication profile.
For a `githubCarrier: platform-token-v1` carrier or `github:GITHUB_TOKEN` release destinations, follow
[platform-token destination setup](#platform-token-destination-setup) instead: private/internal publishing
repositories need workflow access for the publishing repository, while destination packages with `public`
visibility (admitted only under `publication.allowPublicPackages: true`) and every destination of a public
publishing repository need both workflow access and exact repository linkage.

For each package covered by this checklist, an administrator must:

1. Keep visibility private (or internal only when enterprise-wide access is intended).
2. Disable repository permission inheritance and remove the source-repository connection.
3. Remove the source repository under **Manage Actions access**, including explicit grants.
4. Grant the dedicated reader/writer accounts only their required package roles.

The package API verifies visibility and repository linkage, but does not prove absence of separate Actions
grants. Record that settings audit and verify denial for anonymous users, unrelated users, and fork workflows
before changing repository visibility. Replacing a token does not revoke existing package grants.
Do not revoke grants needed by an active old workflow: migrate credentials, merge and validate the new
workflow, then retire the old access. Existing dispatched runs retain their original workflow code.

To enter independent-profile credentials securely from a local terminal (the commands prompt without printing the secret):

```sh
gh secret set NVKR_REGISTRY_READ --repo dsx-ai-factory/nvkr
gh variable set NVKR_REGISTRY_READ_USER --repo dsx-ai-factory/nvkr --body READER_ACCOUNT
gh secret set NVKR_REGISTRY_WRITE --repo dsx-ai-factory/nvkr --env nvkr-release
gh variable set NVKR_REGISTRY_WRITE_USER --repo dsx-ai-factory/nvkr --env nvkr-release --body WRITER_ACCOUNT
```

Before making the source public, verify hidden package grants and anonymous, unrelated-user and fork access
for packages covered by the independent-credential checklist above. Previously retained Actions artifacts, caches, active runs and
old workflow refs also require separate handling; this change does not migrate or delete historical payloads.
Compiled-output caches and CodeQL database uploads are disabled. Candidate OS builds retain private files
only for the exact trusted workflow commit, so arbitrary candidate code cannot access a later storage writer.
The maintained hosted AMD64 nightly uploads no attachments; product bytes and raw deployment captures stay on its disposable runner.

Generated workflows admit at most 2,000 record uploads per attempt, including conditional diagnostic and
finalization uploads. The helper looks up exact selected names and fetches their record ZIPs serially,
with bounded, cancellable waits for GitHub rate limits. Exact-name discovery avoids truncating a growing
inventory at a fixed page count. Each ZIP must match its provider digest and contain one bounded canonical
record for the selected Run. Exact-attempt downloads require the requested attempt. When retries are
allowed, the helper also checks earlier attempts of the same Run and selects the newest eligible record
for each name. Public metadata is limited to 4,096 entries, 8 MiB per file, 64 MiB total text and
128 MiB encoded JSON. For each acquisition selection, serialized records extracted from all candidate
ZIPs, including unselected earlier attempts, must total at most 256 MiB.
Oversized or invalid metadata fails closed. Metadata-only transfers need no registry token or package API
checks. Private payload restoration follows its existing checks. The
generator rejects larger bundles before writing them; signed development retries require a fresh complete Run.

The generator rejects workflows above 500,000 bytes or 50,000 expanded YAML parsing events. YAML aliases
reduce file size but do not reduce the parser's expanded count. Maintained rendering tests reserve five
percent headroom. A job is one authority class on one runner: source fetch, build, observation, SBOM and
packaging share a producer job, and attestation, publication, signing and remote verification share a
release job in which each registry credential stays on its own step. Payloads consumed only
inside their producing job are not packed or uploaded unless finalization needs them. This avoids shipping
an intermediate disk package as well as its prepared publication layout.

Native disk producers prepare access to `/dev/kvm` before checkout or helper/input downloads. Missing,
symlink and non-character devices fail immediately. If the runner cannot open the device read/write, one
fixed noninteractive `sudo chmod 0666 /dev/kvm` attempt runs under a fifteen-second timeout and five-second
kill grace. A failed change or subsequent open rejects the job; an already-accessible device is unchanged.
Full native capacity and held KVM API admission still occurs in the helper with the same producer identity.
Finalizers placed on ARC for disk retention do not use KVM and omit this step. The separately authored
OS-validation preflight remains read-only and can therefore report an inaccessible baseline that the
generated producer would attempt to repair.

The operator-trusted ARC policy explicitly accepts this bootstrap: changing a host-backed/shared device
to mode 0666 can affect access outside the runner job. It does not establish SLSA Build L3 isolation or
upgrade the evidence lane. Provisioning the correct numeric device group on runners avoids the mutation.
The generated bootstrap has not yet completed a real full build.

The per-output pipeline gives each remaining payload transfer a specific purpose:

| Handoff | Bytes moved | Purpose |
|---|---|---|
| Preparation producer → private CI storage → publisher | Original prepared payload and its metadata | Cross the producer/publication credential boundary; validate and publish the native output closure |
| Preparation producer → SBOM attester → publisher | Bounded metadata, canonical SBOM documents and signed bundles | Keep OIDC outside the producer while binding evidence to unchanged subjects |
| Publisher → product registry | Complete validated output closure | Publish the independently consumable native artifact |
| Publisher → artifact signer | Exact-root-bound metadata and reference | Derive signing subjects and verify evidence without another payload download |
| Product registry → independent verifier | Complete served payload closure | Verify the bytes actually published, plus signatures, provenance and SBOMs |
| Verifier → release assembly/finalization | Metadata, references and evidence records | Authenticate membership and completeness without retrieving payloads |

The publisher authenticates the attested metadata against the original preparation, verifies each bundle
and its exact decoded SBOM, and moves unchanged blobs into the final layout before full-byte publication
checks. The SBOM attestation and signing steps do not read or re-upload output payloads. Metadata inspection alone
is not payload verification; the independent remote readback remains required. This is the existing
`pipeline-attested` claim, not qualification or a new SLSA level.

Generated stage restoration streams the nested factory carrier directly from private registry chunks into
its extracted files. The admitted Plan selects the complete locator set, exact carrier members and permitted
inner roots before payload transfer. Both TAR layers and every chunk are checked, including complete outer
size, digest and source EOF, before any extracted root becomes visible. No full carrier TAR is stored beside
the extracted payload. Atomic no-replace publication moves the private staging roots within the workspace;
it does not copy their contents. Bootstrap/helper transfers and finalizer recovery retain their separate paths.

Disk publication reads the existing QCOW2 through a held no-follow descriptor instead of copying it into a
temporary one-image layout. Each upload body checks its exact size, digest and unchanged inode metadata;
independent bodies support HTTP retries without reopening a pathname. A final full rehash is mandatory even
when the registry skips the body because it already has that digest. Remote immutable-reference checks remain.
Independent disk verification can restart an interrupted one-layer download for the typed HTTP/2 peer-reset
failure observed in development. Recovery is bounded to three attempts under one deadline and removes the
failed layout before retrying. It rechecks the complete immutable closure; it does not retry publication or signing.

This is not a zero-copy pipeline. Native disk collection still stages the container archive and its
extracted payload; packaging captures the authenticated disk into a private OCI layout, and preparation
imports that layout. Ordinary nondisk publication also retains its temporary layout. These remaining copies
support the current ownership and mutation checks; they are implementation choices, not SLSA requirements.
Further removal needs equivalent bounded reads or exclusive ownership transfer, with unchanged digest,
cleanup and atomic-completion guarantees. Direct pathname reuse or hardlinks alone do not provide them.

For the native `build-provenance-v1` disk route, the remaining producer-side materializations are:

| Materialization after Packer writes the original QCOW2 | Current purpose | Requirement for removing it |
|---|---|---|
| Container output → Docker TAR file → sealed Linux memory file | Bound container output, join the Docker command and freeze its complete archive before extraction | Stream the bounded archive into private extraction while retaining complete archive validation and command stop/join ownership |
| Held TAR → extracted QCOW2 | Validate the exact archive member and create the held disk owner | Retain one authenticated final payload; the archive staging above is the removable duplication |
| Live disk owner → export temporary → OCI wrapper blob | Bind export to the exact Plan/output, then commit a complete verified OCI transaction | Let the authenticated export write directly into the transaction's final staged blob |
| OCI wrapper blob → prepared publication blob | Give the publication transaction independent ownership and verify its complete closure | Consume exclusively owned blobs with atomic same-filesystem moves and complete closure checks |
| Prepared publication → inner transfer TAR | Produce a deterministic carrier for private registry transport | Stream deterministic TAR bytes over held, verified source files with bounded replay and unchanged integrity checks |

This accounts for six payload-scale filesystem writes and one sealed memory snapshot after the original
QCOW2 on that route. It is an inventory of writes, not seven simultaneous disk copies or a measured peak.
These are implementation costs to eliminate where the replacement preserves the stated guarantees;
SLSA does not require these intermediate files. The replacement paths in the last column are not implemented.

The generated producer emits a manual `workflow_dispatch` pipeline, with no cron
or callable producer trigger. A separately authored downstream CI coordinator can
schedule dispatches; that scheduling and runtime-test ownership are separate
from generated bundle ownership.

Adding `--qualification-policy` also generates the admitted qualifier and its
fixed native smoke worker. The qualifier uses `workflow_run`; the worker uses
`workflow_call` from that same-repository qualifier at the same commit. Their
independent policy, credentials and ownership are separate from the producer
bundle and the downstream nightly E2E adapter. They add no generated cron or
general callable producer interface. When the producer Environment declares
`qualificationResults`, the production qualifier also gets a publish job that sends
each attempt's qualification outcome to the results index (ADR-31); it runs in its
own GitHub Environment and never fails the Run.
The maintained NVKE composite selects `githubBundle: nvke` for production and
`githubBundle: nvke-nightly` for floating-source candidates. Their generated workflows are
`nvkr-run-nvke.yml` and `nvkr-run-nvke-nightly.yml`; each has its own explicitly bound
qualification policy and qualifier/smoke pair. See the [NVKE inputs](https://github.com/dsx-ai-factory/nvkr/blob/main/inputs/definitions/nvke/README.md).
The NVKE nightly producer is manually dispatched. The separate scheduled AMD64 E2E adapter builds
its inputs locally.

Read the top-level workflow to review which jobs can run, their dependency order, permissions, protected
Environments and time limits. Follow a job's local `uses: ./.github/nvkr-run/actions/...` reference to inspect
the shared operations it calls. The helper derives exact node and carrier values from the Plan for each job;
`action-data.json` is not a committed bundle member. Calls such as `execute-node`, `execute-source` and `collect-node-outputs` name the operation rather
than a generated shape. Grouped jobs reuse the node interface for each operation; optional slots and further
individual upload calls preserve every output without adding output-count variants. Invocation parameters
have named roles. The helper recomputes those values from the admitted Plan at runtime; this data is generated,
not another file to author or commit. Templates contain fixed commands
and pinned actions, not scripts supplied as parameters. Native preflight, checkout, operator setup and timed
producer execution remain inline. A controlled transfer delegates to an action containing one upload or
download, with its condition, timeout and failure policy still visible on the caller. Steps whose outcomes
or outputs are referenced remain inline, including finalization and the final Run upload read by the closing
summary. Recovery uses the shared `recover-inputs` action before that inline finalization. Source credentials are passed explicitly and consumed only by the
original source step, separately from packing and uploads.
Repeated native preflight, checkout and helper/parameter preparation steps use descriptive aliases such as
`*check-native-linux-amd64`, `*checkout-workflow-source` and `*prepare-stage-<runner-artifact>`.
Preparation selects the current job through `github.job`; job policies, dependencies and operation calls
remain explicit.

The header points to fixed Plan and manifest files. Provider source-fetch names and ordering follow the
target and its consuming components, so routine source, artifact, toolchain or generator
updates can leave this workflow unchanged while generated data and action bodies change. This holds when
topology, labels, action interfaces and visible policy stay the same. A checkout-pin update, a split or merge
of shared source consumers, or a change to runners, runtime containers/services, permissions, secret
references, time limits, qualification or inline setup can still change the workflow. Transport pins remain
outside the workflow only when their calls can be extracted; the required inline final Run upload makes
upload-action pin updates visible in the maintained workflow. Always regenerate
and check the complete bundle after an input change, even when the workflow file has no diff.

The shared actions are part of the same bundle: commit them with the workflow, Plan and
manifest when adopting a generated pipeline. `--check` covers every template. With manifest v2,
regeneration retires obsolete actions by owned path and mode, including manually edited actions.
Editing an action directly produces drift just like editing the
workflow. Producer jobs retain explicit dependencies and separate results; producer matrices and general
callable workflows remain deferred. The optional qualification bundle has its own fixed reusable native
worker and selected-platform matrix (ADR-21).

## Platform-token destination setup

The accepted [destination-staging decision](https://github.com/dsx-ai-factory/nvkr/blob/main/docs/adr/0020-artifact-publication-and-target-configuration.md#destination-staging-and-release-by-reference)
defines the adopter default using the publishing repository's GHCR namespace and job tokens, with no configured
publication secrets. Private smoke-image and other selected private execution-image pulls still require the independent image reader
described above. Select `publication.credentialRef: github:GITHUB_TOKEN` and a `publication.repositoryPrefix`
at or beneath `ghcr.io/<owner>/<publishing-repository>`. Packages are published beneath that prefix.
This profile is admitted for the existing hosted publisher;
producer destination staging remains a separate migration. Choose either carrier profile described above.
Maintained lanes retain their explicit independent credentials.
Destinations default to internal/private visibility; an unexpected public package must stop publication.
The Environment field `publication.allowPublicPackages: true` is the explicit public-visibility opt-in;
omission or `false` admits only internal/private packages. The field is bound to Environment and Plan identity
and checked for every output, evidence and release destination before payload writes. It does not change
package visibility. This opt-in is supported only for the GitHub platform-token GHCR profile;
independent credentials continue to require private/internal packages.

For a private/internal publishing repository, missing output, evidence, release, export and
`githubCarrier: platform-token-v1` carrier packages no longer need manual initialization. The carrier
also supports this setup without publication. The workflow token needs permission to create packages;
organization policy may deny that operation.

NVKR authenticates the private/internal publishing repository. Each admission call checks its complete package set
before seeding. The publisher admits the release target separately first, so its metadata seed may
precede inspection of output and evidence destinations.
It pushes the existing empty-image seed at `privacy-probe-v1`, containing fixed metadata with no payload
layers, source labels or Run data. GitHub documents that a
[first workflow push creates a private package and automatically links the repository](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry#pushing-container-images).
NVKR then reads the Packages API with the job token and requires the exact package name, type, owner and
private/internal visibility. For a `private` package on a private/internal publishing repository, that
successful job-token read is treated as the grant evidence under the assumption that `GITHUB_TOKEN` can read
only private packages granted to this repository (GitHub documents that isolation for registry downloads, not
specifically for the Packages REST API read NVKR performs; a private package granted to several repositories
is readable from each, so the read proves "granted to this repository", not "owned by it", and shows read
access only, not a write role; a read-only grant is not detected by admission). `internal`
packages remain admitted on ADR-20's enterprise-wide-read basis with no grant claim. Absent or `null`
`repository` link fields stay admitted across seeding, confirmation, and later runs of existing
private/internal destinations on private/internal publishing repositories. A present `repository` link must
carry a nonzero repository ID and canonical `owner/name` full name and name a `private` or `internal`
repository (it need not be the publishing repository, so a link to another private/internal repository is
admitted); any other present link fails closed. Destination packages with `public` visibility (admitted only
under `publication.allowPublicPackages: true`) and every destination of a public publishing repository still
verify exact `repository` linkage in package metadata; the opt-in does not change admission of `private` or
`internal` packages.
After confirmation succeeds, NVKR checks again before admission returns. Each seed check (pre-seed,
confirmation, and each seeded package's final recheck) refreshes the publishing repository's visibility and
refuses a changed ID; for destinations that existed at entry under the platform-token profile, admission
refreshes the publishing repository once before the final recheck loop and reuses that snapshot across those
existing-destination rechecks. The carrier rechecks immediately before upload.
Public or unknown visibility, invalid or non-private present link metadata, wrong package identity and
inaccessible metadata stop the operation.
Only API absence is retried after seeding, at most six checks with waits of 2, 4, 8, 16 and 32 seconds.
Confirmation never repeats the seed or uploads payloads.

This ordering permits only fixed seed metadata before visibility is known. Product bytes wait for
API confirmation. NVKR cannot lock future GitHub visibility changes. During the admission call that
seeds a destination, public visibility is refused even with `publication.allowPublicPackages`.
Later admissions treat that package as existing and apply the configured visibility and access policy.
The carrier always refuses public visibility.

Private/internal repositories may keep workflow-created package settings. Repository administrators
become package administrators through inherited access; the publishing repository also receives
package-admin workflow access. A job token with that access may delete or restore package versions.
ADR-20 proposes accepting this shared administration for private/internal repositories. NVKR does not require
disabled inheritance or Write-without-Admin access, and does not claim to verify those settings.

Existing packages on private/internal publishing repositories need workflow access (and no link to a public
repository); public-visibility destinations and public publishing repositories also require exact repository
linkage. If admission refuses an existing package on a private/internal publishing repository, a package
administrator must grant **Write** or **Admin** under **Manage Actions access**, enable inherited repository
access via **Connect repository** where organization policy permits it, or remove an unsuitable public
repository link. This also applies when migrating an existing dedicated carrier whose setup removed the
repository's Actions access. For public-visibility destinations or public publishing repositories, use
**Connect repository** to select the publishing repository. See
[GitHub's package-linking procedure](https://docs.github.com/en/packages/learn-github-packages/connecting-a-repository-to-a-package).
NVKR does not change package visibility, links or access settings. Reserve `privacy-probe-v1` for NVKR's
fixed seed. A Packages API 404 does not atomically reserve the package: another writer may create it
before the seed push, which can move that tag. Subsequent admission still checks identity, visibility
and the profile's access policy before any payload write.

Public publishing repositories cannot seed missing packages. Before dispatch, their administrators
must initialize each destination, connect the publishing repository, disable **Inherit access from
repository**, and grant that repository **Write**, not **Admin**, under **Manage Actions access**.
Remove other grants of Admin access and retain administration outside workflow credentials.
These existing public-repository obligations are not machine-verified.

Granting a public publishing repository access to a private package can expose that package to forks of
the repository. The platform-token publication profile accepts this exposure; the job-token carrier
requires a private/internal publishing repository. See
[ADR-20's adopter-default policy](https://github.com/dsx-ai-factory/nvkr/blob/main/docs/adr/0020-artifact-publication-and-target-configuration.md#adopter-default-and-independent-credentials).

GitHub's [package REST schema](https://docs.github.com/en/rest/packages/packages#get-a-package-for-an-organization)
does not expose Actions roles or inheritance. Its [Packages GraphQL API](https://docs.github.com/en/packages/learn-github-packages/deleting-and-restoring-a-package#packages-api-support)
does not support registries with granular permissions such as GHCR. NVKR neither probes deletion/restoration
nor requires an operator attestation. Signed development publication still uses dedicated credentials;
platform-token development publication remains deferred. This setup does not replace private-image
reader credentials or establish hosted acceptance of the seed path.

## Tekton cluster execution

Select `--engine tekton` with an Environment containing `tekton` configuration. Generation writes
`.tekton/nvkr-run/resources.json`, `plan.json` and `manifest.json`; `--check` compares their exact bytes.
The resource list contains immutable Plan/configuration ConfigMaps, scoped service accounts and read-only
API roles, and a `tekton.dev/v1` PipelineRun with embedded TaskSpecs. Use server-side apply for the static
resources: client-side apply adds a last-applied annotation that can exceed the annotation limit for large
immutable ConfigMaps. Create the PipelineRun separately: its generated name gives each execution a fresh UID and PVC.

The Environment selects the API HTTPS endpoint and CA, namespace, native Linux platform, storage class
and workspace size, digest-pinned runner/runtime images, three distinct public keys, and native smoke policy.
The signing identity is the exact publisher service-account URI, anchored as a regular expression; the issuer
is the selected API endpoint. Create `nvkr-publisher-key`, `nvkr-smoke-key` and `nvkr-qualifier-key` Secrets in
that namespace, each with a passwordless cosign private key under `private.pem`. Keep those keys outside
authored inputs and generated bundles. Only the corresponding task mounts each key.

Use a dedicated trusted cluster: each build task launches its own privileged Docker sidecar. The route admits
one native platform, `per-output-v1` signed OCI publication, public source/toolchain acquisition and anonymous
registry transport. OS images, foreign platforms, GitHub credentials, private image readers, mutable aliases
and object-store destinations are rejected. Anonymous registry access does not bypass signature verification.

The runner authenticates complete Run/task/PVC bindings and carrier bytes before consuming them. Separate
smoke and qualification tasks reuse the existing complete artifact and delivered-tool checks. The finalizer
has no signing key and independently verifies every member and the release manifest. A failed, omitted,
corrupt or canceled execution cannot become successful. Claims remain `pipeline-attested`.

Run `bash scripts/test-tekton-kind.sh` on a native AMD64 Docker host with at least four CPUs and 6 GiB assigned to Docker,
the repository's exact Go version, and kind v0.31.0 installed. The same command runs in
[the kind CI workflow](https://github.com/dsx-ai-factory/nvkr/blob/main/.github/workflows/tekton-kind.yml). It creates an owned disposable cluster,
in-cluster registry and test-only keys, selects only the maintained core Definition's AMD64
`controller-profiles` and `operator-tools` outputs, and checks publication, signing, qualification,
transport faults and cancellation. Set `NVKR_TEKTON_EVIDENCE` to an
external directory to retain public reports; keys and kubeconfig stay in disposable scratch storage.

## Native GitLab execution

njhensley accepted the ADR-18 and ADR-21 GitLab extension on 2026-12-09. ADR-20's unsigned GitLab publication extension remains proposed.
Select `--engine gitlab` with the intended Definition and an Environment that explicitly declares `gitlab`.
Repeat generation with the same inputs, generator identity and `--check` to check the complete bundle.
The GitHub walkthrough's Environment is not a GitLab configuration. Keep authored inputs and generation
under review before committing or invoking the pipeline.

Run-built OCI execution runtimes are currently refused, including those selected by maintained core and disk
Definitions. ADR-18 §1 (**Proposed: GitLab Run-built execution runtimes**),
ADR-19's proposed same-owner uses, and ADR-27 §8 describe a possible unsigned `static-unqualified` extension.
They would keep runtime production, required evidence, and live-receipt consumers in one native job and process,
with separate protected disk owners and complete-closure deadline and resource admission. These proposals are
unimplemented. They provide no current configuration workaround, serialized cross-job receipt authority, signing,
or downstream disk handoff.

If accepted and implemented, grouped software owners would require Docker for runtime production, loading, and
consumption on the same job daemon. Operators would provision and prune that daemon's image store, and configure
each selected runner's maximum timeout to permit the emitted job timeout; NVKR cannot observe that setting. For
disk groups, operators would also isolate network-enabled builds from metadata, workload, and credential services.

By default, the single-include layout admits `push` and `web` pipelines on the project's authenticated
default branch. The bridge layout admits only `parent_pipeline`. Explicitly list any additional branch in
`gitlab.additionalRefs` and any other source for the single-include layout, such as `api` or
`merge_request_event`, in `gitlab.pipelineSources`. These are exact selectors, not
patterns. Tags and debug modes are refused. When merge-request events are selected, an open merge
request suppresses the duplicate push pipeline. If publication or a disk output is selected, the branch must also be
protected: generated rules check the native flag and runtime verifies protection through the provider API.
Changing a pipeline variable cannot substitute for that authenticated branch check.
Supported source names are `api`, `merge_request_event`, `parent_pipeline`, `pipeline`, `push`,
`schedule`, `trigger`, `web` and `webide`; other source names fail admission.

The Environment supplies these provider settings; values are public configuration and credential references,
never credential contents:

| Setting | Required selection |
|---|---|
| `gitlab.apiURL` | Exact HTTPS provider API base ending in `/api/v4`, without credentials, query or fragment |
| `gitlab.projectID` | Exact positive native project ID |
| `gitlab.certificateAuthority` | Optional explicit PEM CA, at most 64 KiB; replaces system roots and is bound into the Plan |
| `gitlab.additionalRefs` | Optional sorted unique exact branch names in addition to the provider-authenticated default branch; no patterns |
| `gitlab.rootLayout` | Authored root layout, `single-include` by default when omitted or `bridge`. Bound into the Plan and selects the source default and satisfiable source set |
| `gitlab.ciConfigPath` | Optional project-local root CI file path, default `.gitlab-ci.yml`; no remote URL or `file@project`; must match the provider project's `ci_config_path`, which may be null or empty for the default |
| `gitlab.pipelineSources` | Optional sorted unique supported native source names. Omission admits `push` and `web` for the single-include layout and only `parent_pipeline` for the bridge layout |
| `gitlab.apiReadCredentialRef` | `gitlab:VARIABLE_NAME` naming the separately provisioned API reader |
| `gitlab.apiReadCredentialKind` | Explicit `private-token` or `job-token` authentication mechanism |
| `gitlab.runners` | Explicit native `linux/amd64` and/or `linux/arm64` routes covering every resolved operation and the utility platform |
| Each route's `tags` and `bootstrapImage` | Sorted unique literal runner tags and an immutable digest-pinned OCI bootstrap image |
| `gitlab.runners.<platform>.disk.tags` | Sorted unique literal tags for the disk route, distinct from that platform's ordinary `tags` and from other platforms' disk tags |

Provide the exact Go release selected by the generator's bootstrap, a matching native Linux host and the
selected container runtime. Bootstrap checks Go and host architecture before source compilation with
`GOTOOLCHAIN=local`. The runner comes from checkout source or the generator's own exact module version
and checksum contract. Declared producer/vendor/utility images require anonymous immutable access.
GitLab has no hosted-runner default: operators provision runners matching the authored tags. These tags
select placement; they prove neither capacity nor runtime compatibility. GitHub labels and
`GITHUB_*` invocation variables cannot substitute for native GitLab context.

The `gitlab.runners.<platform>.disk` route is declared per native Linux platform and has its own
sorted unique literal `tags`. It is required for every GitLab disk output. All disk jobs use its tags in place
of the platform's ordinary `tags` and keep the platform's digest-pinned `bootstrapImage`. Only a direct-Packer
QCOW2 build whose `vm-image` declares `required` KVM in `buildRequirements` requires the route's runners to
provide `/dev/kvm` and checks the device. The route adds no device check of its own for `preferred` or `forbidden`
builds. A `forbidden` build never uses KVM. A `preferred` build's execution class is selected from the Environment's
classes, not the runner's actual devices. If that class exposes KVM, its execution binding enables KVM and local VM
admission fails closed with `NVKR-E-ENGINE-CAPABILITY` on a host without it, with no emulation fallback. Only a class
that does not expose KVM runs without it, under emulation and possibly slowly. Tag disk-route runners to match the
classes the Environment selects. This is wider than GitHub `native-kvm-v1`, which admits only required-KVM QCOW2.

The route targets a GitLab Runner Docker executor whose job container and container-runtime daemon share one
kernel through the host daemon socket. Whenever the selected execution binding enables KVM, including for a
`required` build or a `preferred` build whose selected class exposes KVM, the operator must pass `/dev/kvm` into the
job container with the Docker executor `devices` setting, and the daemon must be on the same host. Shell and Kubernetes
executors and a daemon on another kernel are not admitted. NVKR cannot observe executor type, so this is an operator
prerequisite. For a `required` build, the job's check fails with `engine-capability` for a missing, symlinked,
non-character, unreadable or unwritable device; the route reuses the existing same-kernel guard, which fails
closed before Packer runs if boot ID or device numbers differ. NVKR does not change device permissions. The job's builds
path, the runner's builds directory holding the checkout, must exist at the same path on the host and be the same directory the job sees there, because Packer's bind
mounts name job-local paths that the host daemon resolves on the host. This is an operator prerequisite NVKR cannot
observe from configuration. Before Packer runs, the job creates and removes, without starting it, a probe container with a read-only bind of a temporary directory in the workspace, and fails with `engine-capability` if the daemon cannot bind that path. The probe checks that the path exists on the daemon host; it does not prove that it is the same directory, which stays an operator prerequisite. #738 implements this; that is not external evidence.

Disk jobs require protected refs and protected runners. Ref protection uses the same authenticated exact-branch
lookup as publication; a job variable is not proof. Runner protection is a GitLab administrator's runner setting
that the job cannot observe, so it is an operator prerequisite, like the tags. Tags prove neither capacity nor
isolation; this is an operator-trusted boundary, not an attested sandbox. A failed device check fails with
`engine-capability` and no partial output.

The following refusals describe the accepted contract and are not external evidence. They produce no partial
output and use `engine-capability`, except for the tags rule:

- No `gitlab.runners.<platform>.disk` route for the producer's platform.
- An unsupported producer or format: anything other than direct-Packer QCOW2 with a digest-pinned toolchain.
  ADR-18 §1 proposes allowing an in-group produced toolchain instead, after separate disk acceptance,
  implementation, and contract tests. Its bind probe would use the pinned disk bootstrap during preparation.
- `publication` set alongside a disk output.
- Internal tools in the Plan.
- `merge_request_event` among the admitted pipeline sources.
- A runtime other than Docker.
- `diskEvidence` or `diskEvidenceOverrides` set.
- Disk tags equal to, a subset of, or a strict superset of any platform's ordinary tags, or of another platform's disk tags: `invalid-catalog` during
  Environment validation before any job, so each side has a tag the other lacks. #738 implements this check.
  Tags may overlap; equality and containment are refused. A runner takes a job only if it carries every tag the job requests, so each disk runner must lack at least one tag of every ordinary route's tag set and of every other disk route's tag set. The generator emits ordinary jobs with only their ordinary route's tags and never with a disk-only tag.
- An unprotected ref, rejected by the authenticated protected-branch lookup.

For each platform with disk outputs, the generated pipeline has a separate disk bootstrap job on that platform's
`gitlab.runners.<platform>.disk` tags, under the same protected-ref rules as the disk jobs. Disk jobs consume the
`nvkr` binary only from that job, and the finalizer authenticates it as it does the ordinary bootstrap. A disk job that would use an ordinary-runner bootstrap is refused with `engine-capability`. The reason is that the protected runner should run only a binary built by its own platform's disk bootstrap. How isolated that runner is remains the operator's runner configuration. #738 implements this. This is not external evidence.

Evidence remains `static-unqualified`; ADR-13 owns admission and specifies that this route admits no disk evidence mode. The disk job
removes the raw disk and build directories it created before exit on success or failure; a lost runner can leave them
behind. Runner reuse and concurrent disk jobs on one host are operator-trusted, and NVKR does not limit them.

The disk job uploads exactly the output's raw QCOW2 payload and producer-result record as
same-Run GitLab job artifacts through the existing bounded node-carrier format, with `expire_in: 1 day` and
`access: developer`. The finalizer downloads them from the original provider job and authenticates that job and
the bounded carrier bytes before restoration, then rechecks the exact bytes and result membership against the
Plan's planned payload and producer description. It reconstructs no runtime, performs no disk inspection or
publication, and issues no receipt; there is no OCI wrapper. Workspace cleanup leaves the uploaded carrier at
the provider until expiry; GitLab can retain the latest pipeline's artifacts longer, so do not rely on one day.
The administrator-set artifact size limit is not readable by the job; an upload refused for exceeding it fails
the Run as a provider failure, not an NVKR coded error. GitLab applies the limit to the
[compressed artifact archive](https://docs.gitlab.com/ci/jobs/job_artifacts/#handle-large-artifacts), not raw QCOW2
size. The carrier is unsigned, evidence remains `static-unqualified`, and finalization proves byte
integrity only.

This first slice covers build and observation only, with no boot-asset publication or signing. Regeneration is
byte-for-byte.
The disk route is implemented, with synthetic tests for generation, admission and the workspace probe. Real GitLab
KVM runner evidence is required before any claim that this route works on GitLab. That evidence must include an
end-to-end case that successfully completes finalization using the original job's uploaded QCOW2 payload and
producer-result carrier. The evidence case uses a `required` KVM build, so it selects a KVM-enabled execution binding
and exercises the route's device check; a `preferred` build can select a class without KVM, build under emulation and
still finalize successfully. Record the pipeline and exact original disk-job and successful finalizer job IDs or links,
and the completed Run's named disk output and payload digest. The named output must be the output the original job was
planned to build, and the payload digest must equal the digest in the original job's producer-result record, which
covers the raw QCOW2 payload and not its carrier archive. The finalizer and its artifact upload also run on failure, so
an uploaded Run record alone does not establish a successful handoff. A successful build alone does not exercise the
finalizer's provider authentication and restoration. Preserve evidence connecting the finalizer's actual carrier
download to the recorded original disk-job ID, and describe how that evidence was captured.

One way to connect the finalizer's carrier download to the original disk job needs no request trace. Within one day,
before the generated job artifacts expire, collect the original disk job's outcome records, under
`.nvkr/gitlab/outcomes/` in its job artifacts, and its producer-result carrier, under `.nvkr/gitlab/carriers/`. Each
outcome record names its pipeline, its own job ID and each carrier's digest and size. Find the producer-result carrier's
entry in the outcome record and check that the collected carrier `.tar` member's SHA-256 digest and byte size equal that
entry before using it. The enclosing job-artifacts archive is not the file to hash. The producer-result record in that
carrier then holds the payload digest to compare with the completed Run. After the finalizer finishes, match its job ID,
project and pipeline to the completed Run, then capture the provider's job list for the pipeline, with each job's status
and its creation, start and finish times. Request retried jobs, which the provider's job list omits by default, and
follow all pages. An incomplete job history cannot establish the attempt. Match the outcome record's pipeline and job ID
against the captured job list. The finalizer downloads a carrier only from the provider's current job for that
operation, refuses an outcome record that names a different job ID, and refuses carrier bytes that differ from the
recorded digest or size. A successful finalizer therefore consumed the disk job that was current through its last check
of the acquired jobs. That check runs before the finalizer writes the Run record and before the provider marks it
finished. The job history identifies the attempt only when no attempt of that disk job was created between the
finalizer's start time and its finish time, inclusive. The consumed attempt is then the newest attempt of that disk job
created before the finalizer started, and it must have finished successfully before that start. The collected outcome
record must name that attempt's job ID before its producer-result record is used. A missing or tied timestamp needed for
these comparisons, or an attempt of that disk job created inside that window, requires separate sanitized download
evidence, and without it the attempt is reported as unproven. This rests on NVKR's own checks, not on a provider record
of the download.

Do not preserve the finalizer's request headers, which carry a job token or a private token. If a request trace is kept,
remove all headers, redirect locations and followed object-storage URLs with their signed query strings. Keep the
request timestamp, the target job ID, the artifact path, the response status and a sanitized record of how the capture
point ties the request to the finalizer job ID, such as a capture inside the finalizer's container, or evidence that a
runner-level capture is exclusive to that job. The timestamp places the request inside the successful finalizer's
execution window, which separates it from a later download of the same artifact. It does not separate it from another
request for the same artifact made inside that window. Without that attribution to the finalizer job, the attempt stays
unproven. Provider debug tracing prints job variables to the job log, so it cannot be used to capture this evidence. The
generated workflow rules refuse a pipeline when `CI_DEBUG_TRACE` or `CI_DEBUG_SERVICES` is visible at pipeline creation
and set to a value other than the literal `false`. They cannot see a variable set only in the runner's configuration, so
do not enable debugging there.

Declare the provider CA explicitly for private PKI. An explicit `certificateAuthority` replaces system
roots for API, carriers and isolated GitLab registry traffic. Without it, NVKR permits system roots only
when `SSL_CERT_FILE` and `SSL_CERT_DIR` are unset. These routes connect directly and ignore ambient proxy
settings. This leaves ordinary non-isolated registry behavior unchanged.

Generation owns only `.gitlab/nvkr-run/pipeline.yml`, `.gitlab/nvkr-run/plan.json` and
`.gitlab/nvkr-run/manifest.json`. Keep the root CI file operator-owned. Select
its project-local path with `gitlab.ciConfigPath` or use the default `.gitlab-ci.yml`. Remote URLs
and `file@project` are not allowed. The provider project's `ci_config_path` must match the selected path.
It may also be null or empty when the selected path is `.gitlab-ci.yml`, which GitLab reports as the default.
Any other value returns `verify-failed`.

To keep operator-internal jobs out of a public export, use a separate project-local root and Environment
for each tree. For example, keep an internal root and its Environment out of the export, and ship a
public root and example Environment. Set each Environment's `gitlab.ciConfigPath` to its own root.
Configure each GitLab project's `ci_config_path` to match. The internal root can use the `bridge` layout
for its repository jobs. The public root can use `single-include`. Create each selected root before
generation as a regular file at a clean relative path outside `.gitlab/nvkr-run/`, without symlinks in
the path. Generate and review each tree's bundle with its matching Environment. Both use the fixed
`.gitlab/nvkr-run/` namespace; different CI root paths do not create separate bundle namespaces in one
tree. Generate the public tree's bundle from its public Environment rather than copying the internal
bundle unchanged. Review the generated Plan for internal configuration before exporting. The export
owner must exclude the internal root, Environment, and other internal files. Choosing a CI path does not
perform the export. The `bridge` layout refuses root-level `include` and a second trigger, including in
hidden templates. Same-root optional includes are not supported. This approach uses separate roots.
Generation alone does not prove hosted execution.

Create the selected operator-owned root before the first generation, including for the default layout.
Select the root layout with `gitlab.rootLayout`. The default `single-include` layout remains valid unchanged
and requires no migration. Keep its root with only one local include of `.gitlab/nvkr-run/pipeline.yml`.
For `bridge`, keep repository jobs and add exactly one bridge. Root admission refuses another job or template
that references the bridge through `extends` as a string or list, a YAML anchor, alias or merge key, or
`!reference`. It could inherit the bridge's `trigger` and add `variables` that reach a second effective bridge.
Root admission also refuses a `trigger` key in any other job or hidden template, so a job extending that
template cannot become a second effective bridge. Admission checks these references and keys without evaluating
unrelated jobs. NVKR reads no other root content except `stages`. Give the bridge only `trigger`, `stage` and `rules`.
GitLab assigns a job without `stage` to `test` and rejects the pipeline when that job is included and a declared root
`stages` list omits `test`. When root `stages` is declared, any explicit bridge `stage` must name a stage in that list. When root `stages` is absent, an explicit bridge `stage` must be one of GitLab's default stages:
`.pre`, `build`, `test`, `deploy` or `.post`. The bridge may omit `stage` only when root `stages` is absent or includes
`test`. Each rule may contain only `if` and `when`,
with no `variables`, `changes`, `exists`,
`needs` or other keys. Admission checks those keys without evaluating expressions. Use `trigger:include`
with that single local file and set `strategy` to exactly `depend`. This
makes the bridge wait for the child and fail when the child fails. In the bridge layout, do not set root-level
`include`, `workflow`, `variables` or `default`, or add bridge `variables`, `inherit` or `trigger:forward`.
An included file could introduce forbidden root keys, add bridge variables or define another bridge. The
authored layout is bound into the Plan, so generated bytes do not depend on the operator-owned root outside
the manifest. Generation and execution read the root at the
selected path and confirm it matches the declared layout. A mismatch or other layout violation returns
`engine-capability` without partial output.

When `pipelineSources` is omitted, the single-include layout admits `push` and `web` and the bridge
layout admits only `parent_pipeline`. In bridge mode, an authored list naming any other source is
unsatisfiable and fails admission.
Every parent source reads as `parent_pipeline` in the child, so the child admits any parent source the
bridge rules allow. Use bridge `rules`, for example on `$CI_PIPELINE_SOURCE`, to narrow parent sources.
The child's generated rules remain the authority for child admission. Without bridge rules the bridge runs
on every branch and tag pipeline. If the child rules refuse a ref, GitLab cannot create an empty child and
the trigger job fails with "downstream pipeline can not be created, the resulting pipeline would have been empty"
([GitLab troubleshooting](https://docs.gitlab.com/ci/pipelines/downstream_pipelines_troubleshooting/)).
To keep the repository pipeline green on other refs, add bridge `rules` matching the admitted refs so the
bridge job is skipped there.
Keep all generated dependencies
and carriers inside the child. Review and commit the root and complete bundle together. Never hand-edit
generated members. Native invocation adds no cron or trigger API. Disable debug tracing and service
debugging. The projection permits at most 256 operations and 50 needs per job.
The publish job uses the per-ref resource group `nvkr-publish-$CI_PROJECT_ID-$CI_COMMIT_REF_SLUG` to serialize publication.
GitLab expands the name before the job starts, so serialization holds only while `CI_PROJECT_ID` and `CI_COMMIT_REF_SLUG`
keep their native values. Do not override them in project, group or pipeline variables.
The group is per project and ref slug, so refs such as `release/1` and `release-1` share it and wait on each other.
It prevents overlapping publication and does not order pipelines, so an older pipeline can publish after a newer one.

Reserve `GIT_STRATEGY=clone`, `FF_DISABLE_UMASK_FOR_DOCKER_EXECUTOR=true` and
`FF_GIT_URLS_WITHOUT_TOKENS=true` for the generated checkout policy. [GitLab variable precedence](https://docs.gitlab.com/ci/variables/)
allows project, group and pipeline variables to override YAML defaults, including job-level defaults.
Before submitting the pipeline, remove conflicting keys from **Settings > CI/CD > Variables** at the
project and inherited group levels, and from schedules, triggers, API/run-pipeline variables and any
applicable policy. Do not override these keys through Runner configuration. An override such as
`GIT_STRATEGY=empty` prevents checkout; disabling the umask switch can change generated-file modes.
`run generate --check` verifies committed bytes, not these external settings, and cannot establish
the prerequisite. Runtime additionally requires the token-free URL flag to remain `true` and checks
the raw root Git config and effective local/include config for the actual job and API-reader token bytes
before provider or build work. This is a bounded credential check, not a repository-wide secret audit.
Remove the override and start a fresh pipeline; never repair its checkout with chmod.

Use the provider-supplied current job's `CI_JOB_TOKEN` for current-job authentication. Separately provision
the API reader named by the Environment for project metadata including `default_branch`, pipeline
metadata, current job enumeration and original-job artifact downloads. Disk jobs and publication additionally require
read access to `repository/branches/<exact-ref>` for authenticated branch protection.
Selecting a credential kind does not grant endpoint permissions. NVKR does not introspect token grants
or verify least-privilege scopes. Provision a project-limited read-only private-token reader (such as
`read_api`), without write or broader account grants; an overprivileged token is not refused solely for
its scopes. Keep API access and masking/protection
policy scoped to the intended project and permitted pipeline sources; never put tokens in authored inputs,
generated Plans or logs. The optional API-reader job-token route has instance-specific permission requirements; project/pipeline metadata,
job-list and protected-branch reads have not been verified with this route. A separately provisioned
`private-token` reader is the alternative mechanism.

Artifact downloads may follow one authenticated provider redirect to a different HTTPS storage host,
without forwarding API credentials. Selecting the provider also trusts its storage destinations; use
runner egress policy when additional destination restrictions are required.

### GitLab job evidence and limits

The provider authenticates the exact current job and pipeline, then consumers fetch original producer
outcomes and digest-bound carriers. They retain original job IDs across retries and reject substituted,
failed, skipped, missing or corrupt members. The always-scheduled finalizer rechecks the complete closure,
recompiles the exact authored inputs and writes the shared immutable Run record. A missing final Run
record proves neither success nor absence of remote effects. The recorded complete or failed Run includes
the authenticated GitLab API, project, pipeline, finalizer job, commit, ref and source as descriptive metadata;
it grants no provider or publication authority when reloaded.

The source sharing selects a deterministic network-fetch owner for each exact repository URL, commit
and tree, and a prepared-closure owner for each additional vendor specification and native platform.
Consumers verify the owners' bounded same-Run artifacts against the Plan and fail closed if they are
unavailable or invalid, while producer identities and Build Digests remain unchanged.

This profile stays unsigned and `static-unqualified`. Optional publication selects HTTPS OCI transport,
either anonymous or the exact `publication.credentialRef: gitlab:CI_JOB_TOKEN` with anonymous access off.
That publication token is separate from API-reader provisioning. Every publication selection requires a
provider-authenticated protected branch. The authenticated route confines all
repositories to the provider-reported current project registry and independently reads back the complete
published closure. It supplies byte integrity, not signer or qualification acceptance.
Signing, stronger evidence lanes, private-source and private execution-image routes,
native-toolchain/runtime-source profiles, unsupported execution requirements, arbitrary runtime setup,
variables/services, storage extensions, object-store copying and user-selected image aliases fail admission.
GitHub-specific runtime/source refresh, qualification generation, catalog maintenance and the diagnostic
projection pilot are also outside this profile.

Disk outputs are limited to the route described above.

## Diagnostic projection pilot

GitHub and Tekton generation can exercise the in-process reference projection pilot. Add
`--projection-pilot=in-process` to a top-level `run generate` invocation, including `--check`,
with the same `--engine`, Definition and Environment. The pilot must emit the exact core bundle;
a different engine, release, Plan schema or generator ABI is rejected before Plan delivery.
Malformed or altered output is rejected before generated files are written.

This is a diagnostic trial, not a supported third-party adapter ecosystem. There is no discovery, acquisition,
registry or authored plugin selection. Generated jobs never run the selected adapter; core bundle checks and
Tekton task admission derive their expected bytes independently. GitHub runtime Plan refresh refuses pilot
selection. Byte-equivalence and refusal tests establish the projection contract, not execution of a plugin
inside a cluster or a change to the evidence lane.

## Recover interrupted qualification generation

When generation includes `--qualification-policy`, an interrupted write can leave files such as
`.github/nvkr-qualification/manifest.stage`. `--check` reports the incomplete generation without repairing
it. Changing policy or other inputs before retrying can produce `CodeWriteConflict`: the saved stage does
not match the newly requested generation, so the writer preserves it and the published files.

1. Restore the exact Definition, Environment, catalogs and pins, qualification policy, and CLI build used
   by the interrupted command. Keep the same paths and output root.
2. Repeat that original `run generate` command without `--check`, then run it with `--check` to confirm
   recovery completed.
3. Reapply the intended policy or input changes, regenerate, and check again.

Do not delete stage files or ownership manifests to force an update. If the original inputs cannot be
established, retain the files for investigation instead of guessing their ownership. The producer and
qualification bundles have separate owners; their writes are not one atomic directory transaction.

Generation neither submits the workflow to GitHub nor builds, signs, or publishes artifacts. Continue with
[Plan inspection and comparison](plan-and-graph-inspection.md) or the [Run lifecycle](lifecycle.md).
