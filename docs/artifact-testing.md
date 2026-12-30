# CLI artifact testing

Run NVKE-owned tests against an NVKR-built `nvkectl`, using the exact upstream
revision recorded in its build Plan. This is a trusted-input diagnostic; it does
not authenticate artifact membership in a Run or grant release qualification.

## Run locally

`nvkr validators` is a hidden command group (omitted from normal help) in development, and its schemas remain provisional.
Discovery and `validators run` read validator registrations from a catalog directory.

### Validator catalog

`validators list` and `validators describe` read the catalog directory selected with
`--validator-catalog <dir>`. The default is the shipped catalog,
`inputs/testing/validator-catalog`, resolved against the working directory. A selected
directory replaces the shipped catalog completely; no entries are inherited. Each registration lives at `{repository}/{suite-group}/{suite}.yaml`, and
its `id` must equal that path without the extension. A suite group need not name an artifact.

Discovery opens the directory once and reads every registration through it. Any other entry
(including hidden files, other extensions and empty directories), a symlink, an invalid
document or a registration whose `id` differs from its path fails the whole catalog. Documents are
strict YAML or JSON: unknown or case-variant fields, duplicate keys, nulls, YAML anchors, aliases
and merge keys, multi-document streams, and values without a JSON type, such as unquoted YAML
timestamps like `2026-12-15`, binary values and application tags like `!custom`, fail loading;
quote a date to keep it as text. A refusal of a YAML value or key, such as a timestamp, null, tag or
duplicate key, names its line and column, and a scalar of the wrong type such as `default: false` names
its field; the other refusals, such as a second document or an unknown field, name neither. Discovery neither imports source, probes Docker nor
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
environment:             # literals, ${inputs.<role>.path|version} or ${parameters.<name>}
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
`${inputs.<declared role>.path|version}` and `${parameters.<declared name>}` anywhere in the text,
any number of times. `path` stands for the staged input's path inside the test container,
`version` for its expected version from the Run's build metadata, and a parameter for the value
the invocation gave it. Each reference is replaced as plain text in one pass before the container
starts, so substituted text is never expanded again; `command` is an argument vector with no shell
evaluation, so a substituted value stays inside its argument. Any other `${` text, including a
literal `${`, fails loading. `acquisition.command` may
not reference `path`, because acquisition runs without inputs; an `environment` value that does names
a path that exists only while `command` runs. The catalog directory
may be given in any spelling (`./dir`, `dir/`); a symlinked catalog root is refused.

In `v1`, an input is an NVKE CLI executable and `version` is its `NVKECTL_VERSION` stamp, or the
legacy `NKECTL_VERSION`. `apiVersion: nvkr.dev/validator-registration/v2` binds an executable of any
component and adds two optional input fields:

```yaml
inputs:
  controller:
    output: nvke-tools
    component: nvke-tools
    format: executable
    versionStamp: BUILD_VERSION   # required when ${inputs.controller.version} is read
    member: nvke-tools            # optional when the producer has exactly one member
```

`versionStamp` names the one build stamp that `version` expands to; reading `version` without it fails
loading, and a missing or blank stamp fails binding as `provenance-missing`. `member` names the member to
stage, matched exactly: a pattern such as `*` is not expanded, and a name with surrounding space fails
loading. An empty `versionStamp` or `member` also fails loading; omit it instead. Without `member`,
the producer must have exactly one member; none is `provenance-missing` and several is
`NVKR-E-AMBIGUOUS`. A local Run names an executable member after its component. In `v2`, only the
`testOrigin` role must be a source build, and only the `image` role needs a pinned toolchain image.

A `v2` role may also bind an image, with `format: oci`, a `versionStamp` and no `member`. The suite
sees it at `${inputs.<role>.path}` as a read-only, single-platform OCI archive that names the image
`nvkr.invalid/<output>:<version>`. The archive holds the image's exact manifest, and `ctr images import`
imports it under that name. So does `docker load` with Docker's containerd image store; Docker's classic
image store can't load an OCI archive. For an image index, the binder stages the child built for
the suite's platform. All inputs of a suite share one declared platform, and an image index alone does
not choose among several. A version that is not a valid image tag, such as one containing `+`, is refused.

`parameters` is optional. It declares each run-scoped value the commands read, such as how far a
suite runs or whether it is a dry run, by name, each with an optional `default`:

```yaml
parameters:
  dryRun: {default: "false"}
  kube: {}               # no default: every run of the suite must supply it
command: [go, test, ., -args, "-ginkgo.dry-run=${parameters.dryRun}", "-e2e.versions=kube=${parameters.kube}"]
```

A name is a lowercase letter followed by at most 62 letters and digits, and a suite declares at
most 64. Defaults are strings: a YAML `false`, number or unquoted date fails loading, so quote it. The empty
string is a value, so `default: ""` is set and empty. A value or default is printable text of at
most 4 KiB, as an environment value is: no line break, escape or other control character, and no
bidi control, zero-width or other format character. NVKR does not interpret a value; the suite owns its meaning and validation.
Values are recorded and printed verbatim, so a parameter never carries a secret.

`results` is optional. `interpreter` names one of the result interpreters compiled into NVKR,
`go-test-json/v1` or `junit-xml/v1`. Each interpreter owns one settings block, and a registration may
carry only its interpreter's block. For `go-test-json/v1` that block is `goTestJSON`, whose
`requiredPackages` lists 1 to 64 unique Go package paths, none with a `.` or `..` element, each of which
must have a passing top-level test. Both shipped registrations declare it: `nvke/nvkectl/cli` requires
`github.com/dsx-ai-factory/nvke/cli/cmd/nvkectl` and `nvke/nvkectl/contract` requires
`command-line-arguments`, the package name Go gives the contract tests' files. Because a skip fails
the suite, `nvke/nvkectl/cli` excludes, by their exact names, the two upstream OTLP flag tests
that skip when the container has only loopback, as the offline test phase always does. The upstream
recipe expands `GO_TEST_FLAGS` unquoted into its shell command, so that `-skip` pattern is quoted for
the shell, with its `$` doubled for Make.

For `junit-xml/v1` the block is `junitXML`, whose `report` names the file the command writes its JUnit
XML report to in `/reports`: one file name of at most 255 letters, digits, `.`, `_` or `-`, starting
with a letter or digit. The command names the full path itself, for example a Ginkgo suite run with
`-ginkgo.junit-report=/reports/site.junit.xml`, or NVKE's site controller suite with its own
`-e2e.junit-report`, which leaves out the specs its label filter excluded:

```yaml
results:
  interpreter: junit-xml/v1
  junitXML:
    report: site.junit.xml   # the command writes /reports/site.junit.xml
```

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
`--parameters <name>=<value>`, repeatable, supplies a run-scoped value to every selected suite
that declares the name. It splits at the first `=`, so a value may contain `=` and commas, and
`--parameters gpu=` supplies the empty string. Each suite receives only the names it declares,
with its own defaults for those not supplied. A name no selected suite declares, a name given
twice, an invalid name or value, a declared name with neither a value nor a default, and a value
that leaves a command with an empty program are refused as `usage`. A refusal never repeats a
value: one about a name or value names the parameter, except an invalid name, which is not echoed,
and one about a command's program or size names the suite. Once references are replaced, each
argument and environment binding must stay under 128 KiB, counting the program's
`--entrypoint=` prefix, and each command with the environment within 256 KiB, the limits a process
launch accepts: values over them are refused as `usage`, and input versions over them as
`engine-capability` before a build-first run builds.
Selection, parameters, test-environment admission and the refusal to run as root complete before
any build or Run access, and a refusal or a failed build prints no record.

`--metadata <key>=<value>`, repeatable, records a fact about the run in the result's `metadata` map, for
example `--metadata target=e2e/forge-gb200`. It splits at the first `=`. At most 16 entries are accepted, a key is 1 to
64 characters from lowercase letters, digits, `.`, `_`, `-` and `/`, and a value is 1 to 256 bytes of UTF-8 text with
no control or format character and no separator other than the ASCII space, the rule a parameter value follows. An entry without `=`, a repeated key, an empty value and any entry over these limits are refused as
`usage` before any build or Run access, and a refusal does not repeat the value. Metadata carries no authority and
reaches no suite, and the result prints it in full, so it must not hold a secret. The result has no `metadata` member
when none was given.

`--out <dir>` names a directory that must not exist. The command creates it, with its parents, and writes
`result.json`, the same canonical record it prints, and `reports/`, holding a copy of the report each suite declares
for `junit-xml/v1` and wrote, under the file name its registration declares. A suite's
`results.testReport` then names that file by its path relative to `reports/`, the SHA-256 of its exact bytes and its
length. The report is read once the command exits. After exit 0 the interpreter decides from it. After a failing exit
status the suite has failed by that status, and its report is recorded and retained but not interpreted, so a suite
whose tests failed names its report too. A suite that wrote no report, that was stopped by a timeout, cancellation
or launch error, or whose report was over the kept output limit or unreadable, has no `testReport`. After exit 0 a
report that cannot be copied makes the suite an execution error. After a failing exit status the suite stays failed,
and its reason says why the report was not recorded. `result.json` is written for a run whose suites failed as well.
A refusal or a failed build writes nothing and creates no output directory. An empty `--out`, two selected suites
that declare the same report name, an output directory that already exists, and one that contains or lies inside
`--workspace-root`, the attempts root that holds the Run or the build's new attempt, or `--validator-catalog`, also
through a symbolic link or a name that differs only by case, are refused as `usage` before any work. So are a
dangling symbolic link anywhere in those paths and a `..` after a name that does not exist. Case is compared by
lowercasing only, so names that differ by full Unicode case folding or normalization are not compared as one.
Without `--out` nothing is written and the result still names the report. Reports are retained as written, so a
suite must not write a secret into one. A report over 4 MiB is retained, but the planned publisher refuses it.

Suites run in selection order, and every selected suite runs even after another fails. When the
command is interrupted (SIGINT or SIGTERM), the running suite is stopped and cleaned up and the
remaining suites are recorded as not started. Build output and the suites' raw output go to
stderr. After the last suite, the command prints one `ValidationResult` to stdout as canonical
JSON, shown here formatted and with one suite:

```json
{
  "schemaVersion": "nvkr.dev/validation-result/v2",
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
tested build subject. `parameters` holds the suite's resolved values, supplied or defaulted,
verbatim, whether or not the suite started or a command referenced them: it is the suite's
configuration, not evidence that a value reached a command, and is omitted when the suite declares
none. Fields that were not observed are null; a suite that never started has a
null `results.status` and a reason. `results.interpreter` names the interpreter that interpreted the
output, even when a later execution error, such as changed input bytes, replaced its verdict, and is
null when none did: the registration declares none, the command did not exit 0, or the suite
became an execution error before its output was interpreted (the output or report exceeded the kept
limit or could not be read, or the suite was canceled). When the interpreter recorded skipped tests,
`results.skipped` lists the first 64, each with a `name` and, when the skip gave one, a `reason`,
both scrubbed of credential-shaped text and cut to 140 bytes, and `results.skippedCount` gives how many there were; both are omitted
otherwise. The overall `status` is `canceled` when the command was
interrupted by the time it released the Run, otherwise `execution-error` if any suite had one, a
suite's cleanup failed or the Run could not be released, `failed` if any suite failed, and `passed`
only when every suite passed and cleaned up and the Run was released. The exit status is that of the first suite error (a failed
suite is `build-failed`, a timeout `timeout`), or `timeout` when interrupted without one, or else a failure to
release the Run; it is 0 only when every suite passed and cleaned up and the Run was released. The record is a description, not evidence. Like other
generated records it carries `schemaVersion` and no `kind`, and fields are added within `v2` only as
optional fields omitted when unset. `build.run` is null when no Run was bound; today a record is
printed only for a bound Run, so readers must not assume it is set once failed builds are recorded.
It is printed only; no record is retained.

Preparation resolves selections
(exact suite IDs or parent paths such as `nvke/nvkectl`, in argument order without duplicates),
admits them against the built-in `local` test environment, and binds each input role to exactly
one named output of a completed local Run. All inputs of one suite must be built for the same
declared platform; an image index supplies its child for that platform. The binding records the Run's content subject and each output's digest and build
subject. That Run is either an existing local attempt with captured compiler inputs, which
binding replays (the default `nvkr run local` captures them; a Run built with an explicit
`--environment` needs `--capture-inputs-root`), or a new attempt built from a repository-relative Definition and Environment, run from the repository
root. Before building, lifecycle's provenance preview must describe every selected input as an
output of the declared component on one declared platform, either single-platform or, for an image, an
index with a child for that platform, with the stamp the version comes from, and the Definition must not be composite, whose Runs cannot be bound yet.
Binding reads the completed Run's provenance description, never its Plan. A failed build binds nothing. If the build completes but binding
refuses, the attempt is kept, the error names its directory, and it can be bound later.

The package then executes one bound suite at a time, holding the Run open for the whole suite:

1. Stage each input from the held Run into a private workspace as a read-only file: an
   executable is streamed and its bytes must be the bound build subject; an image is written as a
   single-platform OCI archive that must hold the bound manifest, and its archive digest is rechecked
   after the suite; the result records the manifest digest.
   Each input's output must be a Definition output name, which is always one file name; admission
   refuses any other before work starts.
2. Import the exact test origin (repository, commit and tree) with the existing local source
   policy, and require `workingDirectory` to exist in it.
3. Run `acquisition.command`, if declared, with network access and without any input
   mounted, bounded by a fixed 30 minutes.
4. Run `command` with no network, bounded by the registration's `timeout`, with each input
   mounted read-only at `/inputs/<role>/<output>` and, when the interpreter reads a report, an
   empty writable `/reports`.
5. Rehash every staged input, an image by its archive digest, then remove the workspace.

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
private writable `/cache` shared by both commands, and a private `/tmp`; for an interpreter that reads
a report, `command` alone also gets a private writable `/reports`, created empty, so a report that
acquisition left in `/cache` is never read. It adds no environment variables of its own. A registration therefore points tool state, such as Go's caches and `HOME`,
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
are the checks of the earlier Go diagnostic adapter, with the required packages moved into the registration.
Package membership is a guard, not an upstream inventory of required tests, so a pass still does
not establish that testing was complete.

With `junit-xml/v1`, the standard output is passed through and not interpreted. After exit 0, NVKR
reads the named report from `/reports` without following a link, up to 256 MiB. A missing report
fails the suite; one that is not a regular file, is larger or cannot be read is an execution error.

The report must be one `<testsuites>` or `<testsuite>` document. `<testsuite>` may nest in
`<testsuites>` or another `<testsuite>`, `<testcase>` must be a direct child of a `<testsuite>`, and
`<failure>`, `<error>` and `<skipped>` must be direct children of a `<testcase>`. Other elements, such
as `<properties>` and `<system-out>`, are output: their content is not interpreted, but it is still
checked against these rules, so a result element or test case anywhere else is malformed. JUnit has no
namespaces: a namespaced root is not a JUnit report, a namespaced element below it is malformed whether
or not its prefix is declared, and a prefix bound to no namespace (`xmlns:x=""`) is malformed, while
resetting the default namespace (`xmlns=""`) is allowed. Namespaced attributes, such as a schema
location, are ignored, even one whose local name is `name`, `message`, `failures` or `errors`.
`failures` and `errors` may be left out of `<testsuites>` and `<testsuite>`, but when present must be
non-negative integers; other attributes, such as `tests`, are not checked. A UTF-8 byte-order mark may
precede the document, followed by at most one XML declaration, spelled `<?xml ...?>` in lowercase, which
must come first; any other instruction whose target is `xml` in any case is malformed, and other
processing instructions are ignored. XML whitespace (space, tab, carriage return and line feed) may
surround the root. A report that breaks any of these rules, or has a document type declaration, an
unknown entity, a repeated attribute, a second root or other text outside the root, is malformed, which
fails the suite.

The suite fails when a test case has a `<failure>` or an `<error>`, when a `<testsuites>` or
`<testsuite>` reports a nonzero `failures` or `errors` count (zero passes), when there is no test case,
or when no test passed. A test
is a test case whose name is not blank and is not one of Ginkgo's suite nodes (`[BeforeSuite]`,
`[SynchronizedBeforeSuite]`, `[AfterSuite]`, `[SynchronizedAfterSuite]`, `[ReportBeforeSuite]`,
`[ReportAfterSuite]`, `[DeferCleanup (Suite)]` or `[DeferOnFailure (Suite)]`), and it passes when it
has no `<failure>`, `<error>` or `<skipped>`. A suite node that passes is not a passing test, so a
report whose specs all skipped has none, but one that fails or errors fails the suite like any test
case.

A skipped test, including a Ginkgo pending spec, does not fail the suite. It is counted, and its
reason is taken from its `<skipped>` element: the `message` attribute, or, when it has none, the
element's text, including the text of elements nested in it. Only the first 64 skipped tests are
recorded with their names and reasons, so `skippedCount` can exceed the recorded list. A test case that
also has a `<failure>` or an `<error>` fails the suite and is neither counted nor recorded as skipped,
and a skipped suite node or test case with a blank name is neither counted nor recorded.

Ginkgo's own `-ginkgo.junit-report` reports every spec its filters excluded as skipped, so a suite
that filters specs should write a report of only the specs it selected, as NVKE's site controller
suite does with `-e2e.junit-report`. Under `-ginkgo.dry-run`, Ginkgo reports every selected spec as
passed without running it, and this interpreter cannot tell that report from a real run's. A
registration that passes the flag from a parameter, as in the example above, leaves the choice to the
caller and records it in the result's `parameters`, so a consumer that needs a real run must check it
there; a registration that hard-codes the flag never exercises its inputs. Like the Go checks, a pass
cannot show that the report covers every test the suite owns.

Whether or not an interpreter ran, a pass also becomes an execution error if the Run is
not held intact through the suite or the input recheck is canceled. Cleanup is recorded
separately and never replaces a suite failure: it fails when the workspace cannot be removed or
a failed, timed-out or canceled container cannot be confirmed removed. Directories a suite left
read-only in its workspace, such as Go's module cache without `-modcacherw`, are made writable
before removal unless a container may still be running.

Execution and the command are contract-tested with mocked Run access, source import and container
runs. `junit-xml/v1` is contract-tested against a report NVKE's site controller suite wrote under
Ginkgo's dry run, run offline as the test phase runs (`pkg/nvkr/validation/testdata/junit`), and
against excerpts of Ginkgo reports for passing, skipped, pending, failed and panicked specs and a
failed `BeforeSuite`. Manual runs of `validators run` at an NVKE #1578 candidate revision passed both
`nvke/nvkectl` suites against an existing local Run and building first, on macOS ARM64 Docker and
as a non-root user in a Linux ARM64 virtual machine. On macOS, a broken executable, wrong version,
missing entrypoint, launch error, a suite that ran no tests, timeout, SIGINT, SIGTERM, changed
bytes and an unreachable source produced the records described above, and an unknown output, an
unsupported capability and an incomplete Run were refused during preparation or binding with their
coded errors and no record; in the Linux virtual machine, a broken executable, a suite that ran no
tests, timeout, SIGINT and changed bytes produced records. No logs of those runs were retained, so they are not recorded runtime
acceptance. Native Linux AMD64 acceptance remains open.

```sh
GOTOOLCHAIN=local go build -o bin/nvkr ./cmd/nvkr

# Discover validators in the shipped catalog, or in a replacement directory
bin/nvkr validators list
bin/nvkr validators describe --validator-catalog ./company-validators nvke/nvkectl/contract

# Run both nvkectl suites against an existing completed local Run, from the repository root
bin/nvkr validators run --run .nvkr/runs/<attempt> nvke/nvkectl
```

Requires the repository-pinned Go version to build NVKR, Git, and Docker.
Validation uses Docker even when the Plan Environment selects Podman.
The command calls the Go Plan loader directly; no helper subprocess or local
NVKE clone is required.

Linux AMD64 and ARM64 are supported; foreign-architecture execution needs
emulation and may affect timing and signal tests. If Docker keeps several platforms of the
toolchain image, as its containerd image store can, admitting a platform other than the one Docker
prefers needs Docker API 1.49 (Docker 28.1) or later. What counts is Docker's effective API version,
so a `DOCKER_API_VERSION` below 1.49 has the same effect. When Docker reports another platform and
cannot be asked for this one, the error names the version in use if it can read it and it is below
1.49, whether or not the image may be pulled. Otherwise a pulled image's error keeps Docker's own
inspect failure, and an image that may not be pulled must be prepared again. The selected toolchain
image must provide Go and Make; Plan validation does not prove those tools are present.
Before staging any input, the executor admits that image for the suite's platform: it
must already be in Docker with its pinned bytes for that platform, or Docker pulls that
platform with your own Docker configuration, and a measured local image must be present.
Suite containers never pull at launch.

### Test input record

A complete local Run writes `test-inputs.json` next to `lifecycle.json`. It describes every output,
including those no suite can use. Pass the attempt directory to `--run`, never the file. Local diagnostic
capture still requires the original compiler inputs and checks every output. It recomputes the record and
rejects any byte difference as `pipeline-drift`. Older attempts without the file use the recomputed record.

The canonical JSON has `schemaVersion: nvkr.dev/test-inputs/v1` and these fields:

- `source`: `kind` (`run`), `planDigest`, `attempt` when known and `contentSubject` on completion.
- `outputs`, sorted by `name`: `format`, `platform` when applicable, `multiPlatform` for an index,
  `buildDigest`, observed `digest` and `producers`. An index has no single platform.
- `producers`, sorted by `component`: `source` (`repository`, `commit`, `tree`) for source builds,
  `toolchainImage`, `toolchainLocal` for an image admitted locally, `versionStamps` by name,
  `executableMember` for one executable of that name and its observed `subjectDigest`.
  Index producers report only facts shared by their native builds.

False flags and unavailable optional facts are omitted. The hidden `run artifact-test-inputs --plan <plan>`
command prints the planned form for all outputs, without an attempt or observations. It takes no `--output`
and does not describe one native child of an index (`<output>/<os>/<arch>`). Neither form is proof
of membership or a substitute for the checked bytes.

## Source import

Source import uses the existing Go local-source policy: global credential helpers
are projected only into fetch; ambient Git routing, hooks, filters and configuration
are excluded. Private access uses a developer credential helper or the supported
explicit local redirect, rather than `GIT_ASKPASS`. Test containers receive no Git
credentials. Scratch uses the workspace parent, or its closest ancestor without
a Git search-path separator for colon-containing paths. This keeps ordinary
cross-filesystem workspaces independent of the system temporary filesystem.
The verified checkout must still share a filesystem with that ancestor for
atomic publication; an intervening mount boundary fails without partial output.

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
registration**. The shipped registrations cover only `nvke/nvkectl/contract` and
`nvke/nvkectl/cli`. Do not register this target for the offline `container-command/v1`
executor or patch an imported checkout to add it. Once adopted, the target must exist at the exact
artifact source commit recorded in the bound Run's Plan and imported by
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
| Subject and source | NVKR selects one output from lifecycle's provenance description; sourcegit imports its exact commit/tree; the eventual adapter must reuse private staging and pipeline execution ownership |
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

The records below exercised the earlier Go diagnostic adapter, which the
registration executor replaced. They remain the baseline for the upstream suites
but are not evidence for the registration executor, whose runs are described under
[Run registrations](#run-registrations).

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

Until their removal with the route, Go regressions covered complete Plan admission
before workspace creation, exact shallow imports, wrong commit/tree refusal, poisoned
ambient Git routing without changing the caller checkout, both suite commands, private
staging, byte changes, result rejection and cleanup. Targeted process-lifetime race tests passed.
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

The checker, now the `go-test-json/v1` interpreter, deliberately retains the diagnostic limitation that a completed
ordinary test in the expected package can satisfy the package guard. A Go
regression records that behavior. Exhaustive acceptance needs an upstream-owned
inventory or marker, and NVKR does not copy upstream test names; that review concern
remains open. The diagnostic's other limitation, that a supplied executable's membership
in a Run was not authenticated, does not apply to registrations: they bind a named Run
output and check the staged bytes against its recorded digest.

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
