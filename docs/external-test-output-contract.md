# External test output contract

`pkg/nvkr/testresults` describes outputs supplied by external test producers. Its lane is **none
(descriptive)**. It supplies an interface, wrapper validation and deterministic serialization, with no
producer implementation, execution, report parser, file collector, signing or qualification integration.

## Producer boundary

`Producer.Produce(context.Context) (Output, error)` is the output implementation interface.
[ADR-16 §6](adr/0016-release-gates-and-digest-first-selection.md#6-passive-external-qualification-handoff--deferred-producer-protocol)
owns its execution and authority boundary. The fields below describe its output; execution requires the separate explicit diagnostic profile below.

`Output` uses schema `nvkr.dev/test-results-output/v1`. It describes `ProducerIdentity`,
`SuiteSelection`, optional `HarnessIdentity`, `Reports []ReportReference`,
`Environment []EnvironmentFact`, `CaptureStatus` and optional NVKR `Binding`. Suite
name/selection/revision and harness name/version stay separate. Raw credentials do not belong in output.

`CaptureStatus` is `complete` or `partial`. Complete requires at least one report reference; partial
may contain none. This declares capture availability, not suite success, format validity or passing tests.
A normal nonzero harness exit can accompany complete capture: original bytes, terminal wrapper cleanup,
matching observations and live subject bindings must all be retained. The observed `harness/process.exitCode`
fact has an unknown cause and cannot distinguish failed tests from a late harness failure. CLI success means
capture completed, not that reports are valid, a suite completed or tests passed. Signals, launch failure,
timeout/cancellation, capture I/O errors, missing results, identity drift and failed wrapper cleanup remain
partial/error. An error may accompany partial diagnostic output. Metadata status is `declared`, `observed`, `unknown`
or `unavailable`; unknown/unavailable carries no value. Environment facts have explicit scope and
`before`, `during`, `after` or `unknown` phase. Observed metadata is descriptive, not independently
authenticated. Missing data stays absent or unknown; never fabricate a Run/attempt, timestamp,
installed artifact, successful cleanup or passing result.

## Original report references

A producer may reference original JUnit XML, CTRF JSON, or both. `ReportReference` declares format,
profile, opaque location, exact SHA-256 and byte length. Validation never opens that location or
recomputes its digest. A future collector must independently check the original bytes. Independent
JUnit/CTRF files need no conversion link. Optional `DerivedFrom` names another included original
reference, with one derivation step only; it proves no conversion. No report bytes are rewritten.

Formats are `junit-xml` and `ctrf-json`. JUnit requires a named producer dialect; no universal JUnit
schema or planned adapter is admitted. CTRF requires profile `ctrf-0.2.0`, referring to
[working draft 0.2.0](https://github.com/ctrf-io/ctrf/blob/e325eb33c7662a208bfa4d093a41cc55439d6e6a/spec/ctrf.md)
and its normative
[Draft-07 JSON Schema](https://github.com/ctrf-io/ctrf/blob/e325eb33c7662a208bfa4d093a41cc55439d6e6a/schema/ctrf.schema.json),
pinned to commit `e325eb33c7662a208bfa4d093a41cc55439d6e6a` from October 10, 2026.
The upstream [license](https://github.com/ctrf-io/ctrf/blob/e325eb33c7662a208bfa4d093a41cc55439d6e6a/LICENSE)
is MIT. Referencing that source establishes neither dependency approval nor format validation.

Authoritative format validation is deferred. The dependency set has no JSON Schema validator, and
no JUnit profile parser is supplied. Wrapper validation does not interpret result counts, evaluate
coverage or judge results passing. A format label is not a validity claim.

## Run configured diagnostic checks

`nvkr test` delegates through SDK `Client.Test` to `validation.RunFiles`. No argument runs
the profile's configured supported checks; one positional name selects that configured check. Supply
flags before the optional check name, following the existing CLI parser convention:

```sh
nvkr test --validation-config validation.json --workspace .nvkr/validation
nvkr test --validation-config validation.json --workspace .nvkr/validation cluster-conformance
```

The former `nvkr validate` spelling is a deprecated alias: it runs the same checks and writes a notice to
stderr. SDK callers use `Client.Test`; `Client.Validate` forwards to it during the two-minor-release window.
The deprecated `--config` flag also remains accepted for two minor releases and emits its own notice on stderr.
Result schemas, canonical stdout and exit statuses are unchanged.

Published-source execution requires Linux support. The [complete local Run route](#complete-local-diagnostic-runs)
also admits Darwin ARM64 tools. Both routes require a complete embedded HTTPS kubeconfig and an explicitly
acknowledged existing disposable local cluster. That acknowledgement proves neither locality nor exclusive
ownership; selected tools execute on the host with cluster credentials, without a sandbox. See
[ADR-18 §3](adr/0018-pipeline-ir-and-ci-adapter-emission.md#3-helper-owned-isolation-and-narrowly-admitted-native-arc-disks).
For `source.kind: published`, product and tools roots must be signed `per-output-v1` hosted publications carrying a qualification handoff;
unsigned local/dry-run and legacy aggregate outputs cannot supply this capability. Both policy paths name
independently selected qualification-policy documents in the [M3 policy format](lifecycle.md#authenticate-a-qualification-candidate).
Set `NVKR_GITHUB_TOKEN` for producing-Run and handoff reads. Trust policy and verifier pins remain independent
of downloaded records.

The profile explicitly selects a published source and independently selected policy. Replace the
reference placeholder with the immutable publication root; there is no automatic latest lookup:

```json
{
  "source": {
    "kind": "published",
    "reference": "<publication-repository>@sha256:<reviewed-root-digest>",
    "policy": "qualification.yaml"
  },
  "checks": [{"name": "cluster-conformance", "suite": "kube-conformance", "harness": "hydrophone", "config": "conformance.json"}]
}
```

Registry authentication is explicit. The CLI selects anonymous access only when `NVKR_REGISTRY`,
`NVKR_REGISTRY_USER` and `NVKR_REGISTRY_PASSWORD` are all absent. Otherwise supply the complete
host-scoped tuple; partial credentials fail owning admission. SDK callers must set
`ValidationOptions.Registry.Anonymous = true` or supply complete matching scoped credentials.
Registry reads use the selected anonymous or host-scoped transport, and OCI cosign children receive private
Docker/Podman configuration rather than ambient configuration. This does not disable every cosign provider
keychain: ambient cloud/provider variables and helper lookup may still affect cosign verification. Anonymous
transport selection is not proof of anonymous cosign provider access. Provider read credentials remain
independently explicit; registry/provider secrets are not forwarded in the cluster tools' restricted environment.

Relative policy and check-configuration paths resolve beside the profile. Lifecycle owns publication,
source-Run lookup and artifact authentication; customers need no GitHub Run URL. An unsigned local
Run or record cannot restore that hosted receipt. The separate explicit local diagnostic route below
captures local bytes through its own concrete lifecycle owner. This route supports native
Linux tools and Darwin ARM64 tools. Darwin uses owner-private executable snapshots with byte
checks before/after commands and joined cleanup; it does not provide Linux sealed execution
against a hostile same-user writer. Published-source validation remains Linux-only.
Linux OCI suite images and exact Run/output bindings are unchanged.
Check `name` is a configurable unique instance name; `suite` and `harness` select separate supported
protocols. The initial suite/harness pair is `kube-conformance` / `hydrophone`. Unsupported pairs,
including user/AI adapters, return `CodeUnsupported` before provider or harness work. New producers
can implement the shared interface but require a concrete supported adapter; no plugin framework, shell
configuration, Definition/product detector or implicit applicability rule is implemented.

The producer configuration independently selects its tools publication and policy:

```json
{
  "toolsSource": {
    "reference": "<tools-publication-repository>@sha256:<reviewed-root-digest>",
    "policy": "tools-qualification.yaml"
  },
  "runner": {
    "hydrophone": {"output": "<executable-output>", "member": "<bundle-member>", "platform": "linux/arm64"},
    "kubectl": {"output": "<executable-output>", "member": "<bundle-member>", "platform": "linux/arm64"},
    "conformanceImage": {"output": "<conformance-image-output>", "platform": "linux/arm64"},
    "busybox": {"output": "<busybox-image-output>", "platform": "linux/arm64"},
    "kubeconfig": {"path": "cluster.kubeconfig", "digest": "sha256:<access-file-digest>"}
  },
  "timeouts": {"run": "2h", "command": "1m", "cleanup": "5m", "startup": "5m"}
}
```

This fragment shows source/member selection; the remaining runner fields are required: `context`,
`cniSelector`, optional `cniNamespace` (defaults to `kube-system`), declared `imageVersion`, `suiteName`, `role: local`, `disposableCluster: true` and explicit `targets`. Each target specifies
`output`, `namespace`, `labelSelector`, `container`, and positive `requiredReplicas`.
The complete profile's source and suite/harness selections are admitted before execution; each
referenced producer configuration is admitted when its check starts. Invalid settings for a later
check can therefore stop execution after earlier checks have run. Outputs retain the producer's
suite name and follow execution order; profile instance names are not serialized into the output.
Invoke one named check when a consumer requires an explicit invocation-to-result association.

Environment overrides are unsupported. Relative tools-policy and kubeconfig paths resolve beside
this configuration. Product and tool sources are independently selected and may name the same
publication root. `conformanceImage` and `busybox` select exact native OCI image outputs from the same authenticated tools publication; raw
caller image references are not accepted. `imageVersion` is declared protocol metadata checked against
server major/minor, not source/version proof. Harness version remains explicitly unknown.

Tools use ordinary catalog-produced executable outputs, authenticated by the existing lifecycle
owner before exact member export, holding both publication receipts through use. No globally installed
Hydrophone/kubectl or caller-supplied executable path/digest is selected. Member exports undergo
native static Linux executable checks. The example names are placeholders, not an approved tool
catalog or published candidate. Tool source/security approval must be established for the selected
publication; exact-byte authentication alone supplies no such approval. Kubeconfig is a self-contained,
owner-only pinned access input for an existing disposable cluster. The acknowledgement is operator
responsibility, not proof of locality or exclusive ownership.

The current binding supports selected native OCI images only. Before/after API checks match PodSpec
and image-ID to the authenticated native manifest selected by node platform, and compare
the `kube-system` namespace UID as a cluster-identity surrogate, plus mapped pod/node/container
identities and restart counts. They describe those two snapshots, not
continuous identity during execution, installed-byte attestation or coverage of unmapped outputs/index
children. No cluster is provisioned. Site/tenant execution is unavailable. The previously reviewed
[Hydrophone `5fe47daaff5fe025215cb257118dc2a0e643e1d6`](https://github.com/kubernetes-sigs/hydrophone/blob/5fe47daaff5fe025215cb257118dc2a0e643e1d6/cmd/root.go)
has name-based automatic normal cleanup; that source review does not establish the revision of a
selected published executable. Wrapper recovery retains UID preconditions.

Hydrophone directly runs the upstream Ginkgo conformance suite and fetches original JUnit. The initial
adapter selects that narrow route. [Sonobuoy](https://sonobuoy.io/docs/v0.56.7/plugins/) offers broader
plugin orchestration and [archive/result processing](https://sonobuoy.io/docs/v0.56.7/results/); it was
not rejected because of a demonstrated technical failure. That additional control plane is not required
by this initial adapter. No report parsing, CTRF conversion or passing verdict is supplied. The CLI
emits a canonical array of output descriptions, preserving partial outputs and original errors. These
outputs never activate qualification signing or publication; external execution of this rewritten route
is not yet established.

## Plan what to validate for a release

`nvkr release validation-plan` describes what to validate for one published release. It runs no validation target and no
executor. It authenticates the release root under a qualification policy, reads the outputs the signed root binds and the
sources the SBOMs it binds record for each output, and builds a validation plan (`nvkr.dev/validation-plan/v1`) from the
planners an authored directory lists. The planners are built into `nvkr`, and `nvke-qualify` is the only one. The
planners directory, its configuration and each planner's own files are checked before the release is reached, and a
configuration that names a planner this build lacks stops there with a coded `NVKR-E-UNSUPPORTED` error that names it.
The command then reaches a registry to authenticate the release, so it needs the credentials and the pinned `cosign`
that reading a release needs.

```sh
nvkr release validation-plan \
  --reference <repository>@sha256:<reviewed-root-digest> \
  --qualification-policy qualification.yaml \
  --planners inputs/testing/planners \
  --planner-var nvke-qualify.overrides=os-image-amd64=https://images.example.test/node-amd64.qcow2 \
  --plan-out validation-plan.json
```

The plan is a list of targets sorted by id. Each target names the executor that runs it and the inputs that
executor takes, so independent workflow jobs can run the targets in parallel. A target's inputs list every
component the executor is given, each with the version, the registry reference (digest-pinned for a release component) or served URL
that applies to it, and an origin: `release` for a value read from the authenticated release, `declared` for a
version a reviewer wrote down, `override` for a version or a url a person supplied for this run, and `resolved` for a value
the planner's own strategies produced, which the release does not vouch for. The plan checks what it can see. A
`reference` that carries a scheme is refused, so a download URL never lands in the reference field, and the
reference of a release component must be a canonical `repository@sha256:digest` reference. A `url` is an https URL
with a host and no credentials, query or fragment, and a release component served at a url carries the
`payloadDigest` of its raw bytes from the release's signed metadata, which a job checks the bytes it fetches against.
The plan also holds a release component to the release it was given. A component that supplies a reference or a payload
digest names exactly one output, carries that output's payload digest (and may leave it out only when the output
records none), and carries a version, when it has one, that sources of that output record. A component that supplies
neither, such as a version read from a source's tag, carries a version that some output or source of the release
records. A test origin repository carries no credentials. A value is read as a URL when it contains `://` or starts
with two slashes. It must parse, be hierarchical, name a host, where a port alone is not one, unless it is a `file`
URL, and have no userinfo, query or fragment. A value that starts with three slashes is a local path and is not read as
a URL, so a `?` or `#` in it is part of the path, as in `/tmp/repo?version`. An scp-style address such as `host:path`
has no `://`, so it is never read as a URL. A URL carries no userinfo at all, including the user `git`, while the scp
form below accepts `git@host:path`. A Git
remote-helper address, `<transport>::<address>`, is refused whatever its address holds. A value with no scheme is a
local path or, when a colon appears in its first slash-delimited segment, an scp-style address, `[user@]host:path`,
whose user, when it names one, is `git` and which has no query or fragment. An scp-style address with no user whose
pathname holds both an at sign and a colon, such as `host:a@b:c`, is refused, because it is shaped like userinfo with
a password. The origin matches a source the release records by repository, commit and tree hash, and by
tag only when the origin supplies one, and when it names a release component, a source of what that component names by
reference, payload digest or version. A version that outputs built from different sources share names no single
source, and the refusal says so. Which origin a value carries is each planner's rule. The `nvke-qualify` planner holds these. A url a person supplies
for an output that the release names by raw digest keeps its origin, because that digest authenticates the bytes. Any
other url has no digest behind it and carries the `override` origin, and a url with no `payloadDigest` is
unauthenticated. A component whose version and location come from different kinds of source is refused, because one
origin cannot say who vouches for each. A node image also carries the `payloadDigest` of its raw bytes from the
release's signed metadata and an https `url` on the artifact CDN. The `url` is the key object-store publication gives
a payload, which is assumed to be where the image was published, and nothing checks that an object is there, so a job
fetches it and checks the bytes against the `payloadDigest`. The executor pulls by digest and never reads the
release again.

A plan is used only inside the workflow run that generated it. It is never stored or committed, because the origins
are claims made by an unsigned file and mean something only while the plan stays in the run that checked the
release. Passing the plan between the jobs of that same run, for example as a run artifact, stays inside the run.

The command takes flags only. The plan flags belong to it alone, and `validate` refuses them. It also takes the
common `--ui` and `--no-color` flags. The plan is one document with no interactive view and no color, so they change
nothing about it, and `--ui=tui` is refused.
`--planner-var` is `planner.key=value`, and each occurrence is taken as given and never split at a comma, so one
value can hold two assignments. Only that planner receives it, and each planner rejects a variable it does not take
and owns the form of its values. A malformed assignment is refused by its position and its value is not printed. Before the release is reached, the planners directory is copied, the configuration is
admitted, each planner's own configuration file must exist and be a regular file, and a planner that checks its own
documents and values does so. The same release and inputs produce byte-identical output.

A failure returns a coded error and writes nothing, with these exceptions. The planner plans are written before the
plan, so a failure while writing the plan leaves the planner plans in `--planner-out`. A short write to standard
output can leave a prefix of the plan there. A file is written by a rename, so a failure after the rename leaves that
file. Cancellation is checked after planning, before each file is published and immediately before the plan is
printed to standard output, and a write that has started completes. A cancellation after some planner plans were
published therefore leaves them in `--planner-out`. `--plan-out` and `--planner-out` are refused before the first
write when they name the same file, and also when their paths differ only by case, because on a case-insensitive
filesystem they are one file. Paths are compared after symbolic links and parent references are resolved the way the
filesystem resolves them, so `link/../plan.json` names the parent of the link's target. A parent reference that
follows a directory that does not exist is refused as ambiguous.

A target also carries a `testOrigin`, which is the repository, commit and tree hash its tests are checked out
from. It is the source of the producer of one of the target's components, read from the SBOMs the release's signed root binds to the output,
and a plan never takes a branch, a tag or a path from the caller. The tree hash is required. A target can name the
component its origin belongs to in `testOrigin.component`, which must be one of its components and cannot be a
value supplied for the run. A target has one origin, so
tests from another repository are another target.

The `nvke-qualify` planner needs no NVKE checkout for a published release. It imports the source the release was
built from, at the repository, commit and tree hash the release's SBOMs record for it, into a private directory that it deletes afterwards,
and NVKE's strategies read tool pins and package locks from it. A node image's package locks are read at the commit
the node image was built from. When that is another commit of the same repository than the one imported, it is fetched
into the same directory and checked against its recorded tree hash, and a node image from another repository, or node
images built at different commits, are refused before anything is fetched. This needs `git` and network access, and the plan always
reads the source the release was built from. The planner admits only the registry
strategies that read the source tree or the release, which are `makeVar` without a `path`, `lockedPackage`, `url` and
its own release strategies, and refuses a registry that names another of NVKE's strategies. Source import refuses
`GIT_CONFIG_COUNT` and `GIT_CONFIG_KEY_n` entries that are not `insteadOf` redirects, so planning fails when the
environment carries them. NVKE starts its own `git` commands with the planner process's environment, and Git reads
`GIT_DIR`, `GIT_OBJECT_DIRECTORY` and similar variables ahead of the directory a command runs in. The planner therefore
runs in a child process with a closed environment, which has the variables Git, source import and the executables they
start need (`PATH`, `HOME`, `XDG_CONFIG_HOME`, `TMPDIR`, the locale, `SSH_AUTH_SOCK`, the proxy and certificate settings,
and the `GIT_CONFIG_*` redirects) and no registry password or CI token. The child removes every
`GIT_*` variable from its own process before NVKE runs and hands them to source import alone. A Git variable in the
caller's environment cannot send a read of the release's lock files to another repository.

A planner can make a plan in its own format. `--planner-out <dir>` writes it to
`<dir>/<planner>.json` in canonical encoding, and a target the planner links to it names its typed digest in
`source.plannerPlanDigest` (`nvkr.planner-plan/v1`), which is recomputed by decoding the file and canonicalizing the
value and is not a hash of the file's bytes. A planner that makes no plan, or a target it does not link, carries no
digest, and a digest that is present must name a plan that planner returned. A planner name is one name of letters,
digits, underscores and hyphens, at most 64 characters, so it is always a safe file name, and two names that differ
only by case are refused because their files would collide. The validation plan does not carry these plans, and an executor takes everything it needs
from its target. When `--planner-out` is supplied, the planner plans are written before the plan, so a written plan
never names a file that was meant to be written and is missing. A plan written with `--plan-out` alone names plans it
does not retain.

A planners directory holds `config.yaml` and each planner's own files. Each entry pairs a built-in planner
with the executor that runs its targets and the planner's own configuration. Planners are a closed set
compiled into `nvkr`, and executors are workflow jobs that this repository does not run. The smallest valid
`config.yaml` lists one planner and the file its entry names:

```yaml
apiVersion: nvkr.dev/validation-planners/v1
kind: ValidationPlanners
planners:
  - name: <built-in planner>
    executor: nvke-e2e-gotest
    config: <built-in planner>/planner.json
```

A configuration that is well formed but names a planner this build lacks is refused with `NVKR-E-UNSUPPORTED`, and a
malformed one with a usage error, so the two are told apart.

The `nvke-qualify` planner resolves the release through NVKE's qualification planner. The maintained inputs are
under [inputs/testing/planners](../inputs/testing/planners/README.md).

Every file of the planners directory is copied into a private temporary directory before the release is fetched,
and the planners read that copy. A file that changes while the release is being fetched therefore does not change
the plan. A symbolic link or other file that is not regular, a file over 4 MiB, more than 256 files and directories, or more than
16 MiB in all is refused before anything is fetched, and the copy is removed when planning ends. A directory is read in
batches and refused as soon as it holds more than 256 entries, so a very wide directory is not listed in full. The
file `config.yaml` and each planner's own configuration file are limited to 1 MiB.

Each planner runs in a child process of `nvkr`, because the planner behind it calls code that takes no context and
starts its own processes. When the command is canceled, or a planner has run for 15 minutes, the child is stopped
with every process it started. The group is sent SIGTERM when the stop begins. The command then waits up to 5 seconds
for the child to exit and its output pipes to close, which a descendant that holds a pipe open can use in full. The
group is then sent SIGTERM again and, after another 5 seconds, SIGKILL, and the command waits up to 5 seconds more for
the group to be gone. A group can therefore receive SIGKILL up to 10 seconds after the stop began. A process that
outlasts the last wait is not reported. Fetching one
source commit is bounded to 5 minutes inside the 15-minute bound. A planner that is stopped returns no result. The
child's temporary directory is made for the call and removed when the call ends, so a stopped child leaves no fetched
source tree behind.

A plan is descriptive and carries `qualificationAuthority: "none"`. It issues no receipt, signs nothing,
and gates no release. Planning establishes neither that a target passes nor that its inputs exist where an
executor would look. Authentication is the release root's signature, which binds the SBOMs the sources are read from. It does not verify each output's signature or evidence, because the root binds
every output's reference and digest and a pull by digest authenticates the bytes an executor fetches. The
release the reader returns must carry exactly the reference that was requested, repository and digest, so another
repository's copy of the same digest is refused. A
release built before SBOMs recorded each source's tag cannot be planned. A release with no output built from a
pinned source is refused before any planner runs, because there is no source to plan against. No executor consumes a plan yet.

## Optional post-publication bindings

Standalone outputs need no NVKR binding. A supplied `Binding` may describe input identities, named
subjects, or both. `Inputs` reuses `lifecycle.ExactInputDescription`: it is a **post-publication**
description requiring `PolicyDigest`, `DefinitionDigest`, `EnvironmentDigest`, `PlanDigest`,
`ContentSubject` and an exact immutable `ReleaseSubject` together. It cannot describe a partially
populated pre-publication Plan. `PolicyDigest` remains a descriptive policy reference; validation
neither authenticates that policy nor applies its enforcement rules.

Named subjects use `SubjectDescription { ref, digest }` and optional concrete native platform.
They are descriptions, not signing subjects or authenticated artifact receipts. Absent platform
and native platform descriptions cannot be mixed for one named output. Reference shape, input
identities and subject digests are validated by their existing owners without authenticating referents.

## Validation and serialization

`Output.Validate()` checks wrapper shape and declarations; success does not guarantee the aggregate
document fits the serialized byte limit. `Encode(Output)` validates, defensively
copies and sorts descriptions through the existing canonical codec. `Decode([]byte)` admits at most
16 MiB, validates exact canonical bytes and rejects non-normalized collection order. Selection,
report and subject collections are bounded to 1,024 entries each; environment facts to 10,000.
Optional empty collections have one omitted wire representation. These operations perform no file
I/O, original-byte hashing, result parsing or execution. Malformed descriptions use `CodeUsage`;
unsupported versions, enums and profiles use `CodeUnsupported`. Nested owner errors retain their
coded cause and context.

Deterministic serialization supplies no new digest family or structured identity. Output is
**producer-supplied descriptive data**, not an authored lifecycle object, authenticated receipt or
publisher evidence. Existing validation-vector v3 (including `ConformanceClaim` and
`ValidationVectorRef`) and qualification-evidence v2 remain unchanged. This output cannot authorize
artifact verification, qualification signing, promotion or release, nor establish current cluster health.
The configured diagnostic route supplies capture and selected-subject observations. Format adapters,
coverage policy and independently authenticated external qualification handoff remain unimplemented;
contract tests establish no external runtime acceptance.

## Complete local diagnostic Runs

Use `source: {"kind":"local","workspace":".nvkr/runs/<attempt>"}` to test an
explicit disposable local cluster against a complete `unqualified-local-execution` Run.
Run paths are canonical repository-relative paths; invoke `nvkr test` from that repository.
The original Plan, compiler inputs, complete output membership and exact held payloads are checked.
A local record cannot substitute for a signed publication, and this route signs no qualification.

The check configuration uses `toolsWorkspace` instead of `toolsSource` and the same `runner`
and `timeouts` descriptions. `bindings.productImages` maps an exact output to its deployed canonical
OCI alias; `bindings.toolImages` maps each tool-image output to a canonical digest reference.
Both arrays contain objects with `output` and `reference`. Tool image digests must match held output
bytes. A product alias alone proves nothing: selected live PodSpec aliases and native runtime
manifest identities must match the held outputs before and after execution. Repository-relative
Run paths are independent of configuration-relative kubeconfig paths. Product and tools may name
the same Run; it is captured once and kept alive through execution and joined cleanup.

Use the shared [native demo](local-nvke-demo.md#conformance-on-the-fresh-tenant) for a
version-matched configuration generated from its fresh tenant. Retained JSON and original JUnit
are diagnostics. Inspect the original suite results; complete capture and zero process exit do not
establish suite completeness, a passing test verdict, qualification or promotion.
