# ADR-21 — Generated-pipeline maintenance & lifecycle

- **Decision status:** Accepted (2026-11-14); Phase 2 storage and merge-queue decision accepted
  by njhensley (2026-12-04). GitLab extension below proposed for maintainer review.
- **Implementation maturity:** Implementation and test evidence do not
  constitute governance ratification.
- **Acceptance-test maturity:** Green unit tests alone do not
  establish end-to-end conformance.
- **Deciders:** njhensley
- **Index:** ADR-21 in the consolidated NVKR ADR set (added to close the day-2 pipeline-maintenance gap).
- **Relates to:** ADR-18 (what is emitted / the runner), ADR-11 (catalog producer overlays), ADR-07
  (runner/profile digest, re-sign), ADR-22 (the pin/lock contract a bump edits), ADR-01 (canonical codec +
  digest provenance), ADR-17 (CLI verbs), ADR-20 (publish phase).
- **Satisfies:** FR-05 (CI portability), FR-21 (standard, replaceable interfaces); supports FR-20 (coded
  errors — the `pipeline-drift` code registers in ADR-03).

## Context

ADR-18 fixes *what* an emitted pipeline is: one IR, provider adapters, and a from-source `nvkr-exec` executing
each node. It does not fix the **lifecycle of those files after they land in an operator's repository**. That is
the day-2 story: a generated pipeline goes stale when pins move, someone hand-edits it, the operator wants a
newer tool, or the operator needs an org-specific step. A stress-test of that journey found no drift gate, no
sanctioned customization seam, no home for the runner/tool upgrade, and an ambiguous owner for "the CI files."
This ADR fixes maintenance.

## Decision

### 1. The emitted pipeline is a generated artifact, not an owned scaffold

`run generate` is the normal owner of committed workflows, generated local actions, complete plans and
manifests. Every owned file regenerates byte-for-byte from exact Definition, Environment, catalog pins, generator version and
engine. Drift checks repeat the recorded Definition and Environment inputs without substituting a different
catalog, path or engine. Definition v5 outputs select exact producers directly, with either a native `platform`
or an OCI aggregate `platforms` set. The v5 Plan/artifact graph embeds one producer graph per native build target: a native
output has one target keyed by output name, while an aggregate derives a target for each required platform
and one image-index packaging node that joins every member's exact result and evidence. Run/Release v4
records retain the required aggregate output and its native membership. Separate per-build graph files are retired through
the previous manifest; hosted operations execute the exact complete Plan. The former recipe selection and catalog criteria
workflow are removed. Cluster-composition files and nodes are also removed; regeneration retires former
owned members through the same prior-manifest checks described below. Changed graph/plan and lifecycle records use their new schema majors; old records
cannot be relabeled into current identities.

The proposed GitLab extension requires maintainer review; the existing ADR acceptance does not ratify it.
GitLab uses the fixed `.gitlab/nvkr-run/` namespace containing `pipeline.yml`, canonical `plan.json` and
`manifest.json`. The manifest binds the complete generated payload inventory and is written last through
the same owned-file writer, drift and retirement rules. The repository root `.gitlab-ci.yml` remains
operator-owned and is never generated, adopted or retired by that writer. Execution requires that root to
contain only one local include naming `.gitlab/nvkr-run/pipeline.yml`; extra root jobs, variables, includes
and replacement policy are not customization seams. The provider project must select its default root CI
configuration. Generated GitLab namespace paths are not authored and cannot be replaced with GitHub layouts.
The generated include's intrinsic Docker-helper umask switch, fresh-clone strategy and token-free Git URL
flag apply before every job's source checkout (ADR-18). Its workflow rules mirror the authored ref/source
selection and protected-publication requirement; they end with refusal, not a catch-all allow rule. Fresh job-owned source checkout avoids incompatible regular-file modes
retained by fetch in reused Runner storage; the switch prevents the standard helper from widening them.
Committed generated payloads still require their exact manifest modes, including `0644` regular files.
No checkout chmod or mode-tolerant drift exception is admitted.
ADR-18 owns native invocation, authenticated current-job/original-carrier admission and unsigned finalization;
ADR-20 owns its bounded publication exception. Named GitHub bundles, GitHub runtime Plan/source refresh,
qualification generation, catalog maintenance and the projection pilot do not extend this GitLab profile.

In production mode, Environment's optional `githubBundle` selects an independent generated GitHub namespace.
Empty preserves `.github/workflows/nvkr-run.yml` and `.github/nvkr-run/{plan,manifest}.json`
byte-for-byte. A nonempty name contains at most 48 lowercase letters, digits and hyphens,
with alphanumeric ends; it derives `.github/workflows/nvkr-run-<name>.yml` and
`.github/nvkr-run-<name>/{plan,manifest}.json`. Authored paths are unsupported. Namespace
selection changes Environment and Plan identity without changing producer Build identity.
The named producer's workflow display name is `nvkr-project-<name>`, disjoint from
the default `nvkr-run-<Definition name>` and development `nvkr-dev-<Definition name>`.
This keeps same-Definition bundles separate under GitHub's workflow-based concurrency
and prevents a named producer from matching the default qualifier's display-name trigger.
That separation is not a destination-wide lock. ADR-20's object-store publication uses immutable
content keys, conditional creation and fully verified pinned reads so independent Runs can share a prefix.
There is no namespace enrollment, mutable cross-Run coordinator or delivery-namespace store. The final
transport inventory records completion of one copy; existing Run finalization still requires every selected
publication operation. The bundle's exact manifest-owned partition workers remain within its entry closure.
ADR-18's rule keeping OIDC jobs in the entry workflow remains in force.
Workflow file paths and explicit signing identities retain the namespace contract above.
Every generated execution, recovery and utility-container command selects that exact
Plan path; validation rejects a bundle whose paths differ from the admitted Environment.
Signing identity and issuer remain explicit Environment policy and are never rewritten
to accommodate a selected workflow filename. Operators must select the matching policy.
GitHub producer generation emits independent bundles whose entrypoints support manual dispatch, with no cron or
callable trigger. By default every producer job remains in its bundle's entry workflow. The opt-in
`githubExecutionPartitions` projection also owns up to 50 same-commit sibling workers named
`<entry-stem>__w-<lowest member job id>.yml`, with a template portion of at most 64 characters.
Only those exact Plan-derived sibling names
belong to this entry's current manifest; arbitrary reusable workflows and another owner's siblings remain
outside its namespace. Every worker receives the same per-file size and parsing bounds as the entry.
Under the target storage contract below, the root manifest owns every worker's path and mode;
regeneration binds its exact bytes. Checks and retirement cover the complete
worker inventory, including changed or unowned leftovers. Workers export per-consumer result fragments so the
entry does not repeat member-by-member projections (ADR-18 §8). This moved most result-forwarding bytes into
workers. The maintained development entry measured 373,817 bytes before the change and 264,038 after, with
the largest worker at 134,308 bytes and unchanged signer jobs. These are local generation measurements.
Workers never contain OIDC jobs. A fixed `<entry-stem>__signer.yml` signer workflow is proposed only
together with ADR-18 §8's explicit certificate-identity and trust-policy migration. It is not an admitted
member name; the reserved child-namespace rules below fail closed on such a file. Workers share one complete Plan and do not add
an authored lifecycle object or a child Release. ADR-18 owns scheduling and result propagation.
Local generation measurements do not establish current-head worker execution, full-product failure/cancellation
recovery or production qualification. Optional qualification
generation separately emits the admitted `workflow_run` qualifier and fixed `workflow_call` smoke pair (§4).
Each named production producer may select an independent policy and owns
`nvkr-qualify-<name>.yml`, `nvkr-smoke-<name>.yml` and `.github/nvkr-qualification-<name>/manifest.json`.
The event trigger uses the producer renderer's exact display name. Default ownership remains unchanged.
A separately authored downstream CI coordinator may schedule
dispatches of those bundles; its scheduling, exact-run correlation and runtime
ownership are outside generation (ADR-16/18).

The Environment's explicit GitHub development mode selects a second fixed generated layout:
`.github/workflows/nvkr-dev.yml`, `.github/nvkr-dev/plan.json`, and `.github/nvkr-dev/manifest.json`.
ADR-26 §9 additionally admits, for composite Definitions only, a named signed development layout
`.github/workflows/nvkr-dev-<name>.yml` and `.github/nvkr-dev-<name>/`, published under its own
`development-<name>` namespace with a signer bound to that workflow; it never shares the fixed layout.
The default production layout remains `.github/workflows/nvkr-run.yml` and `.github/nvkr-run/`. Both use the same
compiler, renderer, exact validation and writer. The admitted Environment selects these paths; callers
cannot relocate one bundle into the other layout. Each manifest owns its private payloads and lock, and references shared frozen Plan objects under the storage contract below.
Regeneration preserves objects still referenced by another bundle. Helper commands and container launches bind the
Plan at that layout and recheck its digest. Development mode changes Environment/Plan identity, not
transport-independent logical Build identity. Its execution and retention policy is owned by ADR-18.
Signed development also binds the disposable namespace and signer policy in this immutable Plan. Actual
run-attempt destinations are derived by the execution owner under ADR-20; runtime substitutions never
rewrite generated inputs or bypass drift checks. The maintained development bundle uses the NVKE GPU site
composite Definition with its separate development Environment (ADR-26 §9).

For a plain Definition, `githubDevelopment: true` with a nonempty `githubBundle` is unsupported and
returns `CodeEngineCapability` before catalog resolution or generated-output work. A composite may use the
fixed layout or a named development layout; only composites may use a named one (ADR-26 §9).
Unnamed development and named production remain separate supported selections.

Execution identity and generated-file ownership are separate. The Plan binds authored inputs and every
executable operation; workflows retain their exact-byte identity where execution or qualification requires it.
The generated-run v2 commit manifest lists each owned file's safe relative path and mode, plus the engine
and workflow path. It stores no per-file hashes, Plan Digest or workflow digest. It is written last and
never lists itself. No self-referential identity is permitted.

Phase 2 means the merge-friendly storage change defined in this section. This revision implements
the v2/v4 readers and writers, on-demand `run index` command, merge-gate Plan identity report and
index artifact, merge-equivalence contracts, and removal of the committed navigation index and
per-job index comments.
It does not establish that the held rollout has landed on `main` or that the new formats have been
externally exercised. Before writer activation, generation emits generated-run v1 with per-file hashes
and Plan/workflow digests, qualification v1 and Plan tree v3 with `graphDigest`.
The regeneration day is the maintainer-announced date for landing index removal and writer activation
back to back, then regenerating affected open branches once. Both changes remain held for that date.
The migration separates the following concerns:

| Record | Phase 2 representation | Preserved guarantee |
| --- | --- | --- |
| Producer manifest | Indented v2 path/mode inventory; no per-file or Plan/workflow hashes | Ownership, safe namespaces and byte-exact regeneration |
| Plan root | Tree v4; ordered snapshot references, no graph digest | Reconstructed canonical Plan and unchanged typed identities |
| Qualification manifest | V2 without Plan summary; policy digest and both workflow hashes retained | Qualification policy and workflow binding |
| Navigation | On-demand JSON and merge-gate artifact; no committed index | Descriptive inspection, without executable authority |

Generated maintenance records do not store a whole-Plan summary or a checksum of each independently
mergeable generated file. This rule does not remove per-input digests, producer Build Digests, packed
Plan identity, qualification workflow hashes or authenticated runtime/evidence bindings. Qualification
keeps both workflow hashes because worker and qualifier admission check them before signing work.
Two changes to the same qualifier or smoke workflow can therefore still conflict on those hash lines;
removing that conflict is outside this storage change. Legacy manifests and trees retain their
original digest checks while their readers remain supported.

GitHub stores that same Plan as a generated file tree.
The bundle's small `plan.json` index uses `storage: nvkr-plan-tree-v4`, outside the executable Plan schema.
The loader also admits v1 through v3 trees under their original contracts. New generation retires old
manifest-owned objects. Like v3, v4 does not store the artifact graph. After admitting and joining the
stored inputs, the loader derives the graph with the same compiler used by Plan validation. V4 stores
no `graphDigest`; the Plan Digest is recomputed from the joined Plan, not read from its ownership
manifest. The merge-gate report shows maintained Plan identities before and after the change for review.
Graph inspection uses `run graph`; the packed Plan and its schemas retain the full graph unchanged.
Legacy readers preserve admitted historical graph encodings. If the current compiler cannot reproduce
such an encoding exactly, generation fails before emission rather than rewriting its identity.
Frozen JSON records and raw scripts live in one repository store, `.github/nvkr-plan-store/`.
The store has three directories: `scripts/`, `steps/` and `plan/`.
Plan records use stable logical filenames, such as `plan/definition-<selection>.json`,
`plan/outputs-<selection>.json` and `steps/<selection>/<target>/<platform>.json`.
Environment, targets and runtime-input records additionally include the owning bundle name.
For `githubRuntimePlan` Environments, every stable Plan and step record includes that bundle name,
so dispatch-time source freezing and carrier installation can refresh one bundle independently.
Runtime bundles therefore give up output and step sharing with other bundles; catalog snapshots
and scripts remain shared by exact content.
Platform filename labels use `linux-arm64` form; an aggregate target includes its platform only once.
Catalog snapshots and scripts can have multiple simultaneous variants within one Plan. They retain
`plan/catalog-<name>@<digest>.json` and `scripts/<component>/build@<digest>.sh`, with the first
12 hex characters of the exact-byte SHA-256 as their suffix. Their full hashes remain authoritative;
a suffix collision with different full bytes fails closed.
The v2 ownership manifest admits each object's path and mode, including stable filenames; it is not a
checksum commitment. Content-addressed locators are checked against recomputed bytes, and legacy
manifests retain their full digest checks. A filename alone is never proof of identity or integrity.
Changing a shared stable record requires coordinated regeneration of all owners. A single-bundle update
whose proposed bytes conflict with the observed bytes of an omitted v2 owner's shared record fails before
payload publication; legacy omitted owners retain their digest checks. Independent selections
have separate step records; differing source pins for the same selection cannot coexist at one stable name.
Likewise, static Environments for one Definition must agree on the remaining shared records after
output bindings are projected out. Differing shared producer or output content needs distinct Definition names.
If the selected owners themselves disagree on stable contents, coordinated generation returns
`NVKR-E-ENGINE-CAPABILITY` and directs the author to separate the selections; rerunning the same batch
cannot repair that structural incompatibility. This differs from an omitted-owner drift refusal.
The maintained generation driver renders the selected producer set before calling the coordinated writer.
`workflows-generate`, `nvke-generate` and `pipeline-dev-generate` regenerate every maintained producer
and qualifier owner together; group-specific check targets remain read-only and scoped to their group.
It holds the store lock and selected bundle locks, admits the complete prospective union, stages all
payloads and manifests, publishes payloads before manifests, then sweeps unreferenced files.
An interrupted write is not an atomic repository snapshot: structural admission can detect damage,
but an internally consistent v2 tree can still load. The byte-exact drift check detects a tree that
differs from generation. Retrying the same coordinated inputs completes an interrupted write;
if inputs changed after an interrupted replacement, restore the committed generated files before regenerating.
Unselected owners retain their exact bytes. Concurrent updates cannot bypass the store lock.
On-demand navigation groups object variants by logical name, with each object's path, full digest
and sorted bundle users. Its job entries link workflow jobs and execution steps to frozen producer records
and exact scripts. Identical job descriptions share one entry with their workflow and bundle users.
One workflow header names `nvkr run index --root .`; no per-job index links or
committed navigation file are emitted. The command reconstructs navigation from published manifests, frozen records and
current-format workflows without rendering workflows or resolving catalogs; retirement-only workflows
are excluded. The merge-gate step uploads the index as a diagnostic artifact. Attaching it to hosted producer
Runs remains deferred. A leftover store `index.json` fails drift checking as unreferenced and is swept
by regeneration. Plan loads consult neither descriptive navigation nor neighboring bundles.
Runtime pin refresh retains the existing target/script-binding and exact workflow/action checks; the
on-demand view reflects the published records. Navigation does not change executable identity.
Each bundle's `plan.json` retains scalar metadata, ordered build names and references, and a
`catalogSnapshots` list sorted by filename. Each snapshot's typed digest is recomputed at load.
Every distinct snapshot is stored once; identical snapshots across bundles share the same object under `plan/`.
Snapshots keep component and source configuration inline. Each step record keeps its resolved component
configuration inline beside the unchanged target name, platform, Build Digest, component selection,
overlays and execution graph, whose source operations carry their exact source commits. There are no
separate component, source or resolved-component pointer records. Loading never resolves them again.
Structured top-level fields are shared records too. Environment-specific graph fields, including runners,
execution bindings, utility containers/platforms and derived publication prefixes, are reconstructed by
the compiler and have no stored node-binding copy. The per-environment targets record retains the derived
output's publication-bound Build Digest and prefix removed from the shared outputs record, beside the
ordinary publication destinations and credentials.
This is a storage projection only: joining and graph derivation restore every original field before canonical
Plan validation. The inventory Build Digest still covers the publication prefix; no Build, Plan or published
identity is recomputed under a different contract. Static Environments share the same outputs record when
their only differences are these environment bindings. The maintained nightly
Environment opts into runtime Plans and keeps its own stable records for independent refresh.
Full target names remain unchanged, including aggregate targets such as `output/linux/arm64`.

JSON objects use the canonical codec's bytes indented with two spaces and one final LF.
Every multiline command operand in a snapshot, resolved component or execution step references the same exact script bytes through a single-key `{ "file": "<store path>" }` operand.
Other operands remain strings.
Raw script bytes gain no header, shebang or newline.
References admit only safe named objects beneath the fixed store; arbitrary paths and symlinks fail closed.

Loading admits the manifest's root and shared objects, their bounded inventory, safe paths, regular-file
modes, per-input identities and content-addressed locators; legacy formats additionally require their hashes.
It reconstructs and validates the complete existing Plan and compares the exact regenerated tree without rendering or reading workflows and actions, fetching catalogs, or resolving inputs again.
Duplicate or unknown fields, alternate encodings, missing members, symlinks and invalid Plan semantics fail
admission. V2 loading alone does not reject every internally consistent edit or mixed-generation tree.
The byte-exact check from authored inputs owns that guarantee at the merge gate, every merge group and
Run bootstrap. Inspection does not imply successful regeneration or execution.
The union of producer manifests describes ownership of the shared store; a manifest does not grant executable authority over another bundle.
A load verifies only the objects listed by its own manifest. A malformed neighboring manifest,
an unreferenced object (including a leftover legacy navigation index) or an interrupted neighboring write cannot prevent that load.
Generation and drift checks validate the union's store inventory and applicable ownership bindings; drift checks
report unreferenced objects without changing files, and generation sweeps them under the store lock.
Complete workflow/action closure checks remain with generation and runtime bootstrap, so read-only inspection does not depend on the binary's workflow renderer.
Execution uses the captured Plan without reopening command files.
The object store has a 64 MiB aggregate bound and 4,096-entry inventory bound, including directories.
The reconstructed index retains the 32 MiB bound; decoded complete Plans, whether packed or
reconstructed, have a 16 MiB (16,777,216-byte) bound.
Size trend: catalog consolidation previously required raising the Plan bound from 4 MiB to 8 MiB.
Reported local generation on the management end-to-end combined branch on 2026-12-04 measured 8,311,955 bytes
for development, 8,428,414 for release and 8,428,706 for nightly; release and nightly exceed 8 MiB.
The 16 MiB bound leaves 8,348,510 bytes of headroom above that largest observation. These are local
size observations, not external execution evidence. Revisit the bound when any maintained decoded Plan
reaches 12 MiB (75% utilization), and during any successor Plan-tree format design. Shrinking root Plans, including
moving per-job content out of the root, remains follow-up design; this bound change does not change the format.
Diagnostic `planSha256` denotes the reconstructed canonical Plan bytes.
The tree adds no Plan schema, digest family, Build identity or execution authority.
Canonical exports and projection requests retain complete canonical Plan bytes. Runtime handoffs and
non-GitHub storage use the compact carrier described below, including Tekton.

Owned payloads are generated provider/configuration files and canonical graph/plan records. Catalogs, profiles,
vectors, roots and credentials remain external inputs whose exact references/policies are recorded, not copied
and silently claimed as generator-owned. Future artifact/result digests belong in runtime observations; the
generator must not invent them. Changes to input mode, environment or output graph regenerate in one reviewed
change. Generated files are not editable scaffolds.

The GitHub bundle includes shared composite templates beneath `.github/nvkr-run/actions/`, with corresponding members in the development
layout. Invocation values are regenerated in memory from the committed or admitted runtime Plan at their point of use.
`action-data.json` is not emitted, committed or transported; regeneration retires a prior-owned copy through
the existing exact-byte retirement contract. The generator selects fixed semantic interfaces for
execution, preparation, collection and transfer. Grouped jobs repeat those calls; declared optional slots
and further individual transfer calls handle differing output counts without shape-specific or numbered
variant actions. Invocation values use named operation roles rather than step positions. These interfaces
lower Plan-derived steps without introducing another executable Plan or authored extension surface.
The helper-preparation, execution, bootstrap and controlled-transfer
families appear in the same commit manifest as the top-level workflow and
Plan. Their exact bytes, safe relative paths and modes participate in regeneration, drift
checks and prior-manifest retirement. Workflow byte identity remains an execution concern; the v2
ownership manifest stores no workflow digest. Validation covers the complete manifest-owned execution closure.

The producer entry workflow is bounded to 500,000 UTF-8 bytes before output work. Shared action interfaces
and descriptive YAML aliases compact repeated operations without introducing callable producer workflows.
The default flat projection rejects producer child workflows. A current manifest may own only the opt-in
`<entry-stem>__w-<lowest member job id>.yml` workers described above. Any other file in the entry workflow's
reserved `<entry-stem>__*.yml` namespace is admitted only from a prior v1 manifest, for migration.
Regeneration retires prior-owned files only after checking their exact prior bytes and modes. Changed or unowned siblings fail closed and are preserved;
other bundle namespaces and handwritten workflows retain their separate ownership.

Identical complete semantic calls without provider controls may share descriptive YAML anchors after
structural equality checks, including their parameter selector and credential references. The outer label names
the operation and job-local part, while the job and expanded role labels retain the selected producer. Controlled diagnostic
steps retain their original caller labels. Static expansion resolves aliases into independent copies before
substituting per-job parameters, so one job cannot mutate another's input or credential bindings. Job
conditions and dependencies remain inline. Every job retains its runner, timeout, permissions and protected
runtime selection in the entry workflow. Identical complete host step sequences may also share descriptive
anchors when they contain only native preflight, credential-free
pinned checkout, current-job preparation and one or two uncontrolled node calls. Complete structural
equality is required; source credentials, authored setup and provider-controlled steps cannot enter this
sequence form. This changes presentation only, not execution membership, evidence or the provider's
workflow-size bound.

The entry workflow references the fixed Plan and manifest paths without repeating the Plan digest. Its
provider source-fetch IDs and scheduling order describe the target and actual consumer cohort rather than
changing source pins. Exact executable identities remain in the Plan and generated invocation data.
Templates contain fixed helper operations and pinned provider actions; the runtime descriptor operation
admits the Plan and regenerates the selected values directly into the bounded provider output.
Routine pin or Plan changes can therefore leave the workflow bytes unchanged while the complete bundle
and ownership manifest change. This stability is conditional on unchanged topology, labels, action
interfaces and visible execution policy; checkout pins, pins of required inline transports and inline
operator-setup changes remain workflow changes. The closing summary's references keep finalization and
the final Run upload inline, so an upload-action pin change affects the maintained workflow. ADR-18 §8
defines the full boundary. Ordinary bundles require complete regeneration and the same all-member drift
check after every input update. Named production Environments may explicitly select
`githubRuntimePlan: true`: the first bootstrap admits the committed baseline, freezes a fresh Plan from
current pinned inputs and distributes its exact data through same-Run helper artifacts. Only the Plan
and derived manifest may change; every workflow/action byte and path, script body and consumer binding,
Environment digest and authored input path stays fixed. Source-version updates within that contract need
no regeneration commit. `--runtime-plan --check` validates that contract without writes; ordinary `--check`
still compares the complete current bundle. The two-file handoff contains the compact Plan carrier
and the manifest of the rendered tree. Secondary bootstraps and
helper consumers restore these two runtime JSON files into a fresh staging directory, then admit
their exact bytes and current authored selection. Bootstraps render and check the complete committed
baseline. Stage jobs load and validate that baseline Plan, render only the delivered candidate, match its
expanded canonical bytes and manifest, and compare every fixed member's path, mode and bytes with the checkout.
The stage path preserves the same Environment, authored selection, target and script-consumer bindings
without rendering the baseline workflow again. A secondary bootstrap's runtime-input check also stages
the two-file carrier, avoiding a duplicate check/render for export.
The generation owner installs the admitted bundle using its existing
lock, per-file atomic replacement and manifest-last semantics; this is not an atomic directory transaction.

The separate compact-carrier rollout follows writer activation. The canonical JSON envelope uses
`storage: nvkr-plan-packed-v1`, a `plan` document and a `catalogs` map keyed by existing typed catalog
digests. Each build omits its repeated `catalogSnapshot` and references that map through its existing
`catalogDigest`. The complete catalog snapshot is stored once per digest; different bytes under one
digest, missing references, embedded snapshots, unused entries and noncanonical envelopes are refused.
Decoding restores every build snapshot before admitting the complete canonical Plan. Existing packed
canonical Plans remain readable. Plan schema, canonical Plan bytes, Plan Digest and every named Build
Digest remain unchanged; transport bytes are not substituted for identity bytes.
GitLab, Tekton, local helper files and GitHub runtime handoffs use this carrier. Canonical exports and
projection requests retain their existing representation. Tekton carrier resources use a distinct name
suffix so unchanged Plan identity cannot collide with immutable resources from the previous encoding.
Local qualification decodes the captured carrier bytes through the factory owner and retains the
expanded canonical Plan in transported evidence. OS validation exports canonical JSON through the
Plan loader before selecting its toolchain. Existing GitLab/Tekton bundles remain loadable but report
generated-file drift until regenerated with the carrier writer.
The encoded carrier and its expanded Plan are both bounded; repeated snapshots count toward the full
expanded Plan limit before allocation. The bound raise is independent. A canonical-schema reduction
is deferred and revisited only if expanded Plans approach that raised limit. This storage contract
does not establish external execution of the compact carrier.

The root and stored JSON objects are refreshable Plan data. Plan and step paths stay stable; catalog
variants retain content addresses. Runtime Plan records are bundle-scoped, allowing a nightly refresh
beside an unchanged production bundle. Static shared records still require coordinated owner updates.
Target membership, script bytes and the scripts' logical consumer cohorts remain fixed.
A source pin that splits or merges a shared fetch cohort requires reviewed regeneration even if both cohorts use identical script bytes.
Private transport never overwrites checked-out files. ADR-18 owns bootstrap ordering and transport. Neither an
unchanged workflow nor runtime compilation establishes execution or publication acceptance.

Same-input determinism and edit locality are separate contracts. Adding an independent named output must
preserve existing outputs' provider job membership, IDs, dependencies, policy and shared action templates
when their own producer closures and execution policy are unchanged. Ordinary grouping is fixed by the
same BuildTarget's observation-to-SBOM dependency (ADR-18 §8), never global adjacency or chunk boundaries.
The pair may additionally wait for a shared pinned root tool acquisition; no extra source or output
dependency is admitted. Failed tool acquisition prevents pair completion.
Packaging owns a separate job and success condition. Aggregate assembly/publication, finalizer accounting
and the opening Run summary necessarily change with required membership. Source-cohort changes and real
new dependencies remain topology changes. YAML anchor definitions may move to an earlier new owner of an
identical sequence; this bounded presentation change does not change the expanded existing jobs. Generation
derives the projection from the current complete Plan without using the previous workflow as an input.
The dependency projection preserves each existing prerequisite closure and condition. Finalizer collectors
are diagnostic accounting, not execution groups: fixed buckets do not move existing members when a new output is added, and their
complete membership is derived from the current Plan. Crossing the direct-result threshold changes finalizer
accounting only. ADR-18 §8 owns collector bounds, exact result normalization and authored-context preservation.
Producer matrices and general callable producer interfaces remain deferred; the opt-in partition workers
above are generated scheduling structure, not an authored callable interface. Worker filenames, caller
IDs and cross-worker outputs use `w-<lowest member job id>`, derived only from current Plan membership.
The local 30-minute finish-gap split (ADR-18 §8) avoids rebalancing other depths when a root is added.
Changing the lowest member, capacity chunks or finish gaps can still change affected workers. Legacy
`__partition-NN.yml` files are accepted only from the prior ownership manifest for authenticated retirement;
new bundles emit only the stable worker names.

Native output utility placement is compiled from the Environment utility-container map and per-platform
catalog tool pins. Changing that selection requires regenerating every consuming Plan and bundle,
including runtime-Plan baselines; rendered workflows are never patched to move a step independently
of its authenticated platform and container. Root scanner acquisitions remain separate jobs, while
output utilities join their native producer subject when authority, prerequisites and limits permit.

### 2. Drift detection is a fail-closed `--check` twin, run by a separate generated gate

`run generate --check` re-emits in memory using the recorded Definition/Environment selection and compares
against committed files. A mismatch fails closed with a distinct coded error (`pipeline-drift`, ADR-03) naming
missing, extra or divergent owned files. Execution admission verifies the commit manifest before consuming its
graph. The dedicated generated Run directory must contain only expected payloads, its manifest and the
persistent lock inode; unexpected files or directories and symlinks fail the check. The check also inventories
the selected owner's reserved legacy child namespace in `.github/workflows/`; remaining child files fail
closed. Handwritten workflows and other bundle namespaces remain independently owned. Qualification
admission and its prior-manifest validation reject reserved legacy producer child paths before either owner can
write or retire them. The unused qualified `bundle` command, bundle manifest and
transport-plan writer are removed. The opt-in M3 qualification pair has its own narrowly scoped ownership
manifest; it does not replace or reinterpret the producer Plan bundle.

Top-level regeneration and generated-stage admission take separate routes. Only `run generate` writes,
qualification generation and catalog maintenance render through the `factory.Render` generation seam. A
top-level `run generate --check` also takes it, but only when the hidden diagnostic `--projection-pilot`
flag selects the GitHub or Tekton reference projection plugin, reached in-process through
one Describe/Emit contract. Core binds the selected engine to its implementation, layout and exact validator;
it refuses an engine, release, Plan-schema or generator-ABI mismatch before sending Plan bytes to the plugin.
Tekton's default built-in generation uses that same contract. The out-of-process transport and serving command are removed. Unknown engines fail
before projection or output work. This adds no discovery, acquisition or supported third-party ecosystem.
Generated bootstraps and stages run `run generate --check`, runtime Plan preparation, runtime input
installation and checking, and action description. These re-emit only through the core's in-binary engine
projection, never that seam. Tekton's core bundle check and native task admission independently render the
complete Plan; neither consults plugin selection. A generation-seam trap over stage owners,
including native Tekton task admission, a selector trap on bootstrap checks and actual generated Tekton CLI
arguments, and an inventory of committed generated closures contract-test this boundary. The pilot is
diagnostic only: runtime Plan refresh refuses its selection, and core admits the plugin's bundle with the
exact validator before any write.

Committed bundle members and `exec-node`'s diagnostic canonical graph are opened as bounded, nonblocking,
no-follow regular file capabilities and revalidated against their live pathname after reading. A symlink, FIFO,
oversized member or inode substitution fails closed before hashing or execution.

A separately generated meta-lint workflow and automatic semantic explanation inside `--check` remain deferred.
The maintained repository gate invokes `run generate --check` for both committed layouts using their exact
recorded inputs and canonical generator stamp. Repository development tooling regenerates these bundles,
checks a clean named branch against the explicit GitHub repository's current commit, and requests manual
dispatch of the development workflow. It does not commit, push, edit deployment policies or authenticate
an eventual provider result. GitHub must first register the workflow on the default branch; a moving remote
branch after preflight remains a provider dispatch race and the resulting Run SHA must be inspected.
Read-only `run diff` separately compares
two fully validated canonical Plans: it reports changed named Build identities, classifies every changed field,
keys named collections without array-shift noise, and preserves command/patch order. Concise text counts all
changes; detailed text and descriptive JSON retain the full comparison. `run graph` exports complete linked
producer/artifact graphs, and `run plan --pretty` emits a display-only view. These views remain outside the
generator-owned directory and do not change stored canonical bytes, Plan identity, or the byte-exact drift gate.

### 3. Churn automation: bump → regenerate → PR, gated by drift

A pin or catalog change moves the IR, which moves the emitted pipeline. The two travel together:

- `catalog bump [--all] --check` previews the lockfile diff without writing (ADR-22).
- `run generate` after `catalog bump` regenerates the pipeline in the **same
  change** as the lock edit. The drift gate (§2) makes a lock change **unmergeable without the matching pipeline
  regen**, so "forgot to regenerate" is structurally impossible to merge.
- `catalogmaintenance` owns an explicitly configured review-candidate refresh: check the existing bundle
  and any configured producer overlays, atomically bump selected independent roots and their declared pin sets,
  regenerate producer overlays before compiling and admitting all dependent Run bundles, publish their shared
  records through the coordinated writer, and repeat the drift
  check. No-op preserves bytes. `--check` previews only the complete pin transaction, without writes or a
  claim that candidate production was exercised. Locks and generated files retain separate transactions;
  failure after pin commit leaves a disposable checkout for diagnosis, never a publishable candidate.
  Recovery context preserves the generating owner's coded cause, including retryable cancellation and
  non-retryable generated-file drift during either generation pass.
- Optional `family` selects explicit catalog/source roots for coordinated interactive bumping.
  Family bump is supported only on a checkout the operator exclusively owns, with no uncoordinated writers during the run.
  The family
  owner prepares issued pin candidates, producer overlays and all configured bundles in a bounded private
  input snapshot before touching working files. Preview describes old/new pins, derived recipe versions,
  overlay paths and consumers; failed resolution or validation leaves working files unchanged. Applying
  locks the existing owners, compares original bytes, stages replacements and recovery copies, and commits
  manifests after payloads. It validates the captured baseline before mutation and the expected complete
  input/output state before success. Each replacement withdraws the actual destination into a retained
  sibling, checks its bytes, then links the candidate without replacing another writer. Restoration uses
  the same protocol; a path can briefly be absent, so concurrent consumers must not use this checkout.
  Ordinary commit failures roll back only this operation's bytes; conflicting
  external edits detected by these checks are preserved and retained backups are reported. The shared Plan-store
  guard covers publication and retirement. Ordinary generation in staging authenticates the baseline and
  final ownership sets; family commitment may retire only captured shared objects removed by that owner.
  It publishes payloads, manifests and shared-object retirements in that order. Navigation is reconstructed
  on demand rather than published as a committed file. Retired
  objects retain recovery copies and use no-replace restoration on rollback. Directory additions or retirements
  fail before commitment and require authored regeneration. Other file retirement requires
  ordinary regeneration. This does not promise crash atomicity across files: an interrupted checkout must pass owner
  regeneration and checks before use. The scheduled refresh operation retains its separate transactions.
- Optional `producerOverlays` names a strict `nvkr.dev/producer-overlay-maintenance/v1` input. Its ordered
  entries declare source catalogs and exact producer IDs, existing named overlay destinations, base catalogs,
  ordered predecessors and any explicitly frozen complete replacements. The maintenance owner derives
  source-bound complete replacements from explicit named catalog producers: templates omit repository
  and source pin fields, retain their full fetch/patch/packaging contracts, and receive only the selected
  source identity plus opted-in derived recipe values from the catalog owner. Explicit toolchain
  substitutions retain their existing exact-pin contract. The maintenance owner derives
  predecessor digests and uses the catalog's whole-producer validator. Missing or ambiguous producers,
  invalid ordering, path escapes and destination ownership conflicts fail before any write. Check mode
  compares exact bytes without opening a writer guard. A persistent kernel-released guard serializes writers;
  all destination bytes undergo CAS and all changes are staged before per-file rename and directory fsync.
  The set is not a cross-file atomic transaction. Interrupted regeneration is repaired by rerunning this
  owner and all dependent bundle generators, then checking the complete candidate. A failed pass retains
  its coded cause and never reports candidate success. The maintenance workflow transports only the exact
  configured overlay destinations alongside its existing lock and bundle allowlist.
- `catalog update-ci` takes no policy path and renders a separate GitHub workflow that discovers the one
  `inputs/policies/*-catalog-maintenance.yaml` when it runs (several share the repository-root generated bundle
  and are refused), with a reviewed schedule (nightly unless one is given, so pins stay current without an
  operator remembering to run the command; an empty schedule is manual dispatch only), default-branch admission,
  exact base checkout, per-ref canceling concurrency and read-only repository permissions. Credentials are
  passed only to the fixed private-source checkout, not resolution or producer execution. Its Git prefix
  override rejects distinct repository URL collisions before workflow output or pin mutation, and `catalog
  refresh --source-repository` repeats the admission at run time; admission covers selected maintenance source
  closures, every revalidated catalog pin set and compiled fetches. Repeated roles and ordinary
  `.git`/trailing-slash aliases for the same repository remain supported. Changed candidates pass deterministic
  regeneration and then the pull request's required checks, which the App's writes start; `local-run`
  additionally requires execution and independent observation of every required output. Unsupported capabilities
  fail without reducing the Definition. An isolated job that alone holds write permission on the workflow's
  GitHub App installation token (minted in that job for this repository only, with contents, pull requests and
  workflows write, and revoked when the leg ends; the workflow token stays read-only everywhere) opens or
  updates the PR for a changed Definition, leaves a branch that already holds the candidate alone, and closes
  the stale PR and branch of an unchanged one. Only a closed, unmerged PR whose head commit carries the current
  candidate keeps a PR from being recreated, even after its branch is deleted, and every PR lookup ignores PRs
  from fork branches with the same name. The policy names the dependent generated bundles (a development Run, a
  production and development qualification pairs and additional named Runs). Each is checked before any pin update, regenerated through its
  own owner (the runtime-Plan owner for a `githubRuntimePlan` Run, which admits only Plan and derived-manifest
  changes) with that owner's coded failure preserved, and transported on an exact path allowlist; a committed
  generated bundle the policy does not name is refused with `CodeEngineCapability` before pin mutation or
  workflow output. `catalog update-ci` also refuses a generator stamp that differs from the committed Plans
  (`CodePipelineDrift`), before any catalog or source resolution, and a symlinked policy location. Regenerating
  a member does not qualify or accept anything. The deployment-image selection is not part of that closure: a
  release advance must coordinate it in a separate authored change, which maintenance neither performs nor
  checks. The job creates the review commit through the GitHub API with a DCO trailer and no author or
  committer, so GitHub is expected to sign it (not verified on GitHub). Because that token can write workflows,
  a candidate that regenerates a generated workflow in the closure is published like any other generated file;
  patch admission still refuses every other workflow path, and code-owner review gates the merge. The App token
  exchange, revocation and DCO attribution are contract-tested only. The rendered workflow is installed, but no
  scheduled run is claimed as exercised.
- Local candidate verification is diagnostic, not qualified reproduction or hosted release acceptance.
  Qualified changes require reproduction; v1 production uses its explicit evidence contract. Merge to the
  default branch is the v1 release decision (ADR-16), without a reproduction claim. Release-manifest issuance
  remains deferred. Regeneration is a reviewable diff.


GitHub actions are catalog sources with `kind: github-action`. The registry owns the GitHub repository
and semver constraint; `catalog pin` and `catalog bump` write exact release commits into the source lock.
The resolved catalog snapshot and generated Run bind those pins. Regenerate after bumping; the generator
binary does not need rebuilding. The GitHub adapter requires its supported repositories and major versions
before emitting bytes. Missing pins, mutable refs, and unsupported interfaces fail closed. Handwritten
repository CI has its own reviewed action pins; it is not part of the generated product Run.
Native action runtime declarations and transport behavior require external checks; a commit pin alone does
not establish compatibility.

### 4. Deferred customization: extension overlay and callable form

Generated shared composite templates and invocation data are internal lowering artifacts owned by the existing
generator. They accept only generated input bindings and do not admit operator-supplied actions, arbitrary commands or
replacement job policies. Their callers retain visible topology, permissions and credential references;
validation checks the expanded steps and exact bytes of every generated member (ADR-18 §8).

General extensions and reusable callable producer interfaces remain deferred design options. The fixed M3
native smoke worker is the separately admitted reusable workflow, invoked by its generated same-repository
qualifier at the same commit. It exposes no arbitrary steps, runner labels, commands or reusable refs.
The independently selected qualification policy and trusted compiled producer inputs determine its exact
worker identity, native images, executable pins, source-read secret names and SHA-pinned actions. Source
secrets are explicitly mapped and scoped to trusted owner steps; there is no blanket secret inheritance.
Worker permissions allow reads and its own report signature, while registry publication belongs only to
the final qualifier. Reusability here binds a distinct signing identity, not a customization surface.

The final owner runs after a completed worker success or failure so an ordinary smoke failure reaches the
complete per-output refusal diagnostics. Its condition independently repeats trusted successful source
admission, permits only those two dependency results and uses `!cancelled()` to override GitHub's implicit
success check without running after cancellation. Skipped or unknown dependency states are not admitted.
[GitHub's status-condition contract](https://docs.github.com/en/actions/reference/workflows-and-actions/expressions#status-check-functions)
owns that scheduling behavior. Scheduling the owner supplies no authority: exact provider job success and
signed complete worker evidence remain mandatory before publication. Failed worker execution and evidence
upload are never converted to successful job status.

Before rendering, lifecycle joins exact tool/non-tool policy membership and native platforms to the
compiled Plan. Impossible policy scope fails before any workflow write. The worker matrix is exactly the
selected executable platform set, while the final signer remains AMD64 with its independent executable pin.
`run generate --qualification-policy` admits and renders this pair before writes, then composes it with
the normal producer generation. The worker is a generated reusable GitHub Actions workflow, not an additional
handwritten integration. The maintained candidate uses `inputs/policies/nvke-composite-qualification.yaml` to emit
`.github/workflows/nvkr-qualify-nvke.yml` and `.github/workflows/nvkr-smoke-nvke.yml` alongside its producer bundle.
Its separate manifest owns exactly the two workflows. A persistent kernel lock serializes writes; bounded
stages are synced and the manifest is committed last. Replacement or
retirement requires prior ownership and exact bytes. Recovery may accept only prior-owned bytes or the
newly regenerated bytes; arbitrary edits fail closed. The read-only check creates neither locks nor output
directories. A partial cross-owner generation is detectable drift, not a valid completed generation.
A leftover qualification stage must match a prefix of the selected generation's exact bytes. A policy or
input change that makes the stage disagree returns `CodeWriteConflict` and preserves staged and published
bytes; the writer cannot infer authority to discard another generation. Restore the interrupted generation's
original authored inputs, pins, policy and generator version, repeat generation and confirm `--check`, then
reapply the intended changes and regenerate. If those original inputs cannot be established, preserve the
ambiguous state for investigation; deleting stages or ownership records is not the recovery protocol.
The Phase 2 `nvkr.dev/generated-qualification/v2` manifest omits the Plan summary while retaining the
full policy digest, producer/qualifier/worker paths and both workflow byte hashes and modes. It uses
indented canonical JSON with a final LF. Legacy v1 admission retains its Plan digest field and syntax validation.
Worker and final qualifier admission
verify this manifest, policy binding and exact finite owner directory before candidate or signing work. This
read-only runtime check does not recompile source inputs or repair drift.

The explicit development policy generates a separate fixed manual-dispatch/call pair,
`nvkr-dev-qualify.yml` and `nvkr-dev-smoke.yml`, with ownership under
`.github/nvkr-dev-qualification/`. Production and development owners have independent locks, stages and
manifests. A prior manifest naming the other producer cannot authorize replacement or retirement. The same
exact-byte runtime policy check applies to both pairs. The development source checkout is untrusted input
data and does not replace the qualifier's generated policy or executable owner. Named composite development producers use `nvkr-dev-qualify-<name>.yml`,
`nvkr-dev-smoke-<name>.yml` and `.github/nvkr-dev-qualification-<name>/manifest.json`.
Development producer names beginning `qualify-`, `smoke-` or `qualification-` are reserved to prevent
ownership collisions. Each source workflow selects its own original Plan path and disposable namespace.
Catalog maintenance additional runs may select `qualificationPolicy`; the same owner regenerates and
checks both producer and qualification files, and includes every manifest and workflow in the refresh closure.

The reviewed policy and generated pair may merge before real hosted acceptance. The fresh producer run and
positive/negative hosted and independent-consumer exercises follow merge; their evidence remains required
before production-readiness claims. Generation, repository checks and merge do not establish hosted behavior
or organizational acceptance, and do not relax source, worker or final-signer admission.

Any broader extension requires explicit input ownership, deterministic identity, credential admission and
transport contracts before implementation. They cannot restore
removed Recipe layers or mixins; catalog overlay v3 remains whole-producer replacement.
Producer matrix scheduling likewise needs an explicit dependency and complete provider-result contract
before admission; the fixed qualification worker matrix does not admit producer matrices, and extracting
existing steps into generated actions does not change their scheduling contract.

Editing generated files directly remains out of contract. Current pipeline changes belong in the Definition,
Environment or owning compiler/renderer and pass the same byte-exact regeneration gate.

### 5. Runner/bootstrap self-upgrade is a profile change, not a catalog change

Helper/runtime upgrades belong to Environment and, for qualified execution, the signed builder profile.
Component toolchains and output-affecting inputs belong to producer/catalog identity. Neither owner can override
the other's pins. From-source helper bootstrap measures the actual helper and bootstrap toolchain; a preexisting
helper must not claim a bootstrap that did not participate (ADR-07/18).

For the qualified source-bootstrap path, `profile repin --runner|--bootstrap-toolchain` writes new expected pins
and re-signs; regeneration accompanies the change and actual execution must reproduce the expected helper and
pass stage two. A pinned helper image is an alternative transport, not automatic qualified admission. Its
qualified path remains unavailable until the exact executable/runtime observation contract is implemented.
The legacy `--toolchain` spelling cannot alter component producer pins.

### 6. Serialized local writes and exact retirement of generated members

Catalog lock writes use original-byte compare-and-swap, a persistent kernel lock inode, same-filesystem
staging, fsync and atomic replacement (ADR-22).
GitHub generation acquires the repository Plan-store kernel lock before its selected per-bundle locks,
in sorted manifest order. Writers stage and fsync all payloads and manifests before publication.
Unchanged shared objects are reused. New content-addressed objects use no-replace publication;
stable objects may replace bytes verified against the selected owners' previous manifests or the exact
incoming generation. V2 owners use bounded observed bytes; an omitted owner's conflicting shared bytes
or a legacy owner's conflicting digest refuses the complete update before payload
publication. All payloads are published before any selected manifest. Obsolete private members are retired
before the manifests; objects unreferenced by every resulting owner are swept afterward.
Generation migrates previous hashed paths through the prior manifests and sweep; it does not preserve a
second committed layout. Sweeping also retires the former navigation index and removes empty
generated store directories. Navigation is regenerated on demand from the surviving owned records.
Each named namespace owns its distinct manifest and lock. Write and check reject mixed
namespace paths or members before output work; retirement cannot claim another bundle's
workflow or generated directory. Default and multiple named bundles may coexist. Changing
a bundle name creates a separate owner and does not delete the previously named bundle.
The current generated Run writer serializes same-checkout writers; it does not promise an optimistic CAS
conflict for two separately compiled bundles.

Retirement reads the previous generated-run v1 or v2 manifest as a bounded ownership description. It validates
its schema, engine, workflow path, sorted member paths, modes and any legacy digests. A member may be retired only
inside the generator-owned directory or the exact owner's reserved legacy child workflow namespace,
and only when it remains a regular file with the owned mode and safe parent chain. Legacy v1 requires
matching prior bytes; v2 has no prior checksum and does not protect hand edits to obsolete generated files.
When all owners of a stable record are selected and any selected prior owner is v2, replacement and
retirement use path/mode ownership, including in a mixed v1/v2 selected set. Proposed replacement bytes
must still agree across all selected owners. Git history supplies recovery for hand edits.
Missing obsolete private members are tolerated for retry after an interrupted retirement.

The shared store has separate sweep authority over admitted stable and content-addressed objects and regular files
with the reserved `.nvkr-run-stage-` prefix. The bounded inventory checks all addresses, modes and
remaining owners before payload publication. A referenced object survives while any producer manifest
lists it, including a script removed from another bundle. Unreferenced objects and abandoned staging
files are rechecked against the inspected bytes and modes immediately before removal. Staging files
may have the writer's initial 0600 mode or final 0644 mode; symlinks, directories, arbitrary names,
altered content-addressed objects, stable objects that violate the applicable prior-owner checks, and malformed
ownership manifests fail generation without being swept.
The reserved `plan/` and `steps/` directories are entirely generator-owned. An unmanifested regular
file with an admitted stable `.json` name is unreferenced garbage and is swept even without a content
suffix. Keep authored notes outside the store. This changes the old hashed-only layout's refusal of
such names; it does not permit arbitrary filenames to be swept. Sweeping retains the byte checks
required by the applicable prior owners and content addresses. Stable records selected by a v2 owner
have no historical byte check, including in a mixed selected-owner set as described above.
The store lock covers ownership inspection, manifest publication and sweeping.

To remove a whole bundle, remove its generated private directory and workflow closure together;
then regenerate a retained bundle from its Definition and Environment without `--check`. Renaming
also requires removing the old owner: generating a new name alone keeps both owners. Regeneration
sweeps only objects no remaining manifest lists. The same sweep recovers unreferenced objects and
abandoned store staging files after interruption. Replaced stable records still referenced by old manifests
require retrying the exact coordinated inputs, or restoring the committed store and manifests first. Loads of
unaffected bundles continue to work while the drift check reports the incomplete repository inventory.
A malformed ownership manifest blocks generation and repository-wide drift checks. Restore that manifest
from version control, or remove that bundle's generated private directory and workflow closure together,
then regenerate. Regenerating over the damaged manifest cannot recover its ownership information.
Drift checks are read-only and take no store lock. Do not overlap them with generation in the same checkout:
they can observe staging files or an unfinished sweep and report transient drift. Rerun after generation finishes.
Symlinks, changed legacy-digest-owned obsolete members and unlisted private directory members fail closed
before payload publication.
Outside the shared store, a missing prior manifest grants no ownership over unexpected files. Empty directories made obsolete by
retired members are removed nonrecursively; unknown files are never swept by a recursive cleanup.

New bundles cannot introduce child destinations; unsupported members fail before filesystem work.
Under the persistent owner lock, a bounded inventory of the reserved sibling namespace rejects files not
covered by the prior manifest's retirement authority before payload publication. A rejected unowned legacy
file may leave the private directory and lock, but no new payloads or manifest. Retained prior-owned members
keep the existing regeneration repair behavior.

Payload replacement and retirement are not atomic across the directory. The writer rechecks applicable
retirement bindings (including prior bytes for legacy digest-owned members)
before removal, writes the new manifest last, and fsyncs generated directories. A process crash may leave
mixed payloads or incomplete retirement that fails the byte-exact check; regeneration is the recovery path
when the prior ownership record remains available. The writer does not claim a crash-wide transaction or
protection from an arbitrary same-user editor outside its kernel lock. If an older generator already replaced
the ownership manifest while leaving old private files behind, recover the authentic prior manifest
from version control before regeneration; private files have no content-addressed sweep authority.

The persistent owner-only lock inode is opened without following symlinks and is never removed. Process death
releases kernel ownership automatically. Acquisition uses nonblocking attempts with context-aware retries;
unsupported lock platforms fail closed. Staging honors cancellation; after publication begins the small
commit finishes without voluntary cancellation. No daemon or distributed lock is required. Separate branches
and worktrees retain Git's ordinary review and merge-conflict behavior for conflicting authored changes.
Independent generated changes are designed to merge as text. A clean merge can still retain an old
bootstrap action or remove an object another branch newly references.

`main` therefore requires the merge queue. Its required `gate` checks the exact merge-group tree,
including byte-exact generation from authored inputs, with every check category enabled for all entries,
including fork contributions. Merge-group runs are not canceled by newer PR runs. A stale tree must fail
with `pipeline-drift` before it reaches `main`; per-bundle loads do not replace that gate.
Queue entry remains a deliberate maintainer merge decision, with no default auto-merge. If the queue is
disabled, require branches to be up to date before merging until it is restored. Emergency bypasses are
permitted only for fixes touching no generated files. The push gate on `main` remains the watchdog;
bypassing the queue is outside its pre-merge guarantee.

Writer activation requires the queue to be enabled and one recorded successful trial merge. The index
removal and format switch land together on an announced regeneration day, then open branches merge
`main` and regenerate with the existing helper. A failed queue group or an unmergeable entry is diagnosed
before retry; do not bypass the interlock to land generated changes.

### 7. Single-owner rule for "the CI files"

`run generate` is the sole owner of the emitted build pipeline; the legacy `bundle` adapter is removed.
`catalog update-ci` renders only the scheduled catalog-refresh workflow, never the build pipeline. Catalog
maintenance regenerates a candidate by invoking the existing owners (`run generate` and the qualification
generator); it renders none of their files itself. Conflating two "CI" artifacts under one verb is
disallowed; that ambiguity is what makes forgotten-regen drift possible.

Native Packer/inspector maintenance is a separate authored hosted workflow. It reuses native preparation,
retains exact source/archive/image/executable measurements, and requires a reviewed main-branch per-image
candidate exception with approver, scope, expiry and license/security review references before publication.
Publication rejects changed build inputs between the preparation commit and the current main revision.
The guarded set is the union of the static inspector's module-local Go dependency package directories
at both revisions, resolved with `go list -deps` for Linux AMD64 and ARM64 with CGO disabled, plus
`.go-version`, `go.mod`, `go.sum`, workspace/vendor selectors, both image-source directories and the preparation script. Whole package
directories include embedded assets and non-Go inputs; ancestor Git attribute files are also guarded
because checkout transformations can change embedded or copied bytes. Unrelated packages do not stale a candidate.
Workspace-based or vendored builds, missing revisions, unresolved closures, local replacement modules outside the main module and source
archive transformations refuse admission. The check neither rebuilds nor executes the candidate;
retained exact subject digests and all other publication gates remain mandatory.
Both architectures and all subjects are admitted before the first write. Publication is limited to the
existing internal candidate packages inside the protected publication environment. Independent-reader
registry read-back and native pulls precede a review-only catalog/overlay/Environment pin change; the existing
owners regenerate all dependent bundles. Exceptions grant no general approval or qualification, and ordinary
producer Runs never rebuild toolchains implicitly. The operational owner, cadence, retention and rollback
procedure live in the maintenance guide.

## Consequences

**Positive**
- The committed pipeline provably corresponds to a specific IR, and staleness or hand-edits self-detect in CI.
- Bump and regen travel together; forgotten-regen drift is unmergeable.
- Future customization must preserve exact regeneration before it is admitted.
- The tool/runner upgrade has a home that preserves the signed-profile boundary.

**Negative / costs**
- A future extension overlay or meta-lint workflow would add an admission and maintenance contract.
- Generated files are off-limits to direct edits; current changes go through authored inputs or the renderer.

**Neutral**
- The `pipeline-drift` code and its classification are surfaced through ADR-03's coded-error table.
- The pin/lock mechanics a bump operates on are owned by ADR-22; this ADR consumes them.

## Alternatives considered

- **One-time scaffold the operator then owns.** Rejected — silent drift breaks "the pipeline builds these
  selected producers"; the byte-identity claim evaporates.
- **Route the runner/bootstrap bump through `catalog bump`.** Rejected — it puts environment identity in the
  definition and skips the required profile re-sign (§5).
- **Overlay OR emit-callable, pick one.** Rejected — in-pipeline gated steps need the drift-checkable overlay
  and org-owned wrapping needs the callable form; they serve different needs.
- **Rely on Git for concurrent writers in one checkout.** Rejected — Git sees only the last filesystem state and
  cannot detect a pre-commit lost update. Catalog lock CAS and bundle serialization are required; a daemon or global lock is still
  unnecessary (§6).
- **Digest recheck without a commit lock.** Rejected — two writers can both pass the check before either rename.
  The narrowly scoped kernel lock makes check-and-commit atomic without introducing a service.

## De-risking spikes

1. **Deferred extension contract** — any future extension must reproduce byte-identically and remain covered
   by the generation drift check.
2. **Deferred drift classification** — distinguish moved pins from hand edits without weakening exact comparison.
3. **Concurrent writer/crash matrix** — same-checkout racers produce one success plus one coded conflict, and
   interruption at every commit step leaves either the prior valid generation or detectable drift.

## Follow-ups

- **ADR-03:** register `pipeline-drift` in the coded-error table.
- **ADR-03:** allocate and freeze `write-conflict` before the CAS interface is published.
- **ADR-22:** the lockfile diff a bump produces and the `catalog bump --check` dry-run.
- **ADR-07:** `profile repin --runner|--bootstrap-toolchain` writes and re-signs the corresponding environment
  identity attribute.
- **ADR-17:** migrate the legacy ambiguous `profile repin --toolchain` spelling to `--bootstrap-toolchain` with
  an explicit compatibility/deprecation path; it must never alter component T1 pins.
- **ADR-18:** the emitted pipeline whose lifecycle this governs.

## Acceptance evidence

Current generated Run contract evidence in `pkg/nvkr/factory/bundle_io_test.go` covers idempotent generation,
byte-exact drift checks, unchanged obsolete-member retirement, empty-directory cleanup, and preservation of
modified legacy-digest-owned or unlisted private files. Phase 2 path-only retirement intentionally drops
the obsolete-byte checksum protection. These tests do not establish a complete crash/kill-point matrix.

Retired qualified renderer and bundle-transaction tests were removed with their unused implementation. The
maintained Run writer keeps its ownership, retirement, cancellation and drift tests. Retired-engine admission
is checked before authored-input or output I/O. No new provider-executed or qualified acceptance is claimed.

Acceptance requires every owned generated file to participate in the byte-exact check. Substitution of external
profile, evidence or trust inputs must fail at the owning authenticated consumer. A complete process-race and
kill-point matrix for stage/fsync/rename/manifest commit remains deferred; it must prove interruption cannot
appear valid. Future extensions, general callable producer workflows and meta-lint generation require their own evidence
before admission. The fixed M3 worker pair requires its own byte-exact generation, ownership and negative
admission tests; local rendering does not establish provider job names, reusable-workflow certificate claims
or hosted qualification acceptance. Two worktree branches updating the same lock must preserve the ordinary Git merge-conflict path.
Phase 2 additionally requires contracts proving that independent text merges equal coordinated
regeneration and stale text merges fail with `pipeline-drift`, in both merge orders.
The CLI contract test must also prove the legacy `--toolchain` option cannot be mistaken for a component
toolchain update.

The queue was externally exercised on 2026-12-04: the
[successful merge-group run](https://github.com/dsx-ai-factory/nvkr/actions/runs/47442836749)
tested commit `c4b83de371542f4e98dee62c9f2322ea600d393c`, tree
`2af72354a7c503676b68c16056ae924797df4edf`. That exact signed squash commit landed through
[the trial change](https://github.com/dsx-ai-factory/nvkr/pull/702) at 23:06:59Z.
The [subsequent main push watchdog](https://github.com/dsx-ai-factory/nvkr/actions/runs/47444047811)
also passed. This fork contribution changed pipeline source files and no generated files. Its merge-group
run executed all check categories, including workflow regeneration and CodeQL analysis.
A [second successful merge-group run](https://github.com/dsx-ai-factory/nvkr/actions/runs/47448569568)
tested `9c6bcbeb5e0dfbc528352adf0074d4c0fb9743c9`, which landed through
[the nightly workflow change](https://github.com/dsx-ai-factory/nvkr/pull/650) at 23:50:09Z and included
generated nightly workflow and manifest changes.
The repository rule observed on that date requires `gate` and a squash queue with
`ALLGREEN`, build/merge limits of five and a 60-minute check timeout. This establishes a working queue
for those trials, including one fork and one generated-file change; it does not prove every failure,
permission configuration or production execution scenario.

At 23:50:09–10Z on the same date, the queue removed
[the source acquisition change](https://github.com/dsx-ai-factory/nvkr/pull/654),
[the qualification flag change](https://github.com/dsx-ai-factory/nvkr/pull/659), and
[the DEB_REVISION admission change](https://github.com/dsx-ai-factory/nvkr/pull/681) with reason
`merge_conflict` after the nightly workflow change above landed. Review replay against that queue head
found only a generated nightly producer-manifest conflict for the source acquisition and DEB_REVISION
changes. The qualification flag change instead conflicted in the hand-written
`cmd/nvkr/interface_conventions_test.go`; this storage change does not address that conflict.
The three entries also conflicted pairwise in generated summaries before the queue head advanced.
This records merge conflicts, not a successful combined-tree trial or a demonstrated drift-check rejection.
Removing whole-Plan summaries reduces the generated conflicts; the merge-group drift check remains necessary
for clean but stale merges.
