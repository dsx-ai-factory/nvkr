# Operational scripts

The maintained scripts use the public lifecycle or demonstrate one focused
supporting contract. They never turn local diagnostics into release authority.
The [demo index](../demos/README.md) collects the presentation and guided journeys.

## First NVKE build

`bash scripts/nvkr-quickstart.sh` checks Git, Go and Docker before starting. Make is not required.
A missing or mismatched Go compiler can be installed inside the checkout after confirmation, or with explicit
`--install-go` consent. Matching installed Go is reused; implicit toolchain downloads are disabled.
The SDK is verified against [official download checksums](../toolchains/quickstart/README.md).
Git must already be installed. Supported Docker package installs are shown for approval; they are never performed without consent.
It selects the checkout's required Go compiler, compiles a native NVKR CLI, then builds
the three [quickstart](../docs/quickstart.md) artifacts and dependency SBOMs.
Each invocation prints the Definition and Plan, retains a fresh attempt, and prints
its output path plus inspection commands. `--build-only` stops after compiling NVKR;
the [hello demo](../demos/hello/README.md) uses this setup and reuses its Go SDK.
An inherited non-redirect Git configuration is refused before compilation with
instructions to unset `GIT_CONFIG_COUNT`.
The launcher runs in a child shell, so failure does not change the caller's SSH shell settings.

## Repository CI tests

`make management-catalog-check` verifies pinned tools and chart inputs on native
Linux, then resolves, bundles, verifies and renders every management config.
`prepare-management-check-inputs.sh EMPTY_OUTPUT_DIRECTORY [CATALOG_ROOT] [AICR_PIN]` fills a fresh diagnostic directory from
catalog pins. `check-management-catalog.sh AICR CHARTS_DIRECTORY [CATALOG_ROOT] [AICR_PIN]` runs the same
fixture checks with supplied tools and charts. The [catalog guide](../inputs/catalogs/management-clusters/README.md#config-checks)
describes standalone use and the limits of fixture evidence. Both helpers default to
`inputs/catalogs` for the catalog root and `management-aicr` for the AICR pin.

`ci-retry-fetch.sh` shares the retry policy for management checks and Go module
downloads. In each Git attempt, `fetch`, `sparse-checkout set` and `checkout`
share a 180-second deadline, plus up to 10 seconds to stop a hung process.
The NKTP Helm dependency download has its own 180-second deadline and the
same 10-second grace period. On timeout or a recognized transport failure,
preparation retries in fresh directories after one and two seconds.
Tree, lock and digest checks run outside the loop.
`helm pull` and `helm repo add` report the source on timeout without retrying.

`check-management-arm64-diagnostic.sh` is the manual ARM64 workflow entry point. It requires the
reviewed commit in `EXPECTED_SHA` and a fresh `EVIDENCE_ROOT`. It acquires AICR through
the ARM64 entry of `management-aicr`, checks its digest and version against that pin, and retains the
fixture bundle and check results. It never publishes or signs a Release.

`bash scripts/check-management-rendered-images.sh INVENTORY RENDERED_YAML...`
compares Helm-rendered image fields with an AICR-validated inventory. It requires
Mike Farah yq v4 and jq. Every rendered image must use an exact inventory image-index
reference, optionally with a tag alongside the digest. Mutable tags without a
digest, unknown digests and native-child inventory entries fail.
The explicit `--allow-temporal-0.74.0-tags` option permits three exact Temporal
tags only for the pinned chart archive and resources with its Helm chart label;
[the catalog guide](../inputs/catalogs/management-clusters/README.md#rendered-image-checks)
lists this temporary exception and its removal issue.
The check covers nested pod templates, operator resources and `--…-image=` arguments. Chart-specific checks
must also cover images assembled inside ConfigMap strings or scripts. It does not
authenticate the inventory, fetch charts or establish installation acceptance.

`bash scripts/check-management-crds.sh RENDERED_YAML...` checks the combined Helm
renders for duplicate CRD names and conversion webhooks. Pass every selected
chart render together so ownership conflicts cannot be hidden by separate checks.
It requires Mike Farah yq v4 and jq. Chart-specific checks own the expected CRD
names and retention settings.

`bash scripts/check-management-chart-versions.sh DATA INVENTORY` requires chart
versions in the inventory and Helm overlay refs to match the component registry's
checked versions. AICR otherwise accepts replacement inventory versions. This
check does not authenticate chart archives; the catalog check must also compare
their hashes and render their values.

`bash scripts/check-management-dynamic-paths.sh CONFIG DATA RESOLVED_RECIPE`
checks each dynamic export against the selected component's authored values.
AICR can create missing dynamic paths; this check rejects them, duplicate exports
and exports for unselected components. AICR separately rejects exports that
intersect inventory-owned image fields.

`make prepush-check` runs `merge-main.sh --check`. It exits nonzero if the clone is
shallow, the upstream fetch fails or the branch lacks commits on `main` that touch the merge
gate's `pipeline` paths. It lists those commits without merging or running generators.

`merge-main.sh` backs [`make merge-main`](../DEVELOPMENT.md#merge-upstream-main-into-a-feature-branch):
fetch upstream main, stop for authored conflicts, regenerate derived files, check drift and create
a signed DCO merge on the current feature branch. It refuses shallow clones, leaves failures
uncommitted and never pushes.

`test-tekton-kind.sh` runs only the core Definition's native AMD64 `controller-profiles` and `operator-tools`
outputs in an owned kind cluster with pinned Tekton and an in-cluster registry.
The [Tekton guide](../docs/generate-pipeline.md#tekton-cluster-execution)
lists prerequisites, trust scope and retained evidence. The GitHub acceptance workflow runs this same
command; it needs no publishing secrets. This explicit integration test fails when prerequisites are absent.

`test-gitlab-docker.sh` runs the single-output NVKE CLI Definition through a real GitLab server and
Docker-executor Runner. It requires a local native AMD64/ARM64 Docker daemon, four CPUs and 12 GiB RAM.
The [development guide](../DEVELOPMENT.md#test-the-gitlab-adapter-against-a-real-server) describes owned
resources, token isolation, HTTPS trust, API submission and retained evidence. It is opt-in and fails
when prerequisites are absent. This is an ordinary unsigned build, not signing or qualification.

`boot-s3-harness.sh` starts a throwaway loopback SeaweedFS, pinned by multi-arch digest, with a fresh
one-day TLS CA, a fixed public test key pair and a bucket that serves anonymous reads. `make test-boot-s3`
runs `boot-s3-harness.sh test`: selective boot-asset preparation, publication and S3-only verification
against that service, then a same-size payload replacement that the pinned S3 read must refuse. Each run publishes
a synthetic non-FDE disk and imager for the host architecture; Merge Gate runs it on AMD64 and ARM64 hosted
runners without secrets. `up DIR` and `down DIR` keep a service running for other local tests; `DIR/env` names
its endpoint, CA, bucket and test keys. Only `DIR/service` (config, certificate and server key) is
mounted into the container. `down` stops only the labeled container started from that directory and fails on
Docker errors other than an already absent container; `test` keeps its temporary root and prints its path.
Trust and OCI acquisition are fixture replays, so this exercises S3 and anonymous serving only, not AWS,
signing or a produced disk.

`ci-download-modules.sh` runs `go mod download` for the root module in the Merge Gate,
the quick E2E job and the OS validation source job. It retries
transient network errors twice, after one and two seconds. Missing versions and checksum failures
stop the download without a retry. Before and after each attempt it compares the working `go.mod`
and `go.sum` with `HEAD`, and exits nonzero if either differs, including a change the download
made. Committed edits to those files are expected and do not stop it.

`go run ./internal/citestshard` discovers the ordinary Go suite and partitions it across the Merge Gate's twenty-three
test jobs. It includes examples and fuzz seed tests, and requires exact completion of the discovered
selection. New packages and tests need no allowlist update. `make test-shard` reproduces one matrix
entry; `make test` still runs the full suite. Each child command may retain at most 32 MiB of stdout;
exceeding that limit fails the shard and stops its process group while preserving diagnostics already
read. `ci-test-summary.jq` summarizes the retained Go JSON events. Partition, completeness, parser and
small offline Go composition contracts run with `make test-ci-tools`; the Go fixture exercises every
matrix entry without rebuilding the product suite.

### Project metrics

With `gh` authenticated for read access to the upstream repository, run
`make metrics-harvest METRICS_OUT="$(mktemp -d)"` to summarize yesterday's last
green push to main. The daily workflow keeps this summary for 90 days. A day
without a green push has no sample, not a zero skip rate. `tests_top_fail` and
`failures` describe only the downloaded streams. They are normally zero and
empty on a green run and cannot identify which tests failed on earlier attempts.

`make metrics METRICS_OUT=DIR` collects five full UTC weeks and the week in
progress into a fresh directory and refuses one that already holds metrics.
It needs full Git history and a current `origin/main`. In a fork, fetch the
upstream branch first and set `METRICS_MAIN_REF=refs/remotes/upstream/main`.
It reads every retained daily harvest attempt, including those of a producer
whose latest attempt failed, and keeps the newest per day. Main pushes from the
week before the first reported Monday seed the outage state only.
`DIR/public/summary.txt` is the Markdown job
summary. The weekly job reads Actions and pull request timelines. Each week's
JSON includes the sample counts and the last week judged for each measure.
Percentiles use the sorted observation at zero-based index
`round((n - 1) * p / 100)`. With eight observations, p90 is the seventh.
Thresholds compare unrounded values; the summary rounds to three decimals.

- Cycle time counts business hours from the first ready-for-review event
  (or creation if there was none) to merge for pull requests from user
  accounts. Deleted accounts and bots are excluded. The `days` setting counts
  from Sunday (0). Windows can extend past midnight and stay fixed in UTC
  through daylight saving changes. Calendar time starts at creation, including
  time in draft.
- The repair rate counts `feat`, `fix`, `refactor`, `perf` and `revert`
  commits on main that touch authored code. It excludes Go tests, fixtures,
  documents and generated files. A later `fix` or `revert` must replace or
  delete lines from the original commit within the repair window. Git blame
  identifies the last writer of those lines. An insertion alone does not count
  as a repair, and nor does a rename Git detects: only its edited lines count.
  A move Git does not pair as a rename, such as one rewritten below its
  similarity threshold, is a deletion and an addition, so its old lines count
  as repaired. The separate share of fixes and reverts includes insertion-only
  changes and needs no waiting period.
  Until the window closes for the whole week, the rate is provisional. A high
  rate can count toward a warning, but a low one cannot clear it.
- Gate time runs from creation to the end of the required `gate` job for
  first-attempt pull request runs with a verdict where `check` was not skipped.
  The summary counts runs missing either named job separately from timed runs;
  a present `check` job with an unknown conclusion fails collection. A gate that
  finished after the report time is excluded, whether timed or missing `check`;
  a run missing `gate` counts by its creation time.
  Queue ejections divide the distinct pull requests that entered the queue in a
  week and were later removed for failed checks by that week's distinct
  entrants. Conflicts and manual removals appear separately; a removal with no
  reason counts in neither.
- A failed or timed-out first attempt on main counts even if a rerun succeeds.
  Time to restore starts at that failure and ends at the first green completion
  of any attempt of the newest failed push or of a later push, ordered by completion time.
  A failure of a push older than a green one does not reopen main. Verdicts
  after the report time are ignored. A failure spanning two weeks
  belongs to the week it started; one that began before the reported weeks
  and ended inside them belongs to the first reported week. An open incident
  keeps every week since it began, and a closed one every later week it
  covered, from being judged healthy; the summary lists an open one once.
  If no main verdict completed before the first reported Monday, main's state
  is unknown through the week of the first verdict. If the first collected main
  verdict, in the lookback week or later, is a failure, its outage may have
  started earlier, so its time to restore is a minimum. Such weeks are marked
  incomplete: they can warn but are not judged healthy. A cell that is both
  incomplete and open shows both, and an open outage from the first verdict
  reads "at least N minutes". Canceled pushes count runs with any canceled
  attempt.
- A green rerun counts only if an earlier attempt failed or timed out. The
  skip share pools top-level tests across sampled days. If a completed UTC day
  had a push with a green attempt by the report time but no sample, the summary
  marks the week incomplete and counts the missing days, including days before
  the first harvest.

The summary reads its thresholds from
[thresholds.json](../.github/project-metrics/thresholds.json). The current week
and small samples keep the last state. The `(changed)` marker reflects the
latest non-provisional week for each measure or a later provisional transition.
A week with no red episode is healthy
for restoration time. During burn-in, review state changes in the summary or
artifact. The workflow sends no notifications and never fails on a metric
value. Failed requests, malformed data and a whole expected series without
observations fail collection. `make test-ci-tools` exercises the collector
without contacting GitHub.

`make continue-on-error-check GATE_BASE_SHA=BASE` compares the working tree's
Merge Gate with a local base commit; it requires Mike Farah yq v4. Pull requests
cannot increase the number of report-only steps. When removing one, lower `merge_gate_continue_on_error_max`
in [thresholds.json](../.github/project-metrics/thresholds.json) to the remaining count.

## CLI artifact validation baseline

```sh
GOTOOLCHAIN=local go build -o bin/nvkr ./cmd/nvkr
bin/nvkr validators run --run .nvkr/runs/<attempt> nvke/nvkectl/contract
```

Imports the NVKE tests from the `nvkectl` output's own source commit and invokes their
`test-artifact` target against that output's executable from the completed Run, without
rebuilding it. Selecting `nvke/nvkectl` also runs `nvke/nvkectl/cli`, the upstream `make test`
source tests. See
[artifact testing](../docs/artifact-testing.md) for prerequisites and the registration route.
This trusted-input diagnostic is implemented in Go. The guide separates prior
Python-adapter runtime results from validation of the Go replacement.
The current production pin lacks the upstream entrypoint; upstream adoption and
explicit maintained-input refresh remain follow-ups. The guide distinguishes prior
results from committed regressions.

## Definition → Run

`make workflows-generate` invokes `generate-maintained.sh`, which coordinates writes through
`run generate-set` with
`inputs/policies/maintained-generation.json`, then regenerates the catalog-refresh workflow.
`make nvke-generate` and `make pipeline-dev-generate` regenerate that complete producer/qualifier set too:
shared stable records require coordinated owners even when only one group motivated the edit.
The read-only `workflows-check`, `nvke-check` and `pipeline-dev-check` targets retain their respective
all/group scopes through `generate-maintained.sh`. Contract tests compare the authored inventory with
committed Plans and manifests, so a new bundle must enter the same image-access contract.
The inventory `runtime` flag selects runtime admission only for checks. Writes regenerate the reviewed
baseline without freezing dispatch-time source heads; the Environment owns runtime policy.

`gate-plan-identities.sh BASE_SHA` reports each maintained Plan's recomputed identity before and after
a change. The gate selects the pull-request base, merge-group base or push predecessor. A dispatch or
initial push without a baseline labels that side unavailable. The script reads an archived baseline's
frozen records with the current CLI; it never executes baseline code. Added and removed inventory entries
are explicit. A baseline predating the inventory or an unreadable baseline Plan is labeled unavailable
and does not fail the report. The checked-out commit may be GitHub's synthetic merge commit. Current-side
read failures still fail the script, but the workflow treats the entire identity report as informational:
report failures remain visible in diagnostics and never change the generated-file drift verdict.
The drift job retains the independently reconstructed navigation index as `merge-gate-plan-index` for
seven days. Diagnostics run after an attempted drift check, including a failed check, and cannot turn a
red drift result green. An index from a failed check may omit missing owners and grants no completeness
or execution authority. Hosted producer Run attachments remain a separate follow-up.
`make plan-index-check` runs the same required reconstruction locally and in the gate; `make ci-check`
includes it. `PLAN_INDEX_OUTPUT` optionally retains the completed JSON through a staged rename;
without it the check discards descriptive output.

For repository pipeline changes, `make pipeline-dev-run PIPELINE_DEV_REPO=owner/repo` checks the generated
development bundle and calls `pipeline-dev.sh`. The helper requires a clean named branch matching the
remote commit and an active registered `nvkr-dev.yml`, then dispatches that branch explicitly. It performs
no commit, push, environment-policy update or registry cleanup. `--check` runs only its provider preflight.
See [pipeline development](../DEVELOPMENT.md#test-pipeline-changes-on-a-feature-branch) for full NVKE branch
execution, separate development signing/publication credentials, and attempt-scoped registry cleanup.
Controlled dispatch-adapter tests run with `make test-ci-tools`; registry cleanup is owned by the Go
development module and the separate default-branch cleanup workflow.

The Go CLI is the entry point for the
[shared native Linux/Mac path](../docs/local-nvke-demo.md#native-linux-and-mac-path):
`nvke-demo build`, `run` and `e2e`; `tools` and `native` expose focused operations. The native site runs in QEMU; Kind is
temporary bootstrap infrastructure. NVKR owns artifact builds, including QCOW2
outputs; native NVKE commands own bootstrap and deployment. Native runtime
acceptance against the selected source remains pending.

Follow the [native build-and-deploy guide](../docs/local-nvke-demo.md#native-linux-and-mac-path).
The standard `e2e` command builds through NVKR, then invokes the same three-VM
deployment owner as `run`. The default Mac BUILD prepares native inputs from the
documented installed prerequisites before invoking NVKR. No Colima execution host is substituted.

`nvke-full-arm64-local.sh ATTEMPT JOBS LANE` also supports
[focused selections](../inputs/definitions/demo/README.md);
`--check LANE` performs diagnostics only. The full demo compiles binaries once and shares
one measured Packer toolchain, including Helm 4.3.1 and ORAS 1.3.6. Profiles are
data bundles, not a separate container image. No publication/signing is enabled.
The launcher prints its exact shell-escaped `nvkr` invocations to stderr before execution, without printing environment values.

Contract tests: `go -C demos/nvke test ./internal/nvkedemo ./cmd/nvke-demo -count=1`.
For qualification, add `--qualify-local` to `nvke-demo build` or `nvke-demo e2e`.
It prepares fresh local keys, a Plan-bound demo policy, pinned cosign, scratch and an owned disk-backed
loopback registry, then stops that registry after qualification while retaining data and evidence.
See [local qualification setup](../docs/local-development.md#qualify-local-artifacts)
for prerequisites and the advanced explicit setup/stop commands.
The reduced flow has not passed a new clean-machine end-to-end run. This is not
a [full source-built distribution](../docs/full-nvke-source-build.md).

```sh
# Plan only: validates and creates no attempt storage.
nvkr run plan --definition docs/examples/nvke-module-tags/definition.yaml --environment docs/examples/nvke-module-tags/environment-local.yaml

# Local execution; Docker, Go and acquisition/build network access are required.
# Despite its historical name, the M1 script executes CLI + nvke-controller + Helm.
NVKE_LOCAL_CLONE=/path/to/nvke scripts/demo-m1-local.sh
```

`demo-m1-local.sh` generates and checks its three-output GitHub bundle in a fresh temporary directory,
whose path it prints for inspection. The repository's committed bundle selects the 76-output NVKE release composite.
The local walkthrough publishes to its loopback registry using dry-run signing. Local attempts are immutable and
`unqualified-local-execution`; plans remain `static-unqualified`. See the
[M1 walkthrough and acceptance limits](../demos/m1-local.md).

The demo uses the loopback registry on port 5000. It generates its own valid
immutable attempt names.

The non-FDE OS-image bootstrap selects explicit catalog inputs. Its maintained routes
are native ARM64 and AMD64 Linux Docker/KVM. The older Podman/TCG route and its
stale toolchain pin are removed; generic NVKR Podman execution support is unchanged.

These OS-only commands require KVM. For Docker/Colima TCG and attempt-pinned
fresh toolchain bytes, follow the
[laptop OS route](../docs/local-development.md#build-the-complete-selection-including-the-os)
instead; its validation does not change the older wrapper's pin contract.

```sh
CONTAINER_RUNTIME=docker NVKE_OS_ARCH=arm64 scripts/nvke-os-local.sh local-arm64-docker-001 1
CONTAINER_RUNTIME=docker NVKE_OS_ARCH=amd64 scripts/nvke-os-local.sh local-amd64-docker-001 1
```

The default guest is Ubuntu 26.04. Set `NVKE_OS_UBUNTU_VERSION=24.04` to select the
[Ubuntu 24.04.5 inputs](../inputs/definitions/diagnostics/ubuntu24/README.md), including their
separate compatible agent compiler. The architecture and native KVM requirements stay the same.

Use a different immutable attempt name for each run. The historical Podman
[full build and boot smoke](https://github.com/dsx-ai-factory/nvkr/blob/a187d6b702cbc1a70452760c606c2c4de1ed6618/docs/evidence/2026-09-23-nke-arm64-local-os-build.md)
does not validate a current maintained route.
The [ARC evidence](https://github.com/dsx-ai-factory/nvkr/blob/a187d6b702cbc1a70452760c606c2c4de1ed6618/docs/evidence/2026-10-01-nke-arc-os-builds.md) records successful ARM64 and AMD64
Docker/KVM builds and boot smoke at an earlier exact commit, not validation of the latest changes.
See the [Definition guide](../inputs/definitions/diagnostics/README.md) for route requirements and limitations.
Set `NVKE_LOCAL_CLONE` to reuse an exact local NVKE checkout, accessible at the
same absolute path to the native Linux runner and Docker daemon.

Local attempts deliberately retain their frozen inputs, bootstrap runner and Run outputs. After reviewing an
attempt, archive those three attempt-scoped directories together instead of reusing its name:

```sh
attempt=local-arm64-docker-001
archive_root=/absolute/path/to/nvkr-attempt-archive
for area in inputs bootstrap runs; do
  if [[ -e ".nvkr/${area}/${attempt}" ]]; then
    mkdir -p "${archive_root}/${area}"
    mv -- ".nvkr/${area}/${attempt}" "${archive_root}/${area}/"
  fi
done
```

The toolchain uses `localhost/nvkr-packer-toolchain:dev-arm64` or `localhost/nvkr-packer-toolchain:dev-amd64`,
according to the selected architecture, not a per-attempt tag. Once no
build is running and no retained workflow needs the local image, remove that optional cache with
`docker image rm localhost/nvkr-packer-toolchain:dev-arm64`. Archiving or
removing storage does not make an attempt name reusable; choose a new name for every Run.

## Release consumption

```sh
scripts/demo-release-consumer.sh --help
```

The consumer takes one digest-pinned reference and one explicit Verification
Policy with `artifact-publication` scope. This does not establish M3 qualification or M4 Release-manifest
acceptance. It requires a real statically linked, digest-pinned Linux cosign executable
and a signed current v4 GitHub publication; local dry-run output is insufficient.
On macOS the script automatically builds a Linux amd64 NVKR helper and verifies inside
the pinned Docker toolchain image. Linux defaults to native execution; `--runtime docker`
selects the container route explicitly, and `--runtime native` selects the host CLI.
Docker mode needs the pinned Go toolchain and a Linux amd64 cosign executable.
Use `--anonymous` for public registry access, or `--registry-config /path/to/auth-dir`
with inline credentials in `config.json` for private access. Host credential helpers
are rejected in container mode. Neither route relaxes executable pins, signer policy,
release membership, or payload verification.
Supplying `--definition`, `--environment`, and `--plan` together additionally
requires the verified publication to bind those exact authored and compiled
identities and realize their complete output set. Partial or empty exact-input
selection fails before registry access. Relative input paths resolve from the
caller's working directory. A successful exact-input check emits the verified
Release and a defensive exact-input description. The opaque receipt remains
process-local; its description grants no stronger evidence lane or Release scope.
Signer-policy rejection is covered by the owning consumer contract tests.

## Focused supporting contracts

The ARM64 build/publish/consume nightly cycle is retired. `nightly-build.sh` remains as
uninvoked legacy code pending removal; no maintained nightly supplies its dispatch inputs.
The current
[nightly](../docs/nvke-nightly.md) builds and tests locally on public hosted AMD64.

- `demo-catalog-change.sh` exercises previewed and machine-managed source pin
  changes against an isolated catalog copy.
- `demo-tamper-detection.sh` demonstrates rejection of changed OCI payload bytes before
  extraction, corrupt transport rejection, and path-containment failures.

Package representation details remain covered by contract tests rather than parallel public workflows.
Workspaces live below `.nvkr/`; scripts either create immutable attempts or require their own workspace
marker before resetting derived output.
