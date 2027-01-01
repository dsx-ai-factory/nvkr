# ADR-35 — Validation results index

- **Decision status:** Proposed (2026-12-11). Outside the 2026-11-14 acceptance of ADR-01 to ADR-31.
- **Implementation maturity:** Partly implemented. `validators run` prints a `v2` ValidationResult with the `metadata`
  field, the optional report reference and the relaxed fields, takes `--metadata`, and `validation.DecodeResult` reads a
  `v2` result from bytes another executor wrote. `validationplan.DecodePlan` reads a validation plan as its writer
  encodes it, and `Plan.Target` finds a target by its id. A suite that declares a `junit-xml/v1` report gets
  `results.testReport` in that result when its command exited and wrote a readable one within the kept output limit and,
  under `--out`, the report could be copied. `validators run --out` writes `result.json` and a copy of each report.
  `resultspublish.PublishValidation` publishes a build with or without a report: the layout, the slug rules, the build
  name, the header keys, the create-only write protocol, the checks of a report against its recorded digest and length,
  its reading with the `junit-xml/v1` rules through `validation.ReadJUnitReport`, and the rewrite of section 6.
  `resultspublish.CheckValidation` makes the checks of section 3 that compare a result with its plan target and holds a
  result to the `nvke-e2e-gotest` row of the result table. The helper's `publish-validation` subcommand reads the plan
  and the result, makes those checks, reads the report the result names from the reports directory, refusing one that is
  missing, a symlink, not a regular file or larger than the read-back bound before reading it, makes every check
  `PublishValidation` makes through `resultspublish.CheckValidationBuild`, and only then opens the store and calls
  `PublishValidation`. No workflow calls it yet. The `validators` row is not implemented, because no planner emits a
  `validators` target and ADR-32 admits an executor name only with the planner that produces it. Such a target is
  refused by `validationplan.DecodePlan` as an unknown executor, with `CodeUnsupported`, before the result table is
  consulted. The `nvke-qualify` planner emits `nvke-e2e-gotest` targets today, and no planner emits a `validators`
  target yet (ADR-32). ADR-31's publisher and helper are implemented, and nothing publishes yet.
- **Acceptance-test maturity:** Contract tests only. Against an in-memory store they cover the build layout, the build
  name, the header keys, the write protocol, and the report checks and rewrite of a build (`validation_test.go`,
  `validation_report_test.go`, `junit_rewrite_test.go`). Contract tests also cover the checks of a result against its
  `nvke-e2e-gotest` target (`validation_check_test.go`). The helper subcommand is covered through its command entry
  point, with a hand-built plan, result and report, publishing to a directory and to an in-memory store, and with each
  of its refusals. Each refusal row that publishes to a directory runs again against a bucket whose opener fails the
  test, so the refusal is shown to happen before the store is opened (`cmd/nvkr-results-publish/validation_test.go`).
  With a fake suite executor they cover recording and retaining a report after exit 0 and after a failing exit status,
  and the `--out` layout and refusals (`report_test.go`). Decoding a validation plan is covered by `validationplan`
  contract tests, including a round trip of a plan built from the `nvke-qualify` planner's real targets. The other cases
  under Acceptance evidence are required, not executed.
- **Deciders:** depohmel, njhensley (proposed)
- **Index:** ADR-35 in the consolidated NVKR ADR set.
- **Relates to:** ADR-01 (canonical codec), ADR-03 (coded errors), ADR-17 (package ownership), ADR-24 (validators
  and the ValidationResult), ADR-31 (qualification results index), ADR-32 (validation plan).
- **Scope:** The contract by which the result of one validation plan target is checked before it is published, for the
  executors a plan names, `validators` and `nvke-e2e-gotest`, and its publication to the internal TestGrid index.
  Qualification outcomes, qualification authority, back-filling earlier runs, a cross-run matrix and the workflow that
  runs the executor are excluded.

## Context

ADR-31 publishes one kind of record, the qualification outcome, under `groups/nvkr/`. Hardware validator results
have no place in that index.

A validation plan (ADR-32) lists targets. Each target names the executor that runs it and carries what that
executor needs: the suite, the test environment, the target's capabilities, the test origin and the resolved
components. The release it describes is named once, by the plan. A `validators` target is run by `validators run`
(ADR-24), which prints a ValidationResult that records what it observed. An `nvke-e2e-gotest` target runs NVKE's
suite directly and prints no record of its own. Together the plan target and a result describe a run completely,
and neither repeats the other.

The shared TestGrid reads the `nvkr` group in one format. Validation results must appear in that format, and
publishing them must grant no authority.

ADR-31 calls the two path segments under `groups/nvkr/` the group and the Definition. This ADR calls them the
dashboard and the tab, which are TestGrid's own terms for the same two positions.

ADR-31 is under revision in #818, which proposes signed proofs and a public NVKR-owned dashboard. The TestGrid index
described here is the internal route. This ADR describes it without relying on ADR-31's text, so it stands whichever
way #818 goes, and the Decision part feeds either route.

## Decision

### 1. The input is a plan, a target and a result

The publisher takes a validation plan, the id of one of its targets, and the ValidationResult of running that
target, with the report files the result names. It takes nothing else about the run from the caller. The target
supplies the executor, the suite, the test environment, the capabilities, the test origin, the components and,
through the plan, the release reference. The result supplies what was observed: each suite's execution, verdict,
inputs, test origin, image, cleanup and report. The record gains no field for a value the plan already holds.

The ValidationResult moves to `nvkr.dev/validation-result/v2`. It gains `metadata`, an optional map of string keys to
string values that whoever produces a result can use to record facts about the run that the schema does not model. It
holds at most 16 entries, keys of 1 to 64 characters from lowercase letters, digits, `.`, `_`, `-` and `/`, and values
of 1 to 256 bytes of valid UTF-8 text with no control character, no Unicode format character and no separator other
than the ASCII space, the rule a parameter value follows, so that two values printed in one record are held to the
same display safety. `validators run` takes each
entry from a repeated `--metadata` flag as `<key>=<value>`, and refuses an entry without `=`, with an empty value or a
repeated key. `metadata` carries no authority. The publisher reads one key, `target`, and refuses a result whose value
is absent or differs from the selected target's id, since several targets of one plan can share a suite id. A target
id that is not a valid metadata value, because it has more than 256 bytes, a control or format character, a
non-ASCII separator or invalid UTF-8, cannot be carried, so the publisher refuses its target with `CodeUnsupported` before any work. The publisher also
refuses a result that is not `v2`.

The target's executor decides what the result must hold. `resultspublish` keeps a table of the result fields each
executor requires, may omit or null, and must omit, keyed by the executor names in ADR-32 section 4:

| Executor | The result requires | The result may omit or null | The result must omit |
|---|---|---|---|
| `validators` | Every field ADR-24 defines for a suite NVKR bound and ran, and `metadata.target` | `results.reason`, `results.testReport`, a null `results.interpreter` and the fields ADR-24 allows to be null | Nothing |
| `nvke-e2e-gotest` | `schemaVersion`, `id`, the overall `status`, `build.run` as null, `metadata.target`, and one suite with the target's suite id, `execution.state` of `completed`, `execution.startedAt`, `execution.finishedAt` and `results.status` | `execution.termination`, `execution.exitCode`, `results.reason` and `results.testReport` | `testEnvironment`, `documentDigest`, `inputs`, `testOrigin`, `executionImage`, `cleanup` and `results.interpreter` |

A success with no report is valid for `nvke-e2e-gotest` and for `validators` without the `junit-xml/v1` interpreter.
The omitted fields describe what NVKR bound and observed, and NVKR runs nothing for `nvke-e2e-gotest`. The plan target
already holds the inputs that executor requires, and its test origin when it has one, so its result does not repeat
them. For `nvke-e2e-gotest`, an `execution.state` of `completed` means the executor's run ended, including when the
tests never ran. The decoder tells an absent field from a null one. `build.run` must be present and null for
`nvke-e2e-gotest`, and a field in the must-omit column is refused when it is present, even as null. A result cannot
choose weaker rules for itself, and an `nvke-e2e-gotest` result cannot claim that NVKR bound a Run. A target of an
executor that has no entry in that table is refused with `CodeUnsupported` before any work.

The board's verdict is the result's overall `status`. Whoever writes an `nvke-e2e-gotest` result states it.
`passed` means the tests ran, at least one test executed (Ginkgo's `-ginkgo.fail-on-empty`, for example) and the
command exited with status zero. `failed` means they ran and exited with another status. `execution-error` means
they never ran, such as after a failed provisioning. The overall `status` equals the suite's `results.status`, a
`passed` status has no nonzero `execution.exitCode` and no `execution.termination` other than `exited`, a `failed`
status has no `execution.exitCode` of zero, and the publisher refuses any other combination. ADR-24's rule
that statuses 125 to 127 are launch errors belongs to NVKR's container runtime and does not apply.

For `validators`, the overall `status` follows the precedence that `validation.ResultStatus` records (`canceled`, then
`execution-error`, then `failed`, then `passed`), which ADR-24 does not state yet, so a failed cleanup or Run release
can make it `execution-error` while a suite's status stays `passed`. The publisher refuses `passed` unless every suite
passed and its cleanup is complete.

The executor's job records `execution.startedAt` when its run begins, before it provisions anything, and
`execution.finishedAt` when the run ends, so a result always has them even when the tests never ran. NVKR supplies no
command for this: the executor's own job writes the file and the report beside it. `validators run --out` writes a
`validators` result and retains the report a `junit-xml/v1` suite declares beside it.

### 2. A description, never authority

The plan and the result are unsigned descriptions. A plan carries `qualificationAuthority` of `none`, and the
ValidationResult has the lane none (ADR-24 section 7). The checks below look at their shape and at whether they agree
with each other, and they authenticate neither. A published form of a result grants no qualification, release or
clearance authority, and nothing in NVKR reads it back as input. Whether a published form is signed belongs to the
route. The TestGrid route below publishes an unsigned description.

### 3. Checks before any work

Before any publication, whatever the route, the publisher refuses with a coded error and no partial output:

- a plan that does not decode and validate, a target id the plan does not list, or an executor that has no entry in
  the result table
- a result that does not decode, that holds a field its executor forbids or lacks one it requires, whose
  `metadata.target` is absent or differs from the selected target, or that does not hold exactly one suite whose id
  equals the target's suite, since one target is one suite
- a result whose overall status is `canceled`, or whose suite never started or has no times, since there is nothing
  to show
- an overall status and a suite status that disagree as section 1 says
- a report whose path leaves the reports directory, is a symlink or is not a regular file, or whose digest or byte
  length differs from the result
- a report that is not well-formed JUnit XML, and a `passed` verdict whose report the `junit-xml/v1` interpreter would
  fail, since a green verdict over red or empty test results would mislead
- a `passed` verdict from a `validators` suite that records `junit-xml/v1` as its interpreter and names no report

Reports are read with the rules of the `junit-xml/v1` interpreter (ADR-24, proposed in #826). That interpreter fails a
report with a `testcase` that has a `failure` or `error` child, a `testsuite` or `testsuites` that counts failures or
errors, no test case, or no passing test. A skipped case does not fail the report, and a suite node or an unnamed case
is not a test. For a `validators` suite under that interpreter the verdict already follows the report, so the check
protects the verdict that an `nvke-e2e-gotest` writer states.

| Condition | Code |
|---|---|
| An executor with no entry in the result table, or a target id that `metadata` cannot carry | `CodeUnsupported` |
| An unknown target id | `CodeUsage` |
| An invalid result or report, a digest, length or target mismatch, an inconsistent verdict, a result that is not `v2`, or a canceled or never-started result | `CodeVerifyFailed` |
| A plan that does not decode or validate | The owner's own code, such as `CodeUnsupported` for an unsupported schema or executor and `CodeUsage` for a missing release, id or required input |

## Publication to TestGrid

This part describes the internal TestGrid route. It is needed whether or not the public route in #818 is adopted.

### 4. Further checks

The publisher also refuses, with a coded error and no partial output:

- a dashboard or a tab, whether derived or supplied, that is empty or is not a path segment (lowercase letters,
  digits, `.`, `_` and `-`, alphanumeric at both ends, at most 128 characters)
- a report, or its rewrite, that is larger than the read-back bound

Everything is projected before the first write. These codes apply as well:

| Condition | Code |
|---|---|
| A missing flag, an unset bucket without `--local-dir`, or a dashboard or tab that is empty or not a path segment | `CodeUsage` (2) |
| A report or a rewritten report over the bound | `CodeVerifyFailed` (22) |
| An existing object that differs from what would be written, or that exceeds the read-back bound | `CodeImmutableViolation` (47) |
| Missing or refused credentials, or a bucket that does not exist | `CodeTrustPolicyMissing` (25) |
| A 408, 429 or 5xx response, or none, from the store or the token exchange after four attempts, and any other store failure | `CodeUnavailable` (30) |
| A deadline or cancellation | `CodeTimeout` (31) |
| A missing job environment | `CodeProvenanceMissing` (45) |
| Writing a local file failed | `CodeInternal` (1) |

### 5. Layout

A build is published under `groups/nvkr/<dashboard>/<tab>/<build>/`, holding `started.json`, `artifacts/junit.xml` and
`finished.json`. The TestGrid group is always `nvkr`. The dashboard names the configuration under test. By default it
is the target's id lowercased, with each run of characters outside lowercase letters, digits, `.`, `_` and `-`
replaced by one `-` and a leading or trailing `-` removed, since an id such as
`e2e/forge-gb200-amd64-ubuntu-24.04-kube-1.36` holds a slash. The publish command can supply another name, for example
one without the planner's `e2e/` prefix. The tab is the suite's id slugged the same way, since a suite id such as
`nvke/nvkectl/contract` holds slashes. A slug that is empty or not a path segment is refused.

Two targets whose dashboard and tab slug alike share a TestGrid tab, and each publishes its own build. A workflow
author avoids sharing by supplying distinct dashboard names.

The build name is the suite's finish time in zero-padded nanoseconds, the run id, the attempt and the SHA-256 of
the target's id in 64 hex characters, so two targets that share a tab and finish at the same recorded time get
different builds. The finish time
leads because TestGrid reads builds in lexical name order and skips any name below the newest one it has read.
`started.json` carries the suite's start in seconds and `finished.json` its finish. The finish time comes from the
result. The run id, the run attempt and the repository come from the job's environment. Running the job again is a new
attempt and publishes a new build, and publishing again within the same attempt computes the same name. Nothing comes
from a clock, or from the result's random `id`.

### 6. The report

When the suite's result names a report (`results.testReport`, with the format `junit-xml`, a path relative to the
reports directory, the digest of its exact bytes as `sha256:<hex>` and its byte length, where a `validators` suite's
path is the file name its registration declares in `results.junitXML.report`), `artifacts/junit.xml` holds its bytes
after one deterministic rewrite. The publisher reads the report with the rules of section 3.
TestGrid keeps 140 bytes of a failure message, so each failed case's `message` attribute becomes a one-line summary
shorter than that, taken from the message or, when there is none, from the first line of the body. The element's
body is emptied, and its full text, the message and the body, moves to the test case's `system-err`, ahead of any
`system-err` the case already had, which it replaces. The moved text, and any `system-err` merged with it, is trimmed
of the whitespace around it. A failure is left as it is when its message is one short line that holds its whole text,
judged after trimming and with a body that only repeats the message, and a message of only whitespace that is long or
spans lines is cleared. A report with nothing to rewrite is uploaded byte for byte. The recorded digest names the original bytes, not the
uploaded bytes. A suite with no report publishes `started.json` and `finished.json` only,
and the board shows its verdict without test rows.

Publishing a report publishes its text. The publisher does not detect secrets. A suite must not write one into its
report.

### 7. Header metadata

TestGrid reads column headers only from `finished.json` metadata, and only string values. The `nvkr` configuration
reads these keys by name:

| Key | Holds |
|---|---|
| `sha` | The commit of the workflow run that ran the validation, from its environment |
| `source_run` | The run id and attempt |
| `qualifier_run` | The same value as `source_run`, since one run executed the suite |
| `lane` | `none` |
| `run_url` | The URL of that run attempt |
| `status` | The overall status: `passed`, `failed` or `execution-error`, kept apart |

The configuration lists only these keys. The metadata also carries `release`, the plan's release reference, which the
board shows once TestGrid's configuration lists it. The overall status maps to `finished.json` as `passed` giving
`SUCCESS` and `passed: true`, and the other two giving `FAILURE`.

### 8. A helper subcommand

`nvkr-results-publish` gains the subcommand `publish-validation`, with these flags:

| Flag | Meaning |
|---|---|
| `--plan` | The validation plan file |
| `--target` | The id of the plan's target that ran |
| `--result` | The ValidationResult file |
| `--reports` | The directory holding the report the result names. Required only when the result names a report |
| `--dashboard` | Optional. The dashboard segment, instead of the slug of the target's id |
| `--local-dir` | Optional. Publish into a directory as a dry run |

The bucket comes from `NVKR_RESULTS_BUCKET` unless `--local-dir` is given. The variable is set from a GitHub
Environment secret, so the name appears in neither the workflow nor its log. The run identity comes from
`GITHUB_REPOSITORY`, `GITHUB_RUN_ID`, `GITHUB_RUN_ATTEMPT` and `GITHUB_SHA`, in both modes, so a dry run computes the
same paths as a real publish. The plan and the result must be regular files, and one that is a link or not a regular
file is refused with `CodeUsage`. A `--dashboard`, `--local-dir` or `--reports` given with an empty value is refused
with `CodeUsage`, so an unset variable cannot select the derived dashboard or the bucket. Every check of the build is
made before the store is opened, so a refusal keeps its own code whatever opening the store would return. The
subcommand has no event, workflow or qualify flags. The helper's existing `publish`
subcommand, which publishes qualification outcomes, is unchanged, so its strict admission is not loosened.

Writes are create-only. An existing object must read back byte-equal, within the read-back bound of 4 MiB
(`resultspublish.MaxReadBytes`), or publishing fails with `CodeImmutableViolation`, so a retry writes only what is
missing. An object larger than the bound could never be read back, so it is refused before anything is written. The
objects are written in this order: `started.json`, `artifacts/junit.xml` when there is a report, then `finished.json`,
so a build is complete only when its last object exists. Publishing stops at the first error. The publishing packages
observe no clock or host.

Errors identify nothing internal. Each carries a fixed message that names at most a relative object path, and store
client error text, which can name the bucket, is never wrapped. Each message ends by saying that the validation
verdict is unaffected, because a publish failure never changes it.

The SDK stays out of the release CLI: `resultspublish` gains the projection, the checks that the plan target and the
result agree and the result table of section 1, and `cmd/nvkr-results-publish` keeps the store and maps flags.
`validationplan` owns decoding a plan and `validation` owns decoding a ValidationResult. Both decoders exist:
`validationplan.DecodePlan` and `validation.DecodeResult`.
`resultspublish` imports both, which grows its own dependency closure from about 124 packages to about 550, and the
helper's from about 690 to about 970.

### 9. Publishing from the executor's job

NVKR generates no job for this. The step that publishes runs in the job that ran the tests, after the test command and
with `if: always()`, so a failed or errored run is published too. The executor's workflow is in this repository, so it
builds the helper from the same commit. The plan reaches the job as an artifact of the run (ADR-32 keeps a plan inside
the run that made it), and the result and the report are files the job wrote. The job uploads the result and the
original report as artifacts of the run, also with `if: always()`, so they outlive the job. The step uses a
short-lived OIDC identity and takes the bucket name from `NVKR_RESULTS_BUCKET`. A retry of the step within the same
job attempt writes only what is missing.

Publishing from this job puts the bucket identity in the same job as the suite's code, which can use it. The identity
can create objects under every dashboard admitted for its publisher, so suite code could forge or pre-empt a build in
any of them, not only its own. Results are unauthenticated descriptions (section 2), and the bucket's admission list
limits which dashboards exist, but nothing in this ADR confines a job to its own dashboard and tab. NVKR cannot
enforce any of this on a workflow it did not generate.

## Alternatives considered

- **A separate input mode for `nvke-e2e-gotest`.** Flags for the verdict and the times beside the report would be
  discarded when the validator catalog replaces that executor. One mode, the ValidationResult, serves both.
  Rejected.
- **A result that carries its own executor, capabilities, release and run identity.** The plan target already
  holds the first three, and the run identity is the caller's context, not an observation of the validation.
  Rejected.
- **A target field in the result's own schema.** The validators do not know plan targets, so a fixed field would put
  a plan concept in a schema they own. The generic `metadata` map carries it instead. Rejected.
- **Storing the result and the target next to the build.** The workflow run already keeps the plan, the result and
  the report as artifacts, and TestGrid does not need them. Rejected.
- **A flag for each fact the plan holds.** It duplicates the plan and lets a caller contradict it. Rejected.
- **A qualification outcome for a validation result.** It has no field for a suite or a report, and every status
  requires qualification evidence and a pipeline-attested lane. Rejected.
- **A mode on `publish`.** It would put a looser admission beside the strict one in one command. Rejected.
- **A separate TestGrid group.** The shared TestGrid reads the `nvkr` format. Rejected.

## Acceptance evidence

Each of the following is required before this decision can be accepted. Contract tests run part of it. Under **The
contract**, `validation_check_test.go` runs every case for `nvke-e2e-gotest`, reaching an executor with no entry only by
removing its row, `metadata_test.go` and `decode_test.go` run the metadata limits of the flag and of the decoder, and
`validation_report_test.go` runs a report's digest and length checks and the refusal of a `passed` verdict over a
failing report. `cmd/nvkr-results-publish/validation_test.go` runs, through the helper, a report path that leaves the
reports directory, a report that is a symlink, is not a regular file, is missing or is over the bound, and a report
whose bytes differ from its digest, a report behind a directory link and a supplied dashboard that is empty or not a
segment, each refused before the store is opened, whether the build goes to a directory or to a bucket. Not executed:
every `validators` case, and an emitted `nvke-qualify` target with its executor job's real result. Under **Publication
to TestGrid**, contract tests against an in-memory store exist for the build layout and name, the header keys, the write
protocol and the checks of a build: a retry after a partial publish writing only the missing objects, a different object
at an existing path failing as `CodeImmutableViolation`, the colliding `target-2649` and `target-19938` pair, the
refusal of an empty, overlong or non-segment dashboard or tab, and, for a build with a report, the refusals of a report
over the bound, a rewrite over it, a digest or length that differs from the result, a report that is not well-formed
JUnit XML and a `passed` verdict over a failing report, and the rewrite of a failure message. Every other case below is
required and not executed.

**The contract.**

- A target of an executor that has no entry in the result table, an unknown target id, and a result with no suite or
  with a suite other than the target's are each refused with a coded error and no partial output.
- A result whose `metadata.target` is absent or names another target of the same plan, including one with the same
  suite id, is refused. So are a `canceled` result and a result whose suite never started, and a target id that is not
  a valid metadata value, including a short one with an internal tab.
- `validators run` accepts `--metadata` at 16 entries, 64-character keys and 256-byte values, and refuses one past
  each, a control or format character, a non-ASCII separator, invalid UTF-8, an empty value, an entry without `=` and a
  repeated key.
- The publisher's decoder accepts a JSON `metadata` map at the same limits, and refuses one past each, a control
  or format character, a non-ASCII separator, invalid UTF-8, an empty value, a repeated member in the JSON object and a value that is not a string. A
  result that is not `v2` is refused.
- An overall status that differs from the suite's status, and a `passed` status with a nonzero exit code or a
  termination other than `exited`, are refused for `nvke-e2e-gotest`, and so is a `failed` status with an exit code of
  zero, while an omitted exit code is
  accepted. A `validators` result whose cleanup failed is refused as `passed`. One whose suite passed and cleanup
  completed but whose Run release failed has the overall status `execution-error` and is accepted, which shows that
  the overall and suite statuses need not match for `validators`.
- An `nvke-e2e-gotest` result with an explicit null `build.run` is accepted, and one with the field absent is refused.
  A non-null `build.run`, or a must-omit field present even as null, is refused, and each of `testEnvironment`,
  `documentDigest`, `inputs`, `testOrigin`, `executionImage`, `cleanup` and `results.interpreter` is tested both as
  null and with a value. A `validators` result that lacks a required field is refused. A success with no report is
  accepted for `nvke-e2e-gotest` and for `validators` without `junit-xml/v1`.
- A report whose digest or length differs from the result, and a path that leaves the reports directory or is a
  symlink, are refused before any write.
- A `passed` result whose report the `junit-xml/v1` interpreter would fail is refused: a failing case, a counted
  suite-level failure, no test case, no passing test or an all-skipped report. A skipped case beside a passing one
  does not fail it. A `passed` `validators` result that records `junit-xml/v1` and names no report is refused.
- An emitted `nvke-qualify` target and the result its executor job produces pass these checks. The `validators`
  counterpart waits for its planner and its release binding, and includes a failed run.

**Publication to TestGrid.**

- A report larger than the bound, and a fitting report whose rewritten object exceeds it, are refused before any
  write.
- A failure message of 140 bytes or more is summarized in its `message` attribute, the element's body is emptied, and
  the full text moves to the test case's `system-err`. A report with nothing to rewrite is uploaded unchanged.
- A retry within the same attempt after a partial publish writes only the missing objects. A different object at an
  existing path fails as `CodeImmutableViolation`.
- The same inputs and attempt compute the same build name, and a changed attempt computes another. Two targets in one
  attempt with the same dashboard, tab and finish time compute different names, including two ids whose SHA-256 shares
  its first 8 hex characters, such as `target-2649` and `target-19938`.
- Without `--dashboard` the dashboard is the slug of the target's id. A supplied name, and a derived dashboard or tab,
  that is empty, overlong or not a path segment is refused.
- A result published with two plans that share a target and a suite, to separate dashboards, is accepted with each
  plan's `release`, as the known gap on `release` states. Published to the same dashboard in the same attempt, the
  second publication is refused as `CodeImmutableViolation`, because its `finished.json` differs in `release`.
- The built subcommand publishes an emitted target and its result through the local helper, and its `finished.json`
  metadata holds `sha`, `source_run`, `qualifier_run`, `lane`, `run_url`, `status` and `release`.
- The `cmd/nvkr` and `resultspublish` dependency tests still exclude the object-store SDK.

## Known gaps

- Nothing publishes. TestGrid shows no data until an executor's workflow has a publish step and the store's owners
  admit the dashboards.
- No planner emits a `validators` target, and `validators run` accepts no release reference (ADR-32), so there is
  no plan to publish with yet.
- NVKE publishes its own end-to-end results with its own tooling under its own group. Until that stops, the same
  run can appear in both places.
- An `nvke-e2e-gotest` result is written by the executor's job, not by NVKR, so its verdict and times are what the
  job said.
- A `validators` suite's report is retained by `validators run --out` and named by `results.testReport`, but nothing
  publishes it, because the helper subcommand reads a plan through `validationplan.DecodePlan`, which refuses a
  `validators` target until its planner exists. Until then a `validators` tab shows no test rows. A report is
  recorded after exit 0 and after a failing exit status, where it is retained but not interpreted. A suite whose
  command wrote no report, was stopped by a timeout, cancellation or launch error, or wrote one over the kept output
  limit or one that could not be read records no `testReport`. A report is retained up to the kept output limit of
  256 MiB, but the publisher refuses one over its 4 MiB read-back bound (section 4), so such a report is retained and
  its build cannot be published.
- A dashboard that equals a qualification dashboard, together with a tab that equals one of its Definition names, puts
  validation builds in a qualification tab, with `lane: none` beside `pipeline-attested`. Nothing detects this.
- A job re-run is a new attempt and publishes a new build. It does not complete a build that an earlier attempt left
  without `finished.json`, which stays unfinished and is eventually shown as failed.
- The `release` key comes from the plan the caller names, and the publisher ties a result to that plan only by the
  target id and the suite. Two plans with the same target and suite can label one result with another release. The
  plan and the result are unauthenticated, so this is a limitation and not a provenance guarantee.
- A build published after TestGrid has read a newer one in the same tab can stay hidden, because TestGrid skips names
  below the newest it has read. A run that finishes earlier but publishes later is not shown.
- A publishing job can create objects under every dashboard admitted for its identity, so suite code could forge or
  pre-empt a build in another dashboard or tab. Nothing confines a job to its own.
- The board does not show which release a build validated until TestGrid's configuration lists `release`.
- A supplied dashboard is the caller's choice and the plan does not vouch for it. Two callers can publish one
  target under different dashboards.
- The publisher compares a result with its target only by the target id and the suite. It does not compare the
  result's bound inputs, test origin or environment with the target's. A local Run and a published release have
  different identities (ADR-32), and two derivations of the test origin exist.
- The publisher does not detect secrets in a report. The plan, the result and the attempt are unauthenticated.
- The publisher interprets only the `testsuites`, `testsuite`, `testcase`, `failure`, `error` and `skipped` elements,
  and moves the text of `failure`, `error` and `system-err`. A report with nothing to rewrite is uploaded byte for
  byte. A rewritten report is serialized again: a self-closing element becomes a start and an end, attribute values
  take double quotes and a leading byte-order mark is dropped, while its other content keeps its tokens. A literal
  tab or line break inside an attribute value is written back as a character reference, and a literal carriage return,
  alone or before a line break, as a line-break reference, because the decoder reads it as a line break first. A reader
  that normalizes attribute whitespace, which read the original as a space, reads the rewrite as that character. An
  encoded carriage return stays one. Writers built on Go escape these characters, so a literal one is unusual.
- A failed or errored run whose retained report is not well-formed JUnit XML publishes no build at all, `finished.json`
  included, so the board shows no row for it. The report is retained, and the result still records the run.
- The headers do not record whether a build has a report. A caller passes the report its result names on every call,
  a retry included: a retry without it completes the build with the report an earlier call wrote, or without one when
  none was written, and a report passed only after `finished.json` exists is written after it.

## Consequences

- Hardware validator results appear in the `nvkr` TestGrid group, in one header format. The builds show in the
  TestGrid tab grids and "All runs". They do not appear in the Qualification matrix.
- The ValidationResult moves to `v2`, which adds `metadata` and the report reference and makes the fields in section 1
  optional. `client/v1` exports the record as `ValidationResult`, so its type changes with it.
  `validation.DecodeResult` decodes it, and `resultspublish.CheckValidation` reads it through that decoder.
- Only the TestGrid build is published. The plan, the result and the report stay as artifacts of the workflow run,
  which the job uploads, for as long as its artifact retention lasts.
- The helper grows one subcommand and a larger dependency closure. `validators run` gains `--out` and `--metadata`.
  The SDK boundary is unchanged.

## Follow-ups

- Comparing a result's bound inputs, test origin and environment with its target's.
- TestGrid configuration: list `release` in the `nvkr` header list and its column labels, so the board shows which
  release a build validated.
- Producing a signed proof of each run, as #818 describes, from the same plan, target and result, and publishing it to
  TestGrid in place of the unsigned description.
