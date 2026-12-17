# Nightly NVKR builds and NVKE end-to-end tests

The authored [workflow](../.github/workflows/nvkr-nightly.yml) runs daily at
03:17 UTC in `dsx-ai-factory/nvkr` and supports ordinary manual branch dispatch.
Forks can dispatch their branches manually; scheduled jobs run only upstream.
One public `ubuntu-24.04` AMD64 job builds and tests together, without NVIDIA
runners, repository secrets, signing permissions or registry writes.

The job checks out the selected NVKR commit and resolves NVKE `main` once.
The existing `TestEndToEnd` Go test uses that exact source revision to build fresh
local Runs, bootstrap a real site-controller KVM VM through kind/Lima, and test
one tenant control-plane node and one worker. Acceptance requires actual host
cloud-init completion on both tenant nodes, the selected workload image and
architecture, workload completion and cluster DNS. The parent passes only after
natural tenant deletion, deletion verification and joined VM/backend/network cleanup.

After those site/tenant checks, before cleanup, `observe-site` and `observe-tenant`
invoke `observe` with the same NVKR executable used to build the Runs. Each uses
a fresh owner-only kubeconfig copy pinned by its exact SHA-256, an explicit context,
the live kube-system UID, and all existing namespaces, including NVKE's namespaces.
The CLI accepts at most
64 namespaces; a larger inventory fails admission without narrowing the scope.
The request budget is 256, allowing pagination beyond one request per list,
with collection still bounded to one minute and by the collector's byte/page limits.
The assertions require complete capture, both completed Node lists (initial and
identity recheck), and one completed Pod list per namespace. They freeze deployed
container placements before collection and require each inventoried container
using a selected Run image to appear with the manifest digest verified during
that Run's native image handoff.
Digest assertions cover only Pods present in that inventory. Pods first appearing
during collection are outside those assertions, even if they use a Run image at
a different digest. A correctly imaged additional Pod is allowed; a replacement
cannot satisfy a missing inventoried Pod UID, so either correctly or incorrectly
imaged replacements fail when the original is absent.
The site must include the NVKE controller, CAPNICo and OVN;
the tenant must include OVN and the workload/DNS Job. Missing identities, changed
placements or digest differences fail the E2E with a coded verification error.

These are local Run assertions, not authenticated Release comparison. This nightly
does not produce a signed published Release root, so `--release`/`--profile` remain
uncovered. Image-volume contents, host binaries and chart identity are also outside
these runtime container assertions. The temporary bootstrap cluster and its
provisioned provider have already stopped before these subtests. Adding these tests
does not establish a live acceptance result; that requires a successful workflow
run at the candidate commit.

Source preparation reuses the existing AMD64 NVIDIA Definition and the maintained
NVKE catalogs, preserving their producer commands, material graph and toolchains. It leaves
committed catalogs and the NVKE checkout unchanged; other dependency pins retain
their owners. NVIDIA OVN remains selected. The existing native helper self-pin
has its separate maintenance owner, including its post-squash canonical-main re-pin.

## Reproduce build preparation

On native Linux AMD64 or ARM64, run `make nightly-preflight` from the repository
root with the pinned Go version, Git, jq, Docker and a container-backed Buildx
builder. The check uses [the nightly configuration](../demos/nightly-nvke.yaml)
and the host architecture's catalog pins. It does not follow NVKE `main`, build
NVKE artifacts, start VMs or publish anything. Each run writes diagnostics to
`.nvkr/native-build/preflight-<id>` and tags a toolchain image of several GiB as
`localhost/nvkr-packer-toolchain:laptop-preflight-<id>`. A passing run tries to
remove both. Removal is best effort: a failure is logged in the test output and
the run still passes, so check that output for `remove preflight` lines. A failed
run, or one with `NVKR_NIGHTLY_PREFLIGHT_KEEP=1`, keeps both for inspection.
`NVKR_NIGHTLY_PREFLIGHT_KEEP` accepts only unset, empty, `0` or `1`. Unset,
empty or `0` attempts to remove both after a passing run. Any other value, such as `false`,
fails the test before configuration and Docker preparation.
To remove them by hand, delete the directory and remove the image from the daemon
the build used. That is always the default socket, so clear any Docker context:

```sh
env -u DOCKER_CONTEXT DOCKER_HOST=unix:///var/run/docker.sock docker image rm localhost/nvkr-packer-toolchain:laptop-preflight-<id>
```

`make clean` does not remove either.

The [merge gate](../.github/workflows/merge-gate.yaml) checks both architectures
on manual runs and on pull requests that change the native NVIDIA demo Definitions,
local KVM Environments, their catalogs, the Packer bootstrap or `nvke-os-plan.jq`.
The filter also covers the nightly configuration, all non-test demo package code,
the Definition, build-graph, derived-output, lifecycle, material, Plan view and
target packages, the factory code that compiles, validates and locally builds the Plan,
the canonical, catalog, execution, IR, errors and held-file packages that the
coverage check imports, Go version and module files, Makefile and both workflows.
Markdown and `*_test.go` changes alone do not trigger the build, except the
preflight test itself and its configuration helper (`nightly_preflight_test.go` and
`e2e_test.go` in the demo package). Changes elsewhere, such as other `pkg/nvkr`
packages the demo imports, are verified only by the nightly. Merge groups and
pushes to `main` skip it. `make ci-check` includes it on Linux and reports a skip on macOS.

Preparation usually took about three minutes in the December 2–15 hosted AMD64
nightlies, excluding compilation. If `native-build-utility-bootstrap` times out,
check the Buildx log for apt retries against `snapshot.ubuntu.com`. When the
mirror is slow, retry later. On pull requests, the hosted `make nightly-preflight`
step, including compilation, took 3 min 42 s and 4 min 28 s on AMD64 and 2 min 59 s
and 3 min 27 s on ARM64 in [one run](https://github.com/dsx-ai-factory/nvkr/actions/runs/49710204521)
and [the next](https://github.com/dsx-ai-factory/nvkr/actions/runs/49726423829).
In [a later run](https://github.com/dsx-ai-factory/nvkr/actions/runs/49750351470) a slow
mirror held the utility bootstrap for about 41 minutes on AMD64 and 46 on ARM64,
and the step took 42 min 31 s
on AMD64 and 46 min 45 s on ARM64. The gate waits for both jobs. The test has 80 minutes, including a minute to stop
active work before the test binary exits. Preflight compiles both plans within
that shared budget, even with a warm Buildx cache. The full nightly still limits
each plan compilation to two minutes.

On failure, the nightly job summary shows the last 200 phase and `NVKR-E-`
lines from the public test log. Look for the phase before the error. The times
below are approximate intervals between markers in the
[December 12 AMD64 nightly](https://github.com/dsx-ai-factory/nvkr/actions/runs/48925377459),
not time limits. The functions are in [native build preparation](../demos/nvke/internal/nvkedemo/native_build_preparation.go).

| Demo phase | Owner | KVM | Time |
|---|---|---|---|
| `native-build-buildx-prerequisite`, `native-build-daemon-prerequisite` | `admitBuildPrerequisites` | No | under 1 s |
| `native-build-baseline` | `prepareDefaultNativeBuild` | No | 19 s |
| `native-build-toolchain-admission` | `prepareDefaultNativeBuild` | No | 1 s |
| `native-build-utility-bootstrap` | `prepareDefaultNativeBuild` → [Buildx script](../toolchains/nvkr-packer/build.sh) | No | 2 min 5 s; [26](https://github.com/dsx-ai-factory/nvkr/actions/runs/48706381059)–[66 min](https://github.com/dsx-ai-factory/nvkr/actions/runs/48465080217) with a slow mirror |
| `native-build-toolchain-image`, `native-build-toolchain-substitutions` | `prepareDefaultNativeBuild` | No | 1 s |
| `native-build-toolchain-overlay-*`, `native-build-toolchain-definition` | `prepareDefaultNativeBuild` | No | under 1 s |
| `native-build-selected-plan` | `prepareDefaultNativeBuild` | No | 19 s |
| `native-build-toolchain-coverage` | `prepareDefaultNativeBuild` → [`LocalToolchainPreparation.Verify`](../pkg/nvkr/factory/local_toolchain_preparation.go) | No | 1 s to failure |

Preflight stops at coverage. Failures in `selected-build-admission`
([`prepareSelectedBuild`](../demos/nvke/internal/nvkedemo/build_selection.go)) or
`build-all` ([`buildLocalArtifacts`](../demos/nvke/internal/nvkedemo/build.go))
require the full build. The nightly admits KVM before it starts that build.

## Run a workflow branch before merging

The following branch-dispatch instructions concern the unsigned NVKE E2E workflow.
The separate full GPU-site candidate is described below.

Push the branch used by your PR to your fork and enable Actions there if GitHub
prompts you. The workflow must also exist on the fork's default branch for manual
dispatch; sync an older fork with upstream after this workflow is merged.

Replace the repository and branch below with your fork and PR branch:

```sh
gh workflow run nvkr-nightly.yml --repo YOUR_GITHUB_USERNAME/nvkr --ref YOUR_PR_BRANCH
gh run list --repo YOUR_GITHUB_USERNAME/nvkr --workflow nvkr-nightly.yml \
  --branch YOUR_PR_BRANCH --event workflow_dispatch \
  --json databaseId,headSha,status,conclusion,url
gh run watch RUN_ID --repo YOUR_GITHUB_USERNAME/nvkr --exit-status
```

The Actions UI also supports **NVKR nightly NVKE end-to-end tests → Run workflow**
with the PR branch selected. No workflow inputs are required. This nightly
intentionally freezes NVKE main once per cycle; it accepts no NVKE-ref override.
The versioned catalog selections do not promise support for arbitrary
older source revisions. Contributors with
upstream write access can use `dsx-ai-factory/nvkr` instead of a fork.

Verify that `headSha` matches the PR commit and that the complete run concludes
`success`; ordinary PR CI and passing child subtests alone do not prove the full
lifecycle. The run summary records both source commits. Share the run URL and
tested NVKR commit on the PR. After pushing a fix, dispatch the branch again:
[re-running an old workflow](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/re-run-workflows-and-jobs)
retains its original NVKR commit. A re-run resolves NVKE main again; compare the
NVKE commit in each run summary. GitHub documents the default-branch requirement
under [manual dispatch](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/manually-run-a-workflow).

## Resources and ownership

The committed [hosted configuration](../demos/nightly-nvke.yaml) owns the test's
resource selection; the workflow does not construct configuration in shell.
The standard Go `-exec` option starts the test binary in the checkout root, so
the existing loader and exact-source owner resolve these relative paths there.
A fixed local attempt/output name is safe because each job gets a fresh
workspace, runs once and publishes no build products.

The nightly configuration selects the explicit `small` profile with a 7-GiB site,
3 GiB per tenant VM, four vCPUs per guest and 512 MiB host/QEMU headroom.
The temporary 6-GiB bootstrap backend stops before tenant creation.
Initial admission requires 13,824 MiB (13.5 GiB) actually available:
site plus the larger of bootstrap or two tenants, plus headroom. Tenant creation
rechecks 6,656 MiB (6.5 GiB) beside the existing site. Less memory or fewer than
four host CPUs fails with `NVKR-E-ENGINE-CAPABILITY` before the associated work.
These checks reserve no resources and do not guarantee freedom from later memory pressure.
An unset profile retains the existing scheduling defaults. These allocations
are functional-test settings, not proven hardware minima or performance qualification.
The small profile also sets the site's system reservation and the tenant's
Reserved/SystemReserved/KubeReserved memory to 256Mi, appends the guest kubelet
`--kube-reserved=cpu=1000m,memory=256Mi,ephemeral-storage=1Gi` override and restarts
it, sets OVN control-plane/node-zone memory requests to 128Mi, and adds 64Mi
memory requests to the seven site telemetry collector roles and three target
allocators.

The demo's default StorageClass has no dynamic provisioner. It supplies four
1-GiB volumes and writable guest directories for NKTP's persistent queues, in
addition to the PostgreSQL and SPIRE volumes. Queue data survives Pod restarts
within the disposable site VM; deleting that VM removes the data.

An optional Helm-rendering check can detect queue-storage drift before a full VM
cycle. Use the NKTP chart selected by the exact frozen NVKE revision and that
revision's `deploy/nico/nktp/values.yaml`; do not mix either input with a newer
checkout. For example, NVKE `d36f0b61ad1b0369087ddb3a277eec99fe63dbdb` selects the
NGC `nktp` chart at `0.2.0` in its
[deployment declaration](https://github.com/dsx-ai-factory/nvke/blob/d36f0b61ad1b0369087ddb3a277eec99fe63dbdb/deploy/nico/nktp/release.yaml).
Keep the chart archive digest (or exact chart-source commit) with the test result.
With Helm available, replace these paths with that matching pair:

```sh
NVKR_NATIVE_PROFILE_NKTP_CHART=/path/to/selected/nktp-0.2.0.tgz \
NVKR_NATIVE_PROFILE_NKTP_VALUES=/path/to/frozen-nvke/deploy/nico/nktp/values.yaml \
  go -C demos/nvke test ./internal/nvkedemo -run '^TestNativeSiteStorageMatchesSourceNKTPChart$' -count=1
```

The check validates rendered queue count, size and binding constraints. It skips
when both inputs are absent and fails when only one is supplied. It remains
optional and does not replace the full hosted E2E or acquire inputs in default CI.

The six-hour job passes its remaining deadline to Go, which preserves two hours
for independently bounded cleanup. Setup requires a GitHub-hosted AMD64 machine,
KVM, unattended administrator access and sufficient disk/memory. A runner-scoped
udev rule preserves mode-0660 KVM access when device policy is reapplied; an actual
unprivileged read/write open admits the device. Unused Android, .NET and Haskell
SDK directories are reclaimed before builds; product files, Docker and Go remain.
The Packer producer still requires 64 GiB free workspace. Its authenticated
transport archives close after staging, while original material capabilities
remain held through producer-consumption recording.

Runtime compatibility changes retain the source's security and identity checks:
the selected installer owns legacy/current controller resource names; helper
staging uses source-supported `sh` and a bounded disk-backed scratch mount;
policy convergence waits only for the unchanged pinned running context to become
Ready within its existing deadline. Identity changes and unknown completion remain
terminal. Tenant pool observation uses the supported unfiltered inventory with
exact cluster/worker ownership, avoiding a separate name lookup during deletion.
After owned deletion starts, joined read-command exit-1 observations can be
retried within the existing 45-minute wait. They never establish absence or retry
the delete command. Success still requires a fresh valid inventory proving absence;
invalid JSON, changed ownership, cancellation and unjoined work remain failures.

## Evidence and privacy

A passing run covers only its recorded revision; it does not prove the causes of
earlier failures, minimum hardware, conformance or qualification.

Build stdout/stderr and ordinary Go test outcomes appear in the public job log.
Raw deployment errors, host output and identity values remain in private local
captures. The workflow uploads no Actions artifacts or shared caches; binaries,
OCI images, QCOW2 files and private diagnostics remain on the disposable runner.
There is no public-error option. Trusted NVKE code retains sudo/Docker access on
that runner; these unsigned diagnostics grant no release or publication authority.

The ARM64 build/publish/consume nightly is retired. Its generated ARM64 producer workflows and two Definitions are removed; no nightly invokes
the legacy published-artifact consumer. The maintained signed candidate is the composite below.

## Dispatch a complete floating GPU-site candidate

The generated `nvkr-run-nvke-nightly.yml` producer uses the complete
[release composite](../inputs/definitions/nvke/nvke-release.composite.yaml), including
its package-derived inventories and the site-capnico bundle, with its own
[Environment](../inputs/environments/github-nvke-nightly.yaml). On first dispatch
it freezes main once for from-source producers in `dsx-ai-factory/nvke`, `dsx-ai-factory/ovn-kubernetes`,
`dsx-ai-factory/cluster-api-provider-nico` and `NVIDIA/aicr`. Released executable pins, including AICR, and acquired
dependencies and the Rancher source remain pinned. Production retains its separate workflow and pins;
future production releases publish below `ghcr.io/dsx-ai-factory/nvkr/candidate/nvke`. References to any
releases already published remain unchanged.

The retained [site Go overlay](../inputs/catalogs/nvke/variants/nightly-go.json)
and [tools Go overlay](../inputs/catalogs/tools/variants/nightly-go.json) select
the Go 1.27.5 multi-architecture index at
`sha256:6db9523eb7ed8157357b9730693b4f860d7b087b22b3beda68c31f222a90f3c4`
for their named components, matching the base catalogs (except
`nvkr-site-identity`, which retains Go 1.27.4 until its source pin advances).
The overlays remain in place to carry the source-version stamp templates used
when the nightly freezes NVKE `main`.

After maintainer configuration and merge to main, dispatch the generated producer:

```sh
gh workflow run nvkr-run-nvke-nightly.yml --repo dsx-ai-factory/nvkr --ref main
```

The producer is manual-only. The first bootstrap uploads `nvkr-runtime-inputs`; its
`plan.json` contains `runtimeInputs.sources` (repository/ref/commit/tree/timestamp) and
the exact captured authored input files. Every job receives that frozen Plan.
A retry restores the original same-Run artifact; it fails if that artifact has expired.
Use a new dispatch to select newer main commits. Workflow topology or recipe changes
still require reviewed regeneration.

Publication is confined to `ghcr.io/dsx-ai-factory/nvkr/nightly/nvke` and its derived
output repositories for future releases. Any artifacts already published under `nightly/gpu-site` remain at their original
paths; digest-pinned consumers must retain the original reference for those releases. The independent
[qualification policy](../inputs/policies/nvke-composite-nightly-qualification.yaml)
generates a complete-composite qualifier and native smoke pair. Finalization and
qualification replay the saved inputs and exact Git commits without re-resolving main.
Artifact checks and smoke do not establish GPU-site deployment or exact-byte reproduction.
No hosted floating-composite execution has been recorded.

Maintainers must authorize the existing scoped registry writer and independent reader
for this namespace, confirm source/private-transport readers and protected publishing/ARC
environments, and admit the new exact main-workflow signer and qualification policy pair.
Retain candidate manifests and exact source/material objects for at least the 14-day
input/handoff artifact lifetime; authenticated source mirrors may supply retained commits.
The input snapshot does not archive upstream Git objects. Missing exact inputs fail closed.
Generation does not create credentials, registry permissions, retention policies or runners.

### Management bundle integration

The release composite selects `management-site-capnico`, produced on AMD64,
alongside `aicr-inventory`. This architecture-neutral bundle references the complete
two-platform image indexes. Its
internal AICR runtime is built within the Run; AICR remains a separately pinned
executable. ARM64 execution must retain its own result and evidence outside Release
membership; the AMD64 result does not cover it. The management NKTP chart and its
eight image outputs are required siblings, not substitutes for the site's other charts.

Production and nightly select the same outputs and dependency closure. Inventories
bind each lane's publication namespace. Recipes and configs travel as captured
bytes in the existing compile snapshot; dispatch compilation checks binding names
and kinds before builds. The pinned AICR resolver checks the selected component
coverage, and fixed verification checks the bundle before import. A missing
package, failed resolver or verification step, or incomplete evidence prevents
the complete Release.

The follow-up **Seed management release wiring** will add
`management-seed-provisioned` after [issue #622](https://github.com/dsx-ai-factory/nvkr/issues/622)
resolves the seed PostgreSQL choice and the catalog supplies the provisioned-provider
chart and seed config. This site-only selection does not satisfy seed acceptance.

Management bundles are reference-only. They carry chart coordinates and versions and
image-index references, not chart archives or container images. The operator supplies
install-time values and credentials separately: Helm needs chart-registry read access,
and node runtimes need image read access. Captured values may name Secrets, but must
not contain Secret values. Overrides supplied at installation are not covered by the
signed bundle. NVKE bootstrap integration and verified chart delivery are separate
downstream work; resolving and verifying a bundle does not test an installation or
authenticate the chart bytes later fetched by Helm using a version tag.

Acceptance needs a local-publication Run followed by a hosted Run, with immutable
references and explicit scope recorded against [ADR-34](adr/0034-management-cluster-bundle-inputs.md).
Both native tool platforms must be exercised, and the resulting bundle and inventory
members must be verified and pulled. A local `static-unqualified` result cannot
establish the hosted `pipeline-attested` claim. The qualification-named policy does
not enable the retired `qualified` lane. No management-cluster execution or
installation evidence is recorded here.
