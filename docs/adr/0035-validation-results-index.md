# ADR-35 — Validation results index

- **Decision status:** Proposed (2026-12-11). Outside the 2026-11-14 acceptance of ADR-01 to ADR-31.
- **Implementation maturity:** Not implemented. The helper subcommand, the projection, the report reference and
  the relaxed fields on the ValidationResult below do not exist. The `nvke-qualify` planner
  emits `nvke-e2e-gotest` targets today, and no planner emits a `validators` target yet (ADR-32).
  ADR-31's publisher and helper are implemented, and nothing publishes yet.
- **Acceptance-test maturity:** None. The cases under Acceptance evidence are required, not executed.
- **Deciders:** depohmel, njhensley (proposed)
- **Index:** ADR-35 in the consolidated NVKR ADR set.
- **Relates to:** ADR-01 (canonical codec), ADR-03 (coded errors), ADR-17 (package ownership), ADR-24 (validators
  and the ValidationResult), ADR-31 (qualification results index), ADR-32 (validation plan).
- **Scope:** Publishing the result of one validation plan target to the TestGrid index that ADR-31 owns, for the
  executors a plan names: `validators` and `nvke-e2e-gotest`. Qualification outcomes, qualification authority,
  back-filling earlier runs, a cross-run matrix and the workflow that authors the publish job are excluded.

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

## Decision

### 1. The input is a plan, a target and a result

The publisher takes a validation plan, the id of one of its targets, and the ValidationResult of running that
target, with the report files the result names. It takes nothing else about the run from the caller. The target
supplies the executor, the suite, the test environment, the capabilities, the test origin, the components and,
through the plan, the release reference. The result supplies what was observed: each suite's execution, verdict,
inputs, test origin, image, cleanup and report. The record gains no field for any value the plan already holds.

The target's executor decides what the result must hold. `resultspublish` keeps a table of the result fields each
executor requires, may hold and must omit, keyed by the executor names in ADR-32 section 4:

| Executor | The result requires | The result may hold | The result must omit |
|---|---|---|---|
| `validators` | Every field ADR-24 defines for a suite NVKR bound and ran | Nothing more | Nothing |
| `nvke-e2e-gotest` | `schemaVersion`, `id`, the overall `status`, and one suite with the target's suite id, `execution.state` of `completed`, `execution.startedAt`, `execution.finishedAt` and `results.status` | `execution.termination`, `execution.exitCode`, `results.reason` and `results.testReport` | `build.run` (null), `testEnvironment`, `documentDigest`, `inputs`, `testOrigin`, `executionImage`, `cleanup` and `results.interpreter` |

The omitted fields describe what NVKR bound and observed, and NVKR runs nothing for `nvke-e2e-gotest`. The plan target
already holds that executor's inputs and test origin, so its result does not repeat them. The ValidationResult schema
therefore makes `testEnvironment` and those per-suite fields optional, omitted when unset, and the executor decides
which of them a result requires. A result cannot choose weaker rules for itself, and an `nvke-e2e-gotest` result
cannot claim that NVKR bound a Run. A target of an executor that has no entry in that table is refused with
`CodeUnsupported` before any work.

Whoever writes an `nvke-e2e-gotest` result states its verdict. `passed` means the tests ran and exited with status
zero. `failed` means they ran and exited with another status. `execution-error` means they never ran, such as after a
failed provisioning. ADR-24's rule that statuses 125 to 127 are launch errors belongs to NVKR's container runtime and
does not apply. The executor's job records `execution.startedAt` and `execution.finishedAt` around the invocation of
the test command, including when the tests never ran, so a result always has them. NVKR supplies no command for this:
the executor's own job writes the file and the report beside it. `validators run --out` writes a `validators` result.

### 2. A description, never authority

The plan, the result and the index entries are unsigned descriptions. A plan carries `qualificationAuthority` of
`none`, and the ValidationResult has the lane none (ADR-24 section 7). The publisher checks their shape and that
they agree with each other, and it authenticates neither. Nothing in NVKR reads a published result back as input,
and it grants no qualification, release or clearance authority. This follows ADR-31 section 1.

### 3. Checks before any work

The publisher refuses, with a coded error and no partial output:

- a plan that does not decode and validate, a target id the plan does not list, or an executor that has no entry in
  the result table
- a result that does not decode, that holds a field its executor forbids or lacks one it requires, or that does
  not hold exactly one suite whose id equals the target's suite, since one target is one suite
- a dashboard, whether derived or supplied, that is not a path segment as ADR-31 defines one (lowercase letters,
  digits, `.`, `_` and `-`, alphanumeric at both ends, at most 128 characters)
- a report whose path leaves the reports directory, is a symlink or is not a regular file, whose digest or byte
  length differs from the result, or that is larger than the read-back bound
- a report that is not well-formed JUnit XML, and a `passed` verdict whose report has a `testcase` with a `failure`
  or `error` child, since TestGrid would show a green column with red rows

Everything is projected before the first write.

### 4. Layout

A build is published under `groups/nvkr/<dashboard>/<tab>/<build>/`, holding `started.json`, `artifacts/junit.xml` and
`finished.json`. The TestGrid group is always `nvkr`. The dashboard names the configuration under test. By default it
is the target's id with each run of characters outside lowercase letters, digits, `.`, `_` and `-` replaced by one
`-`, since an id such as `e2e/forge-gb200-amd64-ubuntu-24.04-kube-1.36` holds a slash. The publish command can supply
another name, for example one without the planner's `e2e/` prefix. The `target` header always holds the target's id,
so a supplied dashboard stays visible next to the id it was published for. The tab is the suite's id slugged the same
way, since a suite id such as `nvke/nvkectl/contract` holds slashes. Two ids that slug to the same dashboard or tab
share it.

The build name is the suite's finish time in zero-padded nanoseconds, the run id and the attempt. The finish time
comes from the result. The run id and the repository come from the job's environment, and the attempt is the
attempt the executor's job last ran in, which the caller passes as ADR-31 does for its qualify job. Nothing comes
from a clock, or from the result's random `id`, so a retry computes the same name. Two builds of one dashboard and
tab in one run attempt that differ in content fail as `CodeImmutableViolation`. A suite that never started has no
times and publishes no build.

### 5. Stored objects

Two objects are stored beside the build's records, under
`validation-results/<dashboard>/<tab>/<run id>-<attempt>/`:

- `result.json`, the ValidationResult as the executor wrote it, with `results.reason` scrubbed as ADR-31 scrubs the
  text of an outcome (`qualificationoutcome.Scrub`). It redacts GitHub tokens, JWTs, `gs://` URLs and email-shaped
  principals, replaces control characters and bounds the length. Scrubbing is idempotent, so a retry computes the same
  bytes.
- `target.json`, the plan target projected to its id, executor, suite, test environment, capabilities, test origin
  and release reference, and for each component its version, reference, payload digest and origin. It omits the
  target's `TestParams`, which can hold run settings, and each component's URL, which says where to fetch and
  identifies nothing.

The root is distinct from ADR-31's `results/`, so the two cannot collide. Each object is canonical (ADR-01),
create-only and read back, as in ADR-31 section 3.

### 6. The report

When the suite's result names a report (`results.testReport`, with the format `junit-xml`, a path relative to the
reports directory, the digest of its exact bytes as `sha256:<hex>` and its byte length), `artifacts/junit.xml` holds
its bytes after one deterministic rewrite. The publisher reads the report as JUnit XML, where a failed case is a
`testcase` with a `failure` or `error` child. TestGrid keeps 140 bytes of a failure message, so each failed case's
message becomes a one-line summary shorter than that, and the full text stays in the case's output. The recorded
digest names the original bytes, not the uploaded bytes. A suite with no report publishes `started.json` and
`finished.json` only, and the board shows its verdict without test rows.

Publishing a report publishes its text. The publisher does not detect secrets. A suite must not write one into its
report.

### 7. Header metadata

TestGrid reads column headers only from `finished.json` metadata, and only string values. The first five keys keep
the order of ADR-31 so the board finds the run URL where it reads it for every `nvkr` group:

| Key | Holds |
|---|---|
| `sha` | The commit of the workflow that ran the job, from its environment |
| `source_run` | The run id and attempt |
| `qualifier_run` | The same value as `source_run`, since one run executed the suite |
| `lane` | `none` |
| `run_url` | The URL of that run attempt |

These follow: `status` (`passed`, `failed` or `execution-error`, kept apart), `release` (the plan's release
reference), `dashboard`, `tab`, `target` (the target id) and `record` (the stored result's path). The verdict maps
to `finished.json` as `passed` giving `SUCCESS` and `passed: true`, and the other two giving `FAILURE`.

### 8. A helper subcommand

`nvkr-results-publish` gains the subcommand `publish-validation`, with these flags:

| Flag | Meaning |
|---|---|
| `--plan` | The validation plan file |
| `--target` | The id of the plan's target that ran |
| `--result` | The ValidationResult file |
| `--reports` | The directory holding the report the result names |
| `--dashboard` | Optional. The dashboard segment, instead of the slug of the target's id |
| `--attempt` | The run attempt the executor's job last ran in |
| `--local-dir` | Publish into a directory as a dry run |

The bucket comes from `NVKR_RESULTS_BUCKET`, as in ADR-31 section 6, and the run identity from the job's
environment. A dry run reads the same environment, so it computes the same paths as a real publish. The subcommand
has no event, workflow or qualify flags, and `publish` is unchanged, so the strict admission of qualification outcomes
is not loosened. Writes are create-only and resumable, in the order of ADR-31 section 3. The SDK stays out of the
release CLI: `resultspublish` gains the projection, the checks that the plan target and the result agree and the
result table of section 1, and `cmd/nvkr-results-publish` keeps the store and maps flags. The errors, their codes and
the note that the validation verdict is unaffected follow ADR-31 section 6.

### 9. An authored publish job

NVKR generates no job for this. The workflow that runs the executor authors a publish job that runs after the test
job in the same workflow run, and the plan, the result and the reports reach it as artifacts of that run (ADR-32
keeps a plan inside the run that made it). As ADR-31 section 7 requires of its generated job, the publish job is
its own job, apart from any job that holds a registry credential, with a short-lived OIDC identity bound to a
dedicated GitHub Environment that holds the bucket name as `NVKR_RESULTS_BUCKET`. NVKR cannot enforce this on a
workflow it did not generate.

## Alternatives considered

- **A separate input mode for `nvke-e2e-gotest`.** Flags for the verdict and the times beside the report would be
  discarded when the validator catalog replaces that executor. One mode, the ValidationResult, serves both.
  Rejected.
- **A result that carries its own executor, capabilities, release and run identity.** The plan target already
  holds the first three, and the run identity is the caller's context, not an observation of the validation.
  Rejected.
- **A flag for each fact the plan holds.** It duplicates the plan and lets a caller contradict it. Rejected.
- **A qualification outcome for a validation result.** It has no field for a suite or a report, and every status
  requires qualification evidence and a pipeline-attested lane. Rejected.
- **A mode on `publish`.** It would put a looser admission beside the strict one in one command. Rejected.
- **A separate TestGrid group.** The shared TestGrid reads the `nvkr` format. Rejected.

## Acceptance evidence

None of the following exists. Each is required before this decision can be accepted.

- A target of an executor that has no entry in the result table, an unknown target id, and a result with no suite or
  with a suite other than the target's are each refused with a coded error and no partial output.
- An `nvke-e2e-gotest` result that holds a bound Run, inputs, a test origin, an image or a cleanup state is refused,
  and so is a `validators` result that lacks one of them.
- A report whose digest or length differs from the result, a path that leaves the reports directory or is a
  symlink, and a report larger than the bound are refused before any write.
- A `passed` result whose report records a failed case is refused.
- A failure message of 140 bytes or more is summarized and the full text kept. A report with nothing to rewrite
  is uploaded unchanged.
- A retry after a partial publish writes only the missing objects. A different object at an existing path fails
  as `CodeImmutableViolation`.
- No stored or published object holds the target's `TestParams` or a component URL.
- The same inputs and attempt compute the same build name, and a changed attempt computes another.
- Without `--dashboard` the dashboard is the slug of the target's id, and a supplied name that is not a path
  segment is refused.
- The built subcommand publishes a plan, a target and a result into a local directory, and the resulting
  `finished.json` metadata has the run URL at the fifth key.
- The `cmd/nvkr` and `resultspublish` dependency tests still exclude the object-store SDK.

## Known gaps

- Nothing publishes. TestGrid shows no data until an executor's workflow has a publish job and the store's owners
  admit the dashboards.
- How an authored job obtains the helper is not decided. ADR-31 builds it from the same commit in its generated
  job, and an authored workflow in another repository has no such commit.
- No planner emits a `validators` target, and `validators run` accepts no release reference (ADR-32), so there is
  no plan to publish with yet.
- NVKE publishes its own end-to-end results with its own tooling under its own group. Until that stops, the same
  run can appear in both places.
- An `nvke-e2e-gotest` result is written by the executor's job, not by NVKR, so its verdict and times are what the
  job said.
- A suite has no report until a registration can produce one. The design proposes a results directory NVKR
  supplies to the command and collects after the run. ADR-24 does not define it yet. Until then a tab shows a
  verdict and no test rows.
- A dashboard that equals a qualification dashboard shares TestGrid's namespace with it. Nothing detects this.
- A supplied dashboard is the caller's choice and the plan does not vouch for it. Two callers can publish one
  target under different dashboards.
- Two derivations of the test origin exist (ADR-32), and the publisher does not compare the plan's with the
  result's.
- The publisher does not detect secrets in a report. The plan, the result and the attempt are unauthenticated.
- The publisher reads only the `testsuite`, `testcase`, `failure`, `error` and `skipped` elements. Other content is
  uploaded unchanged and not interpreted.

## Consequences

- Hardware validator results appear in the `nvkr` TestGrid group, in one header format.
- The ValidationResult gains an optional report reference, and `testEnvironment` and the per-suite fields in
  section 1 become optional. No existing reader decodes the record, so no reader breaks.
- The helper grows one subcommand and `validators run` gains `--out`. The SDK boundary is unchanged.

## Follow-ups

- ADR-24: the results directory a registration's command can write to, which `results.testReport` relies on.
- How an authored publish job obtains the helper, and what an author needs to write one.
- Comparing the plan's test origin with the result's.
