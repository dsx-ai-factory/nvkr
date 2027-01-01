# Development guide

Use the Go version in [.go-version](.go-version) with `GOTOOLCHAIN=local`, golangci-lint v2 built with a compatible
Go compiler, and ShellCheck. Docker or podman is needed for actual local builds; planning and generation need
neither a registry nor a source checkout. Linux is required for held-executable qualified/signing authority;
macOS supports development, planning and contract tests.

The ordinary test gate (`go test ./...`, `make test`, and `make check`) also requires Bash 3.2 or later,
Git 2.38 or later, `jq`, `sha256sum`, and `timeout` or `gtimeout` on `PATH`.
The catalog maintenance tests also run the rendered workflow steps with `yq` v4. Those tests skip locally when
one of these tools is missing; with `NVKR_REQUIRE_SHELL_TOOLS=1` or `CI` set they fail instead, and the merge gate
sets the variable. `make continue-on-error-check` requires Mike Farah `yq` v4; its contract test skips locally without it, like the other shell-tool tests.
Ordinary local source admission uses Git's bounded `ls-files --format` query to reject indexed gitlinks;
an unsupported query fails with a coded diagnostic naming this Git version floor.
The required [authoring lab regression](docs/examples/authoring-lab/README.md) uses these tools and fails
if a prerequisite is missing. `make test-ci-tools` runs the Go CI sharding and local adapter contract suites,
including the shell/jq generation, dispatch, diagnostics and summary contracts.
That target also vets and tests the separate MachineImage catalog Go module, which requires Git 2.45 or newer
with `--no-lazy-fetch` support for offline CRD reads. Its first build needs module-proxy access unless its
hash-locked dependencies are already cached.
Python is optional for the Packer observer's script-specific tests, which skip when `python3` is absent.
The Packer toolchain image retains Python for that observer and NVKE's image-input composer. NVKE's
native deployment scripts also require Python on the execution host; see the native demo prerequisites.
On macOS with Homebrew, install the additional JSON and timeout tools with:

```sh
brew install jq yq coreutils
```

The checksum contract tests execute `sha256sum`, supplied by macOS (including `/sbin/sha256sum` on macOS 26)
or GNU coreutils. The lab discovers `timeout` or `gtimeout` directly; a shell-wide `gnubin` override is unnecessary.

```sh
make build
make check
```

`make ci-check` runs every merge-gate check that can run locally: the code gate plus the build, actionlint,
notices drift, workflow drift, upstream pins, Fern docs and throwaway-S3 boot publication checks. Workflow
drift reads the public NVKE repository. `make test-upstream-pins` needs network access to the public NVKE
and NVKR repositories unless the pinned commits are available locally. The docs check needs Node and the
Fern CLI; `make test-boot-s3` needs Docker, `openssl`, `curl` and a Docker Hub image pull. CodeQL runs only on
GitHub. The file-payload scanner check (`make test-file-sbom`) needs native Linux AMD64 or ARM64 and
network access to GitHub releases for the catalog-pinned Syft executable. The target reports an explicit
skip on non-Linux hosts, including macOS; the merge gate requires both native Linux architectures.

Run [`make verify-ovn-repository`](docs/node-images.md#replay-the-ovn-repository-import)
as a non-root user on native Linux AMD64 or ARM64 with the pinned Go version, Git
and local rootful Docker without user namespace remapping. It needs network access
for downloads and space for image builds in Docker and `TMPDIR`. It does not need KVM.

To check nightly build preparation on native Linux AMD64 or ARM64, run
[`make nightly-preflight`](docs/nvke-nightly.md#reproduce-build-preparation)
separately. It needs a container-backed Docker Buildx builder and network access
to the Ubuntu snapshot mirror and upstream release hosts.

The management catalog check needs AICR v1.5.0, Helm v4.2.4 and the exact chart
versions listed in the [catalog guide](inputs/catalogs/management-clusters/README.md#config-checks).
Native Linux prepares these diagnostic inputs from catalog pins automatically.
On macOS, supply a matching native AICR executable and a prepared chart directory:

```sh
make ci-check MANAGEMENT_AICR=/absolute/path/aicr \
  MANAGEMENT_CHARTS=/absolute/path/charts
```

Run `make management-catalog-check` with the same variables for the focused check.
An omitted variable fails with a prerequisite error; macOS fixture rendering does
not establish native Linux execution or installation acceptance.

`make zizmor-report` runs optional report-only workflow security diagnostics, separate from
`make ci-check`. It downloads zizmor 1.32.0 and verifies the pinned archive SHA-256 before
execution (Linux AMD64 or Darwin ARM64; curl, tar and the required shell/JSON tools). The scan uses strict
collection and offline mode on Git-listed workflows and action definitions under `.github/`,
including committed generated bundles and new non-ignored files. No generated scratch bundles
are scanned. Online audits (including remote action/repository metadata checks) are omitted;
this is not a clean bill of health or release evidence.

The existing actionlint CI job retains the JSON findings, stderr, text summary and input list
as the ordinary `zizmor-report` artifact for seven days. Locally these go to a fresh attempt
under `.nvkr/zizmor-report/`; set `ZIZMOR_REPORT_DIR` to relocate them. Findings return success;
download, integrity, collection, execution, malformed-output and audit-warning failures return
nonzero and are labeled **INCOMPLETE**, with partial diagnostics retained. CI reports these
failures without blocking merging. Review the report status, not the green job alone.
The scan, upload and incomplete-status steps have separate non-blocking timeouts; the job
budget reserves the original five minutes for required checks plus these diagnostic steps.
Actionlint and shellcheck remain required and unchanged. Finding remediation and enforcement
are separate follow-up changes.

Local tool archives and binaries are retained in the `nvkr-zizmor-*` temporary directory
printed in each summary. After reviewing an attempt, archive any needed diagnostics and
remove that attempt’s tool scratch within seven days; keep at most the latest two attempts
for routine local troubleshooting. Cleanup is manual: only remove paths recorded by completed
attempts, never an active scan’s scratch. CI runner scratch is ephemeral.

`make help` lists targets. The full release-blocking verification includes:

```sh
gofmt -l cmd client internal pkg
go test ./... -count=1
go test -race ./... -count=1
go vet ./...
golangci-lint run
make shellcheck
make test-ci-tools
make vulncheck
git diff --check
```

The operator-facing site published with Fern is a separate gate. Pages are those listed in
[docs/index.yml](docs/index.yml); other documents stay on GitHub. After changing a published page, its navigation
or `fern/`, run `make fern-install` once (needs Node) and then `make docs-check`. The Fern CLI and its dependencies
are locked in `tools/fern/package-lock.json`; `fern/fern.config.json` names the same version. CI runs the same target as the `docs` job of the merge gate. The Fern checks run on an isolated copy of
only the listed pages, so a published page must not link to an unpublished page or to a file outside `docs/`; use a
GitHub URL for those. Registered release versions are ignored by this check (it needs `yq` once any exist).

Changes to sign/pipeline authority also need Linux tests. Containerized tests require an init process to reap
children; Linux signing fixtures build static helpers while retaining race instrumentation in the parent suite.
Passing these checks proves contracts, not CI, signing-service or registry acceptance.

## Merge upstream main into a feature branch

Before pushing a feature branch, run `make prepush-check`. It fetches upstream `main` and
lists any commits missing from your branch that touch the merge gate's
[`pipeline` paths](.github/workflows/merge-gate.yaml). A merge commit on `main` counts when it
changes those paths against its first parent.
If it lists commits, run `make merge-main` and review the regenerated files before pushing.
Upstream commits that touch only paths outside those filters do not fail the check. A failed
fetch, shallow history or missing matching commits cause a nonzero exit.

This is a manual check, not a Git hook. It compares committed history without merging or
regenerating files, and removes its temporary worktree ref on exit. It requires network
access and `timeout` or `gtimeout`.

Start from a clean named feature branch, with commit signing configured as described in
[Contributing](CONTRIBUTING.md#signing-your-commits), then run:

```sh
make merge-main
```

The helper fetches `main` directly from `dsx-ai-factory/nvkr`, records that exact commit in a
worktree-local ref, and starts a non-fast-forward merge. It restores the complete generated
baseline from that commit, regenerates producer overlays, the catalog index and maintained
workflows through their owners, runs `make workflows-check`, and creates a cryptographically
signed merge commit with your DCO sign-off. It requires full (non-shallow) Git history, the
workflow-generation prerequisites above, `jq`, and `timeout` or `gtimeout`; fetching and
regeneration require network access.
In a shallow clone it stops before fetching; run `git fetch --unshallow`, then rerun.
It never pushes. When the branch already contains current upstream main it exits without a commit.

Hand-written conflicts stop before restoration or generation and list the files to resolve.
Resolve them, stage each resolution, then resume the same captured merge:

```sh
git add -- path/to/resolved-file
make merge-main ARGS=--continue
```

A generator, drift-check or signing failure leaves the merge uncommitted for inspection and retry.
Before `--continue`, retain or set aside every untracked file, including new outputs from a failed
generation. The helper refuses pre-existing untracked files rather than signing an unrelated file
that happens to match a generated-path pattern. Newly generated members from the current successful
attempt can still be committed. Ignored files that obstruct the merge or generated-baseline restore
must also be retained or moved aside. Ordinary ignored build caches and owner locks may remain.
Local ignore rules must not hide newly generated members: the helper refuses to commit them until
the rules are corrected. Bundle owners' `manifest.json.lease` writer guards remain unstaged.

Use `git merge --abort` to abandon the merge. After failed regeneration, abort can report that a
tracked generated file is not up to date: its worktree bytes differ from the staged baseline.
Inspect `git diff`, then restore **only those tracked generated files** from the index before retrying
abort. For each generated path you identified in the reset inventory below:

```sh
git diff --name-only
git restore --worktree -- path/to/modified-generated-file
git merge --abort
```

The selective restore leaves authored resolutions alone; do not use a repository-wide restore.
Save any authored resolutions you want to retain before aborting the merge itself. Abort does not
remove untracked files created by a failed generator; retain or set them aside separately.
An aborted helper merge cannot be resumed through a later manual merge at the same base.
Do not overlap this helper with another editor or generator in the same checkout.

The reset inventory is the `nvkr-regenerate` patterns in [`.gitattributes`](.gitattributes), plus
the exact destinations in the producer-overlay policy. Review that inventory when adding a new
generated surface. Locks, other catalog variants and authored workflows require manual resolution.
The helper restores all tracked generated members together because a partially merged ownership
manifest is not a valid regeneration baseline. Resuming repeats that restoration, so edits to
generated files must instead be expressed in their authored inputs. Review the resulting merge
and run checks appropriate to the combined source changes before pushing; `workflows-check`
checks drift, not the full code gate.

## NVKE demo module

The VM/site/tenant stack is in `demos/nvke`, with its own `go.mod` and checks.
Root `go test ./...`, `go vet ./...`, `make build` and `make lint` cover the core module.
Use `make demo` for the unchanged `bin/nvke-demo` output, `make demo-test-bin`
for its opt-in E2E test binary, and `make demo-check` for the nested module gate.
`make ci-check` includes both modules; `make tidy` formats and tidies both. The merge gate selects the demo job on
demo/input, root-library, module manifest, toolchain, lint configuration and build-wiring
changes; main pushes and manual dispatches run it unconditionally. While root-library
imports remain, their PRs still pay for the separate demo compatibility check.

This is a partial extraction: the nested module still imports core packages through
a local replacement. Shared internal helpers remain in the root module. Moving to
a binary-only boundary is deferred; no new module release is published by this change.

## Work with product inputs

The [lifecycle guide](docs/lifecycle.md) covers Definition → Run → Release. Begin with `definition validate`,
`run plan`, or `run local --dry-run`. Actual Runs require a new attempt identifier; stored descriptions are not
resume capabilities. The [demo index](demos/README.md) provides bounded generation, identity and local-build
journeys with their prerequisites.

The bundle records its selected Definition and Environment in `.github/nvkr-run-nvke/plan.json`.
The maintained release selection is the 76-output [NVKE release composite](inputs/definitions/nvke/README.md), including
plain and public-bootstrap FDE disks for both native architectures. The separate
[FDE diagnostic workflow](inputs/definitions/diagnostics/fde.md) selects one build-only disk for branch iteration.
Regenerate with the intended selection after changing its inputs or generator code:

```sh
go run ./cmd/nvkr run generate \
  --definition inputs/definitions/nvke/nvke-release.composite.yaml \
  --environment inputs/environments/github-nvke.yaml --engine github --root .
go run ./cmd/nvkr run generate \
  --definition inputs/definitions/nvke/nvke-release.composite.yaml \
  --environment inputs/environments/github-nvke.yaml --engine github --root . --check
```

Use the same generator version and input selection for generation and checking. Generated files are owned by
the generator; edit authored inputs. Selected producer pin changes are build-identity changes; destinations and runtime/signing
configuration belong to Environment. The complete generated Plan is the executable document; there are no separately authored compiler handoffs.

`make workflows-check` builds the generator with the committed `dev`/`unknown` stamp and repeats the
Definition/Environment paths recorded in the committed Plan. A `make build` CLI has a Git-derived version and can legitimately report different generated bytes.
Use [scratch generation](docs/generate-pipeline.md) for v1, deploy, or other examples; generating them with
`--root .` would add an unenrolled default bundle, which maintained-closure checks refuse.

The [NVKE family selections](inputs/definitions/nvke/README.md) are pinned members of both maintained
composites. Production/nightly add the release inventory; development retains the payload-only selection. `make nvke-generate` and `make nvke-check` select the production bundle;
`workflows-generate` and `workflows-check` include production, development and floating-source nightly.
Catalog maintenance enrolls those three exact selections. Standalone family and combined-candidate
bundles are retired under ADR-26 U10; their retained authored fixtures are not supported release paths.

## Quick machinery E2E locally and in a fork

With the pinned Go version, Git, Make and a running Docker engine:

```sh
make e2e-quick
# Select Podman through the shared container-runtime owner:
CONTAINER_RUNTIME=podman make e2e-quick
```

The [quick workflow](.github/workflows/e2e-quick.yml) calls the same target on branch pushes (except merge queue branches) and manual dispatch,
including in a fork. It uses a stock Ubuntu runner and needs no organization secrets, environments,
ARC/KVM or private registry. The target creates and stops its own digest-pinned loopback registry.
Enable Actions in the fork; manual dispatch requires the workflow to be registered on its default branch.
Public image/module downloads need network access. Compiler parallelism is bounded to two; the harness
has a twelve-minute deadline and the hosted job has a fifteen-minute budget. These are limits, not
measured performance guarantees.

The scenario derives scratch inputs from the maintained [hello example](demos/hello/README.md). It keeps
hello's output catalog, uses the NVKE module-tags base for action pins, and selects the native platform,
matching runner label, runtime, loopback publication and dry-run signing. It pins a disposable Git source,
compiles a Plan, renders the GitHub bundle twice and requires identical bytes, then executes the real local
graph through build, SBOM, packaging, publication and dry-run signing/verification. The render comparison
checks determinism for this input, not workflow correctness. Registry traffic stays on the host.
Inputs, logs and artifacts remain in the printed `.nvkr/e2e-quick-*` directory beneath the checkout,
so the container runtime can mount them on macOS. Each invocation uses a fresh directory and port.
The target rebuilds and reuses `bin/nvkr`; retained attempt directories still accumulate and are not pruned
automatically. Archive or remove only completed attempts after reviewing their diagnostics.

Its **unsigned quick artifact qualification** checks complete operation/output membership, Run/Plan and
SBOM/payload bindings, publication/signing/verification subjects, predicate bytes and their Plan/Definition/
Environment identities, and a byte-identical
registry round-trip. It executes the recovered greeting in a native, offline, read-only container and checks
the expected output. The negative test changes the predicate's Plan identity and updates the dry-run record's
byte hash to match; the harness must reject the wrong input identity. Both original records are restored and
checked again. `qualification.txt` records the diagnostic outcome. This is not the three-key signed
[`run qualify-local` rehearsal](docs/local-development.md#qualify-local-artifacts), release authorization,
or qualified reproduction. No signatures or real attestations are produced or authenticated.

**This test does not catch generated-job `needs`, carrier transport or real attestation failures.**
The emitted GitHub jobs are not executed. It also excludes saved compiler-input capture/reverification, disk/KVM builds,
ARC specifics, private-storage authentication, production identities, image-output builds and multi-output
fan-in. Use the full development workflow below for those hosted boundaries. A separate hosted Podman
leg remains follow-up; selectable runtime support alone is not proof that a particular engine was exercised.

## Test pipeline changes on a feature branch

The committed `nvkr-dev.yml` runs the **62-output NVKE GPU site composite**, the four NVKE family Definitions and the GB200 AICR bundle
together, including native AMD64/ARM64 plain and public-bootstrap FDE disks for Ubuntu 26.04 and 24.04, SBOM
attestation, per-output publication, cosign signing, verification and finalization. Its generator and helper come from the dispatched branch. The separate
`inputs/environments/github-development.yaml` selects development credentials, protected environments,
signer policy and disposable registry destinations. Its Plan and manifest live beneath `.github/nvkr-dev/`.
The production bundle remains independently owned and checked.

Private-helper compilation uses disposable Go caches that are removed before carrier restoration.

```sh
# After editing generator code or authored inputs, regenerate and inspect both bundles.
make workflows-generate
make workflows-check
git diff --stat

# Commit and push the reviewed changes to your feature branch, then dispatch it.
make pipeline-dev-run PIPELINE_DEV_REPO=dsx-ai-factory/nvkr
```

The dispatch helper requires a clean named branch matching the selected repository's remote commit and
an active registered workflow. It never commits, pushes or changes provider settings. For a preflight without
dispatch, use `bash scripts/pipeline-dev.sh --repo dsx-ai-factory/nvkr --check` after
`make pipeline-dev-check`. `make pipeline-dev-generate` regenerates all maintained bundles together.

Release metadata assembly and deliverable verification use four concurrent output workers. For a diagnostic
factory invocation, `NVKR_VERIFY_WORKERS` selects a canonical integer from 1 through 16; invalid values fail
before verification work. This is an execution budget and does not change the compiled Plan or evidence.
Assembly logs per-output metadata, signature/provenance and SBOM timings plus total authentication and
metadata-construction wall time. Per-output times overlap when workers run concurrently; do not add them
and report that sum as elapsed job time. No timing field enters the release bytes.

### One-time operator setup

Merge the development producer, qualifier, smoke worker and cleanup workflows onto the default branch before dispatching them. GitHub's
[manual-dispatch registration](https://docs.github.com/en/actions/how-tos/manage-workflow-runs/manually-run-a-workflow)
requires that default-branch presence. Keep the generated development bundle on each tested branch.

Configure repository secrets `NVKR_CI_STORAGE_READ_TOKEN` and `NVKR_CI_STORAGE_WRITE_TOKEN`, plus
repository variables `NVKR_CI_STORAGE_READ_USER` and `NVKR_CI_STORAGE_WRITE_USER`. These are the package
credentials and corresponding GitHub usernames for the separate
`ghcr.io/dsx-ai-factory/nvkr/ci-artifacts` transport package. It must be private/internal and unlinked from
any repository. A writer allowed to create packages can seed it with metadata only; the reader must then
have access before consumer jobs start. Use separate read/write token scopes and verify actual account
permissions; a token name or package prefix does not restrict its authority. See
[private CI transport](docs/generate-pipeline.md) for privacy and retention requirements.

Allow API quota headroom for the full build. Package privacy checks use the token owner's
[GitHub REST quota](https://docs.github.com/en/rest/using-the-rest-api/rate-limits-for-the-rest-api);
separate PATs from one account share that quota. Conditional metadata revalidation reduces usage
only when GitHub returns an unchanged response. Avoid back-to-back full Runs on a temporary personal
account, and honor the `x-ratelimit-reset` time after exhaustion. Use distinct CI-storage and development
publishing service accounts for sustained operation; never disable privacy checks to bypass a quota failure.

Configure these **separate development environments**, retaining the existing production environments:

| Environment | Configuration |
|---|---|
| `nvkr-dev-release` | Admit reviewed feature branches. Store `NVKR_DEV_REGISTRY_WRITE` and `NVKR_DEV_REGISTRY_READ` secrets, plus `NVKR_DEV_REGISTRY_WRITE_USER` and `NVKR_DEV_REGISTRY_READ_USER` variables. |
| `nvkr-dev-arc` | Admit the reviewed development workflow and selected branch refs to the existing ephemeral `arc-amd64-kvm` and `arc-arm64-kvm` pools. Store the separate `NVKR_DEV_REGISTRY_STAGE_WRITE` secret and `NVKR_DEV_REGISTRY_STAGE_WRITE_USER` variable for the fixed disk push step. Preserve the existing capacity, Docker/KVM and isolation requirements. |
| `nvkr-dev-cleanup` | Admit **only the default branch**. Store `NVKR_DEV_REGISTRY_CLEANUP`; allow its hourly scheduled job to run without a per-run approval if automatic cleanup is desired. |

Use a dedicated development publishing account with no production-package write/admin access. Its write
credential needs `write:packages`; its read credential is a separate token restricted to `read:packages`.
The cleanup credential needs package admin access with `read:packages` and `delete:packages`, plus read
access to this repository's Actions metadata. Using the same dedicated account with separate token scopes
lets it access newly created private packages without assigning another account to every attempt.
Check the actual account/package ACLs: names and a registry prefix do not restrict a token's authority.
See [GitHub package permissions](https://docs.github.com/en/packages/learn-github-packages/about-permissions-for-github-packages)
and [package deletion requirements](https://docs.github.com/en/packages/learn-github-packages/deleting-and-restoring-a-package).
Do not use a production administrator's token for these secrets. The generated development jobs grant
no package-write permission to their repository `GITHUB_TOKEN`; verification, assembly and finalization
receive only the dedicated read credential. Only artifact signing and SBOM attestation receive OIDC.
GHCR publication jobs use the automatic repository token separately for source-repository metadata checks;
the development publishing token does not need repository scope for that lookup.

Development disks stage their unsigned prepared layout directly at their final destination, without a tag.
Only the fixed push step receives the stage writer; the producer job has no OIDC or release-environment
credential. This is a step scope, not a machine isolation boundary: candidate code runs on that ARC host.
The stage writer must be a separate token from the release writer, scoped to the disposable
development packages. Use the same dedicated development package principal for stage, release,
read and cleanup tokens: the stage token creates run/attempt-derived packages that cannot be
granted to separate accounts before dispatch. The release writer needs read/write access to these
packages, the release reader needs read access, and cleanup needs delete/admin access. Verify the
actual token scopes and package ACLs.
A missing or under-scoped stage writer fails in the fixed push step after the disk build has completed;
the build does not preflight these credentials.
The staged digest and bounded controls travel through Actions metadata. The release job reads the
complete preparation back by digest without retaining its payload. SBOM attestation uses only controls
and no registry credential; the publisher binds its bundles to the readback before publishing evidence
and root metadata. Signing and independent full-payload verification follow. Other outputs and production lanes retain private CI
payload transport, and all `NVKR_CI_STORAGE_*` settings remain required for those and shared inputs.
This maintained lane retains its explicit scoped accounts; the adopter platform-token default is a
separate migration step.

Packer runtimes are built and loaded inside each disk job; they need no private runtime-package reader.
Configure repository secret `NVKR_REGISTRY_READ` and variable `NVKR_REGISTRY_READ_USER` for the
private smoke images used by `nvkr-dev-smoke.yml`; development output credentials do not replace that reader.
Source-fetch/catalog-validation steps read the public repositories anonymously. If another selected
execution image uses a private root, configure the Environment's scoped reader as described in
[execution image access](docs/generate-pipeline.md#declare-execution-image-access).
Its temporary read credential is removed before producer execution. Branch code participates in these
operations, so run reviewed branches; the workflow is not an untrusted-code sandbox. The generator does
not provision or attest provider access policy.

The development signing policy accepts this repository's `nvkr-dev.yml` branch identities only, using the
GitHub OIDC issuer. Production consumer policies pinned to `nvkr-run-nvke.yml` do not accept those identities.
A real signed development result is `pipeline-attested` under that development policy, with the same
`guest-inventory-v1` disk-evidence scope as maintained NVKE: producer-reported inventory before shutdown,
without independent final-filesystem inspection. It establishes neither production acceptance nor qualified reproduction.
Keyless signatures use the existing transparency services, whose records are not erased by registry cleanup.

### Inspect results and repeat

The helper prints a commit-filtered command for finding the Run. Inspect its head SHA, completion and
Actions summary:

```sh
gh run watch RUN_ID --repo dsx-ai-factory/nvkr --exit-status
gh run view RUN_ID --repo dsx-ai-factory/nvkr --log-failed
```

The `nvkr-lifecycle-run` Actions attachment now contains only locator JSON. `gh run download` does not
restore `run.json` by itself. The Run payload remains in private GHCR and requires an authorized consumer
with the storage reader, matching repository/Run/attempt context and the private transfer helper. Verify
that final record before treating its published references as a completed Run.

Each attempt publishes into
`ghcr.io/dsx-ai-factory/nvkr/development/runs/RUN_ID/attempts/ATTEMPT/`.
The aggregate root is `releases@sha256:…`; named outputs and output-local roots are siblings.
Use the digest-pinned references recorded by the Run with the [release navigation tools](docs/release-navigation.md).
Different branches and attempts cannot advance one another's Helm aliases or share disposable package storage.
The Plan records the namespace policy; the execution owner binds actual destinations to the current
repository, workflow, run and attempt without changing logical Build identity or rewriting the committed Plan.

Signed development Runs are non-canceling. A complete new Run (or rerun of **all** jobs) rebuilds every output.
A failed release job may reuse a staged disk from an earlier attempt of the same Run; its destination and
controls must retain that preparation's exact attempt. Foreign-run and future-attempt references are refused. A cancelled
Run can leave partial publications and may have no final record; cleanup discovers packages independently
of successful finalization. Actions locators for CI helpers/carriers and final Run records retain seven
days; disk diagnostic locators retain one day. GHCR carrier blobs require separate retention management.
After locator transfers expire, start a complete new Run.

### Qualify an existing development Run

The maintained GPU-site development qualifier and native smoke worker are
`.github/workflows/nvkr-dev-qualify.yml` and `.github/workflows/nvkr-dev-smoke.yml`.
`make pipeline-dev-generate` regenerates these with the other maintained owners.
Use the separate development qualification policy for a development Run. Generating workflows does not establish hosted qualification.

### Disposable registry cleanup

The default-branch `nvkr-dev-cleanup.yml` runs hourly and supports a manual preview (`apply: false`, the
default). It uses its own compiled cleanup owner and credential; it never executes a feature branch's code
or downloaded artifacts. Each run previews or deletes at most 25 packages in name order; later runs take
the rest. Preview from the default branch before enabling deletion:

```sh
gh workflow run nvkr-dev-cleanup.yml --repo dsx-ai-factory/nvkr --ref main -f apply=false
```

Cleanup requires private or internal packages in the exact reserved namespace, matching GitHub account and workflow attempt, a completed
attempt at least 24 hours old, and package/version timestamps at least 24 hours old. It rechecks candidates
before deletion, including unchanged visibility. Active, young or ambiguous state is retained; API/admission failures fail the job rather
than claim cleanup succeeded. Whole-package deletion includes that package's versions, signatures and
referrers, avoiding guesses based on tags. The next hourly sweep removes eligible packages; this is not an
exact 24-hour expiry or proof of physical storage reclamation. Existing production and older unscoped
publications are outside the cleanup namespace. GitHub retains its own restoration policy.

The cleanup report records candidates and API-confirmed deletions, including partial progress before a
failure. Its CI artifact retains seven days. A timed-out deletion has an unknown outcome and is not retried
within the command. Inspect the next preview before retrying.

The three-output unsigned Environment in `docs/examples/nvke-module-tags/environment-github-dev.yaml` remains a
smaller scratch-generation example. It uses one-day transfers, automatic cancellation and no publication.
It does not supply the committed full-development bundle. Hosted execution, credential/pool setup and
actual registry deletion still need a recorded external Run; local contract tests establish none of those.

## Publish job failed

The release qualify workflow's **Publish qualification outcomes** job sends the Run's qualification outcomes
to the results index (ADR-31). It continues on error, so its failure never fails the Run, and it never changes
the qualification verdict, which stays the qualify job's.

To retry, re-run only the **Publish qualification outcomes** job itself within 24 hours; the index shows an
unfinished build as running until then. It has no dependent jobs, so nothing else runs, and the qualify job
keeps its result and report. Don't use **Re-run all jobs** or **Re-run failed jobs** only to publish: the first
always qualifies again, and the second does when smoke or qualify failed. A re-run publishes the outcomes
already uploaded and completes a partly published attempt. If the qualify job's outcome was lost, only running
the qualify job again recovers it. If a re-run fails the same way, open an issue with the Run link; the job log
names no bucket or identity.

The job runs in the `nvkr-results` GitHub Environment, which holds the bucket, identity-provider and
service-account secrets named by `qualificationResults` in `inputs/environments/github-nvke.yaml`.
The store identity must admit the maintained `.github/workflows/nvkr-qualify-nvke.yml` workflow.
Token exchange and dashboard readback for this workflow still require a recorded hosted Run.

Publish-only retries depend on the original outcome artifacts remaining visible to the new hosted attempt.
Local retry fixtures supply these artifacts explicitly; cross-attempt download visibility is unverified.
A staged hosted run must qualify once, rerun only the publisher, and confirm that it downloads and publishes
the original attempt's exact record. If a failed qualify job supplies no terminal attempt report, selection
refuses rather than inventing an attempt identity. A publish-only retry cannot repair that missing report;
run qualify again. A failed smoke job still permits qualify when its prerequisites finish.

## Generated and handwritten GitHub files

The generator owns `.github/workflows/nvkr-run-nvke.yml` and every manifest member beneath `.github/nvkr-run-nvke/`,
plus the development workflow and its separate `.github/nvkr-dev/` members.
Qualification generation separately owns the production `nvkr-qualify-nvke.yml`/`nvkr-smoke-nvke.yml` pair
through `.github/nvkr-qualification-nvke/manifest.json`. Development and nightly own their separate
qualification policies, manifests and workflow pairs.
Its checker rejects unexpected managed-directory entries, including symlinks. Human-maintained repository
workflows, Renovate configuration, and issue templates have separate ownership. Action pins for generated
CI come from its selected catalog and lock, rather than edits to rendered YAML.

Pull requests check both producer bundles and the qualification pair. The maintained publication route admits default-branch manual dispatch;
only its isolated artifact-signing and SBOM-attestation jobs receive OIDC minting permission. Generic hosted
runners are the default, with ADR-18's explicitly admitted native ARC disk routes.

## Test timing and cache use

Use `make test GO_TEST_FLAGS="-json -count=1"` to capture uncached ordinary test events. CI runs the same
ordinary suite in twenty-four shards: twelve for factory, three for CLI, two each for lifecycle and
qualification, and five for the remaining packages. Heavy-package selections come from Go's compiled test inventory, including
examples and fuzz seeds; all other packages run whole. New packages and tests are assigned automatically.
Each test runs in one shard, and the gate requires every shard plus the independent static, lint and
vulnerability checks to succeed. `make test` and `make check` retain the complete local suite.

The sharder sets `GIT_ALLOW_PROTOCOL=file`. NVKE compiler tests derive chart pins from a local
Git fixture. Merge Gate's `upstream-pins` job fetches the locked public commits before running
`make test-upstream-pins` with file-only Git. The target sets `NVKR_TEST_EXTENDED=1` for the
Packer runtime file comparison, NVKE catalog checks and authored input matrix. It runs on
relevant pull requests and every merge group and push to main. Running the target locally
requires public Git access unless the pinned sources are already available locally.

Reproduce a shard with `make test-shard TEST_SHARD_GROUP=factory TEST_SHARD_INDEX=0`; group/index values
match the workflow matrix. The shard runner allows only file Git transport. With the default module proxy
that needs nothing extra. If `GOPROXY=direct`, `GONOPROXY` or `GOPRIVATE` sends a module to Git, run
`go mod download` first so the module cache already holds it, as CI does before each shard.
CI retains each shard's event stream for seven days and summarizes slow
packages/tests, including failures. Compiled-output and lint caches remain disabled under the repository's
private-storage policy. Local build caching still works normally. Ten minutes is the job budget for each
test shard; end-to-end hosted performance, including runner queues and cold compilation, must be
measured in an actual Run.

Merge Gate shares public Go downloads for the root module across test shards and other checks.
The cache key covers `.go-version`, `go.mod` and `go.sum`. On a cache miss in a non-pull-request run
or a pull request that changes code, `check-paths` fills the shared cache once and gives that download
45 seconds. The participating root-module jobs (check, lint, tests, upstream-pins, vulnerabilities, hello,
boot-s3, file-sbom, workflows-regen, notices-regen and analyze) restore it and use the files as a local proxy,
so Go verifies them in the runner's own module cache. If the fill takes longer, the cache is
unavailable or no fill ran, those jobs download and verify independently. Each cache step has a
one-minute limit; a step that reaches it fails its job, so rerun that job.
Nested modules, standalone tools, the docs job and the test-matrix build in `check-paths` do not use
this cache; the docs job downloads its root-module dependencies without the retry helper.

[CI test performance](docs/ci-test-performance.md) owns the measured Merge Gate follow-up and focused
profiling commands.

## Opt-in terminal presentation checks

The ordinary presenter suite uses simulated screens. Real terminal fixtures must
run in an isolated interactive TTY with usable `TERM`, never against the user's
active shell input. Use the pinned Go version:

```sh
NVKR_TEST_RUNPRESENTER_TTY=1 go test ./internal/runpresenter \
  -run '^TestPresenterRealTTYRestoresFlags$' -count=1 -v
NVKR_TEST_RUNPRESENTER_HUP=1 go test ./internal/runpresenter \
  -run '^TestPresenterRealTTYHangupJoinsOwner$' -count=1 -v
go test -race ./internal/runpresenter ./internal/rundiagnostics ./pkg/nvkr/progress \
  -count=1
```

The HUP fixture sends SIGHUP and verifies restoration and joined work; it does not
establish physical PTY-master disconnection behavior. These controlled fixtures
do not execute NVKE producers, qualify outputs, or prove human usability. Run the
same opt-in fixture on native Linux for Linux terminal evidence; cross-compilation
alone establishes build compatibility. A skipped fixture supplies no TTY evidence.

## Opt-in integration checks

The ordinary suite skips integrations requiring external tools, private source, or exceptional host capacity.
A skipped test provides no interoperability evidence. With an installed Helm executable, run the
[mapping fixture](pkg/nvkr/factory/helm_mapping_test.go):

```sh
NVKR_TEST_HELM_BINDINGS=1 go test ./pkg/nvkr/factory \
  -run '^TestMappedBindingsWithHelm$' -count=1 -v
```

For the source-chart case, set `NVKR_NVKE_CHART` to the controller chart from the exact upstream revision
you intend to exercise, and run `TestNVKEDeclarativeBindingWithHelm`. Both tests render local chart bytes;
they do not build images, publish, install or verify upstream signatures.

For Helm registry consumption of the explicitly compatible NVKR wrapper, run:

```sh
NVKR_TEST_HELM_REGISTRY=1 go test ./pkg/nvkr/delivery \
  -run '^TestRegistryCompatibilityHelmConsumption$' -count=1 -v
```

This opt-in fixture logs the installed `helm version --short`, pushes synthetic artifacts to a loopback
registry, runs Helm `show chart` and `pull`, and compares the recovered archive bytes. It does not read
an OCI layout through Helm, invoke ORAS, exercise the affected GitLab deployment, or establish hosted
signing or qualification. It is outside the default gate; retain the verbose run log when recording evidence.

For the separate `helm-standard-v1` profile, including an unsigned registry fixture that rejects unknown
artifact/config media types, run:

```sh
NVKR_TEST_HELM_OCI=1 go test ./pkg/nvkr/delivery \
  -run '^TestHelmStandardPublication$' -count=1 -v
```

This checks full and metadata readback, stock Helm `pull`, `show chart` and `template`, exact archive bytes,
and a rendered synthetic image digest. The signed case uses a generic registry and an encoding fixture;
it retains the standard Sigstore envelope without claiming old GitLab acceptance or real signing.
Keep the command output with the installed Helm version as local interoperability evidence.

The independent Debian inspector API regression requires native Linux amd64 or arm64. Use the Syft
archive and executable pins in the selected catalog as the source for the selected tools.
Export `NVKR_SBOM_SCANNER` with the selected Syft executable path and `NVKR_SBOM_SCANNER_DIGEST` with
its measured `sha256:` executable digest. `NVKR_SBOM_PACKAGE_READER_DIGEST` must match the actual
`/usr/bin/dpkg-deb` executable in the test runtime, not a compressed archive hash. The diagnostic toolchain
source is not an approved production runtime. Opting in with missing or mismatched pins fails rather than skipping:

```sh
NVKR_SBOM_DEBIAN_INTEGRATION=1 \
go test ./pkg/nvkr/sbom -run '^TestRealDebianArtifactDependencies$' -count=1 -v
```

It builds controlled gzip/xz fixture packages and inspects them through the separate
`InspectDebianArchiveMetadata` diagnostic. That API always uses the fixed private snapshot name
`subject.deb`, independent of the caller's filename. It checks exact package metadata, pre-scan digest binding,
original-fixture size stability, and rejection of non-archive bytes. The same fixture bytes supplied to ordinary
`InspectDependencies` receive no filename hint and must return `CodeProvenanceMissing`, with no accepted
inventory, under the selected Syft version. It does not test corrupted payload members. The diagnostic method
is rejected by dependency SBOM attachment and serialized BOM validation. Factory callers retain the ordinary
dependency API; no maintained factory output invokes this separate diagnostic. This is not delivered-package
inspection, payload dependency coverage, installation, signing or publication.
See [the dependency SBOM reference](docs/dependency-sboms.md). A
[Linux ARM64 review run](https://github.com/dsx-ai-factory/nvkr/pull/698#discussion_r4796653218)
reports this regression passing with Syft v1.57.2 and `dpkg-deb`; native amd64 execution
has not been recorded. Rerun the opt-in regression when changing the selected factory catalog Syft pin;
record which native executable was exercised.

### Detached Cosign interoperability

The detached signer's raw signature, PEM certificate and legacy bundle are checked against a real hosted
run's material in [testdata/detached-cosign-interop](testdata/detached-cosign-interop); its
`provenance.json` records the run, signer identity and file digests. The default suite verifies only the
fixture's integrity, the archive round trip and NVKR's own legacy-bundle refusals (offline, over the committed bytes); the Cosign-owned refusals run only in the opt-in checks below. That is compiled
coverage, not interoperability evidence. Run the real-binary checks with the pinned Cosign executable
(on Linux, the stock descriptor-exec verifier; elsewhere, the injected-runner diagnostic path):

```sh
# Production sign-blob and verify-blob arguments, including deprecated hidden flags.
# All network is forced to fail: nothing is contacted or signed.
NVKR_TEST_COSIGN_BINARY=/path/to/cosign go test ./pkg/nvkr/sign \
  -run '^TestPinnedCosignAcceptsProductionArguments$' -count=1 -v

# Online verification and changed-byte refusals. Needs read-only network access to Sigstore (TUF root);
# it never signs and never writes to Rekor or Fulcio.
NVKR_TEST_COSIGN_BINARY=/path/to/cosign NVKR_TEST_COSIGN_NETWORK=1 go test ./pkg/nvkr/sign \
  -run '^TestCosignDetachedInterop' -count=1 -v
```

On Linux only, also carry the material through aggregate staging and the stock verifier:

```sh
NVKR_TEST_COSIGN_BINARY=/path/to/cosign NVKR_TEST_COSIGN_NETWORK=1 go test ./pkg/nvkr/lifecycle \
  -run '^TestAuthenticateNativeSmokeArtifactWithRealDetachedCosign$' -count=1 -v
```

That test decodes the fixture's worker report with the current worker schema; if the schema changes, it
fails and the fixture is stale. Re-run all three after any Cosign bump. The logs record the binary digest; retain them when recording evidence.
The fixture's Fulcio certificate is expired by design, since Cosign checks it against the Rekor time. These
tests do not exercise hosted signing or qualification.

## Repository layout

- `inputs/`: distribution, demo and diagnostic Definitions, shared catalogs, Environments, policies and nightly configuration; start with the [input index](inputs/README.md).
- `docs/examples/`: retained tutorial and deploy inputs, alongside the authoring lab.
- `testdata/examples/`: multi-output, worker, and catalog contract fixtures.
- `pkg/nvkr/definition/`: authored inputs, admission and identity.
- `pkg/nvkr/factory/`: complete compilation, Run operations and provider generation.
- `pkg/nvkr/lifecycle/`: immutable attempts and policy-scoped Release consumption.
- `pkg/nvkr/delivery/`: checked publication content and bounded held-resource lifetime.
- `.github/nvkr-run-nvke/`: generated NVKE bundle; regenerate from its Definition and Environment.
- `toolchains/`: development adapter toolchains and helper pins; maintained demos use their declared utility image.

Package comments and the ownership map below identify starting operations. CLI and SDK files group operations
by family; factory execution uses `execute_` files, and `outputs_observed.go` owns the independent output join.
Catalog resolution, pin maintenance, and producer admission have distinct files within their owning package.

## Find the owner

| Work | Owner |
|---|---|
| Definition/Environment admission and identity | `pkg/nvkr/definition` |
| Immutable attempts and Release consumer workflow | `pkg/nvkr/lifecycle` |
| Complete compilation, output joins, scheduling, packaging and provider generation | `pkg/nvkr/factory` |
| Catalog/pins, resolution and canonical identity | `catalog`, `buildgraph`, `target`, `ir`, `canonical` |
| Producer execution and observations | `pipeline` |
| Test input record and interfaces for reading verified bytes | `pkg/nvkr/testinput` — `factory` projects the Plan and `lifecycle` provides local Run inputs |
| External test output descriptions, wrapper validation and deterministic serialization (no execution or authority) | `pkg/nvkr/testresults` |
| Qualification outcome schema, triggering-event description, text scrubbing and publish selection (no authority) | `pkg/nvkr/qualificationoutcome` |
| Release manifest issuance, outcome-input admission and outcome classification | `pkg/nvkr/releasemanifest` |
| Qualification results index layout, TestGrid projection and create-only publishing (no credential or authority) | `pkg/nvkr/resultspublish` — `cmd/nvkr-results-publish` supplies the store |
| Configured diagnostic check selection and local upstream conformance execution | `validation`, `conformance` — delegate product/tool publication authentication and exact executable-member export to `lifecycle` |
| Bounded archive transport and descriptor-safe paths | `internal/transportarchive`, `internal/securepath` |
| Subject-bound evidence and verification | `sbom`, `provenance`, `trust`, `sign` |
| Delivery | `delivery` |
| Public adapters | `client/v1`, `cmd/nvkr` — delegate authority |

Read the relevant current ADR before changing authority.
Use package-issued opaque receipts, admit capabilities before side effects, validate the complete graph at
executable boundaries, and preserve exact subject/policy identities. Low-level diagnostic APIs cannot turn
caller-authored descriptions into authority.

[CONTRIBUTING.md](CONTRIBUTING.md) owns contribution and commit rules. [Documentation guidance](docs/README.md)
identifies active references; historical drafts and dated evidence do not override current contracts.

## Test the GitLab adapter against a real server

Run the opt-in integration test locally. The manual **GitLab Docker acceptance** workflow remains
available, but its standard `ubuntu-24.04` runner does not guarantee the disk requirement below.
The workflow's [`nvkectl` job](.github/workflows/gitlab-docker.yml)
has a fixed `runs-on: ubuntu-24.04`; dispatch offers no runner selector. Before dispatch, change that
job's `runs-on` to an adequately sized GitHub-hosted runner configured for the repository, or use
the local path below.
The standard public runner has four CPUs and 16 GB RAM but only 14 GB guaranteed storage; the private
repository allocation is two CPUs, 8 GB RAM and 14 GB storage. See the
[GitHub runner specifications](https://docs.github.com/en/actions/reference/runners/github-hosted-runners).
The supported alternative is a disposable local Docker daemon with the required capacity. Install
the Go version in `.go-version`, Git and Docker, then use a local Unix Docker context
with native Linux AMD64 or ARM64 execution, at least four CPUs, 12 GiB Docker memory and 35 GiB free disk.
The selected daemon must expose `/var/run/docker.sock` on its own host or VM. The test bind-mounts
that exact daemon-side socket and verifies that its daemon ID matches the selected context before
checking disk space. The client-side Unix socket path may differ. A rootless daemon exposing only
its per-user socket does not meet this prerequisite; select a compatible disposable daemon.
The test checks Docker CPU and memory first, then pulls only the pinned Docker CLI prerequisite and
measures available bytes on an owned daemon volume before pulling the large server images. The
35 GiB observation is a precondition, not a reservation; concurrent use can still consume capacity.
The test neither adds storage nor deletes unrelated resources. It builds the real pinned NVKE CLI;
allow up to two hours.
No existing GitLab service, registration token, SSH key or organization credential is needed.

```sh
export GOTOOLCHAIN=local
export NVKR_GITLAB_EVIDENCE="$(mktemp -d)/evidence"
make test-gitlab-docker
```

The test starts the official GitLab CE server and GitLab Runner in Docker, uses a fresh private project,
and selects only `nvkectl` from the maintained native NVKE tutorial Definition. NVKR builds its own CLI,
generates and checks the committed GitLab include, and retains ownership of every product build step.
The official `glab` executable creates the project and masked read-only API variable, asks the real server
to lint the complete include, submits the pipeline through its API, and polls terminal pipeline and job
statuses. The test requires the exact generated job inventory, success with no retried jobs, a complete
unsigned Run bound to the generated Plan, and an independently inspected downloadable `nvkectl` binary bundle.

Server, Runner and its native helper, external `glab`, Go bootstrap image and Docker CLI images are
pinned in `toolchains/gitlab-docker/pins.json`. The pinned official Go image is the bootstrap image.
A read-only owned volume supplies only the Docker client copied from its pinned official image,
with an explicit Runner tool path. No bootstrap registry, image build, package-manager update or product build
script is added. External `glab` keeps its dependencies outside NVKR's linked Apache-clean binary.

HTTPS uses a freshly generated test CA and server certificate with verified hostnames. Each job receives
only the public CA and its scoped GitLab credentials. The administrator token, server private key and Runner
authentication configuration stay outside the product checkout and job mounts. The fixture's Docker socket
grants its registered jobs control of the selected daemon, so run on a disposable development/CI daemon.
Named build storage is mounted at its reported daemon path so NVKR's own Docker workspace mounts refer
to the same bytes on Linux and Docker-backed macOS. Native image checks refuse emulation or an architecture mismatch.

Cleanup stops scheduling and joins the owned containers before removing this test's network and volumes.
It never prunes Docker or removes unrelated resources. Pulled upstream images remain ordinary shared caches.
Only bounded status, Run and executable-bundle metadata enter `NVKR_GITLAB_EVIDENCE`; credentials, raw server
logs, Runner configuration and job traces are excluded. An unavailable dependency, failed lint, failed/skipped
job, missing artifact or cleanup failure fails the integration test. Its result covers this one unsigned
executable output; it does not establish publication, signing, disks, private-source access or full NVKE qualification.
