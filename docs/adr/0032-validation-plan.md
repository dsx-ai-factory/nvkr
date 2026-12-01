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

The purpose of a plan is to give hardware validation a path across many configurations. One published release is
tested on several streams, each a combination of infrastructure provider, GPU type, architecture and component
versions such as Kubernetes and Ubuntu. The plan lists a target for each combination to run and gives each target
the inputs for that combination.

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

The first built-in planner, `nvke-qualify`, reuses NVKE's qualification planner and does not reimplement it. It
links the `qualification` and `resolve` packages of NVKE's `release` module, which read NVKE's qualification,
policy and registry documents and select the streams. NVKR adds the resolver that reads its own release, and it
admits only a closed set of strategies (§5).

A planner may produce a plan in its own format. It is written beside the validation plan, and each target's
`source.planDigest` names its typed digest (`nvkr.planner-plan/v1`, a descriptive family this ADR defines).
The validation plan does not carry it.

### 5. Each component in a plan says who vouches for it

A component has an optional version, a digest-pinned registry `reference`, an https `url`, a `payloadDigest` and
an `origin`:

| Origin | Meaning |
|---|---|
| `release` | Read from the authenticated release. A reference carries the digest the pull checks, and a url carries the payload digest that authenticates the download |
| `declared` | A version a reviewer wrote in authored input, checked against nothing |
| `resolved` | A value the planner's own strategies produced, which the release does not vouch for |
| `override` | A version or a url a person supplied for this run |

The origin is a claim made by an unsigned plan, and a plan can be altered after it is written. A reader that treats
a value as authenticated checks it against the authenticated release itself and does not rely on the origin field.

A url with no payload digest behind it is unauthenticated, and a url a person supplies for an output the
release does not name by raw digest is recorded as an override. A component whose version and location come
from different kinds of source is refused, and so is a registry that pairs one output's version with another's
location.

A registry decides where a plan reads its values from, so the NVKE planner admits only the strategies that read
the release or the source tree it fetched. A published release is planned from the source it was built from, and
a tree named by the caller is accepted only for a local Run, which lists no sources.

### 6. The validator catalog is one executor of a plan

A target whose executor is `validators` carries an ADR-24 suite ID, `{repository}/{suite-group}/{suite}` (ADR-24 §2,
validator catalog), and its inputs and test environment. The executor job hands them to `validators run`, and the
validator catalog's loader (ADR-24) resolves the registration and admits it. The plan creates no registration and
interprets none, and it carries no result. The other executor today, `nvke-e2e-gotest`, runs NVKE's suite directly.

The model ADR-24 (validator catalog) decides for `validators run` takes suite selections and one local Run, existing
or built first. It is proposed and not on `main` (PR #593), where the command still runs only a `--profile`. Neither
route accepts a release reference, so a plan made from a published release has nothing to hand it today. No planner
emits `validators` targets until the validator catalog binds a published release (ADR-24 §9 and its follow-ups).

A target's `suite` identifies the suite and nothing more. Until a `validators` executor exists, the `nvke/e2e`
suite of `nvke-e2e-gotest` is an identifier owned by NVKE and unchecked by NVKR. The plan states that limit and
does not present the identifier as a registration.

### 7. A target's test origin comes from the release's signed build Plan

A test source is never a branch, a tag or a local checkout, the same rule as ADR-24 §4 (validator catalog). A
target's test origin is the repository, commit and tree hash of the source that built the component bound to the target's test-origin input,
read from the release's signed build Plan, and a plan never takes one from the caller. For a `validators` target
that input is the role the registration names in `testOrigin: {fromInput: ...}` (ADR-24 §2, validator catalog).
For another executor the planner's configuration names the component whose source supplies the tests. A planner
that finds no component bound to that input refuses to plan the target and never falls back to another
component's source. The signed build Plan records what built the release's bytes and says nothing about bytes a
person supplied, so a planner also refuses to plan a target whose test-origin component carries the `override`
origin (§5). A target has one origin, so tests from another
repository are another target. A plan for a local Run has none.

### 8. Planning is a command of its own

Planning runs nothing, so it is not a mode of validation. The command is `nvkr release validation-plan`, a
subcommand of the `release` group beside `browse`, `diff`, `export`, `pull`, `inspect` and `verify`, because a plan
describes a published release and takes that release's reference. It shares no flag with the generic `validate`,
and `validators run` remains the one command that runs imported suites.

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
| `nvkr.dev/validation-plan/v1` | The plan `release validation-plan` emits: `schemaVersion`, `qualificationAuthority`, the `release` reference and the sorted `targets` | `qualificationAuthority` is always `none`, and a reader refuses any other `schemaVersion`. It has no digest family of its own |
| `nvkr.dev/validation-planners/v1` | The `config.yaml` of a planners directory, kind `ValidationPlanners`: a list of entries, each pairing a built-in planner `name` with the `executor` that runs its targets and the planner's own `config` file | One to 16 entries and at most 1 MiB. Strictly decoded: unknown fields, duplicate keys, YAML aliases, anchors, merge keys and more than one document are refused. Each `config` path stays inside the planners directory |
| `nvkr.planner-plan/v1` | A digest family this ADR defines, using ADR-01's family-tag rule (canonical serialization and digest addressing), for a planner's own plan, written beside the validation plan and named by each target's `source.planDigest` | The digest is recomputed from the canonical value and is not a hash of the file's bytes. It is a descriptive record in lane none, never signed or attached |

A reader of the plan dispatches on its exact `schemaVersion` and refuses any other. A reader of a planners
directory dispatches on the exact `apiVersion` and `kind`, as ADR-24 (validator catalog) §2 does for its
registrations.
A change to what a field means, or to what an origin vouches for, is a new schema version. A new optional field
that no executor needs to read is not.

The operator reference, [external-test-output-contract.md](../external-test-output-contract.md), documents, with
the implementation, the command, the plan's fields and origins, the partial-write behavior and the planners directory. `CONTEXT.md` defines
the terms: validation plan, target, planner and executor. Registering the digest family in ADR-01's family table is a follow-up. This ADR does not repeat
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

A hardware or end-to-end job reads one description of what to fetch and which source to check out, in place of
hand-written inputs. The plan is unsigned. Its release-derived values are authenticated through the release, and
every other value carries the origin that says who vouches for it (§5). The cost is a new public schema, a planner registry and a command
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
5. **Snapshot the planner inputs** before acquiring a release, so the admitted configuration is the one that
   runs for every document and not only for `config.yaml`.
6. **Cancellation of NVKE's planner.** Its `Plan` takes no context, so the `git` commands its strategies start
   cannot be canceled. Request a context-taking `Plan` from NVKE.
7. **Pin a tagged NVKE module** and record in this ADR which side owns the strategy contract, once NVKE tags a
   `release` version.
8. **Register the `nvkr.planner-plan` family** in ADR-01's family table, so the tag is reserved where the other
   digest families are.

Named validation, planning and NVKE owners must approve the schemas before maintained adoption.
