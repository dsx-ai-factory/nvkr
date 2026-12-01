# ADR-32: Validation plan for a published release

- **Decision status:** Proposed (pending named-decider ratification)
- **Implementation maturity:** Proposed in [PR #586](https://github.com/dsx-ai-factory/nvkr/pull/586) and not on
  `main`. Nothing here is implemented until that change merges, and no executor or workflow consumes a plan.
- **Acceptance-test maturity:** None claimed. The change under review is contract-tested against fixtures and a
  retained receipt of one published release. No hosted job has planned a release.
- **Deciders:** njhensley (proposed)
- **Index:** ADR-32 in the consolidated NVKR ADR set.
- **Relates to:** ADR-01 (canonical serialization and digest addressing), ADR-03 (coded errors and exit codes),
  ADR-13 (supply-chain evidence), ADR-16 (release gates), ADR-17 (CLI, SDK and package topology), ADR-20 (artifact
  publication and target configuration), ADR-21 (generated pipeline maintenance), ADR-23 (upstream artifact
  behavioral validation), ADR-24 (imported validator catalog).
- **Scope:** Describing what to validate for one authenticated published release, as a list of targets that
  independent workflow jobs can run. It does not run a target, schedule a job, authenticate release membership or
  decide that a release passes.

## Context

NVKE's hardware end-to-end suite needs the NVKR-built artifacts of a release resolved into the inputs it runs
on: component versions, digest-pinned references, download locations, and the source its tests are checked
out from. Those inputs are hand-written today, so nothing authenticates them and they can drift from the release
under test.

[ADR-24: imported validator catalog](0024-imported-validator-catalog.md) decides how NVKR runs imported suites against a completed local Run.
It excludes CI scheduling and authenticated publication membership from its scope. Deciding which jobs a
published release needs, and what each job is given, is both of those, so no accepted decision covers it. That
decision is needed before the plan schema, the planner registry and the command that emits them become a de
facto contract.

This ADR does not overlap the validator catalog and does not replace it. ADR-24 (validator catalog) decides how one suite runs
against one completed Run in one test environment. This ADR decides which suites a published release needs and
what each is given. The validator catalog is one of the executors a plan can name (§6).

## Decision

### 1. A plan describes. It does not validate

A validation plan (`nvkr.dev/validation-plan/v1`) is a list of targets sorted by id. Each target names the
executor that runs it and the inputs that executor takes. The plan carries `qualificationAuthority: "none"`.
It issues no receipt, signs nothing, gates no release and authenticates nothing about the release beyond what
the caller already did. Producing a plan runs no suite and no executor, and it establishes neither that a target
passes nor that its inputs exist where an executor will look.

The lane is **none (descriptive)**, the same lane ADR-24 §7 (validator catalog) assigns validator results. A plan is never evidence
for ADR-13 (supply-chain evidence) or ADR-16 (release gates) and cannot authorize signing or promotion.

### 2. Read a published release by the fast route

The planner reads a published release without downloading or verifying each output. It verifies the release
root's signature under the qualification policy's producer identity and issuer, reads the plan digest and
producing attempt from the metadata that root binds, downloads that attempt's handoff, and requires the
handoff's Plan to hash to exactly the signed digest.

Two parts stay separate. The Plan's sources give each repository, tag, commit, tree hash and the components built
from it. The outputs the verified root lists give each reference, digest, raw payload digest and components.
Component references and payload digests come only from the signed metadata, and source tags, commits and tree
hashes come only from the bound Plan. The route verifies no per-output signature or evidence bundle. The root
binds every output's reference and digest, and a pull by digest authenticates the bytes an executor fetches.
The full artifact check of ADR-16 (release gates) remains the authority for membership.

The handoff is a CI artifact that expires after seven days, so an older release cannot be planned.

### 3. Targets name an executor and carry everything it needs

A target's inputs are the suite, the test environment and its capabilities, the test parameters, a test origin
and the components. Every component is fully resolved, so an executor never reads the release again. An
executor is a workflow job and not NVKR code. NVKR records only which executor names exist and which inputs each
requires, and refuses a target that lacks one.

An executor name is admitted only when a planner produces it. Today that is `nvke-e2e-gotest`. The validator
catalog (ADR-24) is the intended second executor, under the name `validators`. It is added with the planner that
emits its targets, and not before.

### 4. Planners are a closed set that NVKR owns

Planners are compiled into `nvkr`. There is no plugin mechanism. A planners directory
(`nvkr.dev/validation-planners/v1`) pairs each built-in planner with the executor that runs its targets and the
planner's own configuration. It is read once, through a root that refuses escapes, strictly decoded and admitted
before any release is acquired. A planner rejects a variable it does not take and owns the form of its values.

A planner may produce a plan in its own format. It is written beside the validation plan, and each target's
`source.planDigest` names its typed digest (`nvkr.planner-plan/v1`, recorded in ADR-01 (canonical serialization) as a descriptive family).
The validation plan does not carry it.

### 5. Each component says who vouches for it

A component has an optional version, a digest-pinned registry `reference`, an https `url`, a `payloadDigest` and
an `origin`:

| Origin | Meaning |
|---|---|
| `release` | Read from the authenticated release. A reference carries the digest the pull checks, and a url carries the payload digest that authenticates the download |
| `declared` | A version a reviewer wrote in authored input, checked against nothing |
| `resolved` | A value the planner's own strategies produced, which the release does not vouch for |
| `override` | A version or a url a person supplied for this run |

A url with no payload digest behind it is unauthenticated, and a url a person supplies for an output the
release does not name by raw digest is recorded as an override. A component whose version and location come
from different kinds of source is refused, and so is a registry that pairs one output's version with another's
location.

A registry decides where a plan reads its values from, so the NVKE planner admits only the strategies that read
the release or the source tree it fetched. A published release is planned from the source it was built from, and
a tree named by the caller is accepted only for a local Run, which lists no sources.

### 6. The validator catalog is one executor of a plan, and the two share no responsibility

A plan and the validator catalog answer different questions, so neither does the other's work:

| Question | Owner | The other side |
|---|---|---|
| Which suites does a published release need, and what is each given? | This ADR: a plan | The catalog never reads a release, resolves components or enumerates targets |
| How is one suite run against one Run in one test environment? | ADR-24, the validator catalog | A plan never registers, runs or admits a suite |
| Does the test environment satisfy the suite's requirements? | ADR-24, the validator catalog, admits it | A plan only names the environment |
| What does a result mean? | ADR-24 §7 (validator catalog): lane none, a diagnostic, recorded as a `nvkr.dev/validation-result/v1` ValidationResult | A plan carries no result |

A ValidationResult records its verdict from the suite's process outcome until a registration declares a result
interpreter, so a suite that skips its tests and exits zero is recorded as passed (ADR-24 §7). A plan therefore
never reads a target having run as a target having been tested.

One executor implementation of a plan is the validator catalog. A target whose executor is `validators` carries
an ADR-24 suite ID, `{repository}/{suite-group}/{suite}` (ADR-24 §2, validator catalog), and its inputs and test environment. The
executor job hands them to `validators run`, and the validator catalog's loader (ADR-24) resolves the registration and admits it,
including its requirements against the test environment. The plan creates no registration and interprets none.
The other executor today, `nvke-e2e-gotest`, runs NVKE's suite directly.

`validators run` takes suite selections and one Run: an existing completed local attempt (`--run`) or a Definition,
Environment and attempt name that it builds first. It accepts no release reference, and it binds each suite's
inputs from the held Run, not from a plan. A plan made from a published release therefore has nothing to hand it
today. This depends on the validator catalog (ADR-24) binding a published release, whose hosted Run capture is a
later stage (ADR-24 §9 and its follow-ups). Until that exists, no planner emits `validators` targets.

The two inputs serve different callers. A local Run suits feedback before anything is published, on the machine
that built it. A published release suits anything that crosses machines or claims to test the bytes that ship,
because its signed publication binds every output's reference and digest and a pull by digest authenticates what
an executor fetches. A plan reads a release for that reason, and the catalog gaining a release binder is the fix
for the gap above. Giving the planner a second, Run-based input would duplicate that binder.

A target's `suite` identifies the suite and nothing more. Until a `validators` executor exists, the `nvke/e2e`
suite of `nvke-e2e-gotest` is an identifier owned by NVKE and unchecked by NVKR. The plan states that limit and
does not present the identifier as a registration.

### 7. The validator catalog (ADR-24) owns the rule for a test origin

ADR-24 §4 (validator catalog) decides that a test source is the source that built the named input's producer and never a branch, a
tag or a local checkout. This ADR applies the same rule to a published release. A target's test origin is the
repository, commit and tree hash of the source that built one of its components, read from the release's signed
build Plan, and a plan never takes one from the caller. A target has one origin, so tests from another
repository are another target. A plan for a local Run has none.

The two derivations (the validator catalog, ADR-24, from a local Run's Plan through factory and `sourcegit`, this one from a published
release's Plan) must follow one rule. The catalog's implementation records the origin as a repository, commit and tree
in each suite's result, and that is the reference this derivation matches. Sharing the implementation is one of the
follow-ups below.

### 8. Planning is a command of its own

Planning runs nothing, so it is not a mode of validation. The first implementation is `nvkr validate --plan`,
which turns `validate` into a different command: its flags are mode-specific, and it rejects the flags that
`validate` otherwise takes. That is an interim surface. A dedicated planning subcommand replaces it before
the plan schema is called stable. Planning shares no flag with the generic `validate`, and `validators run`
remains the one command that runs imported suites.

### 9. Output is deterministic and fails closed

The same release and inputs produce byte-identical output. A failure returns a coded error and writes nothing,
with the partial-write exceptions the operator reference records. Overlapping output destinations are refused
before the first write, and a canceled run prints and writes nothing.

### 10. Planning has neither scheduling nor membership authority

This ADR decides what a plan describes. It decides nothing about when a job runs or on which runner. ADR-21 (generated
workflows) owns them, and ADR-16 (release gates) and ADR-20 (artifact publication) own authentication of artifact
membership. A plan supplies no
workflow capability, no runner or credential and no release authority.

### 11. Three schemas, and where each is documented

This ADR introduces three schemas. It records the decisions about them. The field-level reference lives in the
operator reference, so the two do not drift.

| Schema | What it is | Rules |
|---|---|---|
| `nvkr.dev/validation-plan/v1` | The plan `validate --plan` emits: `schemaVersion`, `qualificationAuthority`, the `release` reference and the sorted `targets` | `qualificationAuthority` is always `none`, and a reader refuses any other `schemaVersion`. It has no digest family of its own |
| `nvkr.dev/validation-planners/v1` | The `config.yaml` of a planners directory, kind `ValidationPlanners`: a list of entries, each pairing a built-in planner `name` with the `executor` that runs its targets and the planner's own `config` file | One to 16 entries and at most 1 MiB. Strictly decoded: unknown fields, duplicate keys, YAML aliases, anchors, merge keys and more than one document are refused. Each `config` path stays inside the planners directory |
| `nvkr.planner-plan/v1` | A frozen digest family (ADR-01, canonical serialization and digest addressing) for a planner's own plan, written beside the validation plan and named by each target's `source.planDigest` | The digest is recomputed from the canonical value and is not a hash of the file's bytes. It is a descriptive record in lane none, never signed or attached |

Readers dispatch on the exact `apiVersion` and `kind`, as ADR-24 (validator catalog) §2 does for its registrations.
A change to what a field means, or to what an origin vouches for, is a new schema version. A new optional field
that no executor needs to read is not.

The operator reference, [external-test-output-contract.md](../external-test-output-contract.md), documents, with
the implementation, the command, the plan's fields and origins, the partial-write behavior and the planners directory. `CONTEXT.md` defines
the terms: validation plan, target, planner and executor. ADR-01 records the digest family. This ADR does not repeat
the field tables, and the reference is the document to update when a field is added.

## Boundaries

| Boundary | Owner | Limitation |
|---|---|---|
| Release authentication | ADR-16 (release gates) and ADR-20 (publication) | The fast route checks the root and the handoff only, so a plan is no membership evidence |
| Suite registration and execution | ADR-24 (validator catalog) | A plan names a suite and does not register or run it. The catalog is one executor of a plan and reads no release |
| Test source derivation | ADR-24 §4 (validator catalog) | Two derivations exist until they share an implementation |
| Job scheduling and runners | ADR-21 (generated workflows) | No generated job consumes a plan |
| NVKE strategy semantics | NVKE's `release` module | NVKR admits a closed set of strategies. The module is pinned at a commit until NVKE tags a release |

## Consequences

A hardware or end-to-end job reads one authenticated description of what to fetch and which source to check
out, in place of hand-written inputs. The cost is a new public schema, a planner registry and a command
surface that this ADR must keep honest. A plan is easy to mistake for qualification, so the lane statement and
the `none` authority are repeated at every surface that prints one.

## Alternatives considered

| Alternative | Decision |
|---|---|
| Add planning to ADR-24 (validator catalog) | Reject: ADR-24 scopes out CI scheduling and publication membership, and binds a completed local Run, not a published release |
| Plan through `validators run` | Reject: that command runs suites, and planning runs nothing |
| Hand-written job inputs | Reject: nothing authenticates them, and they drift from the release |
| An open planner plugin mechanism | Reject: a planner reads files and runs `git`, so a plugin would widen the trust surface |
| Verify every output's signature while planning | Reject: the full artifact check owns that, and a pull by digest authenticates the bytes an executor fetches |

## Acceptance and follow-ups

1. **Contract tests** for admission, determinism, fail-closed planning, the digest chain from the root to the
   handoff Plan, and the shipped planner over the retained receipt of a published release.
2. **A hosted job** plans a current release under the production policy, and a hardware job consumes the plan.
   Neither exists.
3. **Share the test-origin derivation** between the validator catalog (ADR-24) and the planner, so one package owns the rule.
   This waits for the catalog's `validators run` implementation to merge, since until then there is no stable
   implementation to share.
4. **A `validators` executor.** Once the validator catalog (ADR-24) can bind a published release, a planner emits
   `validators` targets that carry its suite IDs, and the executor job runs them through the catalog. `nvke/e2e` is registered
   there or retired.
5. **Replace `validate --plan`** with a dedicated subcommand before the schema is called stable.
6. **Snapshot the planner inputs** before acquiring a release, so the admitted configuration is the one that
   runs for every document and not only for `config.yaml`.
7. **Cancellation of NVKE's planner.** Its `Plan` takes no context, so the `git` commands its strategies start
   cannot be canceled. Request a context-taking `Plan` from NVKE.
8. **Pin a tagged NVKE module** and record in this ADR which side owns the strategy contract, once NVKE tags a
   `release` version.

Named validation, planning and NVKE owners must approve the schemas before maintained adoption.
