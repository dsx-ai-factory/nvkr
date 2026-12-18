# Create or change customer inputs

Translate the requested outcome into named outputs and supported capabilities before choosing files. Read the
selected revision's [catalog guide](../../../../docs/catalogs-and-components.md), [concept
reference](../../../../docs/user-concepts.md), [input index](../../../../inputs/README.md), and the nearest maintained example. Customer requests for
"recipes" usually mean catalog producers; do not introduce a retired authored Recipe schema.

For AICR, read the [maintained bundle inputs](../../../../inputs/definitions/accelerated-clusters/README.md). Select exact upstream
recipe coordinates and renderer producers through `bundle-oci`; upstream AICR recipes remain producer
inputs. Preserve preview and hardware support limits. Generic Helm deployment bundles are distinct from
native `helm-oci` chart artifacts, and file inventories do not establish deployment or air-gap readiness.

| Requested change | Authored owner |
|---|---|
| Outputs, components, platforms, formats, shared catalog candidates, default and per-output catalog stacks (base + ordered overlays), purpose-selected tools, Helm/APT bindings | Definition |
| Runtime, runner/classes, resource ceilings, destination, credential references, signing policy | Environment |
| Source declarations, version constraints, complete producer commands, materials, output metadata and build toolchains | Catalog `registry.yaml` |
| Replace a producer or substitute an admitted toolchain for a defined scope | Catalog overlay referenced from a Definition catalog stack |
| Exact source or acquired-artifact pins | CLI-managed `pins.lock.yaml` |

Create a customer-owned input directory or edit the explicitly selected existing inputs. Copy a suitable
example only after checking its paths and scope; rebase relative references deliberately. For a new single-output
Definition, `definition init --destination <in-checkout-file>` prints a starting file from explicit catalog
components and a selected format, with catalog references relative to that destination. Follow the
[lifecycle guide](../../../../docs/lifecycle.md#start-a-small-executable-definition) for the root and Environment
selection rules. Read the current
loader/schema and admitted examples rather than inventing fields. Prefer declarations using supported builders
over new NVKR Go code. Never place real credentials in YAML or generated Plans.

Keep the Definition/Environment boundary intact. Select exact producer keys and required material closure;
matching names or source URLs do not imply interchangeability. Output-specific catalog stacks are complete and
overlays bind exact predecessors. An optional top-level `catalogs` list must contain exactly one complete
match for each output without an override; order never breaks collisions. Use an explicit override for
ambiguous names, and inspect the selected catalog through `run plan`. The singular `catalog` still owns
shared utility and action pins. Do not silently refresh a stale overlay or independently bump a derived
pin-set member.

For GitHub generation or standalone CLI diagnostics, follow [pipeline input admission](../../../../docs/generate-pipeline.md#generate-and-check-the-bundle)
to classify selected external images in the Environment before work. Maintained disk
jobs build and admit their own Packer runtime. Private startup and ordinary hosted
image routes remain unsupported.

Publication format selection belongs to the Environment. Read the [OCI representation
contract](../../../../docs/publication-architecture.md#oci-representation) before selecting
`publication.ociRepresentation`. Omission preserves the existing format. An explicit compatible selection
changes newly constructed NVKR wrappers before identity freezing; registry errors never authorize rewriting
identified artifacts, imported producer manifests or signed evidence. Registry and consumer acceptance still
require their own evidence. `helm-standard-v1` selects the narrower standard Helm profile; signed envelopes
and non-Helm outputs still require registry support for their own media types.
Use the same guide's registry diagnostics to inspect API observations and structured failure guidance;
do not infer an OCI feature version from the V2 base endpoint or request a hidden write probe.

## Run diagnostic suites

Use `nvkr test --validation-config <validation-profile> [check-name]` only for an explicitly requested suite run
against built artifacts. Read the [diagnostic checks guide](../../../../docs/external-test-output-contract.md#run-configured-diagnostic-checks)
for supported sources, prerequisites and capture limits. These outputs grant no qualification authority.
`definition validate` and `catalog validate` remain offline input checks; the old top-level `validate`
spelling is a deprecated alias for `test`.

## Review changes with the CLI

Capture a baseline Plan if valid inputs already exist. Use a fresh scratch directory for Plans and alternative
generated bundles, keeping the customer's managed workflow untouched. The selected revision's [pipeline
guide](../../../../docs/generate-pipeline.md) provides exact scratch generation/check commands, and [Plan
inspection](../../../../docs/plan-and-graph-inspection.md) owns canonical JSON, graph, and semantic
comparison.

The normal validation sequence uses:

```sh
bin/nvkr definition validate --definition <definition-file>
bin/nvkr run plan --definition <definition-file> --environment <environment-file> --format json
bin/nvkr run diff --before <baseline-plan> --after <changed-plan> --format json
```

Angle-bracket values are placeholders, not runnable examples. Save `run plan --format json` stdout unchanged as the
canonical Plan; pretty JSON is display-only. For newly created inputs without a valid baseline, explain their
new required outputs instead of fabricating a comparison.

Use `catalog inspect --catalog <catalog-dir> <component>` to read a component and its material closure.
Use `catalog inspect --catalog <catalog-dir> --source <source>` for the validated source pin as JSON.

For source changes, inspect `catalog pin --help` and `catalog bump --help`; use their documented `--check`
preview where supported, then apply the explicitly requested update. Source pin flags precede the positional
source key. Use `catalog pin-artifacts` for its supported acquired-artifact path, reading its distinct options
rather than assuming every pin command has check mode. Derived members update through their owning source. Release
export files are declared in `exportFiles` in `registry.yaml` and pinned by `catalog pin`/`bump` together with their
source; do not hand-edit the lock. The
[pin-set guide](../../../../docs/generic-pin-set-example.md) and [catalog maintenance
guide](../../../../docs/catalog-maintenance.md) cover coordinated updates and matching generator identity.
`catalog bump --all FAMILY` without a catalog path selects only the reviewed maintenance family's explicit roots
and consumer closure; `--all --catalog PATH` retains single-catalog behavior. Preview the declared scope before
applying. Keep independent cohorts and the separately authored commit-only packaging stream explicit.

Export specs and templates are written in YAML. The spec selects `output: {format: yaml}` or
`output: {format: json}`. JSON preserves template key order and schema-validated scalar types, uses
two-space indentation and one trailing newline without HTML escaping, and drops YAML comments.
JSON normalizes number spellings (`1.10` becomes `1.1`, `0755` becomes `493`); quote a value whose spelling
matters, for example `version: "1.10"`.
Signed files use `<name>.yaml` or `<name>.json`; the bundle appends `.sigstore.json`.

Export `push` defaults on only for GitHub production publication with cosign keyless signing to
`ghcr.io` or `registry.gitlab.com`, without a local publication profile. Set `push: false` to opt out.
Other execution or registry routes default off and refuse an explicit `push: true` with
`NVKR-E-ENGINE-CAPABILITY` before fetching export files. Anonymous loopback HTTP is available for diagnostics.
The platform-token profile applies
[destination package admission](../../../../docs/generate-pipeline.md#platform-token-destination-setup) to
`<repositoryPrefix>/exports/<name>`, including metadata-only initialization for private/internal
publishing repositories and job-token private/internal admission (with exact repository linkage verified for public-visibility destinations and public publishing repositories). A publishing Definition cannot
name an output `exports` (also reserved: `release` and `releases`). When push is enabled, the full repository
path, including `exports/<name>`, must fit the OCI client's 255-character limit; a long prefix or export name
can exceed it. The Plan captures these settings. Supported production generation emits export jobs after
Release publication and verification; development and build-only GitHub Plans retain the captures without
export jobs. These paths are contract-tested, with no recorded hosted export acceptance Run.

When a pin feeds configured producer copies, follow the maintenance guide's
[producer-copy sequence](../../../../docs/catalog-maintenance.md#maintain-producer-copies): check the old
baseline before pin mutation, regenerate the configured overlays before dependent Run bundles, and require
all byte-exact checks to pass. Keep excluded variants and downstream profile streams explicit. For new
lock-derived environment values, use opt-in `sourceMetadata`; for argv and artifact paths use `sourceRecipe`
as described in the maintenance guide. Exact-tag bindings can describe commits; semantic release-version
bindings require an explicit packaging stream for commit-only pins. `sourceBound` maintenance declarations
retain a complete producer contract and bind one named producer's source identity. Report changed Plan and
Build Digests when migrating bindings.

Never hand-edit `pins.lock.yaml`, generated `.github/workflows/nvkr-run-nvke.yml`, managed `.github/nvkr-run-nvke/`
members or generated `.gitlab/nvkr-run/` members. GitLab's root stays operator-owned, selected by
`gitlab.ciConfigPath` (default `.gitlab-ci.yml`), and must exist before generation. `gitlab.rootLayout` defaults
to `single-include`, containing only its exact generated local include; `bridge` allows repository jobs plus
exactly one constrained child-pipeline bridge. Follow the [native GitLab guide](../../../../docs/generate-pipeline.md#native-gitlab-execution).
Use the selected inputs and same CLI identity for generation and `--check`. Root generation is
appropriate only when explicitly updating that root's owned bundle; alternate examples belong in a scratch
root. For a GitLab bundle, copy or create a conforming root at `<scratch-root>/<ciConfigPath>` (default
`.gitlab-ci.yml`) before generating there, because generation reads the root under `--root`. Follow the maintained Definition's own instructions when its committed bundle uses a different generator
stamp.

Review the authored diff, complete generated workflow diff where applicable, and before/after Plan. Explain
affected outputs/Build Digests, execution and destination changes, remaining capability constraints, and
validation failures. Plan differences predict changed logical build inputs; artifact byte identities remain
unknown until execution. Local validation does not authenticate a fetched producer or prove its command works.

A bounded learning exercise is the [authoring lab](../../../../docs/examples/authoring-lab/README.md). It uses
fresh local fixtures and retains identity comparisons without Docker or producer execution; its local fixture
Git commits are not customer repository commits. Use it only for a tutorial or explicit validation exercise,
not as a substitute for editing the customer's inputs.
