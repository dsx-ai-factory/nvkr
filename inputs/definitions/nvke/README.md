# NVKE composite release inputs

The [release composite](nvke-release.composite.yaml) is the maintained production/nightly entry point.
It pins four NVKE family files, the [GB200 AICR member](../accelerated-clusters/nvke-gb200.yaml)
and the [management member](management.yaml), selecting 76 required outputs including
`aicr-inventory` and the architecture-neutral seed and site bundles.
Development keeps the [payload-only composite](nvke.composite.yaml) and its 62 outputs.
Family files remain authored selection owners; there are no maintained standalone family workflows.

The `aicr-inventory` catalog component runs after packaging `controller-chart`, `nvke-controller`, `postgresql`,
`spire`, `spire-crds` and `temporal`. It records exact sibling package subjects and known publication
repositories without reading a registry or Release. It is signed and admitted to the qualifier's manifest;
qualification re-projects the inventory and compares its canonical document and archive envelope.
Production and nightly derive independently for their respective namespaces. Development attempt relocation
remains unsupported for outputs containing this producer.

The composite declares `aicr-inventory` as an ordinary `bundle-oci` output with an explicit catalog and
component selection. The `release-inventory` builder emits one file using `schema: aicr-inventory-v1`;
packaging preserves the gzip archive member `artifacts/inventory.yaml`. Its `materials` map binds each
inventory name to an exact chart or image output in this Run. Tool producers can consume this file as a
material after those sibling packages complete.

New authored inputs must replace `derivedOutputs` and `derived.encoding` with this declaration.
The inventory Build identity changes because it now binds a producer graph, schema, publication prefix,
and every material's inventory name, output name, kind and Build Digest. The composite Definition, Plan,
generated bundle and Release identities also change. Member Definition pins and unrelated payload Build
identities remain unchanged. Historical saved records retain their original interpretation; the migration
does not make their derived inventories into component outputs.

The composite-owned `management-seed-provisioned` and `management-site-capnico`
outputs each use native AMD64 AICR to produce one architecture-neutral bundle.
Each includes its own recipe and inventory producers and consumes sibling chart packages and two-platform
image indexes. The management member supplies its internal runtime producer, built
within the Run. ARM64 execution requires its own result and evidence outside Release
membership; the AMD64 result cannot substitute for it.

The [ARM64 check-only workflow](../../../.github/workflows/management-arm64-diagnostic.yaml)
retains its own native executable hash, fixture-based recipe and bundle layout, and verification
results. Its dispatch requires the exact reviewed commit. This diagnostic does not publish and does
not exercise production inventory or the Run-built runtime. Record its immutable Run reference beside
the production Run that exercises the AMD64 pin; neither reference substitutes for the other.

These are reference-only bundles. Operators supply install-time values, Secret
contents and chart/image registry credentials. The [catalog guide](../../catalogs/management-clusters/README.md)
owns the dynamic-value responsibilities and the Temporal image-tag exception.
NVKE bootstrap and verification of chart bytes fetched during installation remain
separate follow-ups. Native local-publication and hosted acceptance are not recorded
by this wiring change; qualification-named policies do not enable the retired lane.

## Working Definitions for an NVKE GPU site

| Member | Outputs | Scope |
|---|---:|---|
| [Core](core.yaml) | 26 | Controller, CLI/operator tools, profiles, NICo charts/images and provisioned infrastructure provider |
| [Services](services.yaml) | 25 | SPIRE, PostgreSQL, Temporal and local-path charts/images |
| [Disks](disks.yaml) | 4 | Ubuntu 26.04 plain/public-bootstrap FDE, AMD64 and ARM64 |
| [Disks Ubuntu24](disks-ubuntu24.yaml) | 4 | Ubuntu 24.04 plain/public-bootstrap FDE, AMD64 and ARM64 |
| [Management](management.yaml) | 11 | Seed PostgreSQL and management NKTP charts and nine two-platform image indexes; the native AICR runtime is an internal tool |
| [GB200 AICR](../accelerated-clusters/nvke-gb200.yaml) | 3 | Kubeflow training Helm, Flux and Argo CD bundles |
| [Validation (optional)](validate.yaml) | 1 | Source-built `nvke-validate` OCI image index for AMD64 and ARM64; excluded from the maintained composites |

The optional validation Definition uses the shared NVKE `v0.25.0-rc.6` source pin and selects its own
NVKE catalog references and ordinary scanner/signing tools. Downstream composites may pin it as an
additional complete member; it does not enlarge core or the maintained release and development selections. Its compile-pair entry reuses the core Environment
as a comparison fixture, without enrolling a standalone workflow. See the
[catalog guide](../../../docs/catalogs-and-components.md#nvke-validation-image) for its source contract
and evidence limits.

Only the release management member carries NKTP 0.4.0; development retains its
existing selection. Management NKTP uses the independently pinned `management-nktp`
source; this does not change the NKTP selection used by NVKE's own installer.
NVKE `v0.25.0-rc.6` installs the NKTP `0.4.0` chart from NGC's public Helm repository.
A Release that lacks that chart leaves NVKE on its public repository. The NVKE
pin set still locks the chart's version and archive digest.

The `provisioned-provider-chart` output contains the Helm chart named `cluster-api-provider-provisioned`.
In pinned production releases, the chart is version `0.1.0`. Its appVersion is the full `nvke-provisioned-provider` commit in
[`pins.lock.yaml`](../../catalogs/nvke/pins.lock.yaml). The production provider image uses the release-aligned NVKE `v0.25.0-rc.6` source.
Nightly builds the chart and image from the NVKE `main` commit frozen for that Run. Find the NVKE commit in
`plan.json` under `runtimeInputs.sources` in the [nightly Run's `nvkr-runtime-inputs` artifact](../../../docs/nvke-nightly.md#dispatch-a-complete-floating-gpu-site-candidate).
The exported Release lists the image digest under `cluster-api-provider-provisioned`.
NVKR writes the same Run's AMD64/ARM64 provider image index digest to `manager.image.digest`.
Set `manager.image.repository` to the provider image repository from the Release description when installing.
The seed bundle binds this repository and digest from its inventory. The seed PostgreSQL chart
uses the same in-Run packaging runtime as the provider chart, supplied by the core member.

The [site consumption guide](../../../docs/release-quickstart.md#install-an-nvke-site-from-the-releases)
owns consumer verification and downstream installation. The [November 6 composite Run, attempt 2](https://github.com/dsx-ai-factory/nvkr/actions/runs/42131864402/attempts/2)
covers its exact candidate; current-head execution, independent verification, qualification and guest boots remain separate acceptance work.

### GPU site composite

| Purpose | Environment | Workflow | Publication prefix |
|---|---|---|---|
| Pinned production | [github-nvke.yaml](../../environments/github-nvke.yaml) | `nvkr-run-nvke.yml` | `ghcr.io/dsx-ai-factory/nvkr/candidate/nvke` |
| Branch development | [github-development.yaml](../../environments/github-development.yaml) | `nvkr-dev.yml` | `ghcr.io/dsx-ai-factory/nvkr/development/runs/<run>/attempts/<attempt>` |
| Floating-source candidate | [github-nvke-nightly.yaml](../../environments/github-nvke-nightly.yaml) | `nvkr-run-nvke-nightly.yml` | `ghcr.io/dsx-ai-factory/nvkr/nightly/nvke` |

Future production and nightly releases use the prefixes above. Any artifacts already published under `candidate/gpu-site`, `nightly/gpu-site` or historical
`m2-candidate/gpu-site` stay at their original paths; this rename does not move or delete them. External consumers may still pin those repository paths and digests. Keep those exact
references when consuming existing releases; use a new Run's published reference when adopting the renamed
namespace. Replacing a path segment in an old digest-pinned reference does not migrate that release.

All three producers are manually dispatched. The separate [AMD64 nightly E2E](../../../docs/nvke-nightly.md)
is scheduled and builds/tests locally. Floating-source NVKE nightly freezes its declared upstream main refs
once per Run. Builds fetch those repositories independently so the reviewed job dependencies stay the same
when two pins resolve to one commit. Development retains isolated credentials and admitted branches. Production and nightly signing identities name their exact new workflows on main; consumers must
explicitly select the corresponding trusted identity. Existing historical roots retain their original signer.

```sh
gh workflow run nvkr-run-nvke.yml --repo dsx-ai-factory/nvkr --ref main
gh workflow run nvkr-run-nvke-nightly.yml --repo dsx-ai-factory/nvkr --ref main
```

Every composite Run rebuilds every output, including eight native disk bakes. Member Release reuse and local
composite qualification rehearsal remain unsupported. Complete-composite qualification uses independent
[production](../../policies/nvke-composite-qualification.yaml),
[development](../../policies/nvke-composite-development-qualification.yaml) and
[nightly](../../policies/nvke-composite-nightly-qualification.yaml) policies. The production/nightly qualifier
runs after its exact producer completes; its native smoke worker is reusable only by the qualifier.
AICR archive checks establish artifact validity, not deployment or application compatibility.

## Generate and check the maintained workflow

After editing a member, update its digest pin and regenerate through the owner:

```sh
bin/nvkr definition pin --definition inputs/definitions/nvke/nvke.composite.yaml
bin/nvkr definition pin --definition inputs/definitions/nvke/nvke-release.composite.yaml
make nvke-generate
make nvke-check
make workflows-generate
make workflows-check
```

`make pipeline-dev-run PIPELINE_DEV_REPO=dsx-ai-factory/nvkr` dispatches a clean pushed admitted branch.
See [development setup](../../../DEVELOPMENT.md#test-pipeline-changes-on-a-feature-branch).
Source resolution may need network access even during generation. No generated file is hand-edited.

## Reuse a maintained member in a downstream project

Copy each needed member Definition and its complete set of upstream input files, including transitive
references, unchanged into the downstream input root as ordinary tracked files. Keep the relative
directory layout. Member Definitions resolve their catalog and overlay paths from their own directory.
Record the upstream commit. During maintenance, compare the copied bytes against that commit. To
upgrade, re-copy those files from the selected new commit and pin the downstream composite again. The
example copies all of `inputs` for simplicity. A smaller copy must include every selected member and
its complete set of required input files.

Run from an empty downstream input root; the current working directory is the input root for these
commands. Set `NVKR_SOURCE` to an NVKR Git checkout and `NVKR_BIN` to an absolute path to the built CLI.
Use Bash with `set -euo pipefail` enabled so a failed archive or extraction stops the example:

```sh
mkdir -p vendor/nvkr
git -C "$NVKR_SOURCE" rev-parse HEAD > vendor/nvkr/UPSTREAM_COMMIT
git -C "$NVKR_SOURCE" archive "$(cat vendor/nvkr/UPSTREAM_COMMIT)" inputs | tar -x -C vendor/nvkr
cat > recipe.composite.json <<'EOF'
{
  "apiVersion": "nvkr.dev/composite-definition/v1",
  "kind": "CompositeDefinition",
  "metadata": {"name": "input-root-trial"},
  "members": [{
    "name": "nvke-services",
    "definition": "vendor/nvkr/inputs/definitions/nvke/services.yaml",
    "digest": "sha256:0000000000000000000000000000000000000000000000000000000000000000"
  }]
}
EOF
"$NVKR_BIN" definition pin --definition recipe.composite.json
"$NVKR_BIN" definition validate --definition recipe.composite.json
```

The resulting layout includes:

```text
recipe.composite.json
vendor/nvkr/UPSTREAM_COMMIT
vendor/nvkr/inputs/definitions/nvke/services.yaml
vendor/nvkr/inputs/catalogs/...
```

Commit the composite, commit record, and copied inputs in the downstream project before hosted use.
Checkout authentication requires selected inputs to be tracked and match their committed bytes;
local pinning and validation do not check that requirement. Pinning updates the member digest in the
composite. It does not modify the copied member. Git submodules cannot supply these inputs. Checkout
authentication refuses selected submodule paths, and generated GitLab jobs do not fetch submodules.
Local member and catalog paths must be relative and resolve beneath the input root.
Selected input files must be regular files, with no symlinks in their paths. Remote Definition members
are deferred by [ADR-26](../../../docs/adr/0026-definition-composition.md). For GitLab root selection and
public exports, see [native GitLab execution](../../../docs/generate-pipeline.md#native-gitlab-execution).
Validation and generation do not prove a successful hosted Run.

## Historical core selection failures

The core family again selects the five NICo outputs; the ARM64 AICR CLI remains unselected. A
development Run of the [GPU site composite](#gpu-site-composite) at `ee5d61d1`, before those outputs were
removed from the core member's selection, failed
both ([41789718662](https://github.com/dsx-ai-factory/nvkr/actions/runs/41789718662)): the
[NICo `nico-chart` fetch](https://github.com/dsx-ai-factory/nvkr/actions/runs/41789718662/job/126440623326)
and the [AICR publication bundle](https://github.com/dsx-ai-factory/nvkr/actions/runs/41789718662/job/126445930388).
That Run's source admission refused infra-controller `v2.3.0` because
`pxe/mkosi.profiles/scout-oss-aarch64/mkosi.extra/etc/systemd/system/multi-user.target.wants/forge-scout.service`
is an absolute symlink ([#375](https://github.com/dsx-ai-factory/nvkr/issues/375)). Source acquisition now
preserves that upstream link as exact link text without following it. The maintained catalog declares all
five transitive child repositories, including DOCA Platform's nested external-attacher. Hosted NICo build
acceptance remains pending.
Publication requires one bundle entry per subject,
and the AICR executable output carries its `aicr-attestation.sigstore.json` companion as a second entry. The
GB200 AICR bundle builds AICR from its own pinned source and does not need this CLI.

## Standalone workflow retirement

The standalone family bundles and the old combined production/qualification bundle are retired by the
explicit 2026-11-17 [ADR-26 U10 decision](../../../docs/adr/0026-definition-composition.md).
The former [combined Definition](definition.yaml) and standalone family Environments remain comparison and
authoring fixtures; they are not enrolled releases. The decision supersedes the former hosted/consumer/output-
equivalence retirement prerequisites without claiming that missing acceptance evidence now exists.
The composite keeps the same member selections and Build identities; production/nightly rename their workflow,
Environment, Plan and qualification-policy identities. That retirement left existing registry prefixes unchanged.

## Selected artifacts and their owners

Rows marked "not selected" are catalogs that stay in the repository although no maintained Definition
selects their outputs.

| Output group | Owning inputs | Selection |
|---|---|---|
| CLI | `../../catalogs/nvke` | `nvkectl` executable index with Linux AMD64 and ARM64 children, from the shared NVKE v0.25.0-rc.6 source pin |
| Controller and charts | `../../catalogs/nvke` | AMD64/ARM64 aggregate `nvke-controller`, image-bound `controller-chart`, PostgreSQL, SPIRE, SPIRE CRDs and Temporal chart packages. The NVKE pin set also locks the NGC NKTP 0.4.0 chart that NVKE `v0.25.0-rc.6` installs; no output selects that chart. The management member selects its independently pinned NKTP chart separately |
| Management NKTP | `management.yaml` and `../../catalogs/nvke` | `management-nktp` chart and eight `management-nktp-*-image` indexes, each with AMD64 and ARM64 payloads |
| Inventories and management bundles | `nvke-release.composite.yaml`, `../../catalogs/nvke` and `../../catalogs/management-clusters` | `aicr-inventory`, `management-seed-provisioned` and `management-site-capnico`; the native AICR runtime belongs to the management member |
| Operator tools | `../../catalogs/tools` | `operator-tools` executable index with Linux AMD64 and ARM64 children, each containing Helm and kubectl at the same pinned versions. kubectl 1.37 supports API servers within one minor version (1.36 to 1.38); use a compatible client for a 1.35 cluster. |
| Node images | `../../catalogs/node-images` | Separate native AMD64 and ARM64 plain and public-bootstrap FDE QCOW2s, with explicit material producers; the Disks Ubuntu 24 family adds `../../catalogs/node-images/variants/ubuntu24.json` |
| Seed database | `management.yaml` and `../../catalogs/nvke` | `seed-postgresql` chart 0.1.2 and `seed-postgresql-image` from the runtime catalog |
| Deployment images | `../../catalogs/runtime-dependencies` | Sixteen image indexes, each requiring AMD64 and ARM64: seed and site PostgreSQL, eleven SPIRE images including OIDC test hooks, and three Temporal images |
| CAPNICo | `../../catalogs/nvke` and `../../catalogs/capnico` | Existing `capnico-controller` image index and `capnico-chart`, packaged from the same v0.3.0 source commit |
| Default StorageClass (services family only) | `../../catalogs/local-path-provisioner` | Source-packaged `local-path-provisioner` chart from Rancher `v0.0.37`, one chart per native architecture with its acquired provisioner and BusyBox helper images bound by digest |
| NICo charts (core family) | `../../catalogs/nico` | Source-packaged `nico` umbrella, `nico-prereqs` and standalone `nico-flow` charts from one infra-controller `v2.3.0` pin, each stamped `2.3.0` |
| NICo images (core family) | `../../catalogs/nico` | Source-built `nico-core-image` and `nico-flow-image`, each one OCI index requiring AMD64 and ARM64, from the same infra-controller pin |
| Controller profiles (core family only) | `../../catalogs/nvke` | `controller-profiles`, the same `nvke-nico-reference-profiles` build as `nico-reference-profiles-fixture`, which the core family therefore omits: the two NICO test config profiles and their runbooks, not fleet configuration. NVKE's `--release` deploy path requires this artifact name for the controller item, so the Release must carry it even when a site sets `images.profiles` to override the image. The composite selects this name through the core member |
| Provisioned infrastructure provider | `../../catalogs/nvke` | Image-bound `provisioned-provider-chart` and the source-built AMD64/ARM64 `cluster-api-provider-provisioned` index. The packaging runtime stays internal to the Run |
| Reference-profile fixture (combined Definition only) | `../../catalogs/nvke` | `nico-reference-profiles-fixture`, one AMD64/ARM64 content image containing the two NICO test config profiles and their runbooks, not production fleet configuration |
| Bootstrap runtime images | `../../catalogs/nvke` | CAPI core and kubeadm bootstrap/control-plane retain separate native outputs. Five cert-manager image indexes cover controller, cainjector, webhook, startup API check and ACME solver; the cert-manager chart is pinned to v1.21.1 |

The core executable indexes replace the former architecture-suffixed outputs without changing native
producer selections or Build Digests. Pulling either output writes both `linux-amd64/` and `linux-arm64/`
directories. The legacy combined Definition retains its native outputs as comparison fixtures.

### Runtime image output migration

The unsuffixed PostgreSQL, Temporal, SPIRE and cert-manager image outputs now contain exactly
`linux/amd64` and `linux/arm64` children. Their former `-arm64` output names are removed; consumers use
the unsuffixed name and the index digest on either architecture. This also applies to
`spiffe-csi-image` and `csi-node-driver-registrar-image`. Every child retains its own acquisition result
and evidence. CAPI and local-path-provisioner native pairs are unchanged.
For example, replace `postgresql-image-arm64` with `postgresql-image` and its index digest;
keep `capi-controller-image-arm64` for the existing native ARM64 CAPI output.

`capnico-chart` contains the upstream chart named `capi-provider-nico`. Its recipe stamps version
`0.3.0` from `ReleaseVersion`, with the same authored `commitVersion` for nightly commit pins.
Consumers use the output repository while Helm reads the chart's internal name. The chart accepts a
complete digest reference through `manager.image.repository`; that value must use `capnico-controller`'s
index digest. cert-manager includes the startup Job and the controller's ACME solver image argument,
as well as its three long-running controllers. Rendering checks do not establish installation acceptance.

The internal `capnico-chart-runtime` producer builds the shell/tar packaging environment inside each
Run, using a digest-pinned Alpine construction base. The chart consumes that observed native runtime
through `toolchainTool`; the runtime is never published or selected as a prebuilt toolchain.

The earlier rendering of PostgreSQL, SPIRE, Temporal and cert-manager with NVKE v0.23.0 values
(excluding NKTP) accounted for 17 runtime images: one PostgreSQL, eight SPIRE, three Temporal
and five cert-manager images.
This includes init containers, install/upgrade Jobs and cert-manager's dynamically selected ACME solver.
SPIRE's OIDC test hooks add `spire-test-busybox-image`, `spire-test-step-image` and
`spire-test-toolkit-image`, bringing that selected set to 20 images. Management NKTP 0.4.0 is now
carried separately by `management.yaml`; those eight image indexes are outside this earlier rendering scope.

The maintained Definitions do not yet select NVKE's seed PostgreSQL chart 0.1.2 or its image.
The site keeps the Bitnami chart and image. The site-configuration bundle awaits a configuration chart
from NVKE. No replacement chart source or configuration profile is authored here.

### Additional release members and their source contracts

These are declarative catalog additions, not NVKE-specific compiler behavior. The existing generic
BuildKit, source-vendor, Helm and acquired-image routes build or acquire them. Each OCI index requires
both native subjects, including acquired images whose child manifests retain their upstream digests. Existing outputs remain required.

| Member | Selection mirrored from pinned upstream inputs | Boundary |
|---|---|---|
| CAPNICo | NVKE's selected `deploy/nico/capnico/capnico.yaml` names controller `v0.3.0-rc.1`; NVKR builds the `v0.3.0` release from CAPNICo's own Dockerfile | Independent source pin and source build, not the provisioned infrastructure provider |
| NICo charts | Not selected by NVKE's pin set; the site installs `nico`, `nico-prereqs` and `nico-flow` from infra-controller's `helm`, `helm-prereqs` and `helm/nico-flow` directories. `v2.3.0` is the latest non-candidate release; subcharts are vendored as local directories and the Flow chart has no dependencies, so packaging is offline | Charts plus the Core and Flow images. Since `v2.3.0` Flow is a standalone release that the umbrella excludes, so it is packaged as its own chart. The prerequisite chart's helmfile-installed operators and third-party images are not selected |
| NICo images | infra-controller `v2.3.0`'s own Dockerfiles. Flow: `rest-api/docker/production/Dockerfile.nico-flow` with `golang:1.26.4` and `nvcr.io/nvidia/distroless/go:v4.0.8`, both bound by index digest. Core: `dev/docker/Dockerfile.release-container-{x86_64,aarch64}` on bases built from the native `Dockerfile.build-container-*` and `Dockerfile.runtime-container-*`, bound by digest. Those bases' `FROM` lines carry upstream's own digest pins, and both receive the Kea package version recorded in `dev/docker/kea.version` | Flow is the only REST image the packaged charts reference, through the standalone `nico-flow` chart; the standalone REST charts are excluded from the umbrella package and not selected. An authenticated component patch sets `CARGO_BUILD_JOBS=1` in both Core release builders, bounding Cargo compiler concurrency while preserving upstream's linkers. A second authenticated patch removes the release containers' full-debug override, using the `line-tables-only` release profile from upstream's `Cargo.toml`. This is a temporary NVKR-side deviation until large-artifact support lands; hosted build memory and export capacity remain unverified. A cold Core Rust build may exceed the generated hosted build-job budget; a hosted Run must prove it. Apart from Kea, both bases still install unpinned public packages and tools at build time. Core stamps version `v2.3.0`, revision `abc446b3` and the pinned commit's date from build arguments derived from the source lock; the date argument is upstream [#6896](https://github.com/dsx-ai-factory/infra-controller/pull/6896)'s `CI_COMMIT_TIMESTAMP`, rendered in UTC rather than with upstream CI's committer offset. Flow stamps the same version, but its Dockerfile declares no revision argument |
| Default StorageClass | Rancher publishes `rancher/local-path-provisioner` images but no Helm repository; the chart is packaged from `deploy/chart/local-path-provisioner` at `v0.0.37`, whose values select image `v0.0.37`. The chart's `busybox:latest` helper is replaced by an explicit `1.37.0` selection | A hashed source patch adds empty `image.digest` and `helperImage.digest` values that render `@digest` when set; unset renders are unchanged. Acquired images are native outputs, so each chart binds one architecture's digests; a mixed-architecture cluster needs a separate index migration for these two images |
| Reference-profile fixture | The selected NVKE fixture Dockerfile, `nico-vms-cp.yaml`, `nico-vms-worker.yaml` and sibling runbooks | The composite delivers it as `controller-profiles`; `nico-reference-profiles-fixture` is only in the former combined comparison input. The control-plane profile skips its pre-join reboot. It must not be installed as production fleet configuration. No empty/failure-test config profile, placeholder example, copied OSProfile or new Dockerfile/patch is added |
| CAPI and cert-manager images | Selected NVKE `make/tool-versions.mk` chooses CAPI `v1.13.6`; its published provider manifests name the three controllers, and its clusterctl config selects cert-manager `v1.21.1` | Acquired runtime images only. Provider manifests/metadata and installation remain a separate consumer contract |

These version selections are explicit mirrors of the pinned upstream files, not live imports. A future
upstream version bump requires a reviewed catalog/lock update; automatic source-to-catalog version drift
detection is not implemented.

### Setting NICo image values from the Release

The core family selects the five NICo outputs again. Source acquisition is exercised, while hosted
artifact-build and Release acceptance remain pending ([historical failures](#historical-core-selection-failures)).
The following consumer steps require a successfully published and authenticated Release.

The `nico` chart is not image-bound. It renders `<repository>:<tag>`, so the consumer sets the values.
First authenticate the Release under your identity and issuer policy with `nvkr release verify --scope
artifact-publication` ([Lifecycle](../../../docs/lifecycle.md)); `nvkr release browse` does not verify
signatures or payloads. The maintained candidate publishes to private GHCR packages. Without
`--anonymous`, `release verify` reads signature, provenance and SBOM bundles with the same registry
keychain as payloads, so log in first. That private read is contract-tested only; no private-registry
verification has been re-run since it changed.
`release verify` writes the verified Release to stdout, so save it:

```sh
nvkr release verify \
  --reference "$RELEASE_REF" \
  --lane pipeline-attested --scope artifact-publication \
  --identity-regexp "$BUILD_IDENTITY_REGEXP" --issuer "$OIDC_ISSUER" \
  --cosign "$COSIGN_PATH" --cosign-digest "$COSIGN_DIGEST" > release.json
```

Take each digest from the verified Release's `.artifacts[]` record with the matching `name`; with the
exact-input flags, the Release is under `.release`, so read `.release.artifacts[]`. `nico` and `nico-flow` are
chart manifest digests, and `nico-core-image` and `nico-flow-image` are their two-platform OCI image
index digests, not the Release root or a per-platform child manifest. Then pass a digest-qualified tag,
because Kubernetes pulls `name:tag@sha256:…` by digest. Upstream's
[setup](https://github.com/dsx-ai-factory/infra-controller/blob/abc446b33dc773d9b8c7f41b54cccf812758b165/helm-prereqs/setup.sh)
installs Core as `nico` in namespace `nico-system`, which its prerequisite phases prepare and Flow addresses
as `nico-api.nico-system.svc.cluster.local:1079`. It installs Flow as its own `flow` release in
namespace `flow`, where `nico-prereqs` delivers its database credentials and the site agent expects
`flow.flow.svc.cluster.local:50051`; the umbrella no longer contains Flow. Install it from the separate
`nico-flow` chart and set Flow's own repository, which otherwise derives
`<global.image.repository>/nico-flow`. The chart renders its own `flow` Namespace, labeled so the site CA
syncs into it, so `--create-namespace` would leave a namespace Helm refuses to adopt. As upstream's setup
does, apply the chart's Namespace first and mark it for adoption by the `flow` release:

```bash
digest() { jq -er --arg n "$1" '[.artifacts[] | select(.name == $n)] | if length == 1 then .[0].digest else error("want one \($n)") end' release.json; }
CHART_DIGEST="$(digest nico)"
FLOW_CHART_DIGEST="$(digest nico-flow)"
CORE_DIGEST="$(digest nico-core-image)"
FLOW_DIGEST="$(digest nico-flow-image)"
helm pull "oci://$PREFIX/nico@$CHART_DIGEST" --untar
helm pull "oci://$PREFIX/nico-flow@$FLOW_CHART_DIGEST" --untar
helm install nico ./nico --namespace nico-system --create-namespace \
  --set global.image.repository="$PREFIX/nico-core-image" \
  --set global.image.tag="v2.3.0@$CORE_DIGEST"
FLOW_ARGS=(--namespace flow
  --set images.flow.repository="$PREFIX/nico-flow-image"
  --set images.flow.tag="v2.3.0@$FLOW_DIGEST")
helm template flow ./nico-flow "${FLOW_ARGS[@]}" --show-only templates/namespace.yaml | kubectl apply -f -
kubectl annotate namespace flow meta.helm.sh/release-name=flow meta.helm.sh/release-namespace=flow --overwrite
kubectl label namespace flow app.kubernetes.io/managed-by=Helm --overwrite
helm install flow ./nico-flow "${FLOW_ARGS[@]}"
```

`PREFIX` is the Environment's publication prefix. Each output is published at `$PREFIX/<output>`;
`$PREFIX/releases-<output>` holds only its internal metadata root (ADR-20). Each chart's `2.3.0` tag is
only a discovery hint; use `helm pull "oci://$PREFIX/<chart>" --version 2.3.0` only when your Helm version
rejects `oci://…@sha256:…`, and then compare the pulled chart's manifest digest with its recorded digest before installing. The Core image
serves the umbrella chart's services that read `global.image`. The default-enabled `nico-ntp` subchart uses
its own upstream image (`dockurr/chrony`), which this Release does not build; consumers must assess or
relocate it.

Until then, consumers must explicitly relocate/bind those references; chart and image delivery alone
does not prove offline installation or that a deployed workload uses the signed image outputs.

The controller and CLI now select NVKE `v0.25.0-rc.6`. The config-only reference image is not a complete
provisioning configuration. Fleet payload selection and delivery of the Kubernetes release resources
remain separate consumer work; updating source pins does not establish deployment acceptance.

The catalogs and their machine-managed locks own exact commits, versions, archive/member hashes and
native image digests. Do not maintain a second digest table in documentation. PostgreSQL and SPIRE Bash
retain their source-owned index digests as well as the selected native child pins; acquisition checks
actual parent-to-child membership before using the native image.

Every NVKE release-family source selects one release, NVKE release candidate `v0.25.0-rc.6` at
`dadd39df3fee99ce9ddd20a119b1a4e040c0968c`, which contains the merged optional-input implementation (NVKE PR 2419).
That covers OS assembly, the base agent and SPIRE packaging, the sysconfig, boot and identity packages,
and Calico, kubeadm and DOCA OVS acquisition. The provisioned-provider chart and the explicitly frozen overlays keep their own
pins; the [catalog maintenance guide](../../../docs/catalog-maintenance.md) lists them. The release
is a candidate tag until NVKE tags `v0.25.0`. The `nvke-doca-ovs` producer fetches the source-locked DOCA OVS
`3.5.0` debs for Ubuntu `26.04` (`24.04` under the Ubuntu 24 overlay) and supplies them as the sixth
image-inputs material, which the source's composer requires. The complete [nine material bindings](../../catalogs/shared/node-images.yaml) are declared in the shared node-images catalog. NVIDIA publishes these packages without source.
SPIRE stages `1.14.1` and TPM plugin `1.9.0`. The updated package adapter selects the
WLI v1.15.0 IMDS executable as an authenticated native material, passes its digest
to NVKE's optional package input, and requests Debian revision `5`. It verifies the
executable extracted from the Debian package before image-input composition and Packer.
The selected OS and SPIRE pins contain that optional-input contract. TPM remains
the default attestor; supplying the binary does not select `dsx_imds`.
SPIRE server/container outputs retain their separately pinned chart-selected versions.
The base agent package stamps its selected tag; the explicitly frozen local/TCG
agent, image-input and disk overrides retain `v0.23.0`. Real package execution, guest boot and two-architecture
attestation acceptance remain separate follow-ups.
These updated inputs do not establish a new build, source-review acceptance or runtime result.
The pinned commit's source-owned direct-Packer contract receives `capture_apt_acquisitions=true` and exports
`non-fde/apt-acquisitions.tar` or `fde/apt-acquisitions.tar`, which each producer declares through `packer.acquisitionArchive`.
The source's composition command receives the required explicit native `--architecture` argument.
The selected material projection binds `image-inputs` as `archive`, `installer-iso` as `disk-image`, and `guest-syft` as `executable`
under `nvke.nvidia.com/os-image-materials/v1`; every selected material and disk target retains its own architecture.

This composite remains a candidate; its selection does not complete product acceptance. The production target Environment reuses
the existing registry credential, source access and workflow signing policy, but publishes only under
the separately authored `ghcr.io/dsx-ai-factory/nvkr/candidate/nvke` prefix. The maintained signer identity
admits only `main`; the temporary branch-test exception has been removed after the
cancelled attempt. Candidate execution is not organizational publication acceptance. Native disk
execution classes select the two ARC KVM pools under `githubARC: native-kvm-v1`. They describe requested
capacity, not observed allocation. Each disk job builds the selected Packer runtime
from the repository Dockerfile with rootless BuildKit, loads it into the job's
Docker daemon, and admits the computed image identity. Runtime archives and use
records remain bound to the original Run. No separately published Packer or
inspector image, private toolchain root, or reader credential is required.
The candidate Environment selects Docker through the existing typed runtime controls;
it declares no storage-driver field or ambient runtime-variable workaround. Storage behavior
is admitted and observed by the existing runtime owner. The historical explicit-VFS probe
is diagnostic evidence, not this Environment's configuration or production approval.
Runner labels do not establish observed runtime capacity.
The maintained development, production and nightly Environments select:

```yaml
diskEvidence: guest-inventory-v1
```

Pinned offline Syft runs as the last Packer provisioner, including for FDE. The
CycloneDX report is downloaded to the host and removed with the scanner from the
guest before shutdown. Publication binds that report to the final QCOW2 digest.
This is a producer-guest inventory before shutdown, not an independent inspection
of the final filesystem or a bootability claim. Empty producer mode retains the
`build-provenance-v1` fallback. The former strict and installed-package modes are retired.

The product acceptance floor remains AMD64; this candidate retains ARM64 and all
eight disk outputs remain mandatory. `VerificationPolicy.minimumDiskEvidence`
defaults to `build-provenance-v1`; `guest-inventory-v1` rejects fallback evidence.
The selected minimum is policy-digest-bound. Qualified disk publication remains
unavailable. Historical runs below do not validate this runtime or evidence change;
the [live evidence reference](../../../docs/nvke-os-live-inspection.md#validation-boundary) describes validation limits.

The [customer choices guide](../../../docs/nvke-customer-choices.md) explains supplier replacement through
the existing catalog interfaces and the precise scope of its graph tests. The
[release transport evidence](https://github.com/dsx-ai-factory/nvkr/blob/e8bc47af0bc4c4017cf3dad1f13b03b1468f3643/docs/evidence/2026-10-06-m2-release-carrier-transport.md) records the
failed candidate's storage exhaustion and why correcting carrier selection alone does not complete delivery.

The [toolchain preparation guide](../../../toolchains/nvkr-packer/README.md)
lists repository-owned source locks, in-Run runtime admission and local diagnostic
preparation. Maintained manual dispatch and
production signing admit only `main`. The October 7 branch attempt at `562a609` used a temporary exact
`codex/nvke-native-arc-foundation` authored exception; it was cancelled after GitHub environment
protection rejected that branch before attestation, disk execution and finalization steps ran
([run 37661490433](https://github.com/dsx-ai-factory/nvkr/actions/runs/37661490433)).
That exception is removed from the authored inputs and regenerated bundle. No deployment-policy
entry was added, and existing unrelated entries are not changed here. Any further branch test
needs a separate non-merge candidate and actual environment admission; this maintained bundle
does not authorize it.
The equivalent validation-branch bundle completed all jobs in
[run 37533806963](https://github.com/dsx-ai-factory/nvkr/actions/runs/37533806963);
that run used a different exact branch exception and is not evidence for this PR's head.

Each disk selects its root and complete material closure: agent, Kubernetes distribution, Calico, OVN,
SPIRE, installer ISO and aggregate inputs. The source composer receives an explicit native architecture.
The direct-Packer contract opts into APT capture and declares the matching plain or FDE acquisition archive under the
source-owned material projection. Capture byte correspondence alone does not authenticate repository
origin or establish a complete installed-software inventory.

The maintained Environment selects `guest-inventory-v1`: the pinned offline scanner
collects inventory before guest shutdown, bound to the final qcow2 digest. This remains
producer evidence; hosted acceptance is pending for both architectures. The composite authenticates each held
disk and its live producer/material subjects, signing the actual per-output scope.
Deep content inspection and reconciliation remain separate from package inventory.
A successful composite pipeline still
requires every named output, exact-subject evidence, publication, signing and verification; deferral
cannot substitute for those gates or establish qualified reproduction.

## Native execution and publication

`nvke-node-fde-amd64` and `nvke-node-fde-arm64` select the pinned source's
`nvke-node-fde.qemu.nvke-fde` target and `fde/nvke-node.qcow2` output. They reuse each architecture's existing
material producers and native toolchain. Each explicitly declares the public bootstrap `luks_passphrase: changeit`;
no private passphrase or new secret channel is admitted. Guest-inventory publication binds `luks2` through
the wrapper and signed release metadata. Independent post-build FDE inspection and qualified reproduction remain
unsupported. The [historical source audit](../diagnostics/fde-audit.md) records the prior pin's shared-key
limitations; it is not an audit of the beta update. These diagnostic images make no deployed confidentiality
claim, even after TPM enrollment. `swtpm` is not required for the bake.

The Disks Ubuntu 24 family's `nvke-node-image-ubuntu24-<arch>` and `nvke-node-fde-ubuntu24-<arch>` outputs add the
[Ubuntu 24 overlay](../../catalogs/node-images/variants/ubuntu24.json) to the same catalog stack. It replaces the
installers, the agent, DOCA OVS and the four disk producers with their 24.04 declarations; the targets,
passphrase, evidence mode and every other material producer are unchanged. The
[Ubuntu 24 inputs](../diagnostics/ubuntu24/README.md) record the agent's libc contract and installer pins.
The composite Environment keeps the native ARC route and execution classes;
all Ubuntu 24 disks select `guest-inventory-v1`, including FDE. Native Run evidence
must identify the exact outputs and commit; contract tests do not establish hosted acceptance.

The [recorded AMD64 diagnostic Run](https://github.com/dsx-ai-factory/nvkr/actions/runs/38443178035)
completed a standalone FDE bake and raw artifact retention. It did not exercise FDE publication, an ARM64
FDE bake, or the maintained release composite. Those operational acceptance checks remain outstanding.

`../../environments/github-nvke.yaml` admits only ADR-18's `githubARC: native-kvm-v1` route on
`arc-amd64-kvm` and `arc-arm64-kvm`, with required native KVM. Each execution class requests 8 CPUs,
36 GiB memory, 224 GiB workspace capacity and a six-hour disk-producer budget. Declarations are admission
budgets, not observed allocation or general runner-capacity guarantees. Docker uses the typed runtime
and producer-declared build-network controls; no ambient storage-driver workaround is selected.

The node-image catalog selects an in-Run Packer runtime for each native disk job.
The runtime Build identity binds its source inputs; observed archive and image
identities bind execution. [Packer preparation and selection](../../../toolchains/nvkr-packer/README.md#native-preparation-and-catalog-selection)
describes the separate local diagnostic path. No current inspector profile or
published Packer pin is selected.

Publication uses the separate `ghcr.io/dsx-ai-factory/nvkr/candidate/nvke` prefix and
`publication.mode: per-output-v1`. Each output is packaged, published, signed and verified independently.
Assembly authenticates same-Plan, same-workflow metadata and evidence; it does not download payload layers.
The release remains one signed entry point. Retry assembly may retain earlier attempt identities. Successful independent retry qualification remains unproved.

Source retrieval and pinned-source revalidation read the public NVKE and OVN repositories anonymously;
native build jobs receive verified source bytes. Runtime preparation uses public
pinned inputs. Restrict `nvkr-arc`, `nvkr-release`
and the signing identity to the selected refs. Maintained production inputs
admit `main` only and contain no validation-branch dispatch exception. Ephemeral runner isolation and
provider access restrictions remain operator obligations.

### GPU system matrix

Definitions select outputs, not hardware: targets are platforms, and downstream systems own placement
([ADR-12](../../../docs/adr/0012-criteria-model-and-aicr-activation.md#1-concrete-target-platforms),
[ADR-19](../../../docs/adr/0019-clusterdefinition-and-provisioning-adapter-boundary.md#3-downstream-systems-own-deployment)).
This table maps each GPU system to the outputs it uses. NVKE's node image excludes GPU drivers and NVIDIA fabric
([NVKE `os-image/SPEC.md`](https://github.com/dsx-ai-factory/nvke/blob/2cfd00081b468d85a4894ec17e9deac13c9d8169/os-image/SPEC.md?plain=1#L192-L195)),
so the disks are per Ubuntu series and architecture, not per GPU system. Each row's Ubuntu series, kernel and
recipe requirements decide which disk a GPU system can use. Where a row names an AICR bundle, that bundle
installs the GPU stack.

| GPU system | CPU/arch | Worker disks | AICR bundle | Upstream status |
|---|---|---|---|---|
| GB200 | Grace, arm64 | `nvke-node-image-ubuntu24-arm64` (24.04, from the Disks Ubuntu 24 family) and its FDE variant. The 26.04 `nvke-node-image-arm64` and `nvke-node-fde-arm64` are built, but the GB200 AICR recipe does not admit 26.04 | `aicr-nvke-gb200-ubuntu-training-kubeflow-*` from the [GB200 Definition](../accelerated-clusters/README.md#gb200-nvke-kubeflow-training); hosted Release pending #325. Its recipe requires Ubuntu 24.04 ([leaf](https://github.com/NVIDIA/aicr/blob/935e0746dc54da890a23c1ecca998244b3a25de7/recipes/overlays/gb200-nvke-ubuntu-training-kubeflow.yaml#L25-L34), [`os-ubuntu`](https://github.com/NVIDIA/aicr/blob/935e0746dc54da890a23c1ecca998244b3a25de7/recipes/mixins/os-ubuntu.yaml#L23-L24)). AICR v1.2.0 has no NVKE inference leaf | NVKE's golden path is Ubuntu 24.04 on GB200, with streams on both series ([policy](https://github.com/dsx-ai-factory/nvke/blob/2cfd00081b468d85a4894ec17e9deac13c9d8169/release/policy.yaml#L23-L24), [streams](https://github.com/dsx-ai-factory/nvke/blob/2cfd00081b468d85a4894ec17e9deac13c9d8169/release/policy.yaml#L68-L75)). NVKE qualifies GB200 only to nodes Ready, with no GPU driver check ([overview](https://github.com/dsx-ai-factory/nvke/blob/2cfd00081b468d85a4894ec17e9deac13c9d8169/docs/qualification/overview.md?plain=1#L185-L187)). NICo lists GB200 trays ([HCL](https://github.com/dsx-ai-factory/infra-controller/blob/abc446b33dc773d9b8c7f41b54cccf812758b165/docs/hcl.md?plain=1#L24-L25)) |
| GB300 | Grace, arm64 | Same as GB200 | None: AICR v1.2.0 has no GB300 NVKE leaf ([overlays](https://github.com/NVIDIA/aicr/tree/935e0746dc54da890a23c1ecca998244b3a25de7/recipes/overlays)) | NVKE roadmap ([ROADMAP](https://github.com/dsx-ai-factory/nvke/blob/2cfd00081b468d85a4894ec17e9deac13c9d8169/ROADMAP.md?plain=1#L26)). NICo lists only the Lenovo GB300 tray ([HCL](https://github.com/dsx-ai-factory/infra-controller/blob/abc446b33dc773d9b8c7f41b54cccf812758b165/docs/hcl.md?plain=1#L27)) |
| VR200 | Vera, arm64 | Same disk outputs; AICR's VR200 recipes require Ubuntu 26.04 and kernel 7.0 or later ([recipe](https://github.com/NVIDIA/aicr/blob/935e0746dc54da890a23c1ecca998244b3a25de7/recipes/overlays/vr200-rke2-ubuntu-training.yaml#L47-L65)), which NVKR does not check against the disk | None: AICR v1.2.0 VR200 leaves are RKE2-only | NVKE roadmap ([ROADMAP](https://github.com/dsx-ai-factory/nvke/blob/2cfd00081b468d85a4894ec17e9deac13c9d8169/ROADMAP.md?plain=1#L27)). Not in the NICo v2.3.0 [HCL](https://github.com/dsx-ai-factory/infra-controller/blob/abc446b33dc773d9b8c7f41b54cccf812758b165/docs/hcl.md) |
| Site controller | amd64 or arm64 | The management nodes' architecture: Ubuntu 26.04 or 24.04, plain or FDE | n/a | NVKE management nodes are all one architecture, either one ([supported platforms](https://github.com/dsx-ai-factory/nvke/blob/2cfd00081b468d85a4894ec17e9deac13c9d8169/docs/overview/supported-platforms.md?plain=1#L79)). NICo documents x86_64 site controller hardware on Ubuntu 24.04 ([hardware](https://github.com/dsx-ai-factory/infra-controller/blob/abc446b33dc773d9b8c7f41b54cccf812758b165/docs/getting-started/prerequisites/hardware.md?plain=1#L12-L21)) |

NVKE links are at the retained `v0.23.0` release baseline, and NICo links at `v2.3.0`. The `nvke-node-fde-*` disks use
a public bootstrap passphrase, so every node built from one shares its volume key and gets no data-at-rest
protection ([Native execution and publication](#native-execution-and-publication)). NVKR does not build NICo's boot artifacts or the `qcow-imager.efi` that iPXE chainloads to write a disk; the site
takes them from its NICo deployment or builds them as
[NVKE describes](https://github.com/dsx-ai-factory/nvke/blob/2cfd00081b468d85a4894ec17e9deac13c9d8169/docs/operate/build-node-images.md?plain=1#L22).

NVKR's role ends at building, signing and publishing these outputs. GPU driver, fabric and runtime acceptance
belongs to AICR and NVKE evidence, and NVKR records none.

## Qualification readiness

The simplified [artifact check](../../../docs/lifecycle.md#authenticate-a-qualification-candidate) takes a Run URL and a
reusable policy. Upstream embedded-component manifests are not a qualification prerequisite. The maintained
catalogs omit the optional declarations, so their metadata checks are `not-applicable`. Any declaration added
later must strictly match its referenced map at the pinned source revision, including exact membership,
versions and known source pins. That comparison reads raw upstream metadata; it cannot establish effective
composition after patches, configuration or material substitutions, or verify installed contents.

Source, patch, configuration and selected material identities remain bound to production evidence. Exact
producer Run, original attempt identities, output membership, signatures, provenance and applicable
delivered-tool smoke remain required. Authenticated partial retries within the same producer or qualification
run preserve successful output/worker evidence when its exact inputs and policy remain unchanged. No source
or artifact pin changes are needed merely to satisfy the optional metadata check.

The [candidate policy](../../policies/nvke-composite-qualification.yaml) records concrete cosign version/executable hashes, native
smoke-image manifest digests, three tool profiles and the exact deployment-image and bundle-archive scope decisions. These
independently authored trust selections are reviewed with the generated workflow pair; they are not inherited
from the producing Run. The [hosted setup guide](../../../docs/lifecycle.md#publish-qualification-evidence)
explains the policy and generated worker. Concrete pins and repository validation do not establish
organizational approval or hosted acceptance.

The current verifier is [cosign v3.1.6](https://github.com/sigstore/cosign/releases/tag/v3.1.6), pinned for
Linux AMD64 and ARM64. This version has no recorded hosted signing or qualification acceptance.
The verifier/native-image preparation evidence below was recorded for the former combined candidate
using cosign v3.1.3; it does not establish acceptance of the updated verifier or composite qualification.

The earlier verifier was [cosign v3.1.3](https://github.com/sigstore/cosign/releases/tag/v3.1.3); both Linux
executables were downloaded and their hashes matched the release asset metadata and checksum file. Smoke
uses Docker Official Debian `trixie-20261005-slim`, pinned to the native
[AMD64 manifest](https://github.com/debuerreotype/docker-debian-artifacts/blob/a3751996111ce2c1c904050c84440184535e23b1/trixie/slim/oci/index.json)
and [ARM64 manifest](https://github.com/debuerreotype/docker-debian-artifacts/blob/cf1f4a45447842b45e9952e0f018ae734a7341c7/trixie/slim/oci/index.json).
Both passed the required utility, environment and container-isolation probes. Catalog-pinned Helm and
kubectl bytes passed their fixed version commands. ARM64 utility execution was native; AMD64 probes used
local emulation. No fresh nvkectl artifact or hosted qualification was exercised by these checks.

The reviewed implementation, policy and generated workflows may merge before the real acceptance runs.
After merge, complete a producer run with its original evidence and successful-attempt handoff, followed by native delivered-tool
checks, hosted positive/negative qualification and independent complete-set consumer verification. Those
results remain unproved and required before production-readiness or operational-acceptance claims. Earlier
successful builds and local contract tests do not replace them. Runtime authority checks remain unchanged.

## Recorded delivery and remaining acceptance

[Run 37533806963](https://github.com/dsx-ai-factory/nvkr/blob/a187d6b702cbc1a70452760c606c2c4de1ed6618/docs/evidence/2026-10-06-team-demo-pipeline.md) completed all 34 outputs and aggregate
publication, signing, verification and finalization. It used an exact validation-branch dispatch/signing
exception absent from the maintained main-only inputs. Independent full-payload signed disk consumption,
main-only acceptance and successful hosted mixed-attempt qualification remain unproved. Earlier deep inspections
timed out; the successful candidate used the explicit build-provenance mode.

CAPNICo, the provisioned provider and the reference config-profile image are explicit required
members, not substitutes for each other or claims of deployed acceptance. Production fleet-profile
selection and provider/resource delivery remain separate gaps described above. Embedded SPIRE and
chart-side SPIRE containers are distinct artifacts; one cannot satisfy the other's evidence row.
M3 build/evidence qualification, delivered-tool smoke and organizational toolchain reviews remain product
acceptance work. Full disk inspection is a separate deferred capability, not an M3 MVP prerequisite.

[The epic specification](../../../docs/epics-v1-spec.md) owns product acceptance. This README owns the
candidate input selections and the maintained workflow instructions.
