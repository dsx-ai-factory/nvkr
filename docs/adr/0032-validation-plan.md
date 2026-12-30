# ADR-32 — Validation plan for a published release

- **Decision status:** Proposed (pending named-decider ratification)
- **Implementation maturity:** The release reader, the plan, the planner registry, the `nvke-qualify` planner and
  its child-process isolation are implemented. No executor or workflow consumes a plan.
- **Acceptance-test maturity:** None claimed. The code is contract-tested against fixtures and a retained receipt of
  one published release, which predates tag versions, test origins and the source tree fetch. The SBOM-based reader
  has never run against a published release. No node image was fetched from its planned CDN URL, and no hosted job has
  planned a release. The child-process bound is contract-tested on Unix only.
- **Deciders:** njhensley (proposed)
- **Index:** ADR-32 in the consolidated NVKR ADR set.
- **Relates to:** ADR-01 (canonical serialization and digest addressing), ADR-03 (coded errors and exit codes),
  ADR-13 (supply-chain evidence), ADR-16 (release gates), ADR-17 (CLI, SDK and package topology), ADR-18 (pipeline IR
  and CI adapter emission), ADR-20 (artifact publication and target configuration), ADR-21 (generated pipeline maintenance), ADR-23 (upstream artifact
  behavioral validation), ADR-24 (imported validator catalog), ADR-35 (validation results index),
  ADR-36 (Run and Release provenance description).
- **Scope:** Describing what to validate for one authenticated published release, as a list of targets that
  independent workflow jobs can run. It does not run a target, schedule a job, authenticate release membership or
  decide that a release passes. Planning for a local Run is not part of this decision.

## Context

NVKE's hardware end-to-end suite needs the NVKR-built artifacts of a release resolved into the inputs it runs
on: component versions, registry references, download locations, and the source its tests are checked
out from. Those inputs are hand-written today, so nothing authenticates them and they can drift from the release
under test.

[ADR-24: imported validator catalog](0024-imported-validator-catalog.md) decides how NVKR runs imported suites against a completed local Run.
It excludes CI scheduling and authenticated publication membership from its scope. Deciding which jobs a
published release needs, and what each job is given, is both of those, so no accepted decision covers it. That
decision is needed before the plan schema, the planner registry and the command that emits them become a de
facto contract.

This ADR does not overlap the validator catalog and does not replace it. ADR-24 (validator catalog) decides how one suite runs
against one completed Run in one test environment. This ADR decides which suites a published release needs and
what each is given. The validator catalog is one of the executors a plan can name (§7).

ADR-16 §6 (release gates) already gives `validate` an authenticated route from publication roots to test inputs.
It authenticates each root and its producing Run, then exports selected executable members and runs a profile's
checks in the same invocation, against one existing cluster named by a kubeconfig. A profile has no streams, no
per-target inputs for a job on another machine and no test source derived from the build, and it supports only the
`kube-conformance` suite today, so it does not fit this need. ADR-16 §6 and ADR-18 §3 (pipeline IR and CI adapter emission) also place
NVKE's end-to-end adapter outside the product lifecycle, as downstream CI test infrastructure. Section 1 decides
what this ADR changes about that line.

## Decision

### 1. The product resolves a release into inputs, and CI still runs the suites

This ADR moves one part of that line into the product: resolving a published release into the inputs of such a
suite, as a plan. Running the suite stays downstream CI, outside the product lifecycle, until an executor in the
validator catalog (§7) replaces it. ADR-18 §3 records the runner and trust constraints of the repository's nightly
adapter. The hardware workflow that consumes a plan is downstream CI whose runner and trust constraints ADR-18 does
not record yet (follow-up 9).

The passive boundary of ADR-16 §6 is unchanged. A plan runs no suite, issues no receipt and manufactures no
conformance evidence (§2).

### 2. A plan describes. It does not validate

The purpose of a plan is to give hardware validation a path across many configurations. One published release is
tested on several streams, each a combination of infrastructure provider, GPU type, architecture and component
versions such as Kubernetes and Ubuntu. The plan lists a target for each combination to run and gives each target
the inputs for that combination.

A validation plan (`nvkr.dev/validation-plan/v1`) is a list of targets sorted by id. Each target names the
executor that runs it and the inputs that executor takes. The plan carries `qualificationAuthority: "none"`.
It issues no receipt, signs nothing and gates no release. Section 3 authenticates the root, not the build Plan.
Producing a plan runs no suite and no executor, and it establishes neither that a target
passes nor that its inputs exist where an executor will look.

The lane is **none (descriptive)**, the same lane ADR-24 §7 (validator catalog) assigns validator results. A plan is never evidence
for ADR-13 (supply-chain evidence) or ADR-16 (release gates) and cannot authorize signing or promotion.

### 3. Read a published release by the fast route

Today's `ReadReleaseBuild` route accepts a GitHub hosted producer policy and refuses Tekton. It reads
a published release without downloading or verifying each output. It verifies the release
root's signature under the qualification policy's producer identity and issuer, reads the build Plan's digest
(`planDigest`) and the outputs from the metadata that root binds, and reads each output's sources from the
per-component SBOMs that the same root binds to that output by digest.

Two parts stay separate. The outputs the verified root lists give each reference, digest, raw payload digest and
components. The SBOMs give, for each output, the source each of its from-source components was built from. Each
records its repository (`nvkr:repo`), exact git tag (`nvkr:tag`, module prefix included), commit (`nvkr:commit`)
and tree hash (`nvkr:treeHash`). Component references and payload digests come only from the signed metadata, and
source tags, commits and tree hashes come only from the SBOMs the root binds. The route verifies no per-output
signature or evidence bundle, and it does not verify an SBOM's attestation. The root's signature covers the SBOM
digests, so the SBOM bytes are the ones the producer published, and what they say is the producer's own claim,
not an independent observation. The root binds every output's reference and digest, so an executor that pulls by
digest gets the bytes the plan names. The full artifact check of ADR-16 (release gates) remains the authority for
membership.

A source is kept for the output and platform whose SBOM names it. The same component can resolve to another
source in a sibling output, such as a variant that overlays a different pin, and in another platform child of one
image index, so sources are never merged across outputs or platforms. A component's SBOM appears once for each
evidence stage, and the stages of one output, platform and component must agree, including on whether the
component was built from a source at all. One stage is exempt: the packaging stage of a bundle or Helm bundle
output describes the packaged files and records no source, while the output's source-build stage records the
source of the archive it was built from (ADR-25). That silence is accepted only when the source comes from the
source-build stage, and no other stage may record none beside a source. The reading fails closed when a
from-source SBOM lacks any of the four properties, which is how a release built before SBOMs recorded the tag
presents, when an SBOM is bound to an output the release does not list, and when two stages of one component
disagree beyond that exemption.

The reading is split by ownership. `lifecycle` authenticates the root and returns the outputs the root lists, each
with its sources read from its SBOMs. Planning groups and orders them as it needs. The reading is an in-process
value that no command prints, so this decision adds no schema for it. Planning takes the release reference and
calls `lifecycle` itself, so a `release` origin (§6) means the value `lifecycle` returned for that reference and
nothing a caller assembled.

Under [ADR-36](0036-run-and-release-provenance-description.md) (proposed), lifecycle checks the signed
root's provenance and SBOM membership before returning producer claims. Planning selects the exact output,
native platform and component through that lookup. Conflicting claims fail the read. The read does not
compare aggregate entries with output-local roots; ADR-36 §3 states that limit, and Release execution
performs that re-check before staging. Planning still
derives `version` from the source tag (§6), so the read also compares tags. The description's source tag
for an output, native platform and component must equal the `nvkr:tag` of every root-bound SBOM stage
for the same triple, and both must be present or both absent. A mismatch fails the read with
`verify-failed` even when repository, commit and tree agree. The check needs no payload fetch. Its
contract test must cover matching revisions with different tags (ADR-36 follow-up 2). Older roots keep
the SBOM rules above. Refuse a target that requires an absent member or named stamp. Never substitute a
source tag for a rendered stamp or fetch the build Plan from CI. Its digest is only an audit link.

### 4. Targets name an executor and carry everything it needs

A target's inputs are the suite, the test environment and its capabilities, the test parameters, a test origin
and the components. Every component is fully resolved. An executor need not repeat planning, but a future
`validators` job must open the pinned release and verify the artifacts under policy before staging (ADR-36 §3).
An executor is a workflow job. NVKR records only which executor names exist and which inputs each
requires, and refuses a target that lacks one.

A plan is used only inside the workflow run that generated it. It is never stored or committed, so the release
check and the pulls happen in one trust domain. A stored plan is only as trustworthy as where it is stored.
Passing the plan between the jobs of that same workflow run, for example as a run artifact, stays inside the run.

An executor name is admitted only when a planner produces it. Today that is `nvke-e2e-gotest`. The validator
catalog (ADR-24) is the intended second executor, under the name `validators`. It is added with the planner that
emits its targets, and not before.

### 5. Planners are a closed set that NVKR owns

Planners are compiled into `nvkr`. There is no plugin mechanism. A planners directory
(`nvkr.dev/validation-planners/v1`) pairs each built-in planner with the executor that runs its targets and the
planner's own configuration. Every document in the directory, the planner configuration and each planner's own files, is read once
through a root that refuses escapes, snapshotted, strictly decoded and admitted before any release is acquired,
so the configuration that runs is the one that was admitted. The admission keeps the values and the planner
implementations it admitted, and a plan is built from those and never from a registry passed in again. A planner
rejects a variable it does not take and owns the form of its values.

Semantic admission of a planner's own files and values is the optional `Admitter` hook. A planner without it gets
the shape and size checks that every file gets, and its files and values can reach the release reader unexamined.
A planner that takes configuration or values therefore implements `Admitter`, and the first built-in planner does.

The first built-in planner, `nvke-qualify`, reuses NVKE's qualification planner and does not reimplement it. It
links the `qualification` and `resolve` packages of NVKE's `release` module, which read NVKE's qualification,
policy and registry documents and select the streams. NVKR adds the resolver that reads its own release, and it
admits only a closed set of strategies (§6). Linking the module is decided in §13.

A planner may produce a plan in its own format. It is written beside the validation plan, and each target's
`source.plannerPlanDigest` names its typed digest (`nvkr.planner-plan/v1`, a descriptive family this ADR defines).
The validation plan does not carry it.

### 6. Each component in a plan says who vouches for it

A component has an optional version, a registry `reference`, an https `url`, a `payloadDigest` and an `origin`. The
reference of a `release` component is digest-pinned. A reference of another origin is carried as given, is not
required to be digest-pinned, and is not vouched for:

| Origin | Meaning |
|---|---|
| `release` | Read from the authenticated release. A reference carries the digest the pull checks, and a url carries the payload digest that authenticates the download |
| `declared` | A version a reviewer wrote in authored input, checked against nothing |
| `resolved` | A value the planner's own strategies produced, which the release does not vouch for |
| `override` | A version or a url a person supplied for this run |

The origin is a claim made by the plan, which is unsigned. It is meaningful because the plan is used only in the
run that generated it (§4).

ADR-36 preserves the meaning of `version` for existing targets. For a source-built release component,
`nvke-qualify` uses the source tag without its module prefix (`cli/v0.23.0` becomes `v0.23.0`).
A target that needs a rendered stamp names it separately through its input registration (ADR-24 §1).
It cannot use the plan's `version` as proof of that stamp.

A url with no payload digest behind it is unauthenticated, and a url a person supplies for an output the
release does not name by raw digest is recorded as an override. A url a person supplies for an output the release
does name by raw digest keeps the `release` origin, because that digest authenticates the bytes from any location.
Apart from that case, a component whose version and location come from different kinds of source is refused, and
so is a registry that pairs one output's version with another's location.

A registry decides where a plan reads its values from, so the NVKE planner admits only the strategies that read
the release or the source tree it fetched. A published release is planned from the source it was built from, and
a tree named by the caller is not accepted. Package locks are read at the commit the node images were built from. When
that is another commit of the tree's own repository, the planner fetches it into the same directory and verifies its
tree hash. A node image from another repository, or node images at different commits, fail the plan before any fetch.

### 7. The validator catalog is one executor of a plan

A target whose executor is `validators` carries an ADR-24 suite ID, `{repository}/{suite-group}/{suite}` (ADR-24 §2,
validator catalog), and its inputs and test environment. The executor job hands them to `validators run`, and the
validator catalog's loader (ADR-24) resolves the registration and admits it. The plan creates no registration and
interprets none, and it carries no result. The other executor today, `nvke-e2e-gotest`, runs NVKE's suite directly.

`validators run`, as ADR-24 (validator catalog) decides, takes suite selections and one local Run, existing or built
first. It accepts no release reference, so a plan made from a published release has nothing to hand it today. No planner
emits `validators` targets until the validator catalog binds a published release (ADR-24 §9 and its follow-ups).

A target's `suite` identifies the suite and nothing more. Until a `validators` executor exists, the `nvke/e2e`
suite of `nvke-e2e-gotest` is an identifier owned by NVKE and unchecked by NVKR. The plan states that limit and
does not present the identifier as a registration.

### 8. A target's test origin is its selected producer's revision

A test source is never a branch, a tag or a local checkout, the same rule as ADR-24 §4 (validator catalog). A
target's test origin is the repository, commit and tree hash of the source that built the component bound to the target's test-origin input,
read through lifecycle (§3), never from the caller or a release-wide union of sources. For a `validators` target
that input is the role the registration names in `testOrigin: {fromInput: ...}` (ADR-24 §2, validator catalog).
For another executor the planner's configuration names the component whose source supplies the tests. A planner
that finds no component bound to that input refuses to plan the target and never falls back to another
component's source. The release describes what built its own bytes and says nothing about bytes a
person supplied, so a planner also refuses to plan a target whose test-origin component carries the `override`
origin (§6). A target has one origin, so tests from another
repository are another target.

The rule above is the proposed ADR-36 binding and is not enforced today. The current check (follow-up 10)
is broader. For a component named by reference or payload digest, it accepts any source of that output,
so it can accept a sibling component's revision when the output records sources at different commits.
For a version-only component, it accepts a source of any output that records the version. For an origin
that names no release component, it accepts any source the release records. Follow-ups 3 and 11 close
these gaps once ADR-36 readers exist. Until then a plan's test origin is a source the release records,
not necessarily one of the selected component.

### 9. Planning is a command of its own

Planning runs nothing, so it is not a mode of validation. The command is `nvkr release validation-plan`, a
subcommand of the `release` group beside `browse`, `diff`, `export`, `pull`, `inspect` and `verify`, because a plan
describes a published release and takes that release's reference. It shares no flag with the generic `validate`,
and `validators run` remains the one command that runs imported suites.

### 10. Output is deterministic and fails closed

The same release and inputs produce byte-identical output. A failure returns a coded error and writes nothing,
with three exceptions. The planner plans are written before the plan, so a failure while writing the plan leaves
them behind. A short write to standard output can leave a prefix of the plan. A file is written by a rename, so a
failure after the rename leaves that file. Overlapping output destinations are refused before the first write,
and cancellation is honored until the first file is written. After that, the exceptions above apply.

### 11. Planning has neither scheduling nor membership authority

This ADR decides what a plan describes. It decides nothing about when a job runs or on which runner. ADR-18 (pipeline IR and CI adapter emission) owns
runners and their trust constraints, ADR-21 (generated pipeline maintenance) owns generated workflows, and ADR-16
(release gates) and ADR-20 (artifact publication) own authentication of artifact membership. A plan supplies no
workflow capability, no runner or credential and no release authority.

### 12. Three schemas, and where each is documented

This ADR introduces three schemas. It records the decisions about them. The field-level reference lives in the
operator reference, so the two do not drift.

| Schema | What it is | Rules |
|---|---|---|
| `nvkr.dev/validation-plan/v1` | The plan `release validation-plan` emits: `schemaVersion`, `qualificationAuthority`, the `release` reference and the sorted `targets` | `qualificationAuthority` is always `none`, and a reader refuses any other `schemaVersion`. It has no digest family of its own |
| `nvkr.dev/validation-planners/v1` | The `config.yaml` of a planners directory, kind `ValidationPlanners`: a list of entries, each pairing a built-in planner `name` with the `executor` that runs its targets and the planner's own `config` file | One to 16 entries and at most 1 MiB. Strictly decoded: unknown fields, duplicate keys, YAML aliases, anchors, merge keys and more than one document are refused. Each `config` path stays inside the planners directory |
| `nvkr.planner-plan/v1` | A digest family this ADR defines, using ADR-01's family-tag rule (canonical serialization and digest addressing), for a planner's own plan, written beside the validation plan and named by each target's `source.plannerPlanDigest` | The digest is recomputed from the canonical value and is not a hash of the file's bytes. It is a descriptive record in lane none, never signed or attached |

A reader of the plan dispatches on its exact `schemaVersion` and refuses any other. A reader of a planners
directory dispatches on the exact `apiVersion` and `kind`, as ADR-24 (validator catalog) §2 does for its
registrations.
A change to what a field means, or to what an origin vouches for, is a new schema version. A new optional field
that no executor needs to read is not.

The operator reference, [external-test-output-contract.md](../external-test-output-contract.md), documents, with
the implementation, the command, the plan's fields and origins, the partial-write behavior and the planners directory. `CONTEXT.md` gains
the terms validation plan, target, planner and executor with the implementation. Registering the digest family in ADR-01's family table is a follow-up. This ADR does not repeat
the field tables, and the reference is the document to update when a field is added.

### 13. Linking NVKE's release module is an accepted dependency

`nvkr` requires NVKE's `release` module and links its `qualification` and `resolve` packages, pinned at a commit
until NVKE tags a `release` version. This ties the product to its first customer's code at build time, so three
consequences are part of the decision:

- **Dependency selection.** Go's minimum version selection raises NVKR's own requirements to NVKE's. The first
  implementation moves `cloud.google.com/go/storage`, `google.golang.org/api` and other requirements in NVKR's
  `go.mod`. NVKE's dependency choices therefore change NVKR's vulnerability surface and notices, and moving the pin
  is a dependency review.
- **Cancellation.** NVKE's `Plan` takes no context and its strategies start `git`. NVKR owns every child process
  through stop and join. Until NVKE takes a context, NVKR runs the planner in a child process. When the command is
  canceled or a timeout passes, NVKR stops the child and every process it started, the `git` commands included, as a
  process group through the repository's owned-command runner. The runner sends SIGTERM when the stop begins and
  waits a grace period for the child to exit and its pipes to close. It then sends SIGTERM again, and SIGKILL after
  another grace period, and waits one more for the group to be gone, so a process that outlasts that wait is not
  reported.
  The child reads the private snapshot of §5 and never the original directory, and the parent strictly decodes the child's answer. The child starts with a closed
  environment and removes its `GIT_*` variables before NVKE runs, because NVKE starts `git` with the process
  environment and Git honors `GIT_DIR` and its relatives ahead of the directory a command runs in. Its temporary
  directory is made by the parent and removed when the call ends, because a stopped child cannot remove the source
  tree it fetched. A canceled run is subject to the
  exceptions of §10.
- **Scope of the pattern.** ADR-24 (validator catalog) rejects a typed Go adapter per upstream interface. A planner
  is a different seam, but it shares the cost that each one is Go code in `nvkr`. That is why §5 keeps the set
  closed and owned by NVKR.

The alternative is to build NVKE's `qualify` planner as a pinned catalog tool output and run it as a held
executable, as ADR-16 §6 does for tools. NVKR would then keep its own module graph.
It is not chosen because the resolver that reads NVKR's own release must run inside the planner, and NVKE's
`qualify` command selects its resolvers from a closed set in its own `main` package, so it cannot read an NVKR
release. NVKE's `qualify plan --overrides` already takes name=value pairs, but they are person overrides with no
digest, which §8 refuses for a test origin, so they cannot stand in for values read from a release. If NVKE lets a
caller supply resolvers, this choice is worth revisiting.

## Boundaries

| Boundary | Owner | Limitation |
|---|---|---|
| Release authentication | ADR-16 (release gates) and ADR-20 (publication) | The fast route checks the root only and reads the SBOMs it binds, so a plan is no membership evidence |
| Suite registration and execution | ADR-24 (validator catalog) | A plan names a suite and does not register or run it. The catalog cannot bind a release today. |
| Test source derivation | ADR-24 §4 and ADR-36 (proposed) | Today Release planning reads root-bound SBOMs through lifecycle and catalog binding reads the Plan through factory. ADR-36 proposes that both use lifecycle's producer lookup. |
| Job scheduling and runners | ADR-18 (pipeline IR and CI adapter emission) and ADR-21 (generated pipeline maintenance) | No generated job consumes a plan |
| Downstream NVKE E2E adapter | ADR-16 §6 (release gates) and ADR-18 §3 (pipeline IR and CI adapter emission) | Stays downstream CI, outside the product lifecycle, until a validator catalog executor replaces it. The hardware workflow that consumes a plan has runner and trust constraints that ADR-18 §3 does not record yet |
| SBOM source properties | ADR-13 (supply-chain evidence) | The current reader requires `nvkr:tag` for each source. It identifies a label, not a rendered version stamp. |
| Results of a target | The target's executor | ADR-24 (validator catalog) defines ValidationResult, and ADR-35 (proposed) lets each executor report one and publishes it to the ADR-31 TestGrid index |
| NVKE strategy semantics | NVKE's `release` module | NVKR admits a closed set of strategies. The module is pinned at a commit until NVKE tags a release |

## Consequences

A hardware or end-to-end job reads one description of what to fetch and which source to check out, in place of
hand-written inputs. The plan is unsigned and is used only inside the run that generated it (§4). Its
release-derived values are read from the authenticated release at plan time, and every other value carries the
origin that says who vouches for it (§6). The costs are a new public schema, a planner registry, a command surface
and a dependency on NVKE's module (§13) that this ADR must keep honest. The current reader cannot plan
releases built before SBOMs recorded the tag of each source. Missing required facts need a new publication.
A plan is easy to mistake for qualification, so the lane statement and
the `none` authority are repeated at every surface that prints one.

## Alternatives considered

| Alternative | Decision |
|---|---|
| Add planning to ADR-24 (validator catalog) | Reject: ADR-24 scopes out CI scheduling and publication membership, and binds a completed local Run, not a published release |
| Plan through `validators run` | Reject: that command runs suites, and planning runs nothing |
| Hand-written job inputs | Reject: nothing authenticates them, and they drift from the release |
| An open planner plugin mechanism | Reject: a planner reads files and runs `git`, so a plugin would widen the trust surface |
| Verify every output's signature while planning | Reject: the full artifact check owns that. The root binds every output's digest, and the plan stays in the run that checked the root |
| Reuse the `validate` route of ADR-16 §6 (authenticated publication roots and exported executables) | Reject: it runs a profile's checks against one existing cluster in the invoking process. A profile has no streams, no per-target inputs for a job on another machine and no test source derived from the build |
| Run NVKE's `qualify` planner as a pinned catalog executable | Reject for now: see §13 |
| Read the sources from the producing Run's handoff Plan | Reject: the handoff is a CI artifact that expires after seven days, and a release from the development Environment or from legacy aggregate publication has none, so an older release could not be planned |
| Publish the build Plan or its source list with the release | Reject: root-bound SBOMs already identify sources. ADR-36 proposes a description that also binds named stamps and members. |
| Read sources from per-output SLSA attestations | Reject: planning would require attestation verification, and ADR-09 lists source commits and trees there but no version tag |

## Acceptance and follow-ups

1. **Contract tests** for admission, determinism, fail-closed planning, the digest chain from the root to each
   output's SBOMs, and the shipped planner over the retained receipt of a published release.
2. **A hosted job** plans a current release under the production policy, and a hardware job consumes the plan.
   The hardware job generates the plan inside its own run, as §4 requires, and does not read a committed one.
   Neither exists.
3. **Share the test-origin rule.** The catalog and planner use the same validation rule to select the
   `testOrigin` input. Once ADR-36 publication and readers exist, both use lifecycle's producer lookup.
   The broader source matches in today's checks (follow-ups 10 and 11) cannot establish that binding.
4. **A `validators` executor.** Once the validator catalog (ADR-24) can bind a published release, a planner emits
   `validators` targets that carry its suite IDs, and the executor job runs them through the catalog. `nvke/e2e` is registered
   there or retired.
5. **Context in NVKE's planner.** Its `Plan` takes no context. Request a context-taking `Plan` from NVKE, which
   lifts the child-process bound of §13.
6. **Pin a tagged NVKE module** and record in this ADR which side owns the strategy contract, once NVKE tags a
   `release` version.
7. **Register the `nvkr.planner-plan` family** in ADR-01's family table, so the tag is reserved where the other
   digest families are.
8. **ADR-17 and owning packages.** Add `release validation-plan` to ADR-17's `release` command list, and name
   `lifecycle` (authenticating a release and reading its outputs and their sources) and `validationplan` (grouping sources and
   planning) as the owning packages.
9. **Runner and trust constraints of the hardware workflow.** Record in ADR-18 §3 the runner and trust constraints
   of the workflow that consumes a plan, which that section does not describe today.
10. **Release-origin values are checked against the release.** `Build` compares each component marked `release` with the
    authenticated output it names. The reference or payload digest must match exactly one output of the release. The
    component's payload digest must be that output's, and a component that leaves it out is refused when the output
    records one. The version must be one that the output's sources record. A component with no reference and no
    payload digest must still carry a version that some output or source of the release records. A URL stays allowed
    because the output's payload digest is what authenticates it. A test origin repository carries no credentials. A
    value is read as a URL when it contains `://` or starts with two slashes. It must parse, be hierarchical, name a
    host, where a port alone is not one, unless it is a `file` URL, and have no userinfo, query or fragment. A value
    that starts with three slashes is a local path and is not read as a URL, so a `?` or `#` in it is part of the
    path, as in `/tmp/repo?version`. An scp-style address such as `host:path` has no `://`, so it is never read as a
    URL. A URL carries no userinfo at all, including the user `git`, while the scp form below accepts
    `git@host:path`, the form Git hosts publish. A Git remote-helper address,
    `<transport>::<address>`, is refused whatever its address holds, because the helper and not NVKR reads the address.
    A value with no scheme is a local path or, when a colon appears in its first slash-delimited segment, an scp-style
    address, `[user@]host:path`, whose user, when it names one, is `git` and which has no query or fragment. An scp-style
    address with no user whose pathname holds both an at sign and a colon, such as `host:a@b:c`, is refused, because
    it is shaped like userinfo with a password. The
    origin must match a source the release records by repository, commit
    and tree hash, with the repository compared in its canonical spelling, and by tag only when the origin supplies
    one, because the tag informs and does not pin. An origin that names no release component, or a component of
    another origin, is still compared with every source the release records, though not bound to that component, and
    one that names a component whose value was supplied for the run is refused. When the origin names a release
    component, it must match a source of the output that component's reference or payload digest names, or, for a
    component with only a version, a source of the outputs or the release that record that version. When those
    sources differ the version names no single source, and the origin is refused with a message that says so. The
    message asks for the output's reference when an output that records the version carries sources, and says the
    release's own sources conflict when none does. A named component that names none of these has no source, so
    the origin is refused. `TestBuildHoldsReleaseValuesToTheOutputsTheyName` covers a swapped digest, an omitted
    digest, a swapped version, an unrecorded version, an unknown reference, an unknown digest, a test origin of
    another commit, repository or output, a test origin that carries credentials, a query, a fragment, an unparseable
    URL or an scp-style user, and a version recorded for sources that differ in repository, tree or release-level
    source. `TestRepoCredentialProblem` covers the accepted and refused repository forms.
11. **Require the checkout input of the end-to-end executor.** The executor's required inputs do not include
    `testOrigin`. A supplied origin is checked for shape and component membership, and against the release. For a
    release component it is checked against the sources of that component's output (follow-up 10). For a component
    of another origin, or none, it is compared with every source the release records and not bound to the component,
    and an override component is refused. Before the executor is enabled, require the input and check its
    repository, commit and tree hash against the selected component's recorded source, and say which checks belong
    to planner resolution and which to standalone shape validation.

Named validation, planning and NVKE owners must approve the schemas before maintained adoption.
