# ADR-24 — Imported validator catalog and artifact bindings

- **Decision status:** Accepted (2026-11-14; revised 2026-12-02). Run-scoped suite parameters (§1 to §3, §7 to §9 and
  acceptance stage 2) are implemented as described here but remain proposed and outside that acceptance until the
  decider accepts them. Of the ADR-36 changes in §1, §3, §4 and §9, binding `v1` and `v2`
  inputs of local Runs through lifecycle's provenance description is implemented, including the
  `versionStamp` and `member` selectors, image inputs and the child of an image index; Release inputs are
  proposed and not implemented.
- **Implementation maturity:** `main` implements registration discovery, selection, Run binding, the
  `container-command/v1` executor, `validators run` over registrations, the `go-test-json/v1` result
  interpreter, which both shipped `nvke/nvkectl` registrations declare, the `junit-xml/v1` result
  interpreter, and run-scoped suite parameters (§3, acceptance pending); the earlier provisional slice is removed
  (§9).
- **Acceptance-test maturity:** No catalog execution against an actual upstream suite and no native-platform
  catalog acceptance is claimed.
- **Deciders:** njhensley
- **Relates to:** ADR-03 (coded errors), ADR-16 (diagnostic and conformance boundaries), ADR-17 (package
  ownership), ADR-21 (generated workflows), ADR-23 (upstream artifact-test interfaces), ADR-26 (composite
  Definitions), ADR-35 (validation results index), ADR-36 (Run and Release provenance description).
- **Scope:** Discovery, selection, Run binding, test-environment admission, execution and result recording for
  imported validation suites. It does not define hardware provider integrations, CI scheduling, authenticated
  publication membership or release qualification. [ADR-32](0032-validation-plan.md) describes what to validate for
  a published release.

## Context

[ADR-23](0023-upstream-artifact-behavioral-validation.md) lets NVKR run upstream tests against NVKR-built
artifacts without owning their assertions. The current CLI diagnostic does this for `nvkectl` only, with
suite, component and execution conventions hard-coded for that one case. Controller images, charts,
end-to-end suites and other repositories need the same capability, and per-suite command branches or a Go
adapter per repository would scatter requirements and repeat Plan interpretation.

Upstream artifact-test interfaces are commands run in a container from a source checkout. One executor with
fixed isolation can therefore serve every repository, provided a registration can declare what it needs but
cannot grant itself access, credentials or runners. AICR's [validator catalog](https://github.com/NVIDIA/aicr/blob/3a6e8609a6c3661b3e0220054232180b50388a67/recipes/validators/catalog.yaml)
is the organizational precedent: checks are named and described separately from their implementations and
from what selects them.

## Decision

### 1. Register suites as container commands

A validation suite is a registered container command that tests selected outputs of a completed NVKR Run.
Assertions, fixtures and entrypoints stay upstream; upstream repositories never depend on NVKR. One versioned
executor, `container-command/v1`, admits each registration's:

| Configuration | Meaning |
|---|---|
| Input roles | Exact Run outputs, expected formats and the required producer component |
| Test origin | Source relationship to an input's producer (§4) |
| Execution image | The selected producer's pinned toolchain image |
| Working directory and command | A path beneath the verified source, and an argument vector run without a shell |
| Environment bindings | Literals, `${inputs.<role>.path}` (the staged input), `${inputs.<role>.version}` (the producer's expected version) or `${parameters.<name>}` (a run-scoped value) |
| Parameters | The names of the run-scoped values the commands read, each with an optional default (§3) |
| Acquisition command | Optional dependency preparation, run without the artifact |
| Requirements and timeout | Platforms, capabilities and the suite execution budget |
| Credential and network requirements | Logical credentials and their delivery; destinations and ports, declared separately for acquisition and test |
| Result interpreter | Optional versioned interpreter that decides the verdict from the suite's output or a report it writes (§7), and what it requires |

Isolation is executor-owned: the schema has no fields for mounts, devices, privileges, credential values or
host paths, so a registration cannot weaken it. The baseline is the `container-command/v1` executor's isolated
command (non-root, read-only root and source, all capabilities dropped, no new privileges, no proxy configuration
inherited from the container client, offline test phase with the artifact mounted read-only). When the declared
interpreter reads a report, the test phase also gets a private, empty, writable `/reports` that acquisition never
mounts, so a report an earlier phase left cannot pass for the suite's; it grants no access the test phase lacked,
since `/cache` is already writable. Only a new executor version changes that isolation. Arguments of `command` and
`acquisition.command`, like environment values, may contain `${inputs.<declared role>.path|version}` and
`${parameters.<declared name>}`. Each reference is replaced in one pass with the bound text before the container
starts, without shell evaluation, so substituted text is never expanded again; any other `${` text fails loading.
Optional fields are added to `v1` once the executor can enforce or apply them: `results`, which names a result
interpreter, and `parameters` exist now; credential and network fields come later, and until then suites
needing them cannot be registered. An older reader refuses such a field as
unknown, and changing a field's meaning needs a new API version. One change within `v1` is not
backward compatible: readers refuse values without a JSON type (§2), such as an unquoted date, which
earlier readers accepted as text, so such a registration must quote them.

Registration `v2` (`nvkr.dev/validator-registration/v2`), from the ADR-36 proposal, requires `inputs.<role>.versionStamp`
whenever a command or environment binding reads `${inputs.<role>.version}`. For example,
if the `executable` role declares `versionStamp: NVKECTL_VERSION`, `${inputs.executable.version}`
expands to that stamp's value alone, even if the producer rendered several stamps. A missing selector
fails registration loading with `usage`, like any other invalid registration. A missing named value
fails binding with `provenance-missing`.

The same version adds `inputs.<role>.member` for a role that stages a member, such as an executable. It
names one member that the selected producer attributes to the selected native child. The name must match
exactly; patterns are not allowed. If the role omits `member`, the producer must attribute exactly one
member: none is `provenance-missing` and more than one is `NVKR-E-AMBIGUOUS`. A named member that the
producer does not attribute is `provenance-missing`. ADR-36 §2 keys members by name and rejects
duplicates within a producer, so an exact name matches at most one member.

A `v2` executable role may bind any component, including one of several producers of its output. Only the
`testOrigin` role must be a source build with a revision, and only the `image` role needs a pinned toolchain
image. A blank named stamp counts as missing. Lifecycle stages a local Run's executable member only under its
component's name, so today `member` can only name the component.

A `v2` role may also bind an `oci` image. It must name a `versionStamp` and no `member`, because the binder
stages the whole native image as a single-platform OCI archive at `/inputs/<role>/<output>`, named
`nvkr.invalid/<output>:<version>`. That name is an import locator only, and the `.invalid` domain never
resolves, so an importer cannot pull another image under it. A version that is not a valid image tag is
`engine-capability`. An image index supplies the child for the suite's platform. A suite runs on the one
platform that its declared platforms and every role's output share, and none or several shared platforms
is `engine-capability`. The archive holds the bound manifest unchanged and is read-only.

`v1` registrations declare neither selector. The binder applies the CLI-component and version rules
below to lifecycle's provenance description; toolchain admission follows §3. The role must bind one standalone, single-platform
executable output with one producer, built from source by one of the NVKE CLI components (`nvkectl`,
`nvkectl-module-tags`, `nvkectl-local-site` or `nvkectl-native-site`), with an attributed executable
member. The binder stages the attributed member named by the role's component, as today.
`${inputs.<role>.version}` is the `NVKECTL_VERSION` stamp or its legacy alias `NKECTL_VERSION`. If both
are present they must be equal. An empty value, two different values or the absence of both fails
binding with `invalid-catalog`. The `v1` example below keeps that meaning.

### 2. Discover registrations by repository, suite group and suite

A registration lives at `{repository}/{suite-group}/{suite}.yaml`; its ID is that path without `.yaml`. A suite
group usually names an artifact (`nvke/nvkectl`) but may be an end-to-end group consuming several. NVKR uses its
shipped catalog by default; `--validator-catalog <dir>` selects a complete replacement with nothing inherited,
and `--data` keeps its producer-catalog meaning. Loading is strict and bounded: any unexpected entry, symlink,
duplicate ID, unknown field or invalid document fails the whole catalog, even when unselected. Readers dispatch
on exact `apiVersion` and `kind` and refuse duplicate keys, nulls, YAML aliases, anchors, merge keys,
multi-document streams and any value without a JSON type: an unquoted timestamp such as a date, a binary value or
an application tag such as `!custom`, which YAML would otherwise turn into different or untyped text. A refusal of a
YAML value or key names its line and column, and a scalar of the wrong type names its field; a second document,
an unknown field or a value of the wrong shape names neither. A registration has at most 64 input roles, platforms, capabilities and parameters, and at
most 256 command arguments and environment bindings.

```yaml
apiVersion: nvkr.dev/validator-registration/v1
kind: ValidatorRegistration
id: nvke/nvkectl/contract
description: Run upstream process contracts against a built nvkectl executable.
inputs:
  executable: {output: nvkectl, component: nvkectl, format: executable}
testOrigin: {fromInput: executable}
image: {fromInput: executable}       # the producer's pinned toolchain image
workingDirectory: cli
acquisition:
  command: [go, mod, download]
command: [make, --no-print-directory, test-artifact, GO=go, "GO_TEST_FLAGS=-count=1 -timeout=15m -json"]
environment:
  NVKECTL_ARTIFACT: "${inputs.executable.path}"
  NVKECTL_ARTIFACT_VERSION: "${inputs.executable.version}"
results: {interpreter: go-test-json/v1, goTestJSON: {requiredPackages: [command-line-arguments]}}
requires: {platforms: [linux/amd64, linux/arm64], capabilities: [docker]}
timeout: 30m
```

`make test-artifact` is NVKE's supplied-executable entrypoint, proposed in
[NVKE #1578](https://github.com/dsx-ai-factory/nvke/pull/1578). It compiles the upstream harness and never
rebuilds `nvkectl`; on a revision without it, the suite fails rather than testing a rebuilt binary.

### 3. Select suites and bind them to a completed Run

Selections are exact IDs or parent paths, processed in user order with duplicates keeping their first
position; a selection matching nothing fails, and there is no implicit run-all. Input is either build-first or
an existing Run (`--run .nvkr/runs/<attempt>`). Build-first checks that every selected input is a planned output
before building, and a failed build binds nothing. Validation continues only from a successfully completed Run.

Lifecycle opens the Run through `CaptureLocalDiagnosticArtifacts`, which checks every output's bytes. Each input
role binds to exactly one named output with the declared format, a declared platform and one build subject of
the declared component. Callers supply no artifact paths or digests. An existing Run must be a local Run with
captured inputs: the default `run local` captures them, and a Run with an explicit `--environment` needs
`--capture-inputs-root`. Hosted Runs need lifecycle capture first;
composite Runs stay deferred under ADR-26.

Under [ADR-36](0036-run-and-release-provenance-description.md) (proposed), build-first admission uses
lifecycle's preview, then binds the completed Run just like an existing Run. Each role selects one output
by name, format, native platform and component. A role that stages a member also selects one attributed
member by the §1 `member` rule. A source tag or another stamp cannot replace the selected stamp (§1).
The execution provider must admit the selected toolchain now, regardless of the producing Run's
`toolchainLocal` flag.

In that design, validation reads neither the build Plan nor the producer catalog. It stages bytes through
the lifecycle handle used for binding and holds it through the final byte check. A future Release input
requires the ADR-16 artifact check under policy before staging. Neither a validation plan nor
root-authenticated metadata alone suffices. Missing required provenance fails with `provenance-missing`
before staging.

`v1` and `v2` inputs already bind this way against local Runs. Binding and build-first select
from lifecycle's provenance description under their version's rules (§1), and a staged member must match
the build subject. A local Run still stores its producers in the historical test input record, which keeps a
toolchain image only for a hermetic OCI build, an executable member only where the package holds one, and
for an index only the facts its children share. Build-first therefore selects from what the completed Run
will record, so a role that record cannot supply, including a `member` it will not attribute, is refused
before any build. Before staging, the local executor admits the toolchain image for the suite's platform: a
registry image already in Docker with its pinned bytes for that platform, or else pulled for that platform
with the caller's Docker configuration, and a measured local image only when present. Docker may run that
platform under emulation. Suite containers never pull at launch.

```sh
nvkr validators run --validator-catalog ./company-validators --run .nvkr/runs/<attempt> \
  --test-env local nvke/nvkectl/contract
```

A suite may also read run-scoped parameters: values only the suite interprets, such as how far an end-to-end run
goes, whether it is a dry run, or the Kubernetes version it installs. Its registration declares each name its
commands read, with an optional default, and `--parameters <name>=<value>`, repeatable, supplies the values for
one invocation. A reference may sit inside a longer argument. NVKE's site controller suite, for example, takes its
run-scoped values as its own test flags, one of which lists several versions:

```yaml
parameters:
  stage: {default: full}
  dryRun: {default: "false"}
  kube: {}
command:
  - go
  - test
  - .
  - -args
  - -ginkgo.dry-run=${parameters.dryRun}
  - -e2e.site-stage=${parameters.stage}
  # The suite's other required versions are omitted here.
  - -e2e.versions=controller=${inputs.controller.version},cli=${inputs.cli.version},kube=${parameters.kube}
```

```sh
nvkr validators run --run .nvkr/runs/<attempt> --parameters dryRun=true --parameters kube=1.36 nvke/e2e/site
```

A flag splits at its first `=`, so a value may contain `=` and commas, and `--parameters gpu=` supplies the empty
string. Values and defaults are strings, and the empty string is a value: a name given an empty value, or declared
with `default: ""`, is set and empty, because a suite may give the empty string a meaning of its own. A name is
a lowercase letter followed by at most 62 letters and digits, a suite declares at most 64, and a value or default
is printable text of at most 4 KiB under the same policy as environment values: valid UTF-8 with no control
character, such as a line break or escape, and no format character or non-ASCII separator, such as a bidi control
or zero-width space, since it is passed as an argument and recorded and must not reshape what an operator reads.
A default that breaks those rules or is not a string, such as YAML `false` or an unquoted date, fails loading as
`usage`, like any other invalid registration. A name no selected suite declares, a name given twice, a value that breaks those rules,
a declared name with no value and no default, and a value that leaves a command without a program are refused as
`usage` before any build, because a misspelled name would otherwise run the suite on its default without notice.
Each selected suite receives only the names it declares, with its own defaults applied, and that resolved set is
frozen before execution (§7).

Once references are replaced, a command must still fit a process launch: each argument and `NAME=value` binding at
most 128 KiB less one byte, the Linux limit for one string, and each command's arguments with the environment at
most 256 KiB, a quarter of macOS's 1 MiB limit for a whole launch. The program reaches the container engine as one
`--entrypoint=<program>` argument, so the prefix counts toward its string. A registration whose literal text exceeds that
fails loading, values that exceed it are refused as `usage` before any build, and input versions that exceed it are
refused as `engine-capability` as soon as the versions are known, before a build-first run builds.

NVKR does not interpret a value: the suite owns its meaning and validation, so NVKR neither fetches nor checks a
URL it passes. Values are recorded and printed verbatim (§7), so a parameter never carries a secret; credentials
reach a suite only through its TestEnvironment's credential bindings (§5). NVKR cannot tell a secret from other
text, so a token in a URL's userinfo or query string is the caller's error and is not detected. A refusal never
repeats a value. An undeclared, repeated or missing name, an invalid value, or a default that is text but not
printable is refused naming the parameter; a default of another type fails loading naming its field, or, for a value
without a JSON type such as an unquoted date, its line and column; an invalid name is refused without echoing it; and a command left without a program or a launch over
the limits is refused naming the suite, since several parameters can contribute.

### 4. Derive the test origin from the artifact's build source

Validation selects the role named by `testOrigin.fromInput` and reads that producer's repository, commit
and tree from lifecycle's provenance description; local `v1` and `v2` binding do this today. Under the ADR-36
proposal the same rule applies to ADR-32 planning. `sourcegit` imports and verifies that revision.
Registrations and invocations cannot substitute a branch,
`latest` or a local checkout, or override toolchain pins. Other inputs keep their own source identity; sharing a
repository or version string does not establish a common revision.

### 5. Admit one TestEnvironment per invocation

A TestEnvironment is a versioned declaration of a provider, capabilities, credential bindings and permitted
network. It is diagnostic configuration, not the lifecycle Environment, and does not affect Build identity.

```yaml
apiVersion: nvkr.dev/test-environment/v1
kind: TestEnvironment
metadata: {name: forge}
provider: forge
credentialRefs:
  forgeAPIKey: {source: env, name: FORGE_API_KEY}
provides: {capabilities: [bare-metal]}
network:
  egress:
    - {host: api.forge.example.invalid, port: 443}
```

`--test-env <name>` selects it; the default is `local`, which provides Docker, no credential bindings to suites
and no test-phase network; a missing toolchain image is pulled with the caller's Docker configuration (§3). This is a resolution rule, not a fallback: an environment that cannot satisfy a selected
suite fails the invocation before any build, and a named environment never falls back to another. The first
stage ships only `local`; the environment directory and file option are fixed by the stage that adds declared
environments.

Registrations declare requirements; they do not authorize access, credential use or runners. Selecting a
network-capable environment never widens a suite's access. Credentials reach only the phases that need them and
are excluded from retained configuration and results. Test commands run without network. Until pipeline can
enforce declared destinations, acquisition keeps the current unrestricted egress (see Boundaries). Suites
needing test-phase network, credentials or a cluster fail admission until the executor can enforce that access.

### 6. Execute through the existing owners

`pkg/nvkr/validation` owns loading, selection, preparation, binding and result recording. Factory keeps Plan
interpretation, `sourcegit` source import, pipeline container execution and process lifetime, and lifecycle
Run opening and the local build path. The CLI and SDK delegate.

Suites run in order. For each: acquire source and image; prepare a private workspace and dependencies; prepare
runtime resources; stage checked inputs; execute; capture outcome and diagnostics; stop and join; clean up;
persist the result. Timeout and cancellation stop the suite, still run cleanup and are recorded as the suite's
termination. Setup and cleanup have bounded timeouts separate from the suite timeout. Cleanup failure is
reported without hiding a suite failure. Suites needing a Kubernetes cluster get an NVKR-managed kind cluster,
one per suite by default, with cleanup ownership registered before creation. Hardware suites need an explicitly
supported integration, such as Forge or DSX, with defined resource ownership and cleanup.

### 7. Record results without granting evidence authority

Four records carry an invocation from input to result:

| Record | Contents |
|---|---|
| ValidationRequest | Selections, catalog, input mode, TestEnvironment, parameter values as supplied |
| PreparedValidation | Ordered suites, admitted registrations and their file digests, each suite's parameter values after defaults, the admitted TestEnvironment, build inputs or Run locator (frozen) |
| BoundValidation | Completed Run identity, exact artifact bindings, resolved test origins |
| ValidationResult | Build outcome, environment, per-suite execution state, verdict, inputs, each suite's resolved parameter values, whether or not it ran (printed in full, at most 64 of 4 KiB per suite), test origin, image, reports, timing and cleanup |

The ValidationResult (`nvkr.dev/validation-result/v2`) is created before any build and updated as execution
progresses. In the first stage it is printed once, after the last suite and the Run's release, and only for a
bound Run: a refusal or failed build prints none, and its build field names the bound Run rather than a build
outcome. `--out`, below, also writes it to a file and retains each suite's report. Recording a failed build and
progress updates come later within `v2`: a failed build's record has a null `build.run`, which the first stage
already allows, and other additions are optional fields omitted when unset. Each suite reports passed, failed or execution error. The verdict starts from the process
outcome: any exit status other than zero is failed, except 125–127. The container runtime exits with those when
it cannot launch the command, and a suite's own use of them cannot be told apart, so they are execution errors,
as are a timeout, cancellation or failed setup. At exit zero, a registration may declare a versioned result
interpreter that decides between passed and failed from the suite's output or a report it writes, and the result records which
interpreter interpreted it, even if a later execution error replaces that verdict. Two exist. `go-test-json/v1`
carries over the earlier CLI result checks: it reads `go test -json` events from standard output and fails results
that are failed, skipped, empty or incomplete, or that have no passing top-level test in each package the
registration requires. `junit-xml/v1` reads the JUnit XML report the command writes to `/reports` under the file
name its settings give, such as the report of the specs NVKE's site controller suite selected. It fails a report
with a failing or erroring test case or a suite counting failures or errors, one with no test case or no passing
test, and one that is missing or malformed. Ginkgo's suite setup, cleanup and reporting nodes do not count as
passing tests, but their failures and errors still fail the report. A report over the 256 MiB kept-output bound, or one that cannot be read, is an execution error. It records skipped tests with
their reasons rather than failing them, because a Ginkgo `Skip` is how such a suite says a check does not apply:
the narrowing is visible in the result, though not refused. The result keeps the first 64, scrubbed and bounded,
and their count. Interpreters are compiled into NVKR,
because each decides what passed means, and are named with a version; a catalog names one but cannot supply
one. Each owns one settings block under `results`, so a later interpreter brings its own settings rather than
reusing another's, and a registration may carry only its interpreter's block. Without an interpreter, exit zero
is passed; that rule cannot detect a suite that skips its tests and exits zero, and the result records that no
interpreter ran. A pass stands only if the inputs still match their bound bytes afterwards and the Run was
held throughout; otherwise it is an execution error. Neither rule proves exhaustive coverage, so a verdict never
establishes that testing was
complete.

ADR-35 (proposed) moves the ValidationResult to `nvkr.dev/validation-result/v2`, which `validators run` prints. It adds
an optional `metadata` map of string keys and values, set with a repeatable `validators run --metadata <key>=<value>`,
and an optional `testReport`
on a suite's `results`: a format, a path relative to the reports directory, the digest of the report's exact bytes as
`sha256:<hex>` and its byte length, omitted when a suite wrote no report. For a suite under `junit-xml/v1` (proposed
in #826), `path` is the file name its registration declares. The report is read once the command exits, and the digest
and length cover its exact bytes. After exit 0 the interpreter decides the verdict from those bytes. After a failing
exit status the suite has failed by that status, and its report is recorded and retained but not interpreted, so a
suite whose tests failed names its report too. A suite whose command wrote no report, was stopped by a timeout,
cancellation or launch error, or wrote a report over the kept output limit or one that could not be read, records
none. `validators run --out <dir>` takes a directory that must not exist and writes `result.json`, the canonical
record, and `reports/`, a copy of each report under its declared name, so `path` is relative to `reports/`. It writes
`result.json` for a run whose suites failed or had an execution error too. A refusal or a failed build returns no
record and creates no output directory. After exit 0, a suite whose report cannot be copied is an execution error,
since its result would name bytes nobody can fetch. After a failing exit status, a report that cannot be read or copied
is not recorded, the suite stays failed and its reason says why. An existing file is never overwritten. Before any
work, `usage` refuses an empty `--out`, two selected suites that declare the same report name or names that differ
only by case, an output directory that exists, and one that contains or lies inside the workspace root, the attempts
root that holds the Run or the build's new attempt, or the validator catalog. These are compared after resolving
symbolic links and ignoring case, so an alias of either directory is refused too. A dangling symbolic link anywhere
in the path of the output directory or of those directories is refused, and so is a `..` after a name that does not
exist, as the filesystem refuses both. Case is compared by lowercasing, so names that a filesystem treats as one only
through full Unicode case folding or normalization, such as final and medial sigma or composed and decomposed
accents, are not compared as one. A report is retained up to the kept output limit, but ADR-35's publisher refuses
one over its 4 MiB read-back bound. In `v2`,
`testEnvironment` and each suite's `documentDigest`, `inputs`, `testOrigin`, `executionImage` and `cleanup` are
optional, `results.interpreter` may be omitted, and `build.run` is null for a result of an executor that
binds no Run, such as `nvke-e2e-gotest`. `resultspublish` owns the table of which of these an executor's result
requires. `validation.DecodeResult` reads a `v2` result that something else wrote: it refuses unknown fields, duplicate
members and members that match a field only by case, checks the enumerations, metadata and report reference, and
reports whether each field was absent, null or set.

The lane is **none (descriptive)**. A pass is a diagnostic result: it issues no ConformanceReceipt, satisfies
no ADR-13 evidence and cannot authorize signing or promotion (ADR-16).

### 8. Keep Build identity unchanged

Registration and TestEnvironment edits and parameter values never change Build Digests or a Plan. Results are
not reused because Build Digests match. Raw SHA-256 records exact file integrity only; no new digest family or receipt is added.

### 9. Migrate in stages

The model replaced the provisional slice in order: discovery, selection and binding, execution and results,
then the `validators run` route. `validators list|describe` moved from `--catalog <index>` to
`--validator-catalog <dir>`. Once `validators run` had migrated and the shipped `nvke/nvkectl` registrations
declared the CLI result interpreter, the index, `nvkr.dev/validator/v1` entries, the `nvke-cli/v1` adapter and
`--profile` were removed, so retiring `--profile` did not drop its skipped-test checks; profiles were never
reinterpreted as Run bindings.
`test --validation-config` (formerly `validate --config`) retains its separate diagnostic semantics; ADR-17 owns the command alias window.

Current bindings use existing ADR-03 codes. Invalid configuration is `invalid-catalog` or `usage`, including
the parameter refusals of §3; unknown selections and environments `unsupported`; unmet capabilities, platforms and
formats, including a bound output whose format differs from the registration, `engine-capability`; an output,
component or member the provenance does not describe `provenance-missing`; an output or producer described more
than once `NVKR-E-AMBIGUOUS`; a description of another Run and a mismatch with the checked bytes `verify-failed`;
an incomplete Run `gate-unmet`; source
acquisition `fetch-failed`; a failed suite keeps the current diagnostic's `build-failed`; timeout and cancellation
`timeout`.

These are the ADR-36 codes. In `v2`, an omitted `member` with several attributed members also returns
`NVKR-E-AMBIGUOUS`, and a named stamp the producer did not record returns `provenance-missing`.

## Boundaries

| Boundary | Owner | Catalog limitation |
|---|---|---|
| Upstream interface | Upstream owners (for the CLI, NVKE #1578) | A registration cannot create a missing entrypoint |
| Suite completeness | Upstream inventory, checked by the interpreter | Exit zero and test counts do not prove exhaustive coverage |
| Run membership | Lifecycle checks local Run bytes; publication owners authenticate | Local binding is diagnostic, not authenticated membership |
| Producer facts and checked bytes | ADR-36 (proposed) | Local binding reads lifecycle's provenance description. Release inputs are not implemented, and a node importing a staged image archive is not yet exercised. |
| Network and credentials | Executor and pipeline enforce; a delivery owner injects | Acquisition currently has unrestricted egress, and the shared `/cache` mount is inside the trust boundary |
| Infrastructure | NVKR-managed kind clusters; supported hardware integrations | A declared capability is not capacity or a lease |
| CI and qualification | ADR-21 generator; ADR-16 evidence | Catalog files grant no workflow, runner or release authority |

## Consequences

Engineers find suites by repository and suite group and add new ones as data when the upstream interface fits
the executor. Run binding replaces caller-supplied artifact paths, and unsupported selections fail before any
build. The cost is one generic executor whose isolation must be reviewed once and changed only by version, a
TestEnvironment schema, and a staged migration. Registrations move a suite's entrypoint and arguments from
reviewed Go into catalog data, so the catalog owner reviews them; a registration can narrow a suite and still
pass, which is why completeness stays unknown.

## Alternatives considered

| Alternative | Decision |
|---|---|
| Typed Go adapter per upstream interface | Reject: Go changes for every repository; the executor keeps the same container isolation |
| Explicit `catalog.yaml` index | Reject: path-derived IDs give each registration one owner |
| Profiles binding a local Plan and artifact paths | Reject: Run binding checks bytes and removes caller paths |
| Shell commands, mounts or provisioning in YAML | Reject: lets registrations weaken isolation |
| Group by deployment, conformance or performance | Reject: repository and suite group are the navigation keys |
| Copy AICR's schema and Job runtime | Reject: no artifact roles; imposes cluster execution on CLI checks |
| Copy upstream tests into NVKR | Reject: duplicates assertion ownership |
| Parameters without a declaration | Reject: a misspelled name would run the suite on its default without notice |
| Pass the caller's environment variables through, or an `--env NAME=VALUE` flag | Reject: a run would depend on the caller's shell, hide which names a suite reads, and record nothing |
| A type or pattern for each parameter | Reject: the suite owns its values' meaning; NVKR bounds, records and substitutes them without a shell |

## Acceptance and follow-ups

Each stage has its own acceptance.

1. **CLI through Run binding:** both `nvke/nvkectl` suites through `container-command/v1` in `local` on native
   Linux AMD64 and ARM64, from `--run` and build-first, at an NVKE revision with #1578. Negatives include a
   broken or wrong-version executable, changed bytes, unknown or ambiguous output, incomplete Run, missing
   entrypoint, unsupported capability, timeout and signals.
2. **Multiple inputs and a cluster:** enforced test-phase access confined to the suite's own kind cluster, then
   one suite consuming two named inputs and run-scoped parameters with teardown after failure, timeout and
   cancellation. Parameter cases include an empty value and an empty default accepted; an undeclared, repeated,
   oversized or missing name and a non-string default refused, with a refused value in neither the error nor the
   result; and a value containing `${` reaching the suite unexpanded.
3. **CI:** hosted Run capture first, then the same registrations on generator-owned workflows.
4. **Hardware:** a supported provider integration with resource ownership and cleanup.

Diagnostic results never become qualification evidence. Named validation, artifact-production and upstream
interface owners must approve the schemas and executor before maintained adoption.
