# ADR-34 — Management-cluster bundle inputs

- **Decision status:** Accepted design (2026-12-02), management-cluster bundles with in-Run toolchains under [#615](https://github.com/dsx-ai-factory/nvkr/issues/615).
- **Implementation maturity:** Authored input capture and staging, inventory production, binding name/kind checks and ordinary composite outputs are implemented. The Run-built runtime route is implemented; [runtime evidence](https://github.com/dsx-ai-factory/nvkr/pull/651) records its execution scope.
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
tree; `configs/` holds one AICR config per bundle. Initial configs are `seed-provisioned` and `site-capnico`.
Roles are `nvke-seed` and `nvke-site`; provider mixins are AICR data. Product owners review values, bindings,
install order and role/provider content. NVKR maintainers own capture, pins and execution contracts.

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
each file's exact bytes. Directory entries include their path, entry type and normalized mode, including
empty directories; adding or removing an empty directory changes the manifest. The canonical manifest is
an input to the producer's typed `nvkr.build` identity
under ADR-01/02. Raw SHA-256 identifies only a file's bytes. It does not replace the structured identity or
authenticate a caller's manifest. A path, executable-bit or byte change changes the Build Digest; host paths and read
times do not enter it. Files normalize to 0444 or 0555 according to executable bits, directories to 0555;
host read/write permissions and umask do not enter Build identity.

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
Every directory in the exposed tree, including implicit parents, has mode `0555`. Authored files retain
their manifest modes. No other entry is admitted, and no material may overwrite an authored entry.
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
offline `aicr verify` gate precedes byte-preserving layout import and packaging.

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

ADR-20 owns its canonical publication-bound identity: schema, exact publication prefix and sorted material
names, output formats and logical Build Digests. The bindings file is captured as an admitted compile input
and checked before work; the recipe tree's file manifest also binds its bytes into consuming builds.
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

Any output whose closure contains `release-inventory` requires publication, computed from the closure.
Build-only Runs and development attempt relocation fail admission with `engine-capability` before work.
Changing the prefix requires a new inventory and consuming bundle identity and evidence. Ordinary chart and
image Build identities remain destination-free.

### 5. Planning checks names and kinds; AICR checks coverage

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

Failures use `invalid-catalog` and identify the offending name before any build. An ignore permits an
inventory entry without a chart/image binding; it does not require every ignored name to be supplied.
Rule 2 assumes one composite ships every role in the shared tree. A Release shipping only some roles would
need a separately reviewed relaxation; the current contract cannot silently omit their bindings.

These rules do not establish coverage. Counterexample: a config selects an enabled Helm component with no
chart binding at all. Every supplied inventory name can pass all three rules, yet the selected component
has no covered chart. The pinned AICR resolver must reject it with `artifact-coverage-required`.

The planned catalog check resolves and bundles every config against a fixture inventory when recipes,
bound chart pins or the tool pin change. During the Run, `aicr recipe` repeats resolution against real
packaged identities before bundling. AICR accounts for every supplied inventory entry, validates its binding
or explicit ignore across the whole tree, and checks chart/image coverage for selected enabled components.
CRD ownership and binding conflicts across the shared tree can fail every config. Planning neither executes
AICR nor asserts chart-version compatibility. Maintained configs must not bypass coverage with catalog pins.

### 6. Native execution and toolchains built in the Run

Both `linux/amd64` and `linux/arm64` must have exact native tool pins and execution routes. The pinned
executable, toolchain and runner platform must agree. No emulation or cross-platform fallback is admitted.
There is one architecture-neutral bundle output per config. Each producer names one native execution
platform; that choice does not select the architecture of the referenced workloads or require duplicate
bundle outputs. Acceptance must exercise both native tool pins. Each required producer use retains its own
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
The pinned AICR release executable remains a separate tool input.

An ordinary source packaging producer may select the same internal toolchain. This route admits
offline `oci-hermetic` builds without vendoring; it preserves authenticated source staging and read-only
inputs. Its source-built runtime supplies the declared command's tools, such as shell and tar. The
executor clears the image entrypoint and invokes the declared command using the authenticated runtime
identity. Networked vendoring, alternate builders and prebuilt image overrides are not admitted by this route.

An inventory image reference is one architecture-neutral OCI image-index digest covering the required
`linux/amd64` and `linux/arm64` children. It retains both native subjects and evidence; it must not substitute
the renderer's native child digest. An acquired image pair needs admitted aggregate packaging before this
contract can be exercised. Neither one native test nor an emulated run establishes both-architecture support.

### 7. Reference-only delivery and credentials

Management bundles contain chart coordinates and versions and image-index digest references. They do not
contain chart archives or image bytes. The referenced charts and images are signed members of the same
Release. AICR runs offline with no credentials; chart vendoring, registry push and networked signing are not
admitted inside its sandbox. NVKR imports the original layout and signs through its own publication owner.

The rest of the Run uses its separately scoped registry reader for acquired inputs and publication writer
for delivery. Those credentials never enter the AICR sandbox. An integrator needs Release read access;
Helm at install time needs chart-registry access; Flux needs its own source-controller credentials when used;
node container runtimes need image read access. Operators or downstream tooling supply these independently.
AICR does not provision chart-registry credentials.

Captured values may name Kubernetes Secrets, including image-pull Secrets. Secret values, tokens, passwords,
private keys and registry credential files are excluded from recipes, configs, manifests and bundles.
Install-time values and secrets are downstream inputs applied after bundling. Their values and overrides
are not covered by the signed bundle, and downstream owners validate which overrides they accept.

### 8. Production claim and outstanding product input

The hosted claim remains `pipeline-attested` with the `wrapped-build` source lane. File integrity, AICR
verification and signed Release membership establish no installed-cluster, hardware, air-gap or qualified
reproduction claim. Reference-only Helm installation uses coordinates plus version; recording a chart archive
digest does not verify the downloaded archive at install time. Verified chart fetching and install validation
belong to NVKE/AICR and the operator and remain outside NVKR's production claim.

Seed PostgreSQL awaits NVKE input: which chart is suitable, and whether it differs from the site's chart.
No development chart is selected by this decision. A different chart requires a distinct component and
inventory entry because the shared tree has one component namespace and at most one chart per component.

Management outputs belong to the production and floating-source nightly release composite once implemented.
Recipes target exact chart versions; source repins, authored nightly `commitVersion`, recipe versions and
values move together. The nightly repins from-source producers and preserves the released AICR tool pin.
Successful nightly rendering would establish resolution against that dispatch's artifacts, not that the
values install successfully. The catalog, scanner change, schema migration, runtime, inputs and nightly
wiring are follow-up implementation slices of [#614](https://github.com/dsx-ai-factory/nvkr/issues/614).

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
Name/kind tests must include all three rules, ignored entries, unknown schema and the missing-binding
counterexample. Resolver tests must separately demonstrate refusal of that counterexample.

Native execution must be recorded independently for AMD64 and ARM64, including fixture resolution and
real-inventory rendering. Hosted signing/publication, independent consumer verification and downstream
installation each require their own evidence. This documentation change supplies none of those runs.
