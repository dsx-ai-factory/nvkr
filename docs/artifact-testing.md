# CLI artifact testing

Run NVKE-owned tests against an NVKR-built `nvkectl`, using the exact upstream
revision recorded in its build Plan. This is a trusted-input diagnostic; it does
not authenticate artifact membership in a Run or grant release qualification.

## Run locally

`nvkr validators` is a hidden command group (omitted from normal help) in development, and its schemas remain provisional.
Discovery and `validators run` read validator registrations from a catalog directory;
`validators run --profile` keeps the earlier versioned local-plan profile below until it is removed.

### Validator catalog

`validators list` and `validators describe` read the catalog directory selected with
`--validator-catalog <dir>`. The default is the shipped catalog,
`inputs/testing/validator-catalog`, resolved against the working directory. A selected
directory replaces the shipped catalog completely; no entries are inherited. Each registration lives at `{repository}/{suite-group}/{suite}.yaml`, and
its `id` must equal that path without the extension. A suite group need not name an artifact.

Discovery opens the directory once and reads every registration through it. Any other entry
(including hidden files, other extensions and empty directories), a symlink, an invalid
document or a registration whose `id` differs from its path fails the whole catalog. Documents use
the same strict YAML/JSON rules as profiles. Discovery neither imports source, probes Docker nor
checks that any requirement can be met; `requires` is a declaration.

```yaml
apiVersion: nvkr.dev/validator-registration/v1
kind: ValidatorRegistration
id: nvke/nvkectl/contract
description: Run upstream process contracts against a built nvkectl executable
inputs:
  executable:            # input role
    output: nvkectl      # exact Run output
    component: nvkectl   # producer component
    format: executable
testOrigin:
  fromInput: executable  # test source is the role's recorded producer source
image:
  fromInput: executable  # execution image is the role's producer toolchain
workingDirectory: cli    # optional, relative to the test origin
acquisition:             # optional dependency preparation
  command: [go, mod, download]
command: [make, --no-print-directory, test-artifact, ...]
environment:             # literals or ${inputs.<role>.path|version}
  GOCACHE: /cache/go-build   # the shipped suites also set GOPATH, GOFLAGS, HOME, ...
  NVKECTL_ARTIFACT: ${inputs.executable.path}
  NVKECTL_ARTIFACT_VERSION: ${inputs.executable.version}
results:                 # optional result interpreter
  interpreter: go-test-json/v1
  goTestJSON:            # settings of go-test-json/v1 only
    requiredPackages: [command-line-arguments]
requires:
  platforms: [linux/amd64, linux/arm64]
  capabilities: [docker]
timeout: 30m
```

Arguments of `command` and `acquisition.command`, like `environment` values, may contain
`${inputs.<declared role>.path|version}` anywhere in the text, any number of times. `path` stands
for the staged input's path inside the test container and `version` for its expected version from
the Run's build metadata. Each reference is replaced as plain text before the container starts;
`command` is an argument vector with no shell evaluation, so a substituted value stays inside its
argument. Any other `${` text, including a literal `${`, fails loading. `acquisition.command` may
not reference `path`, because acquisition runs without inputs; an `environment` value that does names
a path that exists only while `command` runs. The catalog directory
may be given in any spelling (`./dir`, `dir/`); a symlinked catalog root is refused.

`results` is optional. `interpreter` names one of the result interpreters compiled into NVKR;
`go-test-json/v1` is the only one. Each interpreter owns one settings block, and a registration may
carry only its interpreter's block, so another interpreter would bring its own block rather than reuse
these fields. For `go-test-json/v1` that block is `goTestJSON`, whose
`requiredPackages` lists 1 to 64 unique Go package paths, none with a `.` or `..` element, each of which
must have a passing top-level test. Both shipped registrations declare it: `nvke/nvkectl/cli` requires
`github.com/dsx-ai-factory/nvke/cli/cmd/nvkectl` and `nvke/nvkectl/contract` requires
`command-line-arguments`, the package name Go gives the contract tests' files. Because a skip fails
the suite, `nvke/nvkectl/cli` excludes, by their exact names, the two upstream OTLP flag tests
that skip when the container has only loopback, as the offline test phase always does. The upstream
recipe expands `GO_TEST_FLAGS` unquoted into its shell command, so that `-skip` pattern is quoted for
the shell, with its `$` doubled for Make.

### Run registrations

```sh
# Validate an existing completed local Run
bin/nvkr validators run --run .nvkr/runs/<attempt> nvke/nvkectl/contract

# Build a new local Run first, then validate it
bin/nvkr validators run --definition <definition.yaml> --environment <environment.yaml> \
  --attempt <new-attempt> nvke/nvkectl
```

Run the command from the repository root. Arguments are exact suite IDs or parent paths.
`--validator-catalog` selects the catalog as for discovery, and `--test-env` the test environment;
only `local` exists. `--run` takes a completed attempt directory as a repository-relative path
under `.nvkr`. Building first takes a repository-relative `--definition` and `--environment`, a
new `--attempt` and optionally `--attempts-root` (default `.nvkr/runs`). Each suite works in a
private workspace under `--workspace-root` (default `.nvkr/validations`) that is removed after it.
Selection, test-environment admission and the refusal to run as root complete before any build
or Run access, and a refusal or a failed build prints no record.

Suites run in selection order, and every selected suite runs even after another fails. When the
command is interrupted (SIGINT or SIGTERM), the running suite is stopped and cleaned up and the
remaining suites are recorded as not started. Build output and the suites' raw output go to
stderr. After the last suite, the command prints one `ValidationResult` to stdout as canonical
JSON, shown here formatted and with one suite:

```json
{
  "schemaVersion": "nvkr.dev/validation-result/v1",
  "id": "<random 128-bit hex>",
  "build": {"run": {"attempt": "<attempt>", "planDigest": "sha256:…", "contentSubject": "sha256:…"}},
  "testEnvironment": {"name": "local"},
  "status": "passed",
  "suites": [{
    "id": "nvke/nvkectl/contract",
    "documentDigest": "sha256:…",
    "execution": {"state": "completed", "termination": "exited", "exitCode": 0,
                  "startedAt": "…Z", "finishedAt": "…Z"},
    "inputs": [{"role": "executable", "output": "nvkectl", "component": "nvkectl",
                "format": "executable", "digest": "sha256:…"}],
    "testOrigin": {"repository": "https://github.com/dsx-ai-factory/nvke", "commit": "…", "tree": "…"},
    "executionImage": {"reference": "golang@sha256:…"},
    "results": {"status": "passed", "interpreter": "go-test-json/v1"},
    "cleanup": {"state": "complete"}
  }]
}
```

`documentDigest` is the SHA-256 of the registration file's exact bytes and `inputs[].digest` the
tested build subject. Fields that were not observed are null; a suite that never started has a
null `results.status` and a reason. `results.interpreter` names the interpreter that interpreted the
output, even when a later execution error, such as changed input bytes, replaced its verdict, and is
null when none did: the registration declares none, the command did not exit 0, or the suite
became an execution error before its output was interpreted (the output exceeded the kept limit or could
not be read, or the suite was canceled). The overall `status` is `canceled` when the command was
interrupted by the time it released the Run, otherwise `execution-error` if any suite had one, a
suite's cleanup failed or the Run could not be released, `failed` if any suite failed, and `passed`
only when every suite passed and cleaned up and the Run was released. The exit status is that of the first suite error (a failed
suite is `build-failed`, a timeout `timeout`), or `timeout` when interrupted without one, or else a failure to
release the Run; it is 0 only when every suite passed and cleaned up and the Run was released. The record is a description, not evidence. Like other
generated records it carries `schemaVersion` and no `kind`, and fields are added within `v1` only as
optional fields omitted when unset. `build.run` is null when no Run was bound; today a record is
printed only for a bound Run, so readers must not assume it is set once failed builds are recorded.
It is printed only; no record is retained.

Preparation resolves selections
(exact suite IDs or parent paths such as `nvke/nvkectl`, in argument order without duplicates),
admits them against the built-in `local` test environment, and binds each input role to exactly
one named output of a completed local Run. All inputs of one suite must be built for the same
platform. The binding records the Run's content subject and each output's digest and build
subject. That Run is either an existing local attempt with captured compiler inputs, which
binding replays (the default `nvkr run local` captures them; a Run built with an explicit
`--environment` needs `--capture-inputs-root`), or a new attempt built from a repository-relative Definition and Environment, run from the repository
root. Before building, the compiled Plan must contain every selected input as an output of the
declared component, all on one declared platform, and must not come from a composite Definition, whose
Runs cannot be bound yet. A failed build binds nothing. If the build completes but binding
refuses, the attempt is kept, the error names its directory, and it can be bound later.

The package then executes one bound suite at a time, holding the Run open for the whole suite:

1. Stream each input's executable from the held Run into a private workspace as a read-only
   file, and require its bytes to be the bound build subject. Each input's output must be a
   Definition output name, which is always one file name; admission refuses any other before
   work starts.
2. Import the exact test origin (repository, commit and tree) with the existing local source
   policy, and require `workingDirectory` to exist in it.
3. Run `acquisition.command`, if declared, with network access and without any input
   mounted, bounded by a fixed 30 minutes.
4. Run `command` with no network, bounded by the registration's `timeout`, with each input
   mounted read-only at `/inputs/<role>/<output>`.
5. Rehash every staged input, then remove the workspace.

Both commands run in the bound image as the invoking user's UID and GID, not the image's default
user, from `/src/<workingDirectory>`. The first element of each command replaces the image's
entrypoint and default command, so an image entrypoint cannot run in its place. Execution refuses to start when NVKR runs as root
(`engine-capability`): without user-namespace remapping, root in the container would be root on the
host if the container were ever escaped. Run NVKR as an unprivileged user. The runtime must map
the container's UID and GID to the invoking user, as rootful Docker and Docker Desktop do; under
rootless Docker or user-namespace remapping the suite cannot write its private `/cache`, and
these runtimes are not yet detected before work starts. Such a run is never a pass, but it may be
recorded as `failed` rather than a setup error when the suite has no acquisition command. Both commands run with
a read-only root filesystem, all capabilities dropped, no new privileges and the same
`environment`. The executor mounts the test origin read-only at `/src`, a
private writable `/cache` shared by both commands, and a private `/tmp`; it adds no environment
variables of its own. A registration therefore points tool state, such as Go's caches and `HOME`,
at `/cache` or `/tmp`, as the shipped suites do. Proxy variables (`HTTP_PROXY`, `HTTPS_PROXY`,
`NO_PROXY`, `FTP_PROXY`, `ALL_PROXY` and their lowercase forms) that a registration does not set
are bound empty, so proxies configured for the Docker client, which may carry credentials, never
reach either command. Acquisition through a proxy needs a later environment that delivers it explicitly.

Any exit status other than 0 is failed. Exit status 125–127 (which the container runtime uses when
it cannot launch the command, and which a suite's own use cannot be told apart from), a timeout, a
cancellation, a setup failure or input bytes that changed during the run are an execution error.
At exit 0, a registration without `results` passes. With
`go-test-json/v1`, the command's standard output is passed through unchanged, and up to 256 MiB of it is
also kept in the suite workspace, then read as `go test -json` events; more output is an execution error.
Lines that do not start with `{` and build output events are ignored. A suite canceled by the time its
output has been read, or whose kept output cannot be read, is an execution error, not an interpreted
verdict. NVKR forwards that output itself. When the standard output destination is a file, such as
the CLI's standard error, the command writes its standard output to a pipe NVKR owns and NVKR copies
it on; a reader that pauses as the command exits then only delays the copy. When standard error
shares that destination, as it does for the CLI, it gets its own NVKR pipe so that it is never
interpreted; a separate standard error destination is passed to the runtime unchanged. If the
command exits 0 but its output cannot be delivered, the suite is an execution error that keeps exit
status 0, coded `timeout` when the output was abandoned at the deadline or on cancellation. The file is written through NVKR's own descriptor for it, as the container runtime
wrote it: a reader that goes away is a write error rather than a fatal SIGPIPE, and NVKR installs no
signal handling. A host that subscribes to SIGPIPE itself, with `signal.Notify`, still receives the
kernel's SIGPIPE for such a write, since Go cannot confine that signal to one descriptor. For a file,
a reader that stops reading holds the suite at most 10 seconds past its timeout or cancellation,
whichever comes first; the remaining output is then dropped and the suite is an execution error. On
Linux, NVKR reopens a pipe as its own non-blocking descriptor, and when that reopen succeeds the
stalled write has been interrupted by the time the suite returns and none of its output is still
being written. If it fails, as without `/proc`, and on other platforms or descriptors, NVKR uses a
duplicate, and a write blocked on a blocking descriptor can complete after the suite returns. Other
writers are written synchronously, as `os/exec` writes them, so a writer that stops accepting output
holds the suite, even past cancellation, until it returns. The suite fails when a package fails to
build, when any test, benchmark or package fails, when any test or benchmark is skipped, when no
top-level test ran (a benchmark is not one), when a top-level test run or a package start has no
pass of its own within that package invocation, a pass answers no run or start, or a test event falls
outside its package's start and result, when a required package has no passing top-level test, or when an event is malformed or
a line exceeds 16 MiB. Go reports a package without test files as skipped, which skips no test, so
that is accepted, even when the same package passed tests in another invocation of a combined
report; a package invocation that reported tests and then skipped fails. Event fields are read by
their exact names, an event may not repeat a key, and a present `Test` must be a non-empty string. These
are the profile route's result checks, with the required packages moved into the registration.
Package membership is a guard, not an upstream inventory of required tests, so a pass still does
not establish that testing was complete. A pass also becomes an execution error if the Run is
not held intact through the suite or the input recheck is canceled. Cleanup is recorded
separately and never replaces a suite failure: it fails when the workspace cannot be removed or
a failed, timed-out or canceled container cannot be confirmed removed. Directories a suite left
read-only in its workspace, such as Go's module cache without `-modcacherw`, are made writable
before removal unless a container may still be running.

Execution and the command are contract-tested with mocked Run access, source import and container
runs. Manual runs of `validators run` on macOS ARM64 Docker, against an existing local Run and
building first, passed both `nvke/nvkectl` suites, and the failure, timeout, interruption and
changed-byte cases produced the records described above. No logs of those runs were retained, so
they are not recorded runtime acceptance. Native Linux AMD64 and ARM64 acceptance remains open.

`validators run --profile` below still uses the earlier indexed catalog under
`inputs/testing/validators/` until it is migrated.

```sh
GOTOOLCHAIN=local go build -o bin/nvkr ./cmd/nvkr

# Discover validators in the shipped catalog, or in a replacement directory
bin/nvkr validators list
bin/nvkr validators describe --validator-catalog ./company-validators nvke/nvkectl/contract

# Execute a validation profile
bin/nvkr validators run --profile /path/to/validation.yaml --keep
```

Requires the repository-pinned Go version to build NVKR, Git, and Docker.
Validation uses Docker even when the Plan Environment selects Podman.
The command calls the Go Plan loader directly; no helper subprocess or local
NVKE clone is required.

Linux AMD64 and ARM64 are supported; foreign-architecture execution needs
emulation and may affect timing and signal tests. The selected toolchain image
must provide Go and Make; Plan validation does not prove those tools are present.

### Profile

`validators run --profile` is the earlier NVKR route for these artifact tests. It requires a
profile that selects the validator, the source Plan, and an explicit artifact binding.
Paths below are relative to the profile file:

```yaml
apiVersion: nvkr.dev/validation-profile/v1
kind: ValidationProfile
catalog: /path/to/nvkr/inputs/testing/validators/catalog.yaml
source:
  kind: local-plan
  plan: ./plan.json
checks:
  - name: cli-contract
    validator: nvke/nvkectl/contract
    inputs:
      executable:
        output: nvkectl
        artifact: ./nvkectl
```

Use `nvke/nvkectl/cli` instead of `nvke/nvkectl/contract` for the full CLI suite.

```sh
bin/nvkr validators run --profile /path/to/validation.yaml --keep
```

`output` is required in every binding; use the Plan's output name. The `catalog` path may be
absolute or relative to the profile file; use an absolute path to decouple the profile
from its location.

The SDK exposes `ListValidators` and `DescribeValidator` for the catalog directory, and
`PrepareValidatorProfile` for profiles; execute the returned invocation with `Run(ctx)`.
Profiles have no implicit catalog or suite fallback.

Every selected instance must explicitly bind `executable` to one named output and one
artifact path; no inference, glob or run-all behavior exists. Multiple instances
execute in profile order and stop at the first failure. Complete structural, adapter
and Plan admission finishes before any workspace creation, source acquisition, artifact
staging or execution. Executable paths are checked for regular executable files during
admission; supplied bytes are copied and hashed by the existing private staging owner
when each check starts. Artifact locations remain descriptions, not authenticated
membership.

One admitted invocation holds the selected entries, resolved absolute artifact paths,
validated Plan, producer/source descriptions and suite selectors. `Run` does not reopen
profiles, entries or Plans. With `--keep`, each existing CLI workspace also retains
`selection.json`: canonical resolved configuration, exact profile/index/entry document
SHA-256 values, the admitted Plan document SHA-256 and that check's factory inputs.
The SDK's `Configuration()` returns a detached canonical description of the full
selection and resolved inputs. These are diagnostic records, not new semantic identities.
Original `tests.jsonl` and success-only `result.json` retain their existing meanings.
Default cleanup still removes the workspace, including selection metadata.

The new format currently admits **local-plan only**, through `nvke-cli/v1` with no
adapter-configuration extension. Unknown fields, versions, duplicate keys/IDs/instances,
missing or extra roles, unknown outputs, unsupported adapters or requirements fail
without executable work or fallback. YAML aliases, merge keys, multi-document streams,
symlink traversal and escaping index paths are forbidden. YAML and JSON use the same
strict typed model. See ADR-24 for document, catalog and instance limits.

`timeout` in an entry bounds its test container and cannot exceed the adapter's
30-minute maximum. Dependency acquisition has its own fixed 30-minute bound; source
Git commands and cleanup retain their existing independent bounds. A shorter caller
context wins. `test --validation-config` retains its separate published-source
authentication and capture-only semantics, together with its independently admitted
complete-local-Run conformance route. New profiles are not reinterpreted as
`test --validation-config` documents. A new-format published adapter remains unsupported in
this slice.

### Profile requirements and limits

- A profile is required. The Plan, suite (by validator ID) and artifact are set in it,
  not by command-line flags.
- `output` is required in every binding and there is no default suite or inference of
  a Plan's sole CLI output; a profile must name it (for example `nvkectl`), and a
  missing value fails with `invalid input binding`.
- Test execution is capped at 30 minutes per check and dependency acquisition has its
  own fixed 30-minute bound; longer bounds are not accepted.
- There is no per-run timeout override. The test-container bound comes only from the
  catalog entry's `timeout`, so a shorter bound needs a separate catalog entry.
- Admission errors use the profile loader's codes (for example unknown validator exits
  13 and an excluded platform exits 29); a missing `--profile`, an empty
  `--validator-catalog` or a missing catalog directory is a coded usage error (exit 2).
  Suite-failure status, timeout classification and cleanup follow the execution owners.
- Workspaces use `--workspace-root` and `--keep`; with `--keep` each also retains
  `selection.json`.
- Both phases now run through the registration executor's isolated command, so proxy
  variables configured for the Docker client are bound empty here too. Acquisition
  (`go mod download`) needs direct access to the module proxy; a run that reached it only
  through a Docker-client proxy now fails in acquisition.
- Relative `plan`, `artifact` and `catalog` paths resolve against the profile file's
  directory, not the working directory.

Contract tests cover deterministic discovery, strict refusal, complete admission before
execution, edits during dispatch, both suite/architecture selections and retained
configuration. Factory import/container dispatch is mocked in these tests;
these tests do not constitute a fresh actual upstream execution or native-host evidence.
The prior actual CLI execution records below exercised the earlier Go diagnostic adapter
and remain the baseline; the profile route has only its own source contracts and
separately scoped manual observations. New catalog execution
on native Linux AMD64/ARM64, upstream adoption, bootstrap, controller/chart adapters,
CI migration and shared schema stabilization remain separate work.

## How it works

1. Factory validates the complete canonical Plan and selects one CLI producer
   using the same loader as `nvkr run artifact-test-inputs`. `validators run`
   reaches it through `factory.CLIArtifactPlan.Admit`.
2. Shallow-fetch the exact source commit, check its tree and clean worktree, and
   require the upstream `test-artifact` entrypoint.
3. Copy and hash the supplied executable in a private workspace. Dependency
   acquisition runs without the artifact; test execution mounts it read-only.
4. Run upstream Make offline, with dropped capabilities, no new privileges,
   explicit binary/version inputs, and writable temporary/cache/coverage paths.
5. Reject failed, skipped, empty, incomplete or missing contract-package results
   and check that staged bytes are unchanged. Package membership alone is not
   an upstream-owned guarantee that every required binary contract ran.

`--keep` retains the printed `.nvkr/artifact-tests/cli-*/` workspace. Source and
cache exist only after their phases run; `tests.jsonl` is created for test execution
and `result.json` only on success. Otherwise the workspace is removed on exit.
The test container is bounded by the entry's `timeout` (at most 30 minutes) and
dependency acquisition has its own fixed 30-minute bound. Each source Git command has
its own fixed 30-minute bound; the entry `timeout` does not shorten fetch. Cancellation stops
and joins the client and requests container removal; removal is best effort.
Removal uses the existing reaper's separate two-second budget with reserved
termination grace. The execution outcome is captured before cleanup, so a later
deadline during cleanup cannot replace an already-completed process failure.

Source import uses the existing Go local-source policy: global credential helpers
are projected only into fetch; ambient Git routing, hooks, filters and configuration
are excluded. Private access uses a developer credential helper or the supported
explicit local redirect, rather than `GIT_ASKPASS`. Test containers receive no Git
credentials. Scratch uses the workspace parent, or its closest ancestor without
a Git search-path separator for colon-containing paths. This keeps ordinary
cross-filesystem workspaces independent of the system temporary filesystem.
The verified checkout must still share a filesystem with that ancestor for
atomic publication; an intervening mount boundary fails without partial output.

Errors use NVKR's coded exit contract; timeouts and cancellation use the timeout
code, while a failed suite preserves its positive process exit status. A failed
suite never writes a successful result. Output delivery failures also return a
coded error after otherwise successful execution; with `--keep`, a completed
passing result may still be retained. Output failures do not replace a failed
suite's primary status. Executable staging and rehashing observe cancellation at
copy chunk boundaries; cancellation cannot interrupt an already-blocked kernel I/O.

## Bootstrap E2E interface candidate (IV1 first slice)

The NVKE bootstrap interface candidate [#1801](https://github.com/dsx-ai-factory/nvke/pull/1801),
stacked on process-contract interface [#1578](https://github.com/dsx-ai-factory/nvke/pull/1578),
adds a producer-neutral entrypoint:

```sh
# From the matching NVKE checkout, on an already prepared Linux host:
sudo -E env "PATH=$PATH" make -C cli test-e2e-bootstrap-artifact \
  NVKECTL=/absolute/path/to/staged/nvkectl \
  NVKECTL_EXPECTED_VERSION=<version-selected-from-the-Plan>
```

This is a candidate upstream interface, **not an implemented NVKR bootstrap
adapter**. `nvkr validators run --profile`
still admits only `contract` and `cli`; their selection, source import,
offline containers and error semantics are unchanged. Do not point the offline
runner at bootstrap or patch an imported checkout to add this target. Once adopted, the target must exist at the exact
artifact source commit selected by `LoadCLIArtifactTestInputs` and imported by
`sourcegit`; a convenient local checkout is not an alternative test revision.

The new target has no CLI build prerequisite, requires an explicit executable
and expected version, makes a relative path absolute, and calls the existing
bootstrap script. Before fixture preparation that script hashes the executable
and runs its `version -o short`, bounded by GNU timeout to 30 seconds plus five
seconds of kill grace. Both `generate sitespec` and `bootstrap site` use the same
read-only shell variable. Once fixture cleanup is installed, exit paths also
rehash the executable; a mismatch fails an otherwise successful invocation and
cannot replace an earlier preparation or suite failure. No staging, Plan
interpretation or source-selection implementation is added upstream.

The default `test-e2e-bootstrap: build` and direct upstream CI invocation remain
available. All assertions and supporting preparation stay upstream. The candidate
also stops and joins the background bootstrap process group before tearing down
its resources, with a five-second termination grace and escalation to SIGKILL.
This is process cleanup, not a guarantee that all external resources disappeared.

| Resource or phase | Existing owner and requirements |
|---|---|
| Subject and source | NVKR factory selects one output from the complete Plan; sourcegit imports its exact commit/tree; the eventual adapter must reuse private staging and pipeline execution ownership |
| Host and capacity | Caller/upstream CI supplies a disposable, native Linux host with root, sufficient capacity, `/dev/vtpmx`, Go, Make, GNU timeout/coreutils, Kind, kubectl, Helm, clusterctl and jq for VIP checks |
| Runtime daemons | Host owner supplies standalone containerd, nerdctl and BuildKit; upstream `cli/hack/bootstrap-e2e-host.sh` installs them in CI; daemon installation and Docker removal are not suite teardown duties |
| Controller image | Caller/CI builds it into the same containerd image store and names it with `NVKECTL_CONTROLLER_IMAGE`; this is a supporting dependency, not the CLI subject |
| Other support | Upstream prepares OVN/Helm packages, agent/fake-node and provisioned-provider images; caches may reuse existing support images under upstream semantics |
| Live fixture | Upstream creates fake nodes/network, bootstrap Kind cluster, SPIRE/TPM, Postgres, Temporal, provider/controller, tenant control planes, FRR/BGP, and the Traefik/whoami workload |
| Networking | Upstream installs cross-bridge/VIP forwarding and addresses/routes; downloads modules, images and charts using its existing mirror controls. This requires connected execution, unlike IV0 |
| Teardown | Upstream registers fixture removal in reverse order and collects failure diagnostics; caller owns host services, preloaded images and caches. Several removals suppress errors and diagnostics may remain |

Traceability to the draft imported-validation specification:

- **IV-R01, IV-R03, IV-R05; IV1-A2/A3:** no-build interface, explicit input,
  shared upstream preparation/assertions, and documented dependency ownership.
  Contract tests consume a supplied executable at version preflight and the real
  site-spec invocation, with a working default present; broken/version-mismatched
  subjects fail. This is not real cluster execution.
- **IV-R09/R10; IV1-A1/A4 (partial):** before/after byte observations on exercised
  fixture exit paths, preparation and supplied-process failures, bounded version
  timeout, preparation process-group cancellation, and Linux bootstrap-group
  stop/join contracts. Cleanup after failure remains best effort; full phase budgets,
  cleanup-failure reporting, retention and real runtime cancellation are unproved.
- **IV-R04/R11/R13–R15; IV1-A1/A5 (open):** no fresh matching-revision NVKR build
  has completed bootstrap. No machine-readable upstream completion protocol or
  NVKR bootstrap result parser exists; process success must not become an IV1
  acceptance result. Required bootstrap completeness remains unestablished.

Validation record (source/interface contracts only; no real bootstrap Run):

- The interface reviewed in [NVKE source commit
  `f33b7afb55d421958540589ca03d206531bfa16b`](https://github.com/dsx-ai-factory/nvke/commit/f33b7afb55d421958540589ca03d206531bfa16b)
  includes the corrected process helper. The [hosted CLI job for that exact
  head](https://github.com/dsx-ai-factory/nvke/actions/runs/39347477494/job/118383877388)
  passed the bootstrap contract package on Linux. The overall job and workflow
  failed: the CLI telemetry contract encountered `CloseIdleConnections`, and
  other jobs reported tracing and API compatibility failures. A package pass
  does not establish a clean repository gate or real bootstrap acceptance.
- On 2026-10-20, the review follow-up source was checked at [NVKE commit
  `e8562635ef329f3ce335c668f5bb0a533d511a6a`](https://github.com/dsx-ai-factory/nvke/commit/e8562635ef329f3ce335c668f5bb0a533d511a6a),
  tree `204643ad1ad0575400ad583e3373b59f3490163d`.
  `gmake preflight MODULES=cli PREFLIGHT_BASE=HEAD` passed on the identical
  pre-commit tree on macOS ARM64, including CLI lint, the full CLI Go suite with
  race detection, license checks and shell checks. A restricted-PATH probe also
  passed all three input-admission cases while skipping only shell-dependent
  cases. These local logs are not retained immutable CI artifacts; the source
  commit identifies the tested implementation, not an authenticated Run.
- Earlier local preflight and Linux ARM64 container checks were recorded before
  their source identities were pinned in this guide. Their original logs are
  local diagnostics, not immutable acceptance evidence. The source and hosted
  job above replace mutable PR references as the inspectable record.

No fresh NVKR-built CLI has completed real bootstrap on a native Linux AMD64
host. There is no immutable real-bootstrap Run or artifact to cite. The
source/interface contracts use controlled supporting tools and cannot establish
live cluster assertions or exhaustive teardown. The NVKR documentation branch's
aggregate local gate also failed two timing-sensitive contracts; separate passing
reruns do not make that aggregate gate successful.

The execution follow-up must retain upstream bootstrap preparation, runtime,
networking and assertions in development and verification. It must use an
importable matching source commit and identify upstream/integration/execution
owners. Native Linux AMD64 execution remains to be demonstrated. This work does not grant host privileges, add runner
policy, change maintained pins, introduce catalog infrastructure, or weaken IV0.
The next smallest slice is an upstream-owned terminal completion/cleanup report
(with missing-result and teardown-failure negatives), then pipeline-owned bounded
execution on the agreed route using existing factory/source selection. A real
fresh-build positive and broken-executable negative on that route must precede
IV1 acceptance. Local contract logs are validation, not operational evidence.

## Validation and remaining work

The Go replacement was exercised on 2026-10-15 from the main-based migration
working tree (base `c722be5`). A fresh recipe build and both separately imported,
cold-cache suites passed: **9 process contracts** and **532 top-level CLI tests
across 30 packages**, with no failures or skips. This was macOS ARM64 hosting
native Linux ARM64 in Docker's VM; it does not establish native Linux host or
Darwin executable acceptance.

Exact NVKE candidate `3da7d64940ffe94722a5a913ab5dc26b28430d72`, tree
`86d6b4cc3a9a021cc6d38aa445ed90f04da2b28b`, combines the supplied-binary interface
[#1578](https://github.com/dsx-ai-factory/nvke/pull/1578) with the independent
[FIFO startup fix #1637](https://github.com/dsx-ai-factory/nvke/pull/1637).
The selected output is `nvkectl`, with version equal to that commit and image
`golang@sha256:5bc7f572bbaa98885a3a1fd9c0aa76b59e3e14e8628bfc316bbfd0c701e4818c`.
Artifact SHA-256 remained
`df3de95b9df1ac89d6bca75eae7140a295cb0be51f99ed14531cefc784ca727c`.

Both Go suites ran from a working directory containing spaces, a colon, a comma
and a quote. Docker inspection records acquisition without an artifact mount and
execution with no network, read-only source/artifact/root filesystem, dropped
capabilities and no new privileges. Local raw records, candidate inputs, Plan,
fresh artifact and retained results are under `.nvkr/go-adapter-verification/`.
The separate [native Go runtime record](https://github.com/dsx-ai-factory/nvkr/actions/runs/38788495912)
uses the same Go implementation (`a553c56`) on native Linux AMD64 and ARM64.
Its diagnostic workflow and candidate inputs stay outside #138. The earlier
[native Go run](https://github.com/dsx-ai-factory/nvkr/actions/runs/38785478450)
passed full uncached repository tests, race checks and fresh recipe builds on
both architectures, then failed during unprivileged checksum collection from
root-owned attempt storage. The final runtime workflow corrects checksum reads
and transfers completed private workspaces before collecting their results.

Bounded real Go-command negatives rejected a freshly recipe-built
`v9.9.9-negative` executable and an `exit 7` executable with suite exit 2.
Maintained source `ed9fb09b` failed on its missing entrypoint with capability
exit 29. A two-second container timeout and SIGINT/SIGTERM delivered while a
container was running returned timeout exit 31. All six cases removed the default
workspace and owned container and published no success result; raw logs and
`negative-results.json` are in the same local record directory. The cancellation
exit contract deliberately differs from the historical Python 130/143 mapping.

Go regressions cover complete Plan admission before workspace creation, exact
shallow imports, wrong commit/tree refusal, poisoned ambient Git routing without
changing the caller checkout, both suite commands, private staging, byte changes,
result rejection and cleanup. Targeted process-lifetime race tests passed.
The [PR Merge Gate](https://github.com/dsx-ai-factory/nvkr/actions/runs/38785476658)
passed on `5df8a63`. Local formatting, vet, lint, shellcheck, CI-report tests,
build, other package tests and vulnerability scan passed. Local `make check`
exhausted its default ten-minute lifecycle package budget; an uncached lifecycle
rerun with `-timeout=20m -count=1` passed in 596.7 seconds. This records successful
constituent checks without relabeling the timed-out aggregate invocation.
Compiler/loader fixtures cover both architectures, scalar/map precedence and
fallback, permitted relocation, unsupported producers and complete Plan admission.
The current main base admits renamed `NVKECTL_VERSION` stamps; loader contracts
cover renamed/equal aliases and reject conflicting values.

The checker deliberately retains the diagnostic limitation that a completed
ordinary test in the expected package can satisfy the package guard. A Go
regression records that behavior. Exhaustive acceptance needs an upstream-owned
inventory or marker; NVKR does not copy upstream test names or authenticate
supplied executable membership in a Run. Those review concerns remain open.

The [2026-10-14 native run](https://github.com/dsx-ai-factory/nvkr/actions/runs/38659640835)
and its [separate repository gate](https://github.com/dsx-ai-factory/nvkr/actions/runs/38659644233)
are historical Python-adapter evidence, not validation of the Go replacement.
That candidate passed six fresh builds (scalar, native image map and permitted
registry relocation on native Linux AMD64/ARM64), each with 9 contracts and 532
CLI tests. Its raw records remain in the run artifacts and locally under
`.nvkr/validation-20261014/full-verification/`.

#156 and #172 have landed in the current main base. The upstream supplied-binary
interface still needs adoption before routine maintained use, followed by explicit
source/toolchain/build-input refresh and Plan regeneration. Production pins are
unchanged. Diagnostic success grants no conformance or qualification authority;
authenticated exact-output membership, exhaustive suite acceptance and review
approval remain prerequisites for stronger integration.
