# ADR-34 — Management-cluster bundle inputs

- **Decision status:** Accepted design (2026-12-02), management-cluster bundles with in-Run toolchains under [#615](https://github.com/dsx-ai-factory/nvkr/issues/615).
- **Implementation maturity:** Native runtime binding, acquired image indexes, authored input capture and staging, inventory production, binding name/kind checks and ordinary composite outputs are implemented. Exact two-platform inventory admission remains a design requirement. The [runtime evidence](https://github.com/dsx-ai-factory/nvkr/pull/651) records its execution scope.
- **Acceptance-test maturity:** Required cases below are not executed evidence. No management bundle, hosted Run or install is recorded by this decision.
- **Deciders:** njhensley
- **Index:** ADR-34 in the consolidated NVKR ADR set.
- **Relates to:** ADR-01/02 (identity), ADR-11 (selection), ADR-19 (membership and ownership), ADR-20 (publication), ADR-22 (bounded inputs), ADR-25/27 (bundles and pinned tools), ADR-26 (composition).
- **Scope:** Content-addressed authored inputs and directory material staging for management bundles in the `pipeline-attested` lane. Planning remains `static-unqualified`; qualified execution is unavailable.

## Context

Management bundles need product-owned AICR recipes and configs alongside exact references to charts and images
packaged by the same Run. Before this extension, pinned-tool producers accepted regular-file materials but
could not consume an authored data tree or a material placed inside it. Authored capture and nested file
staging are now implemented and contract-tested. The inventory is an in-process file producer following
sibling packaging. This decision defines the input contract; the owning ADRs define selection,
membership, publication and composite declarations.

The lifecycle remains Definition → Run → Release. AICR owns its recipe schema, overlays, selection,
binding composition, rendering, layout and verification. NVKR hosts content in AICR's schema and captures
its bytes. It adds no recipe lifecycle object, installation schema, AICR SDK dependency or deployment command.

## Decision

### 1. Recipes and configs belong beside their producer catalog

The designed owner is `inputs/catalogs/management-clusters/`. Its registry and lock own the inventory,
recipe and bundle producers and the pinned AICR executable. `recipes/` holds one shared external AICR data
tree; `configs/` holds one AICR config per bundle. The maintained configs are `seed-provisioned`
and `site-capnico`. Production and nightly select one bundle per config.
Native-pin acceptance for both configs pairs the Release Run's AMD64 executable use with a separate ARM64 check-only
diagnostic Run. Each retains its own result and exact executable-pin evidence. The prepared ARM64
diagnostic resolves, bundles and verifies against the catalog fixture inventory; it grants no Release
authority and does not prove the production inventory or Run-built runtime path. Record both immutable
Run references, artifact digests, executable digests and their scopes before claiming native-pin
acceptance. Preserve the diagnostic artifact before its 90-day retention expires. No paired acceptance
is recorded yet; ARM64 real-inventory rendering remains unrecorded.
Roles are `nvke-seed` and `nvke-site`; provider mixins are AICR data.
[CODEOWNERS](../../.github/CODEOWNERS) requests review from `@dsx-ai-factory/nvke-write` for recipe
and config changes, including values, bindings, install order and role/provider content.
NVKR maintainers own capture, pins and execution contracts. The
[management-cluster catalog guide](../../inputs/catalogs/management-clusters/README.md) names the NVKE chart
owners to ask about recipe values, bindings and role/provider content.

The accelerated-cluster catalog rename is separate migration work. This decision creates no input directory,
producer or output. The shared management tree uses `--external-only`; built-in AICR recipes cannot silently
enter its identity. Recipes and configs remain usable with the pinned AICR executable and a matching inventory
outside NVKR. Such rendering grants no signed Release authority.

Catalog discovery must exclude subtrees explicitly declared as producer `files` from producer-registry
discovery. In particular, `recipes/registry.yaml` is AICR data, not an NVKR registry. Ordinary nested producer
catalogs remain discoverable. Discovery and maintenance must use the same ownership rule and reject ambiguous
ownership; the rule does not admit legacy overlays or mixins at an NVKR catalog root.

### 2. Capture authored files as logical inputs

A pinned-tool producer's `files` list names regular files or directories relative to its catalog directory.
Compilation reads the complete selected trees through the bounded, no-follow input reader. Absolute paths,
traversal, links, special files, duplicate or overlapping declarations, conflicting file/directory ancestors,
and size or count overflow fail before work. Bounds must be explicit in the implementing owner and covered by
contract tests; this decision does not grant an unbounded directory reader.

The compiler records a sorted manifest of normalized relative path, size, normalized executable mode and SHA-256 of
each file's exact bytes. Directory entries record normalized relative path, entry type and normalized mode,
including empty directories; file entries carry their entry type as well. Adding or removing an empty
directory changes the manifest. The canonical manifest is an input to the producer's typed `nvkr.build` identity
under ADR-01/02. Raw SHA-256 identifies only a file's bytes. It does not replace the structured identity or
authenticate a caller's manifest. A path, executable-bit or byte change changes the Build Digest; host paths and read
times do not enter it. Files normalize to 0444 or 0555 according to executable bits, directories to 0555;
host read/write permissions and umask do not enter Build identity.

Directory entries bind normalized paths and types, including empty directories; adding or removing one changes the manifest.
Maintained catalogs must reproduce their manifest from a fresh checkout using tracked files and Git's
executable bit. They do not depend on untracked empty directories or local read/write permission changes.
A required directory contains a tracked, product-approved file that is itself captured. Snapshot replay
preserves admitted empty directories but does not claim that Git can recreate them.

The compile-input snapshot carries the captured bytes with the Plan through local and hosted execution,
including dispatch-time compilation and retries. Workers do not reopen the current checkout to obtain them.
Before adding material files, the executor authenticates its private copy of the captured authored tree
against the authored manifest. It re-hashes every authored file and verifies the exact directory entries
and modes, including empty directories. Missing, extra or changed authored entries fail with `verify-failed`
and produce no result. Material files are verified separately under §3. Provenance records the file manifest
alongside tool, recipe and inventory dependencies. Generated Plans must be regenerated after an input change.

### 3. Stage materials inside declared directories without overwriting authored files

`{{.File "<path>"}}` resolves only a declared file or directory, under `/nvkr/inputs/files/`. It is a typed
argument token, not a host path or shell expansion. Unknown paths and template forms fail with
`invalid-catalog`. Existing output, architecture and material tokens retain their meaning.

For example, a producer declares `files: [recipes, configs/site-capnico.yaml]` and binds the regular-file
inventory material at `recipes/artifacts/inventory.yaml`. The executor stages authenticated material bytes
at that relative path inside the verified private copy of `recipes/`. Before launch, it verifies the completed
tree against the union of the authored manifest and authenticated material bindings, then exposes it
read-only. This union accounts for `recipes/artifacts/inventory.yaml` and any required parent directories.
Nested material files use canonical read-only mode `0444`, independent of producer or transport modes.
New material-parent directories are created with mode `0755` and sealed before execution. Every directory
in the exposed tree, including implicit parents, has mode `0555`. The executor verifies
those modes along with bytes and paths before each consumer launch, including after worker handoff.
Authored files retain their normalized manifest modes. No other entry is admitted, and no material may
overwrite an authored entry.
The directory's `{{.File "recipes"}}` token accounts for the nested material; it does not also require a
`{{.Material}}` token. Other bindings, such as `recipe.yaml`, retain ordinary material staging and tokens.

The destination must be strictly beneath one declared directory, with no traversal, links, duplicate targets,
authored-file collision or file/directory ancestor conflict. A fixture inventory belongs in `testdata/`,
outside the captured recipe tree, so it cannot collide with the Run's inventory. Each bound material remains
one regular file authenticated from its exact producer result and observed digest. This rule admits directory
placement of a file, not arbitrary directory producer outputs or caller-controlled mount paths. Staging
failure exposes no partial input tree to the tool and yields no producer result.

AICR receives ordinary `--data` and `--config` paths. It discovers `artifacts/inventory.yaml` under the data
root; no NVKR sandbox path must be authored into the config. A recipe producer emits `file`; a bundle producer
consumes that recipe and the same data/config/inventory closure and emits `oci-layout`. The existing fixed
offline gate first imports an exact private layout snapshot, extracts its layer through the bounded archive
owner, and runs fixed `aicr verify` arguments against that snapshot. Only after verification succeeds may
the producer result be accepted and its verified bytes packaged without rewrapping. Private snapshot import
before verification grants no publication authority.

[AICR also permits inventory selection through `spec.recipe.artifacts.inventory`](https://docs.nvidia.com/aicr/user-guide/artifact-inventories-and-bindings).
The designed admission boundary must bind the effective selection for both recipe and bundle execution
to the authenticated inventory material. An authored override selecting another file fails before work,
even if that file is valid and belongs to the captured tree. Default-path discovery must remain valid.
This selection check belongs to the management-input route; runtime production alone does not implement it.

### 4. Inventory production precedes consuming builds

The `release-inventory` catalog builder is in-process and has no source or tool invocation. It
declares `schema: aicr-inventory-v1`, `outputType: file`, `artifactPath: inventory.yaml`, a `bindings` file,
and an explicit `materials` map from inventory names to this Run's named chart or image outputs. Unlike
ordinary component materials, these edges name output packages. They cannot select arbitrary components,
another inventory, a consuming bundle, the Release or its publication root.

ADR-20 owns its canonical publication-bound identity: schema, exact publication prefix and sorted tuples
of inventory key, selected output name, output format and logical Build Digest. Both names are bound;
rebinding a key to another output changes identity even when format and Build Digest match.
The bindings file is captured as an admitted compile input
and checked before work. It must resolve to the same captured entry that AICR consumes under the recipe
data tree. The compiler compares the admitted entry identity and exact-byte digest across the inventory,
recipe and bundle inputs; matching binding names in different documents is insufficient. A mismatched
captured path or digest fails with `invalid-catalog`. The recipe tree's file manifest binds those same bytes
into consuming builds.
Runtime package digests enter the inventory payload; they never retroactively change logical identity.

The complete acyclic Plan orders sibling packaging before inventory production, then recipe and bundle
builds, verification, packaging and publication. Every named sibling package and its native evidence must be
authenticated before projection; reading a registry or a partially published Release is forbidden. Exact
edges and required-output membership survive job partitioning and transport. Missing packages, cycles or
equal-digest sibling substitutions fail closed. No signing or publication of this bundle can bypass its
inventory and verification dependencies.

An output selects the root and its complete component material closure. An inventory-only `bundle-oci`
output keeps the deterministic gzip tar containing `artifacts/inventory.yaml`. Composite-owned ordinary
outputs replace `derivedOutputs` under ADR-26's explicit schema migration. Existing saved and signed records
retain their original meaning; the contract does not silently reinterpret them.

ADR-20's publication verification owner must retain the inventory comparison after migration. The qualifier
re-projects the exact named chart/image membership authenticated from the signed Release using the admitted
schema and publication prefix. The inventory-key to named-output mapping comes from the producing Plan's
identity-bound material declarations, authenticated against the exact Plan identity in the signed Run
evidence and Release binding. A caller-supplied Plan or either inventory cannot supply that authority.
Verification must validate the Plan and recompute the inventory Build projection, then join each declared
output name to authenticated signed membership; missing Plan evidence fails closed.
It compares that projection with both the standalone archive's inventory
and the authenticated inventory file consumed by the recipe and bundle. The retained archive must also
match its canonical tar envelope. Missing consumer-input evidence, different bytes or a different named
output fails verification; matching Build Digests alone is insufficient. This is publication verification
in the `pipeline-attested` lane, not admission of the deferred qualified-execution lane.

The effective composite's selected SBOM tool applies to these file producers too. The evidence owner
admits exact file-payload inspection with the pinned Syft executable and binds its evidence to each named
producer result. The `syft-file-payload/v1` method records the exact file subject and scanner digest;
a successful scan may report zero discovered packages. That result records scanner execution, not a claim
that the file has no dependencies. Publication requires this method and the selected scanner pin for each
file producer. Unsupported inspection refuses the route before work. Omitting the selected scanner or
relabeling a file as an archive is not a fallback. The final bundle's file inventory does not replace
producer evidence. Contract tests and the native AMD64/ARM64 scanner test do not establish management
rendering, signing, publication-service or installation acceptance.

Any output whose closure contains `release-inventory` requires publication, computed from the closure.
Build-only Runs and development attempt relocation fail admission with `engine-capability` before work.
Changing the prefix requires a new inventory and consuming bundle identity and evidence. Ordinary chart and
image Build identities remain destination-free.

### 5. Planning checks names, kinds and platforms; AICR checks coverage

The inventory's `bindings` field names an `aicr.run/v1beta1` `ArtifactBindings` document. Catalog overlays
must preserve the binding path and captured bytes; they cannot author, replace or remove them. NVKR reads the keys
of `charts`, `images` and `ignoredArtifacts`, without interpreting values, overlays or component selection.
Unknown API version or kind, malformed maps, ambiguous names and unknown input forms fail closed. At every
Plan compilation boundary, including generation, drift checks and nightly dispatch, rule 3 holds.
Rules 1 and 2 also hold when the producer declares `bindings`; the general inventory producer permits
omitting it. The management catalog must supply the resolver's binding document as a prerequisite.
The maintained inventory without `bindings` has no plan-time binding name/kind coverage:

1. Every inventory name is in `charts` for a `helm-oci` output, in `images` for an `oci` output, or explicitly
   in `ignoredArtifacts`. A name cannot authorize a kind mismatch or ambiguous binding.
2. Every key in `charts` and `images` is supplied by the inventory. This is stricter than AICR's selected
   component coverage: an unselected component's binding still needs an entry here.
3. Every inventory material resolves to a named output of this Run whose format is chart or image. Missing
   outputs and other formats are refused, including for ignored names.
4. The management-bundle design additionally requires every inventory image material to resolve to one
   OCI image-index output whose declared platforms are exactly `linux/amd64` and `linux/arm64`. A valid single-platform image output, an incomplete index or an
   index with additional platforms must be refused before work, including for ignored names. This platform
   admission check remains unimplemented.

Failures use `invalid-catalog` and identify the offending name before any build. An ignore permits an
inventory entry without a chart/image binding; it does not require every ignored name to be supplied.
Rule 2 assumes one composite ships every role in the shared tree. A Release shipping only some roles would
need a separately reviewed relaxation; the current contract cannot silently omit their bindings.

These rules do not establish selected-component coverage. Counterexample: a config selects an enabled Helm
component with no chart binding at all. Every supplied inventory name can pass all four rules, yet the selected component
has no covered chart. The pinned AICR resolver must reject it with `artifact-coverage-required`.

The planned catalog check resolves and bundles every config against a fixture inventory when recipes,
configs, bindings or any other captured resolver input changes, or when bound chart pins or the tool pin
change. During the Run, `aicr recipe` repeats resolution against real packaged identities before bundling. AICR accounts for every supplied inventory entry, validates its binding
or explicit ignore across the whole tree, and checks chart/image coverage for selected enabled components.
CRD ownership and binding conflicts across the shared tree can fail every config. Planning neither executes
AICR nor asserts chart-version compatibility. Maintained configs must not bypass coverage with catalog pins.

### 6. Native execution and toolchains built in the Run

Both `linux/amd64` and `linux/arm64` must have exact native tool pins and execution routes. The pinned
executable, toolchain and runner platform must agree. No emulation or cross-platform fallback is admitted.
There is one architecture-neutral bundle output per config. Producer names describe their role and remain
the same on both platforms; each output selects one native execution platform. That choice does not
select the architecture of the referenced workloads or require duplicate bundle outputs. Acceptance must exercise both native tool pins. Each required producer use retains its own
result and evidence; identical inventory bytes do not authorize sibling-result substitution.

Toolchains are built inside the same Run as explicit required internal producers under ADR-19. Their pinned
construction inputs, Build identities, native results and evidence bind the consuming build. The execution
owner authenticates the exact produced image closure before every consumer use, including the fixed
`aicr verify` step. Toolchain production and consumption are explicit acyclic edges; missing or substituted results prevent completion. Toolchains are not published or
selected as prebuilt execution images. Existing producers retain their current behavior until migrated.

A pinned compiler or build-service image may be an explicit construction input. It does not authorize
consumer execution. The runtime is built from pinned source in the Run, and a process-local receipt binds
its native image closure to the producer and Build Digest. Hosted production and consumption share one
native runner process; serialized results and caller-supplied image IDs cannot restore that receipt.
Run-built runtime admission limits the encoded OCI archive, each logical member of its outer
tar and the sum of those logical member sizes before layer decompression to 64 MiB
(67,108,864 bytes) each. The 64 MiB whole-archive limit includes tar headers and padding.
Each image layer is limited to 256 MiB (268,435,456 bytes) after
decompression. The held-file input bound and archive reader share the same 64 MiB limit;
an oversized file is refused before snapshot hashing. Refusals at the 64 MiB archive,
member and decoded-total bounds and the 256 MiB layer bound report the applicable byte
limit and observed size, using "at least" when a bounded read stops early. The outer OCI
tar reader may return at most 1,024 logical members, including directories. This count
does not include files inside image layers.
These are current admission limits, not configurable capacity settings.
The loader first imports the held OCI archive and accepts its exact config or original manifest ID,
which binds the authenticated config and layers, on the native platform. If the OCI `load` command
exits non-zero, the loader derives a Docker-compatible archive, preserving config and layer bytes.
That exit status does not establish that the container daemon refused the archive. Cancellation,
failure to start the load process, or post-load identity or platform verification failures do not
trigger fallback.
This fallback must resolve the exact config ID and native platform; a daemon-synthesized manifest is not
admitted. The original OCI production receipt remains authoritative through both import routes.
Load failures retain up to 8 KiB of raw stderr per attempt, quoted for safe display; escape sequences
can expand that prefix to 32 KiB plus quotation marks. If both imports fail while the context remains
live, both labeled prefixes are retained. Cancellation instead returns the timeout code wrapping
the context error and discards the load diagnostics. Contract tests cover both import routes and receipt
continuity; this does not establish hosted runner acceptance.
A digest-pinned base image may supply a runtime's content when the runtime is built inside the Run
and its produced image closure is authenticated before consumer execution.
The pinned AICR release executable remains a separate tool input.

An ordinary source packaging producer may select the same internal toolchain. This route admits
offline `oci-hermetic` builds without vendoring; it preserves authenticated source staging and read-only
inputs. Its source-built runtime supplies the declared command's tools, such as shell and tar. The
executor clears the image entrypoint and invokes the declared command using the authenticated runtime
identity. Networked vendoring, alternate builders and prebuilt image overrides are not admitted by this route.

An inventory image reference is one architecture-neutral OCI image-index digest covering the required
`linux/amd64` and `linux/arm64` children. It retains both native subjects and evidence; it must not substitute
the renderer's native child digest. Acquired image-index packaging authenticates both native results
and preserves their pinned child manifests. The management inventory contract additionally requires
planning to refuse a named single-platform image before execution, and inventory production to authenticate
the packaged index, both required native children and their evidence. Missing children or evidence must
prevent inventory and bundle production; the platform admission requirement remains unimplemented.
Neither one native test nor an emulated run establishes both-architecture support.

For Temporal chart 0.74.0 only, njhensley accepted a temporary exception on 2026-12-03:
`temporalio/server:1.30.3`, `temporalio/admin-tools:1.30.3` and `temporalio/ui:2.48.1` may
remain tag-rendered in seed and site bundles. The rendered-image check requires explicit opt-in,
the exact pinned chart archive and its Helm chart label; every other image remains digest-bound.
These three references do not authenticate deployed image bytes. They must not be described as
inventory-bound image identities. Chart selection and version checks still apply, and no general
catalog-pin exception is granted. [Issue 644](https://github.com/dsx-ai-factory/nvkr/issues/644)
tracks chart digest support and removal of this exception.

### 7. Reference-only delivery and credentials

Management bundles contain chart coordinates and versions and image-index digest references. They do not
contain chart archives or image bytes. The referenced charts and images are signed members of the same
Release. AICR runs offline with no credentials; chart vendoring, registry push and networked signing are not
admitted inside its sandbox. NVKR imports the original layout and signs through its own publication owner.
Product-owned payload expectations list the permitted rendered entries for each config. Bounded layout-layer
inspection must compare actual payload membership with those expectations and reject vendored chart or image
payloads; correct reference values alone do not satisfy the reference-only contract. #623 owns the content
check and must refuse a layout containing correct references plus a vendored chart archive.

The rest of the Run uses its separately scoped registry reader for acquired inputs and publication writer
for delivery. Those credentials never enter the AICR sandbox. An integrator needs Release read access;
Helm at install time needs chart-registry access; Flux needs its own source-controller credentials when used;
node container runtimes need image read access. Operators or downstream tooling supply these independently.
AICR does not provision chart-registry credentials.

Captured values may name Kubernetes Secrets, including image-pull Secrets. Secret values, tokens, passwords,
private keys and registry credential files are excluded from recipes, configs, manifests and bundles.
Product input authors and reviewers must enforce that exclusion before capture. This is a content-review
obligation, not a claimed NVKR secret detector or redaction pass: capture preserves exact authored bytes,
and credential isolation cannot remove a secret already present in those bytes. Reviewers must inspect
the complete selected file tree, including configs and values, before it is admitted as maintained content.
Install-time values and secrets are downstream inputs applied after bundling. Their values and overrides
are not covered by the signed bundle, and downstream owners validate which overrides they accept.

### 8. Production claim and outstanding product input

The hosted claim remains `pipeline-attested` with the `wrapped-build` source lane. File integrity, AICR
verification and signed Release membership establish no installed-cluster, hardware, air-gap or qualified
reproduction claim. Reference-only Helm installation uses coordinates plus version; recording a chart archive
digest does not verify the downloaded archive at install time. Verified chart fetching and install validation
belong to NVKE/AICR and the operator and remain outside NVKR's production claim.

NVKE chose its local `postgresql` chart 0.1.2 for the seed in
[issue 622](https://github.com/dsx-ai-factory/nvkr/issues/622). The site keeps Bitnami 18.5.15.
A different chart requires a distinct component and
inventory entry because the shared tree has one component namespace and at most one chart per component.
The seed recipe binds `seed-postgresql` and `seed-postgresql-image` separately from the site's
`postgresql` and `postgresql-image`. Both bundles consume the complete management inventory.

Management outputs belong to the production and floating-source nightly release composite.
The config-selection test compares both Plan selections with the product-owned config set from #623: each config must map
to exactly one selected bundle with that config's captured identity. Tests must reject a missing config
and duplicate config selection even when the duplicates use distinct output names.
Recipes target exact chart versions; source repins, authored nightly `commitVersion`, recipe versions and
values move together. The nightly repins from-source producers and preserves the released AICR tool pin.
Successful nightly rendering would establish resolution against that dispatch's artifacts, not that the
values install successfully. Both the production and nightly Plans select `management-seed-provisioned`
and `management-site-capnico`. [#614](https://github.com/dsx-ai-factory/nvkr/issues/614) tracks the
remaining work and evidence.

## Consequences

Product recipe content can be reviewed beside the producers that consume it, without making NVKR an
installation engine. Package-before-build edges and captured directory inputs extend the compiler and
executor contracts. The small ArtifactBindings name/kind reader introduces explicit format coupling;
AICR retains all selection and recipe semantics.

## Alternatives considered

| Alternative | Decision |
|---|---|
| Link the AICR SDK into NVKR | Rejected for this flow. It adds AICR's dependency graph to NVKR, runs rendering in-process and ties renderer updates to NVKR releases. The pinned executable keeps version selection in the catalog and execution in the sandbox. Revisit for a concrete in-process requirement. |
| Reimplement rendering without AICR | Rejected because it duplicates role composition, binding checks and rendering that AICR owns. |
| Derive inventory membership from bindings | Rejected because the build graph would depend on interpreting AICR data. Explicit output selection owns membership; the name/kind check only validates it. |
| Resolve early against placeholder digests | Deferred. It requires a second inventory mode; reconsider only if failures after packaging prove costly. |
| Vendor charts into the bundle | Not admitted. Vendoring needs network, credentials and Helm inside the offline sandbox and still copies no image bytes. Referenced packages already belong to the Release. |
| Publish components and bundles in separate Releases | Deferred until independent recipe iteration warrants an authenticated cross-Release producer-input contract. |
| Render only outside NVKR | Retained for development with matching recipes, config, tool pin and inventory. It does not produce a signed bundle member or declare supported configs in a Release. |

## Acceptance evidence

Implementation must supply table-driven coded-error tests for capture bounds, path and mode identity,
snapshot replay, empty-directory identity and staging, authored/material union verification (accept the
bound inventory and reject an undeclared extra file), default inventory discovery, refusal of a config
override selecting another valid captured inventory, staging mutation and collisions, directory-token
accounting, unsupported platforms and in-Run toolchain substitution. Graph tests must cover missing packages, cycles, independent named uses,
publication admission and prefix sensitivity, byte-preserving layout import and complete native index evidence.
Inventory identity tests must rebind one key to a different same-format output with the same Build Digest
and require a different inventory Build identity; #619 owns the projection and this test.
Binding admission tests must include all four rules, ignored entries, unknown schema and the missing-binding
counterexample. Platform cases must reject a valid single-platform sibling image (such as
`capi-controller-image-arm64`), an incomplete index and an index with additional platforms with
`invalid-catalog` before any build. Resolver tests must separately demonstrate refusal of that counterexample. A config-only
change selecting an unbound component must trigger the fixture catalog check and fail with
`artifact-coverage-required` before sibling packaging; #623 owns that check and test.

Capture tests must compare fresh-checkout manifests with the maintained tree's expected modes and entries.
Binding tests must refuse a different captured entry or digest even when both documents have identical keys.
#617 must test nested-material mode `0444` on initial staging and worker handoff, including refusal when
the completed tree's mode differs despite unchanged bytes.
Saved-Plan tests must reject a changed ordinary composite-owned declaration and a composite-owned/member
producer pin conflict under ADR-26. Publication verification tests must re-project signed membership and
reject a changed consumer inventory, changed archive inventory or noncanonical archive envelope. #619 must
also reject swapping two same-format signed siblings in both inventories while leaving the authenticated
Plan mapping unchanged, including when the siblings have equal Build Digests.
Test the management composite with its selected SBOM tool: supported file inspection must produce exact
subject-bound evidence, and unsupported inspection must refuse admission without output.

Image tests must refuse a named single-platform image at planning and an index missing either required
authenticated native child or its evidence before inventory production. A positive publishing Plan must
authenticate an in-Run toolchain result and deliver its exact image closure to a separately scheduled
consumer without a registry push or prebuilt fallback. On each native route, that consumer must execute
rendering and the fixed verifier using ADR-27's Run-built `/nvkr-runtime` launcher, which sets the fixed
umask and replaces the image environment. An incompatible
produced image must fail with no result and no prebuilt fallback. #618 owns these execution tests.

Native execution must be recorded independently for AMD64 and ARM64, including fixture resolution and
real-inventory rendering. For every config, compare the successful layout's rendered chart coordinates and
workload image-index references with its intended selection and same-Run inventory. Product owners must
also provide config-specific expected roles and values; substituting another config's otherwise valid
layout must fail that comparison even if its chart and image references match. #623 owns those expectations
and catalog checks. On each native route, a structurally valid management layout that fails the fixed AICR verification must yield no producer result
or packaged output. These are bundle-content checks; they do not establish installation acceptance.
Hosted signing/publication, independent consumer verification and downstream installation each require their own evidence. This documentation change supplies none of those runs.
