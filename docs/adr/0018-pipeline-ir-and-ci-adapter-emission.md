# ADR-18 — Pipeline IR & CI-adapter emission (hermetic execution)

- **Decision status:** Accepted (2026-11-14); GitLab extension below accepted by njhensley (2026-12-09).
- **Revised:** Accepted by njhensley on 2026-11-20 on the maintainer's own behalf — destination staging
  by digest, with platform-token access as the adopter default.
- **Revision proposed (2026-12-10):** Private/internal platform-token carrier seeding under ADR-20's
  proposed package administration policy.
- **Implementation maturity:** Implementation and test evidence do not
  constitute governance ratification.
- **Acceptance-test maturity:** Green unit tests alone do not
  establish end-to-end conformance.
- **Deciders:** njhensley
- **Index:** ADR-18 in the consolidated NVKR ADR set (added to close the Definition→realized-pipeline gap).
- **Relates to:** ADR-02 (IR), ADR-10 (builder types), ADR-07 (builder profile / runner-digest pin), ADR-04
  (verify), ADR-19 (deployment ownership boundary).
- **Satisfies:** FR-05 (CI portability), FR-06 (hermetic build), SEC-06 (terminal verify), SEC-11 (build
  isolation).

- **Scope:** Sections 1–7 define shared execution requirements and the deferred qualified provider protocol.
  Qualified CI renderers and their TransportPlan implementation are removed; shared local authority primitives
  remain. Section 1 also defines the bounded ordinary unsigned GitLab profile, accepted by njhensley on
  2026-12-09. Section 8 defines the GitHub Run emitter and event policy. The destination-staging decision is
  accepted. The completed named-disk consumption subsection in §1 is Proposed and outside that acceptance.
  It provides no implemented capability.

## Context

The IR must become a **concrete, realized pipeline** on whichever maintained execution target an operator runs.
For an exact subject in the qualified lane, each admitted environment must build hermetically and the independent
outputs must compare byte-identically. Pipeline-attested producers instead retain their stated evidence contract;
matching their inputs or content does not turn their output into a reproduction. The open question is what
executes each build node, and how execution semantics stay aligned across environments without a fragile parallel
implementation of rendered strings that must be kept in sync.

## Decision

### 1. One IR, many adapters — topology/transport only

The GitHub adapter, local runner and bounded ordinary unsigned GitLab adapter use the same producer IR.
The local runner additionally admits one explicit local publication profile (§8). It is a transport and
trust selection for local execution only. No generated engine accepts it.
Argo generation is unavailable. Separate qualified GitHub/GitLab renderers remain retired.
Tekton's cluster execution and independent key policy are specified below. Generation admits only that explicit contract.
The former GitLab-only `runtime.builderImage` schema field remains rejected; native GitLab bootstrap images
belong to its explicit runner policy below. GitHub uses its pinned setup-go action for source bootstrap. The generator's
own build selects how bootstraps obtain the runner. Any build of a local checkout emits bootstraps that install
`./cmd/nvkr` from the checkout with its `.go-version`; they require NVKR source. A module-mode install of an
exact module version, either a release (`go install …/cmd/nvkr@vX.Y.Z`) or a commit
(`go install …/cmd/nvkr@<commit>`, recorded as a pseudo-version), records that version and its module checksum
in its build information. It emits bootstraps that install exactly that module version with the generator's Go
release and refuse a runner whose recorded module version or checksum differs, so repositories without NVKR
source, such as a customer recipes repository, run the module version that generated them. The
committed-generation check guards rendering differences between NVKR revisions; it is not a trust control over
the runner, which the exact version and checksum pin provides. Such an install carries no linker stamps, so its
generator version label comes from the same build information, which records no VCS revision: a release is
labeled with its version and an `unknown` commit, and a commit install is labeled `dev` with the 12-character
revision its pseudo-version encodes. Linker stamps still take precedence, and unstamped checkout builds keep
the fixed `dev (unknown)` label so committed bundles do not depend on the checked-out commit. The label is
descriptive and grants no authority.
A future provider must satisfy its evidence admission before receiving an implementation. Adapters map **job/step
topology and artifact transport only**, never build semantics. Adding an engine is one thin adapter; adding a
component is one catalog entry and no code. Definition v5 names each output and its exact catalog producers.
A native output declares one concrete `platform` and derives one internal build target. An OCI aggregate or executable index declares a sorted, unique `platforms` set
and derives one native build target per member plus one image-index package output. Every native member
retains its own producer results and evidence obligations; the aggregate binds their complete exact closure.
No authored reusable producer group, recipe selection, criteria matcher, mixin or recipe layer participates. The BuildDigest
identifies the selected executable producer closure and excludes the output name, packaging and transport.
Two named outputs with equal BuildDigest retain independent executions, results and evidence obligations.
Existing Helm image-output dependencies remain explicit packaging edges. ADR-20 inventory derivation adds
a package node downstream of every selected sibling package. Its transferred inputs include the exact
sibling packages and producer records needed to authenticate them independently. It runs in process without
network access or a new runner class. Derived outputs use ADR-20 publication-bound identity; ordinary
producer Build Digests retain the exclusions above. Run-plan and artifact-graph v5 contain no cluster-composition nodes or records. Compiler handoff documents
are removed; the complete Plan retains the exact authored Definition and Environment.

The Plan retains its base catalog snapshot and each output's selected catalog snapshot, checked against their
catalog identities before deriving executable tools. The Plan's action pins must exactly match the base
snapshot. Each output's complete executable build graph is recompiled from its selected snapshot, with only
Environment-authorized toolchain registry relocation and deterministic execution binding applied. Admission
compares canonical full-graph bytes; the transport-independent Build Digest cannot authenticate repository,
artifact or flake locators, image registry prefixes, or execution metadata.
Compilation, validation and graph-free Plan-tree loading share one complete artifact graph derivation.
The tree loader authenticates its stored inputs before deriving the graph, checks the root's typed graph
digest, then validates the complete canonical Plan against its manifest identity (ADR-21 §1). This storage
layout leaves packed Plan bytes, Build Digests, graph identity and published identities unchanged.
Validation compares every node and artifact, including exact input/output sets, transport
URL, format, archive and executable digests, executable member and output path. Producer source and receipt
edges, package membership and terminal-observation gates, and publication/signing routes must match the
admitted inputs. Missing, extra or substituted operations, artifacts or edges fail before execution or emission.
Only the local runner may relocate admitted artifact paths into its selected workspace; a serialized path does
not grant relocation authority.

#### GitLab ordinary unsigned execution contract

njhensley accepted this extension on 2026-12-09. Acceptance covers the contract below; it is not provider evidence.
That acceptance excludes ADR-20's optional GitLab publication extension, which remains proposed.
The profile admits only `static-unqualified` execution against the complete Plan. Fetch, build, acquisition,
verification, SBOM and packaging operations retain their existing owners. Optional publication is the bounded
unsigned HTTPS OCI route in ADR-20. Signing configuration, `pipeline-attested` and `qualified` claims,
private-source access, private execution images, native-toolchain/runtime-source profiles, runtime
storage extensions and unsupported producer execution requirements fail capability admission before output.
Arbitrary setup hooks, job variables, services and legacy runtime/helper image overrides are not admitted.
Neither authenticated provider metadata nor successful publication upgrades this evidence lane.

The GitLab disk route admits native direct-Packer QCOW2 outputs for `linux/amd64` and `linux/arm64`.
Each GitLab disk output requires a `gitlab.runners.<platform>.disk` route with its own sorted unique literal
`tags`. Every disk job uses these tags in place of the platform's ordinary `tags` and keeps the platform's
digest-pinned `bootstrapImage`. The output's `vm-image` producer declares its KVM policy in `buildRequirements`.
Only `required` builds require the route's runners to provide `/dev/kvm` and check it; the route adds no device
check of its own for `preferred` or `forbidden` builds. A `forbidden` build never uses KVM. A `preferred` build's
execution class is selected from the Environment's classes, not the runner's actual devices. If that class exposes
KVM, its execution binding enables KVM and local VM admission fails closed with `NVKR-E-ENGINE-CAPABILITY` on a
host without it, with no emulation fallback. Only a class that does not expose KVM runs without it, under emulation and
possibly slowly. Operators must tag disk-route runners to match the classes their Environment selects. This is
wider than GitHub `native-kvm-v1`, which admits only required-KVM QCOW2. A failed device check is refused with
`engine-capability` and no partial output. NVKR never changes device permissions on GitLab.

The following refusals describe the accepted contract and are not external evidence. They produce no partial
output and use `engine-capability`, except for the tags rule:

- No `gitlab.runners.<platform>.disk` route for the producer's platform.
- An unsupported producer or format: anything other than direct-Packer QCOW2 with a digest-pinned toolchain.
- `publication` set alongside a disk output.
- Internal tools in the Plan.
- `merge_request_event` among the admitted pipeline sources.
- A runtime other than Docker.
- `diskEvidence` or `diskEvidenceOverrides` set.
- Disk tags equal to, a subset of, or a strict superset of any platform's ordinary tags: `invalid-catalog` during
  Environment validation before any job, so each side has a tag the other lacks. #738 implements this check.
  Tags may overlap with an ordinary route. A runner takes a job only if it carries every tag the job requests, so each disk runner must lack at least one tag of every ordinary route's tag set. The generator emits ordinary jobs with only their ordinary route's tags and never with a disk-only tag.
- An unprotected ref, rejected by the authenticated protected-branch lookup.

For each platform with disk outputs, the generated pipeline has a separate disk bootstrap job on that platform's
`gitlab.runners.<platform>.disk` tags, under the same protected-ref rules as the disk jobs. Disk jobs consume the
`nvkr` binary only from that job, and the finalizer authenticates it as it does the ordinary bootstrap. A disk job that would use an ordinary-runner bootstrap is refused with `engine-capability`. The reason is that the protected runner should run only a binary built by its own platform's disk bootstrap. How isolated that runner is remains the operator's runner configuration. #738 implements this. This is not external evidence.

The route targets a GitLab Runner Docker executor whose job container and container-runtime daemon share one kernel
through the host daemon socket. Whenever the selected execution binding enables KVM, including for a `required`
build or a `preferred` build whose selected class exposes KVM, the operator must pass `/dev/kvm` into the job
container with the Docker executor `devices` setting, and the daemon must be on the same host. Shell and Kubernetes
executors and a daemon on another kernel are not admitted. NVKR cannot observe executor type, so this is an operator
prerequisite. For a `required` build, the job's device check fails with `engine-capability` if `/dev/kvm` is missing,
a symlink, not a character device, or not readable and writable; the route reuses the same-kernel guard below,
which fails closed before Packer runs if the boot ID or device numbers differ. The job's builds path, the runner's
builds directory holding the checkout, must exist at the same path on the host and be the same directory the job sees there, because Packer's bind mounts name
job-local paths that the host daemon resolves on the host. This is an operator prerequisite NVKR cannot observe from
configuration. Before Packer runs, the job creates and removes, without starting it, a probe container with a read-only bind of a temporary directory in the workspace, and fails with `engine-capability` if the daemon cannot bind that path. The probe checks that the path exists on the daemon host; it does not prove that it is the same directory, which stays an operator prerequisite. #738 implements this in `pkg/nvkr/factory/gitlab_disk.go` (`probeGitLabDiskWorkspace`); that is not external evidence.

Disk jobs run only for protected refs on protected runners. Ref protection uses the same authenticated exact-branch
lookup as publication; a job variable is not proof. Runner protection is a GitLab administrator's runner setting
that the job cannot observe, so it is an operator prerequisite, like the tags. Tags select placement and prove
neither capacity nor isolation. This is an explicit operator-trusted boundary, not an attested sandbox. Evidence
remains `static-unqualified`; ADR-13 owns admission and specifies that this route admits no disk evidence mode.
The disk job removes the raw disk and build directories it created before exit on success or failure; a lost runner
can leave them behind. Runner reuse and concurrent disk jobs on one host are operator-trusted, and NVKR does not
limit them.

The disk job uploads exactly the output's raw QCOW2 payload and producer-result record as
same-Run GitLab job artifacts through the existing bounded node-carrier format, with `expire_in: 1 day` and
`access: developer`. The finalizer downloads them from the original provider job, authenticates that job and the
bounded carrier bytes before restoration under the consumer rule below, then rechecks the exact bytes and result
membership against the Plan's planned payload and producer description. It reconstructs no runtime, performs no
disk inspection or publication, and issues no receipt; there is no OCI wrapper. Workspace cleanup does not remove
the uploaded carrier, which remains at the provider until expiry; GitLab can retain the latest pipeline's artifacts
longer, so one day is not a deletion guarantee. The administrator-set artifact size limit is not readable by the
job; an upload refused for exceeding it fails the Run as a provider failure, not an NVKR coded error. GitLab applies
the limit to the [compressed artifact archive](https://docs.gitlab.com/ci/jobs/job_artifacts/#handle-large-artifacts),
not raw QCOW2 size. The carrier is unsigned, evidence remains
`static-unqualified`, and finalization proves byte integrity only.

The implemented disk slice covers build and observation only, with no boot-asset publication or signing. The GitLab profile
remains unsigned. Regeneration is byte-for-byte. The disk route is implemented, with synthetic tests for generation,
admission and the workspace probe. Real GitLab KVM runner evidence is required before any claim that this route works
on GitLab. That evidence must include an end-to-end case that successfully completes finalization using the original
job's uploaded QCOW2 payload and producer-result carrier. The evidence case uses a `required` KVM build, so it selects
a KVM-enabled execution binding and exercises the route's device check; a `preferred` build can select a class without
KVM, build under emulation and still finalize successfully. Record the pipeline and exact original disk-job and
successful finalizer job IDs or links, and the completed Run's named disk output and payload digest. The named output
must be the output the original job was planned to build, and the payload digest must equal the digest in the original
job's producer-result record, which covers the raw QCOW2 payload and not its carrier archive. The finalizer and its
artifact upload also run on failure, so an uploaded Run record alone does not establish a successful handoff. A
successful build alone does not exercise the finalizer's provider authentication and restoration. Preserve evidence
connecting the finalizer's actual carrier download to the recorded original disk-job ID, and describe how that evidence
was captured.

One way to connect the finalizer's carrier download to the original disk job needs no request trace. Within one day,
before the generated job artifacts expire, collect the original disk job's outcome records, under
`.nvkr/gitlab/outcomes/` in its job artifacts, and its producer-result carrier, under `.nvkr/gitlab/carriers/`. Each
outcome record names its pipeline, its own job ID and each carrier's digest and size. Find the producer-result carrier's
entry in the outcome record and check that the collected carrier `.tar` member's SHA-256 digest and byte size equal that
entry before using it. The enclosing job-artifacts archive is not the file to hash. The producer-result record in that
carrier then holds the payload digest to compare with the completed Run. After the finalizer finishes, match its job ID,
project and pipeline to the completed Run, then capture the provider's job list for the pipeline, with each job's status
and its creation, start and finish times. Request retried jobs, which the provider's job list omits by default, and
follow all pages. An incomplete job history cannot establish the attempt. Match the outcome record's pipeline and job ID
against the captured job list. The finalizer downloads a carrier only from the provider's current job for that
operation, refuses an outcome record that names a different job ID, and refuses carrier bytes that differ from the
recorded digest or size. A successful finalizer therefore consumed the disk job that was current through its last check
of the acquired jobs. That check runs before the finalizer writes the Run record and before the provider marks it
finished. The job history identifies the attempt only when no attempt of that disk job was created between the
finalizer's start time and its finish time, inclusive. The consumed attempt is then the newest attempt of that disk job
created before the finalizer started, and it must have finished successfully before that start. The collected outcome
record must name that attempt's job ID before its producer-result record is used. A missing or tied timestamp needed for
these comparisons, or an attempt of that disk job created inside that window, requires separate sanitized download
evidence, and without it the attempt is reported as unproven. This rests on NVKR's own checks, not on a provider record
of the download.

Do not preserve the finalizer's request headers, which carry a job token or a private token. If a request trace is kept,
remove all headers, redirect locations and followed object-storage URLs with their signed query strings. Keep the
request timestamp, the target job ID, the artifact path, the response status and a sanitized record of how the capture
point ties the request to the finalizer job ID, such as a capture inside the finalizer's container, or evidence that a
runner-level capture is exclusive to that job. The timestamp places the request inside the successful finalizer's
execution window, which separates it from a later download of the same artifact. It does not separate it from another
request for the same artifact made inside that window. Without that attribution to the finalizer job, the attempt stays
unproven. Provider debug tracing prints job variables to the job log, so it cannot be used to capture this evidence. The
generated workflow rules refuse a pipeline when `CI_DEBUG_TRACE` or `CI_DEBUG_SERVICES` is visible at pipeline creation
and set to a value other than the literal `false`. They cannot see a variable set only in the runner's configuration, so
do not enable debugging there.

The project's provider-authenticated default branch is always admitted. Optional `additionalRefs` adds
a sorted, unique list of at most 32 exact branch names from the existing bounded dispatch-branch subset,
not patterns. In the single-include layout, optional `pipelineSources` selects a sorted, unique list of at
most 16 supported native sources. Omission admits only `push` and `web`. Other sources, including API,
merge-request and parent pipelines, require explicit selection. Generated rules deny debug modes and tags, apply the exact ref/source
selection and end with refusal. When merge-request events are selected, an open merge request suppresses
the duplicate push pipeline. Any publication or disk selection additionally requires a protected ref, both in the
generated rule and through an authenticated exact-branch lookup; a job variable is not protected-branch proof.

The authored Environment `gitlab.rootLayout`, bound into the Plan, selects `single-include` by default or
`bridge` and determines the `pipelineSources` default and satisfiable source set. In the bridge layout,
every parent source reads as `parent_pipeline` in the child. The child admits any parent source the bridge
rules allow, so operators narrow parent sources with bridge `rules`, for example on `$CI_PIPELINE_SOURCE`.
The generated child rules admit exactly `parent_pipeline` even when `pipelineSources` is omitted. An authored
list naming any other source is unsatisfiable and fails admission. The child's own `workflow:rules` remain
the authority for its admission and evaluate its predefined variables for the parent's ref and commit.
Without bridge rules the bridge runs on every branch and tag pipeline. When child rules refuse the ref,
GitLab cannot create an empty child and the trigger job fails with
"downstream pipeline can not be created, the resulting pipeline would have been empty"
([GitLab troubleshooting](https://docs.gitlab.com/ci/pipelines/downstream_pipelines_troubleshooting/)).
Operators who want a green repository pipeline on other refs add bridge `rules` matching the admitted refs,
so the bridge job is skipped there.

Environment's `gitlab` policy selects an exact HTTPS `/api/v4` endpoint, positive native project ID, API-reader
credential reference and kind, and one or two native `linux/amd64` / `linux/arm64` runner routes. Each route
declares sorted unique literal tags and a digest-pinned bootstrap image. There are no inferred organization
tags or GitHub runner-label substitutions and no hosted-runner default. The operator provisions runners
matching these authored tags. Selected execution images require declared anonymous access.
The operator supplies the native host, matching Go installation and container runtime. Placement and time
budgets resolve through the Plan's executable producer view; an empty scheduler reference cannot substitute
the utility platform or hide source-owned requirements. Actual host mismatch fails before execution.
The source-built runner follows the generator's checkout or exact module-version bootstrap contract above;
bootstrap checks the selected Go release and native host before compiling with automatic toolchain download disabled.
The generated include selects native `FF_DISABLE_UMASK_FOR_DOCKER_EXECUTOR=true`,
`GIT_STRATEGY=clone` and `FF_GIT_URLS_WITHOUT_TOKENS=true` before checkout for bootstrap, operation
and finalizer jobs. Runtime admission requires the token-free URL flag to remain enabled. The first removes the
Docker helper's default `umask 0000` override; the second creates a fresh source checkout in the job-owned
CI workspace, including when Runner storage was previously used. Git fetch and forced checkout do not
normalize unchanged files' non-executable permission bits. Native Runner owns this workspace lifecycle;
NVKR does not change file permissions after checkout or relax the exact generated-file mode contract.
Before provider or build work, the existing Git owner checks the raw root `.git/config` and effective
local configuration, including includes, for the actual current-job and selected reader credential bytes.
A match is refused without exposing those bytes. This bounded check is not a general repository secret
scan or protection against a compromised runner. These intrinsic provider settings do not admit authored
job variables or arbitrary Git configuration.
Non-root build images must supply working `id -u` / `id -g` for Runner's native ownership handling.
The switch does not itself force a particular umask: a nonstandard helper or repository policy still fails
the exact mode check. Source acquisition and artifacts continue through their existing owning boundaries.

For source instructions without source preparation, the implemented GitLab adapter deterministically selects a network-fetch owner from the current Plan for each exact
repository URL, commit and tree, and a prepared-closure owner for each additional vendor specification and native
platform, using the GitHub shared source seed keys. Instructions with source preparation, including pinned-submodule
preparation, fetch independently and are outside this sharing scope. Each owner keeps its own admission. The fetch owner publishes
the source closure and receipt, and the prepared-closure owner publishes the prepared closure and receipt, as
bounded same-Run artifacts. Each consumer admits its own source environment and verifies the receipt and tree
against the Plan before use.
The [GitHub shared-source rules](#6-lane-lowering) also govern carrier contents, restoration, job grouping and
cross-platform reconstruction unchanged; only artifact transport differs, using GitLab job artifacts instead of
Actions artifacts. The carrier holds only the Git object store and shallow boundary beside the closure, without
config, hooks, refs, attributes or index. Restoration copies only those objects and the shallow boundary into a fresh repository, refuses
alternate object sources and runs Git's full integrity check. Ordinary consumers receive a closure with the
immediate Git administrative directory removed in private staging before restoration. An owner needed by another consumer finishes in a
source-only job before producer work; credentialed fetches keep separate jobs. A consumer on another native platform
reconstructs the pristine tree and runs its own vendor operation. Adding a consumer can change the selected owner.
Each consumer's owner edge is a native needs edge and counts toward the 50-needs cap of its job; selection never drops an
edge to stay under it, so a graph with any job over the cap fails.
When NVKR runs and finds a missing, oversized or mismatched closure, it fails with `verify-failed` without an
unverified fetch fallback.
The closure uses the existing transport archive format and its 64 GiB ceiling. The owner cannot read the instance's artifact size limit. An upload that exceeds it is refused by the
provider after the script finishes. This is a provider or Runner failure, not an NVKR coded error; it fails the Run without fallback. The generated artifact has `expire_in` set to `1 day`, but
GitLab can retain the latest pipeline's artifacts longer. Neither closure availability nor storage cleanup
should be assumed to follow one day. Owner needs edges use `artifacts: false` for scheduling only. NVKR authenticates
the current owner job and downloads its outcome and selected carriers through the job-artifacts API. A missing
or expired owner artifact, or a mismatched owner outcome, fails with `verify-failed` for a seed consumer;
transport timeouts retain `timeout`. No network-fetch fallback is admitted. In the ADR-21 and ADR-18 child-pipeline layout,
the generated pipeline is self-contained, with no cross-pipeline needs or artifacts. The owner and consumers
remain in that pipeline and use ordinary needs edges. Logical producer identities and Build Digests remain
unchanged, and equal digests never authorize sibling reuse. This source-sharing behavior is implemented and
contract-tested with synthetic provider responses and local Git repositories. Provider acceptance remains subject to the real-server and
Runner evidence requirement below.

ADR-21 owns the fixed generated file and both operator-owned root layouts. Native GitLab invocation adds
no GitHub dispatch event, generated cron, trigger API or callable producer interface. At most 256 operations
and 50 native needs per job are admitted. An oversized graph fails rather than changing its output selection.
Dependencies retain their full prerequisite closure. Ordinary operations require successful prerequisites,
while verification runs after completion. Debug trace and service modes are refused by workflow rules.

The generated child is self-contained. It emits no `needs:pipeline`, parent job reference or artifact
transfer to or from a parent job. Any cross-pipeline reference in a generated file is drift. Parent jobs
and their artifacts are invisible to NVKR and cannot become inputs. The finalizer uses `when: always`,
but an omitted bridge or a child that never starts leaves no Run, as can cancellation or provider loss.

Caller-supplied project, pipeline, job and commit values describe a selection. Before operation work, the
provider owner authenticates the current running generated job using its own `CI_JOB_TOKEN` and checks
project configuration and exact pipeline identity. It enumerates the complete current non-retried job map
and requires exact generated membership. In bridge mode this is the child's map only. Foreign jobs in the
child are refused. Carrier downloads use only original jobs whose pipeline ID equals the current child's.

Authority binds to the child's own provider-authenticated pipeline ID, project, commit, ref and API source.
The API source must be `parent_pipeline`. The selected ref and commit must match the child's own
authenticated pipeline record.
The child neither authenticates its parent nor needs to. The bridge passes no parent pipeline ID, and that
ID is never an authority input. The API has no documented parent link for the child. If real-server evidence
establishes an authenticated link, a later change may record it only as descriptive metadata.
The separately configured API reader must cover project metadata (including `default_branch`), pipeline
metadata, job enumeration and original-job artifact downloads. Any publication or disk selection also requires
read access to the exact `repository/branches/<ref>` endpoint for the protected-branch check. Its `private-token`
and `job-token` kinds describe authentication mechanisms, not a grant of API permissions; the operator must
establish the selected instance's endpoint access.
NVKR does not introspect token grants or enforce least-privilege scopes. For a `private-token` reader,
the operator must provision project-limited read access (such as `read_api`), without write or broader
account grants; a more privileged token is not rejected solely for its scopes.
The current-job token is not interchangeable with that API reader. Provider clients have bounded I/O and a
caller-derived lifetime; closing an owner cancels and joins its work.

Optional `certificateAuthority` contains at most 64 KiB of explicit PEM CA material bound into the Plan;
it replaces system roots. Omission admits system roots only when `SSL_CERT_FILE` and `SSL_CERT_DIR`
are absent. API metadata, artifact carriers and isolated GitLab registry transport share the direct TLS
owner and do not select proxies from the job environment. This does not change the default, non-isolated
registry transport. Provider redirects remain refused; carrier storage follows its separately bounded
credential-free delegation contract.

The provider authenticates the commit identifier, but checkout comparison establishes consistency only
with the runner's clone. The runner's object database is trusted; NVKR does not independently rehash the
commit/tree/blob closure. Comparing raw committed blobs with worktree bytes excludes worktree conversion
from that comparison, not a malicious object database or a compromised runner.

Provider-client reuse is subject to the repository's linked-dependency license and security admission.
The official GitLab Go SDK remains a candidate for API plumbing and generated test facilities when its pinned
runtime dependency closure can be admitted under that policy. Reuse must preserve the provider owner's
bounded I/O, exact endpoint/token scope, redirect refusal, caller lifetime and opaque receipt issuance.
No SDK exception is implied by its top-level license. The official `glab` CLI may instead provision the
external acceptance fixture through an owned, bounded subprocess with explicit credentials; it does not
replace runtime provider authentication or create a linked SDK dependency.

Runtime compares the caller's ref and source with authenticated provider metadata, then checks that
invocation against the authored selection. Every refresh retains the original default branch and invocation;
a changed default branch, ref or source is refused. Each outcome binds its exact Plan operation, project,
pipeline, commit, authenticated ref and source, original job ID, inputs and carrier
digests/sizes. Consumers authenticate the original provider job and bounded carrier bytes before restoration;
workspace files and digest strings confer no authority. A retried producer replacing an acquired original job,
foreign or ambiguous membership, missing outcomes and failed/skipped jobs fail closed. Original bindings are
revalidated before acceptance. The finalizer authenticates its role before recompilation, compares the exact
authored-input Plan, validates the complete job/outcome closure and delegates observation, named-output
binding and immutable Run writing to the shared lifecycle. Both complete and failed Runs recorded after
admission carry optional descriptive GitLab invocation metadata (API, project, pipeline, finalizer job,
commit, ref and source); loading this metadata cannot restore a provider receipt. Finalization compares
the complete captured authored-input closure with the runner clone before accepting its recompilation.
No alternative public lifecycle object is added.
Both layouts are accepted design. Claim contract coverage only after implementation and
testing. Any provider acceptance claim requires a real GitLab server and GitLab Runner in Docker executing
the layout claimed, with native job authentication, original-job artifact transfer and finalization. For
the bridge, record the child's API source, exact job membership and final status and the bridge's resulting
status. Record exact server, runner and source identities and job/Run outcomes, including failure and transport refusals.
HTTP fixtures and SDK test doubles do not substitute for real-server evidence.

##### Proposed: completed GitLab named-disk consumption

**Lane and maturity:** Proposed for ordinary unsigned GitLab at `static-unqualified`. This is a decision candidate,
not accepted design, implementation, contract coverage, or provider acceptance. Existing refusals for disk
publication and internal tools stay in force. This proposal does not implement the separate Run-built runtime owner
proposed in [PR #960](https://github.com/dsx-ai-factory/nvkr/pull/960) or transfer its live receipts. Maintained
disk acceptance depends on that owner separately; a reduced fixture cannot prove it.

The first step is a bounded read operation for one exact named QCOW2 from a completely finalized Run. It runs in an
operator-owned job inside the immediate parent of ADR-21's generated child, after the existing bridge succeeds. The
child stays self-contained and keeps its exact generated job inventory. No consumer, new needs edge, payload copy,
or executable hook is added to the child. The parent pipeline may still be running, because requiring parent
pipeline success would make the consumer wait on itself. However, the entire child pipeline and its finalizer must
have succeeded. The following topologies are deferred: same-pipeline custom jobs in the single-include layout,
sibling children, nested or cross-project consumers, external clients, GitHub Runs, and cross-Run reuse. Any unsupported
topology fails before any payload or destination work begins.

**Selection and ownership.** The consumer supplies the reviewed complete Plan, the exact output name, and a destination
directory. The unique bridge is derived from the authenticated root; a supplied selector is only an optional assertion.
Paths, job IDs, pipeline IDs, digest strings, and downloaded Run descriptions are selection data only.
The provider owner authenticates the consumer's running job with its own job token and checks the project, commit,
ref, selected root layout, and protected branch. The consumer must belong to that authenticated same-project
parent; a parent whose own source is `parent_pipeline` is a deferred nested topology. Rather than trusting
caller-loaded Plan bytes, the owning modules authenticate the complete Plan and root against the same complete set
of committed inputs and generator identity used by the child. Using the separately provisioned API reader, the
provider owner authenticates the parent's selected current successful bridge and its unique downstream child. The
child's project, commit, ref, `parent_pipeline` source, successful status, complete generated job membership, and
original finalizer must match both the Plan and that bridge link. Equal commits alone do not prove this link.
Missing, ambiguous, superseded, inaccessible, or unsupported link metadata fails closed. The consumer must not
select a child through a branch's latest-successful-artifact lookup or a caller's pipeline ID alone.

The parent reader uses a new admission path, not a generated job role or a relaxed finalizer role. It authenticates
the running parent job directly with its job token and the root and bridge checks above. The accepted statements
that parent jobs and artifacts are invisible and that the parent link is descriptive govern generated child jobs;
only this proposed parent reader uses that link as selection authority. Child execution and finalization still
authenticate only the child; they accept no parent artifacts and gain no parent pipeline authority. ADR-21 owns this consumer seam. The provider's paginated trigger-job listing can report a bridge's
downstream pipeline ([Jobs API](https://docs.gitlab.com/api/jobs/#list-all-trigger-jobs-by-pipeline)), but the
selected server's endpoint and credential support need contract and real-server evidence before admission. A parent
link cannot be inferred from the child's pipeline response.

**Run handle and completion facts.** The read opens the GitLab Run through lifecycle's proposed ADR-36 §3 Run
handle. Lifecycle owns the Run schema, public selection, complete membership, and completion checks. The finalizer
extends the versioned Run record after successful full-closure validation and final revalidation with only the
missing original bootstrap and operation job IDs, each operation's outcome digest and size, and each named disk's
producer-result subject and carrier digests and sizes. Each disk entry binds its exact name, producer use, platform,
Build Digest, and raw payload digest and size to those facts. Existing attempt, Plan, output, and GitLab invocation facts remain
in the Run record and are not copied into a second completion record. Lifecycle owns schema registration and strict
versioned decoding; factory derives and checks these additions. The canonical codec and typed identities bind
structured data; raw SHA-256 identifies exact bytes only. Reject unknown versions, unknown or missing fields,
duplicates, extra or substituted members, and older Runs without these facts. A successful finalizer and readable
Run artifact are required; a failed or partial upload cannot authorize a read. Serialized facts grant no capability.

This proposal must merge after [PR #960](https://github.com/dsx-ai-factory/nvkr/pull/960). For its grouped disk job,
the Run records that one original job ID for each operation in the group, each operation's own outcome, and the
carriers belonging to each exact named producer use. It includes every required output and internal tool and use.
Equal Build or payload digests never collapse names or uses. Factory owns the exact Plan/output joins, outcome
closure, selected producer-result validation, and GitLab admission of original jobs and artifacts. The GitLab
identity owner authenticates the consumer, parent, bridge and child. Pipeline owns live runtime capabilities;
this read issues none. The CLI adapts inputs and presentation.

The handle reads the Run from the authenticated successful finalizer and each operation's bounded outcome from its
original job, including operations with no carriers. Each must match the Run and full required membership. Only the
selected disk's result and payload carriers are fetched from its original grouped producer job. Workspace files,
sibling outputs, finalizer payload copies, and caller-supplied artifact paths cannot supply them. Other outputs'
payloads are not downloaded again.

Both the carrier digest and size and the extracted raw QCOW2 digest and size must match their exact bound subjects.
The reader rechecks the producer description, named Run observation, native platform, and admitted QCOW2 framing.
It retains held regular bytes in private staging through validation and commit, under held no-follow parent
directories. Links, special files, archive path escapes, unexpected members, and file identity or metadata changes
are refused by the existing file and archive owners. Output names cannot choose destination paths. The reader
reuses the existing archive, held-file, and no-replace owners. The committed directory contains only the selected
raw QCOW2 file named `<output-name>.qcow2`; the validated name must be a single safe file component. The handle
holds the bytes through verification and export. It syncs the file and staging directory before atomic no-replace
commit of the new destination directory, then syncs the destination's parent directory. Closing the handle grants no
further authority over the exported path.
Immediately before committing, it revalidates its original running consumer, parent identity and invocation, root,
protected branch, bridge, child, finalizer, and all original job bindings. Changed or retried attempts invalidate
the selection; a refresh cannot silently rebind acquired bytes. Provider snapshots do not act as an atomic lock
against a later retry. Success states which original attempt passed that final check and promises no future
provider state. Failure returns no partial payload or success. Cancellation observed before rename
prevents commit and stops and joins all owned I/O. If persistence fails or cancellation is detected after rename,
the complete destination may remain. The operation returns an error and reports that a
complete destination may remain without exposing staging paths, and requires fresh verification for another
read. Persistence failure returns `immutable-violation`. A retry needs a new destination or removal of the prior
destination by the operator; the reader never overwrites or silently adopts it. Private staging is removed on exits
the job observes; cleanup failure prevents success. A lost or killed runner can leave staging and the operator must
reclaim its storage. Payload bytes are never streamed to stdout.

**Bounds, access, and privacy.** The existing developer artifact access and one-day expiry request remain for disk
carriers and the Run. This guarantees neither availability nor deletion. The operation
needs read access to project, branch, parent trigger-job, child pipeline/job, and exact artifact endpoints.
Authentication mechanism names grant no permissions; operator provisioning and real-server endpoint access remain
prerequisites. The operator must use a protected consumer runner and protected ref, a trusted independently supplied
NVKR binary from a digest-pinned image, and a clean checkout of the exact reviewed commit with the child admission's
`GIT_STRATEGY: clone`, `FF_DISABLE_UMASK_FOR_DOCKER_EXECUTOR: "true"`, and
`FF_GIT_URLS_WITHOUT_TOKENS: "true"`, with no higher-precedence overrides. A matching generator version is only a consistency check, not binary
authentication. The operator confines the API credential to this reader job, keeps media tooling out of that job,
and does not execute child bootstrap artifacts in the parent. Credentials never reach the disk producer or payload.
The existing Plan-bound TLS and credential confinement rules apply. Metadata redirects stay refused; artifact
reads permit only the existing single bounded HTTPS storage delegation, using a new credential-free request with
no cookies and no further redirects. No ambient proxy, credential, or unverified fetch fallback is admitted.

The Run record has a 4 MiB read limit, reusing the existing inspection bound. Provider metadata listings, including bridge discovery, keep the limits of 4 MiB per page, at
most 100 entries per page, and at most 100 pages per listing. Exhausted or inconsistent pagination fails instead of
silently truncating required membership. The existing 256-operation Plan bound limits outcome reads. Each outcome
keeps its 4 MiB read bound, and each carrier keeps the shared 64 GiB archive bound, including archive overhead. The
raw file must fit both its authenticated size and that carrier bound. Provider compressed-artifact limits and
storage quotas may be lower; they are operator prerequisites and are not inferred from raw size. Splitting,
truncation, external uploads, and unverified fallbacks are not allowed. Consumer admission requires space for both
carriers and extracted bytes. Before any I/O or staging, the operation starts a positive total deadline of at most
two hours, capped by earlier caller and enclosing-job deadlines. Metadata requests retain their thirty-second limit
and admission/refresh retains its two-minute limit. Run, outcome and carrier reads are artifact requests. This proposal adds one thirty-minute budget per artifact,
shared by the API request and any storage delegation; today each request has its own thirty-minute client timeout. Every narrower deadline is capped by the remaining total
deadline; pagination and retries never renew it. All blocking work and revalidation use owned, bounded contexts.
Cancellation stops and joins owned work before releasing handles or private storage. Teardown uses §6's existing
independent finite cleanup bounds after work cancellation; this grace cannot renew work or permit a successful
read after its deadline. Cleanup failure prevents success. Producer budgets and §6's timeout-only refusals are
unchanged. Slow or oversized transfers fail; these ceilings prove no capacity.

No read may succeed for missing, failed, canceled, skipped, pending, or partial Runs, failed finalizer uploads,
incomplete membership, sibling substitution, changed results or payloads, erased or expired artifacts, denied
access, revoked or changed consumer admission, or unsupported schemas. Owning codes apply: `engine-capability` for unsupported routes or bounds; `release-incomplete` for incomplete
completion; `unavailable` for denied or unavailable provider metadata; `verify-failed` for ambiguous or changed
links, job maps, pagination, identity or bytes; `fetch-failed` for unavailable artifacts and artifact transport
timeouts when the caller context remains live; `timeout` for cancellation or a caller deadline; and
`immutable-violation` for destination collisions or persistence failures. Missing required provenance uses
`provenance-missing`. Only `unavailable` and `timeout` are retryable. Credentials, signed storage URLs, raw provider
traces, private workspace paths, and raw outcome bodies must not enter any output mode, diagnostics, progress,
errors, or public summaries. Text and JSON report only the selected output, Run and attempt, safe provider job
identities, digest, size, explicit unsigned integrity scope, and destination state after a commit error.

**Claim and acceptance boundary.** Success proves only authenticated provider origin and byte integrity for that
named output of that completed Run at the committed destination at read time. A later artifact transfer or media
operation is outside this claim. The provider, finalizer and consumer runners, consumer binary, and reviewed Plan
remain trusted. Success does not establish signer authenticity, disk inspection, reproducibility, bootability, installer correctness,
qualification, or Release-policy acceptance. ADR-20 keeps publication separate, and ADR-19 leaves media composition
downstream. Before claiming support, independent review and normal-entry contract tests must trace the Run completion facts from finalizer through the handle, schema rejection, every failure above, retry races, limits, cancellation,
cleanup, and no-replace output. Tests must catch deliberately broken completion facts, including equal-digest siblings,
consumer cancellation/retry, and revoked parent or protected-branch admission. Text and JSON, errors and progress
must be tested for credential, URL, outcome-body and private-path leaks.
Real-server acceptance must record exact candidate/base and input identities, protected original disk and bootstrap
jobs, child and finalizer success, authenticated bridge selection, selected named bytes, and missing, altered,
expired, and refused cases. Acceptance follows #960, the disk route's real-runner evidence above, and the bridge
layout's real-server evidence above. The finalizer unconditionally writes the extended Run for disk Plans; its
existing Run artifact path remains the upload path. Generated disk bundles must change as needed to write that record;
non-disk generation and drift remain byte-stable. CLI spelling and public encoding are implementation work; this proposal introduces no runnable command or configuration
field.

#### Tekton execution, signing and qualification contract

This is the implementation contract for the Tekton adapter, not recorded provider acceptance. Its status
and exact exercised scope belong in PR descriptions, Run links and release notes.
Tekton uses `tekton.dev/v1` PipelineRuns with embedded
PipelineSpecs and TaskSpecs. The complete canonical Plan, shared execution graph and NVKR runner own
producer instructions, dependency conditions, artifact membership and completion. Kubernetes resources
schedule those operations and carry their declared inputs/results; they do not contain replacement build
scripts. Mutable Task references, remote resolvers and implicit retries are not admitted.

The operator independently selects the API endpoint, its certificate authority, namespace, native platform,
runner image, per-task runtime image and signer-role policy. Runner and runtime images are digest-pinned.
Each invocation binds the API endpoint, namespace, PipelineRun name and UID, complete Plan digest and exact
embedded execution specification. Each task additionally binds its TaskRun UID, sole controlling PipelineRun,
task name, embedded TaskSpec and service account. A caller-supplied UID, label, result or digest grants no
authority until the owning provider module authenticates the complete binding through the selected TLS API.
The client uses explicit credentials and roots, no ambient kubeconfig, proxy or system-root fallback, bounded
requests and responses, and no redirects. Unknown, substituted, failed, deleted, retried or canceled execution
cannot issue a successful transport receipt. Kubernetes and Tekton control-plane administrators are trusted
to preserve these records; this is an explicit provider trust boundary, not protection against the cluster owner.
Initial admission may wait at most 30 seconds for the controller to record its child reference, with no
execution or receipt before complete authentication. A missing binding after admission revokes active work
without that startup grace period; substitutions, ambiguity and cancellation are never retried.

Each producer task receives its own container daemon and private scratch volume. There is no host Docker
socket or shared privileged daemon. The NVKR launcher still owns pinned toolchain execution, declared
network isolation, read-only source, private output and credential scrubbing. API, registry and signing
credentials belong to the orchestration steps and must never enter producer containers. Publisher and
qualifier use distinct service accounts and independently selected public keys; only their respective tasks
mount their private key. A test-only kind installation creates fresh, distinct keys in its isolated namespace.
Those keys establish only the explicitly selected cluster's trust; they are neither GitHub identities nor a
public Fulcio issuer. No Tekton path synthesizes `GITHUB_*` variables or consumes GitHub credentials.

The native cluster route requires `per-output-v1`, public source and toolchain acquisition, and anonymous
registry transport. GitHub credential references, private image readers, object-store destinations,
mutable aliases and disk execution classes fail capability admission. Anonymous transport describes
registry access, not trust: complete exact-byte signature and publication verification remain mandatory.
The per-task Docker sidecar is privileged. Use a dedicated trusted cluster or node pool; this does not
provide isolation against hostile tenants or a compromised node administrator.

Artifact transport binds exact named Plan artifacts to producer and consumer tasks, Run/TaskRun UIDs and
content digests. A completed TaskRun result authenticated through the provider API binds the transported
carrier; every consumer checks the received bytes and the exhaustive carrier membership before restoring
inputs. A writable workspace, arbitrary path or unauthenticated digest file is insufficient. Missing,
substituted, sibling, cross-Run and corrupted carriers fail closed. Artifact transport never grants release
or qualification authority.

Publication retains ADR-20's digest-addressed OCI roots and exact named-output membership. Signing retains
ADR-04's held executable, exact-byte and independently selected trust requirements under an explicit cluster
key policy. The production predicate identifies the Tekton invocation and builder, never the local or GitHub
builder. An independent qualifier verifies the complete published closure and required checks before signing
its subject-bound qualification claim; consumers reverify the published bytes under their own policy.
These are pipeline-attested artifact qualification claims in ADR-16's sense. They do not satisfy the distinct
`qualified` lane's exact-byte reproduction and clearance requirements, which remain capability-rejected.

A `finally` task performs exact required-operation accounting even after a producer failure. Its inputs must
not depend on a successful producer's result variable being present: missing results must be reported rather
than causing the finalizer to be skipped. Tasks and finalization have separate bounded time budgets within
the PipelineRun deadline. Cancellation never becomes success; graceful cancellation schedules finalization,
while force cancellation or provider loss may prevent it. In those cases absence of a completed, authenticated
Run is failure, not acceptance. No retry or recovered finalizer can erase an earlier required failure.

Acceptance selects only the maintained core Definition's pinned native AMD64 `controller-profiles` and
`operator-tools` outputs; the other platform is refused before work. The same kind harness runs locally and
in CI. It pins kind, Kubernetes, Tekton and the in-cluster OCI registry, executes real NVKR producers, publishes and signs
their outputs, runs independent qualification and verifies the published closure. It also exercises producer
failure, omitted and corrupted transport, and cancellation. A smaller synthetic fixture or unit-test fake
does not establish that acceptance.

#### Required engine capability and transport contract

A future qualified adapter must admit an explicit capability contract before lowering. At minimum the engine or its configuration
must provide:

1. a digest-pinned toolchain container launched by the admitted helper/runtime per execution node;
2. an enforceable network-deny mode for build nodes — not merely a convention that the command will avoid the
   network — with fetch and build split into different jobs or pods when isolation cannot change within a job;
3. read-only logical inputs, a private output directory, a fixed environment allowlist, and no ambient secret or
   service-account credentials in build/verify nodes;
4. content-verified artifact/workspace transport between jobs and pods;
5. an always-run finalizer capable of receiving all successful node reports and detecting missing or failed
   nodes; and
6. for a from-source graph, a typed provider execution-attestation adapter that measures the runner, the
   provider-selected container/toolchain identity, sandbox, and any realized closure after materialization, and
   produces ADR-07's stage-two receipt before artifact work.


The deferred qualified protocol requires a canonical transport plan. It must bind each logical item to its producer, exhaustive
consumer set, allow-listed workspace paths, media type, and authentication method: verified runner binary,
canonical node bundle and bundle manifest, fetched input blobs and bindings, component outputs, per-node result
receipts, ValidationVector, and terminal verification result. An implicit shared path is not a transport
contract.

Such a plan **cannot claim the future content digest** of a runner, source closure, component output, or result
that does not exist at emission time; such a digest is unknowable then. The runtime producer emits a content
receipt after creating the item, transport carries the item plus receipt, and every consumer re-hashes the
received bytes before use. Exact digests of already-existing static bundle members stay in the execution-bundle
identity and must never be fabricated as future transport-plan values. The former unused TransportPlan and
qualified bundle writer are removed. Maintained Runs use their complete Plan and generated ownership manifest.

Emission validates both the adapter's declared capabilities and the requested policy. If the target engine cannot
express offline isolation, immutable container selection, required transport, or unconditional finalization, the
emitter fails with the coded `engine-capability` error. A from-source emitter also fails with that code when no
provider execution-attestation adapter is configured; runner, toolchain, and sandbox declarations are not
observations. The emitter MUST NOT emit a best-effort pipeline or silently weaken policy. Capabilities supplied by
external infrastructure — a Kubernetes NetworkPolicy, for example — are named as immutable configuration inputs
and checked by an emitted preflight rather than assumed.

The maintained renderer is context-first and returns one finite bundle value. Publication to a terminal,
file, repository, or provider is a separate owning boundary. Writer-callback emission is rejected before graph
inspection or output, so a blocking caller-controlled writer cannot defeat cancellation.

### 2. A shared, from-source runner owns execution semantics

Build execution is a single **static, from-source runner** (`nvkr-exec`, a mode/subset of `nvkr`) that executes
one IR node (`fetch → build → collect`). Every job uses the same execution code as the local runner, avoiding duplicated build semantics. Reproduction still requires independently checked bytes and execution evidence.
The IR is pinned data. Qualified graph diagnostics execute the exact admitted node bundle; maintained Runs
execute a producer reference from the complete Plan through `factory execute-node`.

### 3. Helper-owned isolation and narrowly admitted native ARC disks

GitHub jobs use generic hosted runners except the explicit native ARC disk policy below. With `runsOn`
unset and no ARC policy selected, ordinary native ARM64 producer fetch/acquisition/build operations select `ubuntu-24.04-arm`;
AMD64 producers and legacy single-platform utility operations retain `ubuntu-latest`.
An Environment may enable native output utilities with `utilityContainers`, a platform-to-digest-pinned-image
map covering every output platform and the default `utilityPlatform`. The default entry must equal
`utilityContainer`. Observation, SBOM generation, packaging and publication-package preparation select
the output platform; aggregate packages, attestation, signing and publication retain `utilityPlatform`.
Missing platforms fail capability admission before catalog resolution or output. The omitted map preserves
legacy Plan bytes. Native utility operations use the same default hosted platform routing as producers. An explicit `runsOn` overrides
this default; a VM execution binding and the complete native ARC routing projection keep their existing
precedence. This is deterministic hosted routing, not runtime platform/capacity proof or
qualified execution. The same-Run, source-bootstrapped `nvkr-exec` helper launches each pinned toolchain container
through the shared `pipeline.Local.ExecNode` launcher used by local and hosted Run operations. Adapters render job topology, dependencies
and declared transport; they do not reproduce isolation as provider-specific build syntax. Fetch/pull nodes
materialize pinned inputs first; hermetic build and verification nodes enforce network denial, read-only inputs,
private output and a fixed credential-free environment. The launcher also has a test-only caller-identity
mode for isolated `oci-hermetic` builds on rootful Docker without user namespace remapping; it refuses
rootless and remapped daemons before the build starts.
The mode is local and unqualified, no Definition, Environment, workflow or CLI flag can select it, and
production Runs keep the image's default user. The local byte-observation exception in §8 executes
no producer code and carries no container-isolation or qualification claim. Shared code prevents semantic
drift; it does not alone prove byte identity across hosts.
The pipeline-attested workflow trusts the bootstrap job and authenticated same-Run metadata delivery.
The accepted target design retires product payload transport through a separate CI registry in favor of
destination staging by digest.
After observation and offline packaging, one fixed stage step in the producer job pushes the exact
payload closure, untagged, to its final output repository. It exports bounded controls, evidence documents and
digest references; the release job reads back the staged closure, attests and signs by reference under ADR-20 §6.
No product payload is restored from CI storage and pushed again by the release job. Stage success, a locator
or a digest supplied by a producer is not release authority. Exact named-output, Plan, invocation, subject and
evidence checks remain mandatory, including full served-byte readback before release acceptance.

The platform-token profile is the default adopter profile: the source repository's own GHCR namespace, job-scoped
`GITHUB_TOKEN` with `packages: write` for staging and release writes, and OIDC only in release jobs.
It requires zero configured registry secrets. ADR-20 owns destination admission, the accepted fork-package
exposure and the opt-in independent-credential profile. The planned GitLab equivalent uses `CI_JOB_TOKEN`;
this decision does not add signing to the separate ordinary unsigned GitLab profile above. Tekton retains
its explicit cluster-key policy.

Residual helper, source, intermediate and diagnostic edges must either stay with their consumer or use
digest-addressed destination siblings with exact membership and byte checks. This includes build-only
workflows, which gain no release destination or authority implicitly. Their residual transport admission must
be resolved before deleting CI storage. Until each edge migrates, the existing private carrier's visibility,
credential and integrity checks continue to apply; there is no unchecked fallback. Migration proceeds through
development disks with release-root byte comparison, all outputs and indexes, then residual edges and deletion
of the private CI package dependency and every `NVKR_CI_STORAGE_*` secret/variable. These are separate changes.

A separate `nvkr.dev/ci-metadata/v1` record carries admitted metadata directly in Actions storage.
The factory derives its selection from the complete Plan and validates the held carrier's exact inventory:
publication/signing/prepared/attested control layouts, provenance predicates, signing/verification records,
immutable publication references, producer results, source receipts, terminal observations and SBOM sets.
A kind or filename only selects the validator; it does not authorize the bytes. Closed record schemas and
indexed SBOM membership are checked by their owners. Control layouts must pass metadata-only delivery
inspection, exclude output payload blobs and unreachable members, and contain only the exact OCI control
files and JSON blobs. Unknown fields in canonical records, executable file modes, links, binary members,
extra files and unsupported shapes fail before publication. No invalid metadata silently falls back.
The factory keeps an operation-local admitted snapshot until publication; layout validators use a bounded
private snapshot that must be cleaned up before export. Single-record and SBOM-set validation stays in memory.
Only validated text bytes, paths and modes enter the record; TAR headers, padding and opaque archives do not.

Metadata records retain exact file bytes (including signed predicate terminators), one factory carrier
member and its exact inner root. A record permits at most 4,096 entries, 8 MiB per file, 64 MiB total text
and 128 MiB serialized JSON. Larger metadata is refused, not truncated or silently sent through another lane.
Metadata and staged payloads confer no release or qualification authority. Signer separation, consumer signatures,
exact artifact digests, source closure checks and finalizer completeness remain mandatory.

The generated workflow admits at most 2,000 Actions uploads per attempt, counting helper, diagnostic and
finalization uploads even when conditional. The runner helper uses the bootstrap job's digest output, not
an Actions lookup. The Go transport owner acquires selected Actions records serially, looking up each
fixed name through the authenticated same-Run API. Exact-name queries avoid listing cutoffs
and page-position races. The Run-attempt response binds repository IDs and head; each lookup must return
zero or one matching artifact for exact-attempt consumers. Hosted retry selection admits at most
100 same-name candidates in one complete response, with at most 2,000 candidates across the selection.
Every candidate must authenticate before selecting the greatest source attempt; multiple records for
one source attempt are ambiguous and fail closed, regardless of provider order or artifact ID.
Truncated responses, invalid candidates and future attempts fail closed without index publication.
Each ZIP must match its provider SHA-256 and contain one canonical record
bound to repository, Run, source attempt and selected name. Production and development transfer templates explicitly admit
retained records from earlier canonical positive attempts of that same Run, no later than the consuming
attempt. Provider repository/head and ZIP authentication still precede index publication; restoration
preserves each original source request and private image/config binding. Different repositories, Runs,
names and future attempts fail closed. Explicitly selected cross-Run downloads remain exact-attempt;
exact store APIs do not inherit this transport opt-in. Development qualification separately authenticates
bounded retained metadata candidates from the same successful source run before selecting the newest
original attempt per control name.
Consumer Plan, invocation, signature and completeness checks still own acceptance under ADR-20.
Private locators retain their 32 KiB decoded limit;
public metadata uses the bounds above. Each downloaded ZIP is limited to 129 MiB. When parsing its
footer and central directory, the reader may request at most 1 MiB in total. Repeated requests for
the same bytes count each time. This read budget does not increase the archive size limit.
Actions acquisition limits the serialized records extracted from
all candidate ZIPs to 256 MiB per selection, including unselected retries. For each control name,
development qualification separately limits the combined ZIP sizes and the combined extracted
record sizes to 256 MiB each, including unselected retries.
Provider digests and all selected records are checked before publishing the fresh index. Actions acquisition
uses the repository workflow token; metadata-only restoration needs no registry credential or package API
request. Mixed stage batches admit their complete selection and private credentials before transfer. Private
payload privacy admission is unchanged and remains mandatory for every private carrier.
API request starts are separated by at least 100 milliseconds. Each API request permits at most four
attempts, only for HTTP 429, an HTTP 403 JSON response identifying a secondary rate limit, or transient
HTTP 500/502/503/504 responses. Cancellable waits honor `Retry-After` up to 120 seconds, with a 60-second
exponentially increasing fallback for rate limits and a two-second exponentially increasing fallback for
transient server failures. Repeated retries have an increasing minimum delay. A delay beyond the bound or an exhausted primary
quota fails without an early retry. Acquisition has a twenty-minute bound and each HTTP request a thirty-second bound;
earlier caller cancellation/deadlines still win. ZIP reads use one credential-free request after an admitted
redirect and have no generic retry. Ambiguous selections, malformed metadata and integrity or binding
failures fail closed. This replaces eager concurrent locator downloads without adding jobs or payload
copies; private GHCR authentication and payload restoration are unchanged. Missing required inputs still
fail closed during restoration and completeness checking. Each native bootstrap builds the runner once
with pinned Go from the checkout or a pinned module whose version and checksum it checks. It records the
private carrier digest and executable SHA-256 as a job output. Consumers require `curl`, `jq`, `sha256sum`,
`tar` and `base64`. They check package privacy, pull by digest, verify the same-Run binding and check the
executable SHA-256 before use. There is no rebuild fallback or public binary delivery.
The separate post-Run export source bootstrap owns fresh Go build and module caches beneath the runner's
temporary directory. A shell step under coreutils `timeout --kill-after` gives dependency acquisition and
compilation one 900-second deadline with five seconds of kill escalation. Public module acquisition
retries any failed invocation at most three times without backoff; exhaustion fails closed. Go's download
diagnostics reach the runner log without the former captured-output size bound or JSON error filtering.
The two dependency manifests must be regular, non-symlink files no larger than 4 MiB. They are copied
into private Go inputs and separate pristine snapshots before dependency acquisition; both the source and
Go inputs must still match those snapshots after acquisition and compilation. These are pathname checks,
not atomic no-follow descriptor opens or protection against a hostile same-user writer. Compilation runs once with read-only module metadata and
proxy/checksum-database networking disabled. Only PATH, HOME and optional TMPDIR/GOROOT pass from the
runner environment; Go's toolchain, environment-file and workspace settings are fixed. No producer,
signing, verification or publication operation is retried by this bootstrap policy. Coreutils bounds the
process group. The step shell forwards INT/TERM to timeout and re-waits before cleanup, returning the
coded timeout error for cancellation, including cancellation during cache cleanup. The joined child PID
is cleared and cleanup completes before the final status is selected; failed cleanup is retried once.
Dependency acquisition and helper compilation receive closed input via `/dev/null`; a compiler's nonzero exit is a build failure even when its status resembles a timeout. This does not add supervision
of arbitrary detached descendants after a successful Go exit. Cleanup removes only the invocation's disposable caches. The installed Go
toolchain and produced helper remain available; ambient runner caches are not cleanup targets. Missing
toolchain/timeout capabilities or failed cleanup fail closed. Published-module acquisition additionally
uses a standard-library-only Go program, compiled offline in the same isolated environment, to check the exact
module path, version and checksum before the shell copies the source.
This remains separate
from qualified exact-helper-byte verification.

Artifact movement must serve a required stage boundary or an explicit byte-verification operation.
Payloads used only inside one generated stage are neither packed nor uploaded unless finalization needs
them; the renderer, runtime packer and validator share that selection. Metadata records remain available
for diagnostics and finalization. For a single-file carrier, the GHCR uploader presents deterministic TAR
framing around the held file without writing another archive. Chunk hashing and a final held-source rehash
bind the uploaded bytes, including when registry deduplication skips a body. Download authenticates ordered
chunks while extracting into private staging, then checks exact size, source EOF and the complete archive
digest before publishing any restored root. These paths preserve the v2 wire format and remove the outer
archive's full-size disk copy; generic directory/multiple-root uploads retain their bounded packing path.
An interrupted chunk body may restart extraction only for narrowly typed transient read failures, at most
three attempts with one- and two-second cancellable waits under the original deadline. Each attempt opens
fresh bodies from the authenticated immutable descriptors and repeats full archive verification. Failed
responses must close and all failed extraction staging must be removed before retry. Integrity, archive,
filesystem, cleanup and publication failures do not authorize this recovery. Admitted HTTP/2 interruptions
are typed, nonzero-stream peer resets with `PROTOCOL_ERROR`, `INTERNAL_ERROR` or `REFUSED_STREAM`;
local protocol violations, connection errors, other reset codes and matching error text do not qualify.
The pinned Go standard-library transport converts its stream errors to the pinned public HTTP/2 error
type. Bounded single-cause extraction wrappers may preserve the exact stream-issued retry permission;
joined independent failures cannot acquire it. Diagnostics distinguish the admitted reset categories and
byte counts without retaining provider URLs, credentials or response bodies. Recovery restarts the entire
archive rather than trusting a partially received prefix, and repeats neither publication nor signing.

During migration, default CI transfer admission requires an API-confirmed private/internal package with no linked repository,
including while the source remains private. A missing package may receive an empty metadata-only seed;
payload upload requires a subsequent successful privacy check. Post-seed API absence uses the same
bounded confirmation backoff as publication (ADR-20); no payload is admitted on retry exhaustion.
By default, transfers require separate dedicated read
and write credentials with their configured account usernames, scoped only to their consuming steps, without repository-token fallback or extra
repository package permissions. The repository token authenticates repository metadata separately from the
package credential. These principals must have no production publication grants. No Actions-payload fallback
exists. GHCR supports the automatic workflow token, but its Actions grants are repository-scoped;
GitHub [warns that granting a public repository private-package access can also expose packages to forks](https://docs.github.com/en/packages/learn-github-packages/configuring-a-packages-access-control-and-visibility#ensuring-workflow-access-to-your-package).
Separate secrets avoid granting that public-repository token access to the CI package. Moving execution
to another build repository requires separate source, invocation and signing-policy admission.

An Environment may explicitly select `githubCarrier: platform-token-v1` for GitHub transfers.
The field is bound into Environment and Plan identity; omission preserves the dedicated-credential
profile and generated bytes. Local, GitLab and Tekton execution refuse this selection with
`NVKR-E-ENGINE-CAPABILITY` before work. It is admitted with no publication or with
`publication.credentialRef: github:GITHUB_TOKEN`. Independent credentials, anonymous publication,
plain-HTTP publication and non-GHCR OCI repository prefixes are refused with `NVKR-E-ENGINE-CAPABILITY`.
Object-store destinations are validated separately by
[ADR-20's S3 file delivery policy](0020-artifact-publication-and-target-configuration.md#s3-file-delivery-contract).
The source repository must be authenticated as private/internal. The exact
`ghcr.io/<owner>/<repository>/ci-artifacts` package must be read with the job token (`GITHUB_TOKEN`) and
authenticated with the exact package name, type, owner and `private`/`internal` visibility. For a `private`
package, a successful job-token read is treated as the grant evidence under the assumption that `GITHUB_TOKEN`
can read only private packages granted to this repository (GitHub documents that isolation for registry
downloads, not specifically for the Packages REST API read NVKR performs); `internal` packages remain
admitted on ADR-20's enterprise-wide-read basis with no grant claim. Absent or `null` `repository` link
fields stay admitted. A present `repository` link must carry a nonzero repository ID and canonical `owner/name`
full name and name a `private` or `internal` repository; it need not be the publishing repository, so a link to
another private/internal repository is admitted. Any other present link (malformed, invalid identity, or
non-private) fails with `NVKR-E-TRUST-POLICY-MISSING`.
Limits: a `private` package granted to several repositories is readable from each, so the read proves
"granted to this repository", not "owned by it", and shows read access only, not a write role (a read-only
grant is not detected by admission); `internal` packages are readable enterprise-wide and carry
no repository-grant claim. `NVKR_CI_CARRIER_TOKEN` must be the workflow job token (`GITHUB_TOKEN`): generated
workflows pass `${{ github.token }}` from the calling job to the generated composite transfer action as its
credential input, which the transfer step binds to `NVKR_CI_CARRIER_TOKEN`, and bind `NVKR_CI_REPOSITORY_TOKEN`
to the step's own `${{ github.token }}`. NVKR refuses missing or unequal values before contacting GitHub
(relying on the caller-supplied and step `github.token` values being identical; hosted equality is unproven).
NVKR does not verify the token's type, issuer, claims, or scopes with GitHub, and cannot prove that an operator
or modified workflow did not supply a broader credential (such as a personal access token) in both bindings.
Public, unknown, wrong-identity or inaccessible metadata fails with `NVKR-E-TRUST-POLICY-MISSING` before
payload access.
Provider availability failures, including connection refusal and response-body reset, retain
`NVKR-E-UNAVAILABLE`. Cancellation and request deadlines, including the HTTP client timeout before
headers or during metadata or 403 diagnostic body reads, retain `NVKR-E-TIMEOUT` (ADR-03).
The 403 diagnostic body is capped at 1 MiB. For a 403 response, primary-quota and retry-delay headers are considered only
after a complete body within that cap identifies a secondary rate limit. HTTP 429 and 5xx responses also use these headers.
Whenever they are evaluated, more than one `X-RateLimit-Remaining` header value (even identical
values), a single value exactly equal to `0`, a repeated or invalid `Retry-After` value, or a resulting
delay over 120 seconds returns `NVKR-E-UNAVAILABLE` before waiting for that response.
The primary-quota guard does not parse a singleton as a
number: a single `0, 1`, another malformed value, or a missing value does not itself trigger it.
Eligible retries are bounded to four total requests per metadata GET and at most 120 seconds per wait.
A retryable error code does not itself trigger another metadata request; transport and body-read
failures return to the caller.
The delay cap also applies to defaults without `Retry-After`, indexed by the request attempt
within the GET.
HTTP 429 and secondary-limit 403 default to 60, 120, then 240 seconds across attempts 1–3;
5xx defaults are 2, 4, then 8 seconds. A third-attempt rate-limit response without `Retry-After` returns
`NVKR-E-UNAVAILABLE` before waiting, even if earlier responses had different statuses.
A valid `Retry-After` replaces the default before the retry minimum (1, 2, then 4 seconds
across attempts 1–3) and delay cap apply. Ordinary or oversized
403 bodies return permanent `NVKR-E-FETCH-FAILED` errors from the shared metadata reader regardless of those headers.
Diagnostic read errors instead retain their classified timeout, availability or permanent cause
and the known HTTP status in a sanitized message.
With a live context, individual certificate-verification failures, TLS protocol alerts
before headers or during body reads, redirect refusals, HTTP scheme mismatches and bare unrecognized
errors return `NVKR-E-FETCH-FAILED` from the shared metadata reader.
A non-alert `net.OpError` converts only an inner `unknown` classification to `NVKR-E-UNAVAILABLE`
while preserving any TLS-alert flag; text-fallback matches (messages over 4 KiB, `http2: ` or
`stream error: stream ID ` prefixes, or anchored digest/size mismatches) are not `unknown`.
An unrecognized leaf is `unknown`; oversized and HTTP/2 text fallbacks return
`NVKR-E-FETCH-FAILED`, while anchored digest and size mismatches return `NVKR-E-VERIFY-FAILED`.
For an inner `unknown` classification, a `net.OpError` reporting `remote error` or `local error`
is also classified `NVKR-E-UNAVAILABLE` and sets the TLS-alert flag.
The classifier shares a 32-node traversal budget across the error tree. A node past budget, an
empty multi-error join, or a join wider than the remaining budget classifies that node as
`NVKR-E-FETCH-FAILED`. Within the traversal bounds, an exposed
`context.DeadlineExceeded` or `context.Canceled` sentinel takes precedence over
any joined sibling, including a TLS alert, in either order and retains `NVKR-E-TIMEOUT`.
This requires the sentinel itself, directly or through unwrapping. Coded errors and terminal typed errors (certificate-verification,
TLS-record-header, filesystem, and registry transport errors) are classified without unwrapping.
These boundaries hide their own causes, not a separately traversed sibling context sentinel.
Otherwise, a join keeps its first sibling's classification unless that classification carries
the transient marker; the first later sibling without that marker then replaces it.
A completed join clears the transient marker before it participates in an outer join; actual
chunk-read retry also requires a reading operation.
The join also carries the TLS-alert flag from any traversed sibling. Admission maps any
`NVKR-E-UNAVAILABLE` result with that flag to `NVKR-E-FETCH-FAILED`. A connection refusal joined
with a TLS alert classified within the traversal budget returns `NVKR-E-FETCH-FAILED` in either order.
A later coded limit or traversal-budget failure without a TLS-alert flag does not replace the refusal's
`NVKR-E-UNAVAILABLE`.
An arbitrary wrapper's `errors.Is` match alone does not grant context precedence.
Separately, a `net/http` `Client.Timeout` error is classified as a transient timeout and
retains `NVKR-E-TIMEOUT` alone. When joined with a traversed TLS alert in either order, the classifier
produces an `NVKR-E-UNAVAILABLE` result with the TLS-alert flag; admission maps that result to
`NVKR-E-FETCH-FAILED`. Among HTTP/2 stream errors, only typed resets received from the
peer on a nonzero stream with `PROTOCOL_ERROR`, `INTERNAL_ERROR` or `REFUSED_STREAM` retain the availability
classification above; local stream errors and other stream reset categories remain permanent.
The shared metadata error mapper applies the TLS-alert mapping to direct metadata reads and
platform-token seed-write errors; the platform-token policy caller applies the separate wrapper
described below. Dedicated-credential storage and direct GHCR publication metadata lookups return
the mapped errors unchanged.
Under the platform token, direct lookups are the initial source and package lookups, the publishing-repository
refresh before the final recheck of destinations that existed at entry, and the final package recheck of each
such destination.
Platform-token carrier admission and every platform-token publication seed-policy check wrap
non-retryable lookup errors, such as `NVKR-E-FETCH-FAILED`, as `NVKR-E-TRUST-POLICY-MISSING`
only while the operation context is live. Once it is canceled or expired, lookup errors return
unchanged without the policy wrapper. Cancellation checks return `NVKR-E-TIMEOUT`; an error
produced before a check keeps its own code. During carrier admission or a seed-policy check,
a source 404 received as the context ends stays `NVKR-E-FETCH-FAILED`; a malformed 200 response
already has `NVKR-E-TRUST-POLICY-MISSING` before the wrapper and retains that code.
With a live context at the seed-write error boundary, platform-token seed-write errors return their
admission-mapped code without the lookup policy wrapper and dedicated-credential seed-write errors
return `NVKR-E-FETCH-FAILED`; a done context returns `NVKR-E-TIMEOUT` in either profile.
For each package missing at entry, seed-policy checks are the pre-seed check, post-write seed
confirmation if this invocation wrote a seed, and that package's final recheck. If the pre-seed
check observes an admissible package created by another uploader, this invocation skips the seed
write and post-write confirmation. The final recheck still uses seed policy because the package
was missing at entry, comparing the freshly authenticated source repository ID with the entry ID
to reject replacement by a different repository with the same name.
Uploads initialize a missing carrier through ADR-20's metadata-only seed, then authenticate package identity,
private/internal visibility, and link policy with the job token before payload access. Exhausted upload seed confirmation
fails with `NVKR-E-TRUST-POLICY-MISSING`. Downloads never seed; a missing package fails with the same code.
Admission repeats immediately before the first payload write and before each private download.

Fixed transfer steps receive the job token and actor as explicit credential bindings. Jobs that upload,
including runner bootstrap jobs, receive `packages: write`; download-only jobs receive `packages: read`
unless their other admitted operations already require write. No `NVKR_CI_STORAGE_*` binding is emitted
under this profile, and no transfer token enters a producer container. Package permissions last for the
whole job: a producer job can write any package granting its repository write access, including release
destinations. The carrier loses its independent package principal, and repository package readers can
read source, helper, intermediate and diagnostic payloads. This exposure is accepted only for a
private/internal source repository. Workflow-created packages may retain inherited repository access and
package-admin workflow authority. Provider APIs do not expose these settings; NVKR neither requires
changes nor claims to verify them. ADR-20 owns this trade-off and the corresponding destination policy.
This opt-in complements destination staging and changes neither its migration order nor payload integrity.
Qualification generation refuses this carrier profile with `NVKR-E-ENGINE-CAPABILITY` before output;
its reader requires the dedicated unlinked carrier. Hosted support for this opt-in
is unproven until a private/internal repository Run with no stored credentials is recorded as
external evidence; local contract tests do not establish hosted support.

Repeated metadata checks within one transfer or publication operation may use authenticated HTTP ETag
revalidation. Every existing admission boundary still contacts GitHub. A `304 Not Modified` response may
reuse only the exact successful response bytes retained in memory for the same endpoint and credential;
response ETags use HTTP's weak comparison for `If-None-Match` (the same opaque tag with or without `W/`).
Different opaque tags are rejected; changed responses undergo the full policy check. No disk, cross-job
or stale-on-error cache is admitted.
The bounded operation-local cache is an optimization, not authority: a missing validator uses an ordinary
request, and inaccessible or malformed policy still fails closed. GitHub documents that authenticated
[`304` responses do not consume the primary API quota](https://docs.github.com/en/rest/using-the-rest-api/best-practices-for-using-the-rest-api#use-conditional-requests).
Savings depend on the provider returning unchanged metadata; concurrent package updates can require full
responses. Separate tokens owned by one account still share its quota, so repeated full Runs require quota
headroom or separate service-account identities.
The v2 transport splits the held archive into ordered raw chunks of at most 1 GiB (at most 64), binds
their digests in the OCI manifest/config, and verifies each chunk plus the complete archive before restoration.
This avoids GHCR's per-layer size bound without a second transport runtime or gzip expansion. It increases
bandwidth and registry storage compared with compressed carriers. Provider locator expiry does not delete
registry blobs; retention is operator-managed.
Visibility checks do not authenticate all enterprise grants or prove the absence of manually granted fork
access. Historical Actions artifacts, caches, active runs and old workflow refs must be handled before making a repository public.
Repository checks disable compiled-output caches and CodeQL database/TRAP/overlay uploads; runner debug
mode is rejected before CodeQL initialization because it enables extra diagnostic uploads. The authored OS
validation workflow retains private post-build files only when the selected candidate equals its exact
trusted workflow commit. Arbitrary candidate execution receives no later storage credential and retains no
file artifacts; trusted selection summaries and runner logs remain diagnostic. These limits are not SLSA
Build L3 or qualified execution claims.

The explicit diagnostic `test` route is separate from generated producer execution. Published-source
validation remains Linux-only with sealed executable descriptors. Captured-local-Run validation also
admits Darwin ARM64 tools using private executable snapshots checked before/after commands; this
local pathname execution does not provide Linux sealing against a hostile same-user writer. Both
execute authenticated tool bytes on the host with the selected embedded kubeconfig. Private
workspaces, pinned descriptors, bounded output, restricted environment and process cancellation/join
protect capture and lifecycle; they provide no filesystem, network, privilege or container sandbox.
The cluster endpoint can be remote: local/disposable acknowledgement is an operator declaration, not
proof of locality or exclusive ownership. Admission requires that explicit acknowledgement and exact
selected subjects; the operator owns endpoint access and execution trust. This route grants no qualified
execution, fleet-management or promotion authority. ADR-16 §6 owns its scope; it does not weaken the
producer isolation or native ARC requirements below.

Landlock/seccomp application and process replacement run on one dedicated locked OS thread. Restrictions are
thread-local before exec; a Go scheduler handoff must not change the thread that enters the build command.
If the transition fails, its goroutine exits without unlocking so the runtime retires the possibly restricted
thread instead of returning it to the scheduler.

Environment selects the runtime and its pins. Docker is the default for omitted runtime selections, matching
the maintained hosted Environments; Podman remains an explicit alternative. Local Runs inherit the Environment
runtime, and an explicit conflicting executable fails capability admission before workspace or execution work,
including dry runs. Runtime selection describes the CLI dialect, not observed rootlessness; engine-observed
container-user mapping remains deferred. Admit the configured runtime before work; do not silently choose another sandbox
or weaker isolation. Rootless operation still depends on supported user namespaces, UID mapping, storage,
cgroups and the provider's nesting policy. A mounted privileged Docker socket remains an explicit trust cost.
Missing prerequisites fail capability admission. Arbitrary self-hosted labels are not admitted by the native disk route.

The pipeline-attested `githubARC: native-kvm-v1` Environment policy admits only native Linux AMD64 and ARM64
direct-Packer QCOW2 outputs with required KVM. Plain and ADR-10's explicit public-bootstrap LUKS2 outputs
admit `guest-inventory-v1` and the `build-provenance-v1` fallback for publication. Secret-valued FDE,
out-of-band encrypted inspection and qualified execution fail admission before work.
Their execution classes select exactly
`arc-amd64-kvm` and `arc-arm64-kvm`. This is an explicit operator-trusted runner/daemon boundary: it does not
claim an authenticated provider allocation, subordinate identity, independent sandbox attestation or qualification.
Production and standalone diagnostic disk jobs use the `nvkr-arc` protected Environment, with pool access
restricted to reviewed producer workflows on the default branch and any exact branches explicitly admitted by
`githubDispatchBranches`. The separate signed-development policy is described below. The separately authored
downstream E2E adapter has its own trust and provider-admission requirements in this section's
[repository NVKE E2E adapter](#repository-nvke-e2e-adapter-outside-generated-execution) subsection;
producer admission does not establish admission of that downstream workflow.

With publication and signing omitted, the same native policy also admits a **build-only diagnostic**
workflow at `static-unqualified`. It accepts plain disks and ADR-10's explicit public-bootstrap LUKS2
producer. Its grouped executor retains the live owner through exact QCOW2 export and producer-result
recording, then transports the raw disk through private GHCR with a same-Run Actions locator. Finalization rechecks the selected
output's bytes and result membership without reconstructing runtime or publication authority. No disk
inspection, release wrapper, product publication, signing or OIDC job is emitted. The workflow still requires
the exact dispatch branch and `nvkr-arc` deployment policy. Generated build-only workflows admit exactly one
disk output. Their finalizer restores the complete source/material/raw-disk closure on that output's selected
native ARC pool, using its matching helper and `nvkr-arc` Environment with repository `contents: read` and
`actions: read` permissions and the dedicated storage reader. Its two-hour
job bound covers transfer, recovery and exact-byte observation; it does not rebuild, inspect or use KVM.
If the catalog selects a private pin set, existing catalog-source credentials remain scoped to the
final catalog-recompilation step; they are not passed to recovery or disk execution.
The pool's configured scratch capacity is not a provider reservation or an observed finalizer capacity proof.
Maintained disk jobs build and load their selected Packer runtime in the same Run. Any separately selected
private execution image is pulled by image preparation, which reads only the Environment-declared private
roots with the independently declared reader. Its temporary read-only credential remains outside producer
execution. This build-only diagnostic mode does not use publication configuration
as a surrogate for build credentials. Real native FDE execution is acceptance evidence recorded separately.

The operator must provision ephemeral single-job runners and restrict pool access to reviewed workflows and
admitted refs. Production uses the default branch plus exact `githubDispatchBranches` entries and the
`nvkr-arc` protected Environment. Signed development uses the separate `nvkr-dev-arc` Environment and its
reviewed branch policy described below, with the same two fixed runner labels and execution contracts.
Provider configuration and fresh native interoperability are external acceptance requirements; emitting a
label or naming an Environment does not establish those facts.

Production `nvkr-arc`/`nvkr-release` and development `nvkr-dev-arc`/`nvkr-dev-release` deployment policies
and the corresponding signing identity must admit each selected ref.
It permits no arbitrary setup, injected environment, job container or services.
Docker is the initial admitted runtime. For publication workflows, bootstrap, source fetch, release metadata publication,
attestation, signing and finalization remain on generic hosted runners. Each disk output contracts its acquisition/build, terminal observation, guest inventory
and packaging operations into one bounded helper invocation against the complete Plan. The original producer
session and held disk survive through packaging; guest inventory retains the same attempt's pinned scanner report. The raw disk has no independent
carrier; its standard OCI wrapper carries its exact bytes. All component evidence and producer-result slots
remain required. Only fixed source-fetch steps receive private-source credentials. ARC producer commands
receive no source token, registry credential or OIDC signing token. After packaging, one fixed stage step
receives the destination writer and pushes the prepared payload by digest. Under the platform-token profile the producer job
has `packages: write`; an opted-in independent-credential profile uses a stage-only writer distinct from the
release-environment secret. Neither profile gives ARC the release environment or OIDC minting authority.
Step environment isolation does not enforce package-scoped grants or isolate the writer from trusted
root-equivalent code sharing the runner. This destination-write exposure is accepted; signing stays hosted.
With `publication.mode: per-output-v1`, the
same ARC group also prepares that disk's offline publication layout using its existing material files. The
exact derived OCI package node is admitted only with network disabled; networked staging is a separate fixed
step. Hosted release jobs receive bounded preparation controls and evidence plus the immutable destination
reference. They authenticate the complete staged closure by readback without restoring a CI payload carrier.

Environment `toolchainAccess` declares transport access separately from publication. Its sorted
`privateRoots` and `publicRoots` contain explicit registry/repository paths, with no overlap or trailing
slash; at most 128 roots are admitted. Each root matches its repository and path-component descendants.
Every digest-pinned execution image selected by a GitHub Plan, including producer and vendor images,
utility operations, startup containers and services, must match exactly one class.
The owning inventory derives consumers from producer IR and utility instructions before renderer job
grouping. Local image IDs and native bundle digests are separate sources, never registry references.
Standalone CLI diagnostics classify their selected registry image through the same classifier and require
an anonymous route, or retain a measured local image ID; private diagnostic materialization is deferred. Unclassified images
fail generation and helper admission with a coded capability error before output or pulls. Public roots
select anonymous pulls; they do not prove registry visibility. Private roots currently admit only GHCR.
Ordinary in-process operation helpers keep shared capability checks but select local image semantics unless the
Environment declares an explicit hosted route. Local IDs remain local; registry consumers still require
classification. The inventory supplies route descriptions, never proof of local image availability.
Runtime admission below owns the process-local prepared-image receipt.

The optional `reader` declares one `credentialRef: github:SECRET_NAME` and
`usernameRef: github:VARIABLE_NAME` for the private roots. A selected private root requires this reader
and the admitted `native-kvm-v1` route. Ambient `GITHUB_*` references are refused. Environment admission
also rejects reader reuse of the publication credential or either fixed production/development writer
reference, comparing names case-insensitively; it does not establish the grants of other secrets. Publication prefixes,
development mode and build-only mode grant no image access. Private toolchains use a separate preparation
step with `contents: read` and no workflow package scope. Only preparation and the manifest preflight below receive the declared secret and
account variable; foreign owners and lookalike paths outside the declared roots receive no reader.
Maintained disk Environments build their native Packer runtime in the job and no longer declare the
private native-toolchain root or its reader credentials. Adding an output namespace requires no
code allowlist or security-test enrollment. The access declaration changes Environment/Plan identity,
not logical Build identity; existing GitHub Environments, including ordinary hosted configurations, must
declare their complete selected image roots before regeneration. Private startup containers/services and
private ordinary hosted execution remain refused before output. General private registry support remains deferred.

Environment `runtime.imageLocations` maps exact source repositories to explicit registry repositories for
build and vendor consumers, retaining each immutable content digest. The reserved `mirror.invalid/<key>`
source requires a binding; missing keys fail compilation. Legacy bare `nvkr-toolchain-*` sources also require
an explicit binding, and `runtime.toolchainRegistry` is refused with migration guidance. Neither a basename
nor publication namespace selects relocation. Measured local IDs and native bundle digests bypass registry
relocation. The authored maintained generation inventory is checked against discovered committed Plans and
manifests; new maintained bundles must join that same access and per-job preparation contract.
The entry workflow binds both values as explicit composite inputs; composite metadata does not evaluate
caller-only `vars` or `secrets` contexts. Calls without image preparation omit both inputs, whose empty
defaults are admitted only with the absent image role. The helper admits the complete Plan,
native platform and disk host requirements before pulling; it uses a private temporary Docker
configuration and deletes it on success or failure before source or producer execution.
One pipeline-owned image admission path accepts an already-local exact repository subject and checks
its platform and local image ID. Docker's classic store uses the config digest as
that ID; its containerd store uses the manifest digest. Config and manifest remain
distinct identities. Only an
explicit anonymous route can pull after a failed local lookup, within a ten-minute admission bound.
Private and measured-local consumers never pull: an unavailable private image requires a new invocation
of the separately credential-bearing preparation step. Present mismatched or ambiguous metadata fails
without retry. A process-local prepared-image receipt binds subject, platform, local image ID and observed
runtime identity; it grants neither qualification nor provider authority. Factory utility and ordinary
producer launches reauthenticate locally through this owner and use `--pull=never`. Held source and
qualified observers retain their held executable/daemon authentication while using the same image
admission logic. No registry credential is forwarded into producer containers.
The package owner grants the reader account access without granting the source repository Actions access.

For Plans with declared toolchain access, generated support jobs observe exact image manifests after
all runner bootstraps have validated or refreshed the runtime Plan. Each selected runner placement
gets its own probe job, including native ARC placements under their protected Environment. Producer
jobs require successful preflight; completion-scheduled verification also retains explicit preflight
success predicates through dependency reduction and reusable worker projection. Probe jobs load the
delivered final Plan, never a separately authored image list. The current selection covers projected
registry-backed execution images; in-Run images are admitted from their live producer instead. The complete cross-owner image-use inventory remains a
separate capability. Explicitly public job/service startup images may be probed; private startup
images have no admitted provider startup credential route and fail before bundle output.

Probes deduplicate registry/repository/digest, platform, credential route and placement. Anonymous
access requires a public route; private requests use only the declared reader. The operation bounds
itself to two minutes, ten seconds per HTTP request, four joined workers, 4 MiB per manifest/config
and 64 KiB per token response. At most one retry follows a transient transport, rate-limit or service
failure; authorization and missing-object failures are not retried. HEAD admits an exact bounded GET
fallback for unsupported HEAD, and GET additionally checks exact bytes and platform membership.
An index must select exactly one matching image child. The exact image config establishes platform;
no layers are downloaded. Config CDN redirects remain bounded, HTTPS-only and free of reader
credentials. Challenge exchanges request only repository pull scope; foreign reader realms and
scope escalation fail closed. Errors omit credentials, token URLs and response bodies.

Sorted observations bind the final Plan digest, image and selected manifest, platform, route,
placement and observation time. They describe point-in-time metadata availability, not continuing
grants, layer availability, runtime acceptance, qualification or release authority. Per-job pulls,
byte/platform checks and credential destruction remain mandatory. Local registry fixtures establish
protocol and scheduling contracts only; fresh-runner reader exercises for each admitted placement
class remain separate external acceptance evidence.

Each generated native disk producer first prepares access to the fixed `/dev/kvm` path, before checkout,
helper downloads or input restoration. The credential-free, one-minute step rejects a missing device,
symlink or non-character device. If the invoking runner cannot open it read/write, the step makes one
noninteractive `sudo -n -- chmod 0666 /dev/kvm` attempt, bounded to fifteen seconds with a five-second kill
grace. A failed permission change or subsequent runner read/write-open fails with `engine-capability`.
An already-accessible device requires no permission mutation. Each read/write-open runs in a POSIX shell
under a five-second timeout with a five-second kill grace, within the one-minute step. Missing tooling,
failed access or timeout fail closed with a runner-capability fault naming the ARC runner pod from
`RUNNER_NAME`. No helper binary is available before checkout and acquisition, so this early check
establishes device access only; full Go-owned KVM API and capacity admission still follows.
At both private-image preparation and disk execution admission, engine-capability failures identify the
ARC pod and admission phase as a runner-capability fault. A failed KVM device open retains its path and
OS error through required-KVM admission; unavailable, unselected KVM does not reject TCG discovery.
There is no arbitrary path, background retry or change
to the producer's UID/GID. ARC finalizers do not use KVM and omit this step. The separately authored
repository OS-validation workflow retains its read-only, no-chmod preflight.

This fixed bootstrap is an explicit exception within the operator-trusted native ARC policy. Mode 0666
permits access by other identities that can reach the device; a host-backed or shared device can retain
that change beyond the runner job. Ephemeral single-job runner pods alone do not establish exclusive host
device ownership. The operator accepts that effect when selecting this route; provisioning the device's
numeric group on the runner remains an alternative that avoids this mutation. The bootstrap does not
establish SLSA Build L3 isolation, qualified execution or provider allocation. The selected evidence lane
and producer/publication/signing separation remain unchanged. Successful open is only an access check,
not a retained capability or execution authorization.
Before toolchain preparation or producer work the helper binds the native host and observes cgroup-capped
CPU/memory, held-workspace capacity and KVM through the existing single-use VM admission. It repeats admission
inside the producer deadline, uses the same guarded Docker device projection, and closes/joins all held owners.
The group builds the native Packer runtime through rootless BuildKit and loads the computed image into
the job daemon under its original producer owner. `guest-inventory-v1` collects pinned offline Syft
inventory in the plain or FDE guest before shutdown and binds it to the final QCOW2. The fallback
`build-provenance-v1` authenticates live producer/material evidence without inventory. The strict
out-of-band inspector and its diagnostic transport are retired (ADR-13 §6).
Local execution also retains each disk's validated runtime image binding in its completed factory
Run record, keyed by the exact output name. Diagnostic boot smoke checks that binding against the
Plan's runtime producer and native platform, then checks the recorded Docker local image digest,
which must equal the authenticated config or manifest digest. This readback
cannot restore a runtime capability or authorize publication from serialized records.
The ARC group sums only executed material-producer budgets, applying the selected VM class ceiling to its
root producer. On `native-kvm-v1`, a non-VM build in the disk job may declare
`buildRequirements.timeoutSeconds` (1 to 3,600 seconds) and no other execution requirement.
The timeout must fit the native runner's class. Without a declaration the build gets 3,600 seconds,
as do acquisitions and internal tool SBOMs. The disk helper enforces each producer's budget under
the shared deadline. The generator sums seconds before rounding the complete job up to minutes.
The local Run owner enforces the same declared limit so both routes can use one catalog.
Even in an ARC Environment, separate runtime groups, package scans and other non-disk jobs reject it.
Synthetic SBOM/package nodes do not each add an adapter-default hour. One shared adapter-default
hour covers public toolchain pulls (each bounded to fifteen minutes), terminal observation,
`CompleteHostedDiskPublication` and, in per-output mode, offline `executePackage` preparation. These operations
share the helper deadline; the hour is not a separate allowance for each operation. Beyond the helper deadline, the job
reserves fifteen minutes shared across provider pre-steps and successful carrier packing/uploads, and five
minutes each for cleanup and failed Packer diagnostic upload. Each producer is
independently bounded; earlier caller deadlines still win. GitHub permits at most six hours for an explicit
[step timeout](https://docs.github.com/en/actions/reference/workflows-and-actions/workflow-syntax#jobsjob_idstepstimeout-minutes),
including on self-hosted runners. The disk step emits that timeout only when its full helper deadline plus
cleanup headroom fits the limit; longer steps omit the provider step timeout and remain bounded by their
unchanged helper deadline and enclosing job. The complete job remains capped at twenty-four hours; generic hosted jobs retain their
six-hour cap. These configured allowances provide neither per-step transfer budgets, a maximum transferable-byte
proof, nor a measurement of remaining provider-job time. Near the ceiling, slow image pulls or successful
carrier transfers can exhaust the shared reserves; fifteen minutes is an allowance, not evidence that those
transfers fit. Runner capacity and transfer headroom require separate operational evidence.

The maintained NVKE native plain and FDE producers declare a 359-minute (21,540-second) VM deadline,
instead of 360 minutes, through the existing `buildRequirements.timeoutSeconds` contract. This is a
one-minute producer-deadline contract change, not an adapter budget exception. Boot, identity,
sysconfig, image inputs and the AMD64 patched installer each declare a 1,800-second (30-minute)
allowance. These timed ARC builds bind to platform-matched execution classes under the timeout
contract above. The sysconfig source retains its own declaration and unvendored fetch outside the disk job,
but is pinned in lockstep with `nvke-os`. In the AMD64 FDE disk job of [main pipeline run 49368701676](https://github.com/dsx-ai-factory/nvkr/actions/runs/49368701676) (2026-12-14),
builds and acquires took about 11 minutes and source fetches plus the internal runtime about 8 more: 19 minutes
total, with no non-VM step over 189 seconds. The VM producer took 1,474 seconds. The run predates boot and
identity, so measured only sysconfig (33 seconds), image inputs (78 seconds) and the patched installer
(90 seconds) of the five declared producers. This supports the allowance choice without proving every future build or transfer fits it.
The AMD64 plain and FDE closures each have 18 build/acquire producers totaling 1,229 minutes
(`359 + 5 × 30 + 12 × 60`); the internal runtime SBOM and shared completion hour bring the helper
to 1,349 minutes. Development destination staging adds its existing one-minute writer preflight
and 35-minute push allowance to the 25 minutes of provider, cleanup and failure-diagnostic reserves:
all 61 minutes remain reserved, giving a 1,410-minute job, 30 below the unchanged 1,440-minute ceiling.
Without destination staging the job is 1,374 minutes. ARM64 retains its patched installer's default
hour, so its helper is 1,379 minutes and its staged/unstaged jobs are 1,440/1,404 minutes.
The class ceiling remains 360 minutes; the authored producer deadline wins. These same four native
recipes feed the Ubuntu 24 variants and local native selections; alternative TCG recipes retain
their existing deadlines. A build that needs the removed minute now fails with timeout. Beyond the run cited above,
no hosted execution evidence establishes that representative bakes or transfers fit these bounds. There is
no receipt handoff between jobs.

On failure the sealed Packer sink can emit one exact diagnostic-route description. The generated job uploads
only that bounded route, with one-day retention (14 days for the dispatch-frozen multi-source lane)
and a five-minute upload limit; early admission or failed
sealing emits no route. Diagnostic transport grants no artifact, receipt or release authority.
Current availability is not a capacity reservation. The local runtime observations
remain unqualified descriptions; the complete hosted finalizer, signing and consumer checks own the production claim.

The generated disk job owns native runtime production and consumption on matching native hosts.
Runtime observation records exact archive, manifest and config identities; it makes no byte-reproducibility
claim. Full generated NVKE operational acceptance must be recorded separately for both architectures.

Held Linux Podman execution uses a package-owned, initially empty `XDG_CONFIG_HOME`, removed by the same
runtime owner on close. It does not inherit caller Podman configuration or ambient storage-driver overrides;
this is configuration isolation, not a new user-namespace or provider boundary. An explicit typed
`podmanStorageDriver` is supported by Environment-bound direct-Packer admission,
where command arguments and observed driver must agree. Complete-Plan local, GitHub and execute-node
adapters reject nonempty overrides before work because other runner, utility and producer routes do not
yet project that setting. Empty preserves the runtime's existing store selection.

The observed Podman identity includes UID/GID mappings, remote-service status and OCI runtime name in
addition to the existing host, storage, security and version fields. Adding these fields changes the
`nvkr.runtime-identity/v1` preimage; this implementation does not translate older identities
or prove compatibility with previously recorded qualification profiles.

For native multi-architecture pipeline-attested Runs, `Environment.githubRunners` maps each explicit
`linux/amd64` or `linux/arm64` execution platform to a supported generic hosted Ubuntu runner. It cannot
be combined with `runsOn`; unknown platforms, unrecognized labels, mismatched labels and missing output or
utility routes fail before catalog loading or emitted output. Omission retains the default native ARM64 producer routing and any explicit `runsOn` selection. The hosted adapter rejects unrecognized legacy labels and foreign-platform
execution rather than assuming emulation. The initial supported routes are `ubuntu-latest`, `ubuntu-22.04`
and `ubuntu-24.04` for AMD64, and `ubuntu-22.04-arm` and `ubuntu-24.04-arm` for ARM64, as listed in the
[GitHub runner reference](https://docs.github.com/en/actions/reference/runners/github-hosted-runners).

The adapter resolves routes from the already admitted execution view without changing producer IR or logical
Build identity. Route selections remain bound to Environment and complete Plan identity. Producer jobs use
their target-platform route. With `utilityContainers`, output utility operations use that same native
route and a separately pinned scanner acquisition for each required platform. Signing, attestation and
publication retain the default utility platform route. Scanner selection is checked again when executing
and authenticating SBOMs; a same-name scanner for another architecture cannot satisfy the edge.
Catalog and Environment changes alter the Plan identity, while producer instructions and Build Digests
remain unchanged. ARM64 dependency SBOMs record the ARM64 scanner executable digest; scanner inventory
equivalence and payload-byte equivalence require separate execution evidence. Each configured native job checks its realized kernel OS/architecture before checkout or
helper use. Bootstrap builds a separate static Linux helper with explicit `GOOS`/`GOARCH` for each route;
transport pairs each job with that route's helper. The execution entrypoint checks its own native helper
platform against the exact Plan before work. Before build execution, the pipeline owner checks the
actual Docker/Podman daemon platform and admits the selected image through the shared local-first
owner and its explicit materialization route. It verifies image platform, manifest subject and local
config identity. Failed platform-admission pulls capture at most 1 MiB of
stderr and report only a fixed diagnostic category; raw registry messages, URLs and credentials are not
included. Overflow and unrecognized responses remain distinct diagnostic categories. Cancellation takes
precedence, and classification does not retry a pull or relax admission. Held source vendoring separately checks its daemon against
the native helper platform before image materialization or Git checkout, using the source owner's isolated
runtime environment rather than its Git credentials. It retains the pinned native vendor-image checks.
Plain Git fetching without a vendor command launches no container and requires no daemon check.
A foreign daemon or image fails before the corresponding source or build output work. Utility operations perform the same factory-owned full-Plan/node and container checks on the host
before their helper-owned container launch; the helper inside the utility container revalidates the Plan and its
own native platform without needing a nested daemon. The compact hosted helper owns this host
preflight. The shared hosted execution projection also supplies readable Plan views with effective runner
routes; presentation does not reconstruct the map. These are capability checks, not qualified runtime
receipts or provider-allocation proof.

The map does not itself admit resource requirements, VM execution, arbitrary host labels or
foreign-platform emulation. With `githubARC: native-kvm-v1`, the separately admitted disk group retains
its exact ARC route and raw-disk carrier suppression; the map routes ordinary hosted work. Local Runs reject this GitHub-only field and continue using a separate local
Environment and their existing explicit container-platform path.

The repository-owned NVKE OS integration workflow is a narrow validation exception, not generated Run CI and not
a hosted VM adapter. Each push to `main` selects that exact commit for full AMD64 and ARM64 builds, boot smoke,
and short-retention QCOW2 uploads. Manual dispatch from the default-branch workflow remains available for
toolchain-only or full validation of either architecture or both, after an exact main commit or copy-pr-bot
mirror is authenticated. Runs are independent; newer pushes do not cancel earlier attempts. Both routes may
select only the declared `arc-amd64-kvm` or `arc-arm64-kvm` KVM scale sets for full validation. Main pushes use
the NVKE pin from the merged catalog and validated Plans; manual full dispatch additionally checks the entered
NVKE commit against that pin. The cross-repository source credential must not share a job with candidate code; the
trusted source-fetch job alone receives it. That job verifies the selected commit and tree, makes a fresh
credential-free Git checkout, and uploads it as a one-day internal artifact with an exact SHA-256 passed as a
job output. The build job verifies the archive digest and Git commit/tree before candidate code runs. Candidate
code receives no authority-bearing evidence role. The build job's logs, image observations, QCOW2 digest and boot
result are explicitly unqualified diagnostic output. The [2026-10-01 runs](https://github.com/dsx-ai-factory/nvkr/blob/a187d6b702cbc1a70452760c606c2c4de1ed6618/docs/evidence/2026-10-01-nke-arc-os-builds.md) exercise both
ARC pools from `nvkr`; they do not establish lasting availability or provider isolation. Shared Actions
caches are disabled for the trusted bootstrap and generated helper so candidate cache writes are not restored
into those trusted binaries. Mirror selection checks an open, non-draft same-repository PR head, not a human
approval. `/ok to test` is procedural vetting; branch equality does not authenticate the mirror's writer. The
repository-scoped source secret remains a separate policy gap. This exception grants no pipeline-attested or
qualified claim and changes no generated adapter rule.

A secret-free manual `preflight` mode may execute a branch workflow at its exact dispatched commit to test
the same no-chmod KVM-access step used by full validation on either ARC pool. It has no source checkout on
the KVM runner, private-source fetch, image build or source credential. This branch exception is diagnostic
only; this workflow's selection step requires toolchain and full validation to run from the default branch.
That self-check is not GitHub-enforced authorization: the recorded branch probe reached both ARC KVM pools,
and a different branch-authored workflow can omit the check. The repository-scoped source secret is likewise
not restricted to this workflow. Restricting runner-group access to selected workflows/refs and moving the
secret into a main-restricted environment remain separate provider and repository configuration follow-ups.

Helper delivery can use pinned source bootstrap, the exact published-release install above, or a pinned
helper image. Delivery identity is not qualified
execution authority: a qualified claim still needs exact helper bytes and the ADR-07 runtime observation.
Prebuilt helper-image qualification stays disabled until that admission contract exists. Runtime/helper changes
belong to Environment/profile configuration; component toolchains remain producer inputs.

#### Repository NVKE E2E adapter outside generated execution

The authored nightly uses one public GitHub-hosted AMD64 job for local build and
native Go E2E. It freezes NVKE main once, derives temporary source overlays through
the catalog/local-preparation owners and calls the existing `TestEndToEnd` flow.
The AMD64 Definition and selected catalogs own the complete material graph;
source freezing preserves producer commands, materials, toolchains and independent
dependency pins. Committed catalogs and locks are unchanged. Source preparation
authenticates each distinct catalog stack once within its bounded invocation and
holds those values across its validation passes; no cross-invocation cache is used.
Changed outputs retain separate overlays, and the complete derived graph is still validated.
The same job builds fresh local Runs, bootstraps the site VM,
checks site readiness and tenant workload/DNS, and joins owned cleanup.

This workflow uses ordinary branch `workflow_dispatch` and retains its daily
trigger. It has no promotion/lock refs, NVIDIA runner or protected environment,
repository secrets, publication/signing permission, Actions artifact upload or
shared cache. Product bytes and private diagnostic files stay on the disposable
host; build output and ordinary Go test outcomes enter the public job log. Raw
deployment stdout and stderr remain private. Success requires the full test and
joined cleanup, rather than a progress observation or child subtest alone.
The ARM64 build/publish/consume nightly cycle is retired. Generated ARM64
producer workflows remain available under their existing ARC admission policies,
but no nightly invokes them or the legacy published-artifact consumer.

KVM and observed capacity are prerequisites. The six-hour job passes its remaining
deadline to Go, which preserves two hours for independent cleanup.
Trusted source code has sudo and Docker access on the disposable hosted VM.
Results remain unsigned local diagnostics, outside qualified release acceptance.

#### Repository NVKE hardware E2E adapter outside generated execution

A second authored workflow, dispatch-only, runs NVKE's hardware site-controller suite on real machines. The
workflow is not generated, uses only generic hosted `ubuntu-24.04` runners, and has no schedule, push or
producer-release trigger, so nothing takes a
machine except a person's dispatch. It signs, publishes and tags nothing, uploads nothing to TestGrid, and
cannot gate an NVKR Release. Its run summary states `qualificationAuthority: "none"`, and the final job fails
the run unless the summary meets that contract.

The suite runs from an NVKE checkout at the harness commit, against an NVKR validation plan
(`nvkr.dev/validation-plan/v1`) that the plan job generates inside the run with `nvkr release validation-plan`
(ADR-32) from the Release the dispatch names, authenticated under the qualification policy the dispatch names. The
plan is never committed or stored beyond the run. It names the Release and one self-contained target per run, with
each component's origin (`release`, `declared`, `resolved` or `override`). The planner lists every stream its
policy names, including streams this workflow holds no credentials for, so the dispatch names the target ids to
run and the plan job keeps only those; an id the plan does not hold is refused. The workflow runs one leg for each
kept target, keyed by the target's id. The intake validates the kept plan's shape, requires every release
reference to be pinned by digest and to name the exact release output, and refuses a release component of another
version than the dispatch's. The Release authentication belongs to `nvkr`, and no external run has yet exercised
it from this workflow; the intake's checks are contract-tested only. The dispatch names the subject with two
required inputs, a full commit and the version tag at it. Each
target names where its tests come from (`testOrigin`), and the intake refuses a plan whose tests are at another
commit than the harness commit (the subject's unless the dispatch names another) or at another tag than the
dispatch's version, and refuses a tag when the harness is not at the subject; that is the plan's own claim checked
against the dispatch, not proof the Release's artifacts were built from that commit. An `override` is a person's word where nothing in the Release backs
the value, so it is accepted only on a component that declares or resolves a version or a bootloader URL, never on
a `release` component or a node image; the substitution record and the run summary list each one by target and
component. The imager bootloaders are not Release outputs: the planner's own inputs declare them, and the plan
carries each as a `resolved` URL with no payload digest, so nothing authenticates those bytes until an imager is
a Release output. A dispatch may name a bootloader URL, which reaches the planner as an override and is recorded
with origin `override`. The selected plan's raw SHA-256 is recorded in the summary; it is a
description of the file's bytes, not a typed identity.

Each leg stages what its target names: the controller and capi-provisioned images pulled by digest, nvkectl pulled
from the plan's Release with `nvkr release pull` using an executable each leg builds from its own checkout with the
plan job's exact command and refuses to run unless it matches the digest the plan job measured (the executable is not
passed between jobs as an artifact), and the node image the plan serves. The Release publishes nvkectl as an
executable index (ADR-28): the plan's `cli-amd64` and `cli-arm64` components name the same aggregate digest, the pull
reports the platforms the index requires and writes one file for each, and the leg stages the file of its own
architecture and hashes it itself. The plan gives a node image's HTTPS `url` and the
`payloadDigest` of its bytes, which is the digest of the file served, not the digest in its release reference; the
URL does not authenticate the bytes, the `payloadDigest` does. The node image manifest names, for each node image,
how its bytes are checked before any machine is taken: fetched and hashed from the runner (`http-get`), read
through the object store and hashed under a read-only role the check job assumes (`s3-get`), or the read-back a
publication run recorded (`s3-readback`), which the lane records without fetching and labels as not observed by its
own run. The CDN that serves node images sits behind an address allowlist that a GitHub-hosted runner is not on, and
the allowlist is not widened to the runner ranges, so `http-get` cannot pass from a hosted runner. `s3-get` holds the
bytes to the same digest, declared length and qcow2 checks as `http-get`, observed by this run, and has no range
probe, because its read does not go through the server that fronts the image. It shows this run read the object the
URL names; it does not show the hardware site can fetch the image through the CDN, which the provision stage does.
The check job runs in the hardware environment, because that is the identity the role trusts. The role's trust
admits that environment on `main` and the pull request mirror branches; its policy allows `s3:GetObject` on the
content-addressed blob prefix and nothing else, so a leg, which runs NVKE's harness code in the same environment,
can read the images and cannot write one. No leg names the role, and the workflow runs no `aws` command of its own:
the check tool does, with an environment reduced to the role's credentials. The role ARN is an environment secret,
and the bucket and region are environment variables. What the tool prints of a failed command is redacted of ARNs,
account numbers and the bucket name before it reaches the public run log. A dispatch that gives no manifest file has
the intake derive one from the plan's own Release: each image's source is that Release at the version the plan
names, its verification is the `node-image-check` the dispatch names (`s3-get` by default, or `http-get`), and the
dispatch names the publication run that produced the Release. A manifest file is the only way to cite an
`s3-readback`, it names each image's verification itself, and it carries its own producer run. A node image with no named method is refused. A `url` or `sha256` the manifest repeats must
equal the plan's, or the intake refuses the run. The manifest also names each node image's source. An image whose source is an NVKR release is NVKR-built. An image whose source is another CI run, such as the
NVKE run that published a release image, is recorded and summarized as not NVKR-built, and the run summary is
refused if it claims otherwise in either direction. A node image another CI run published at another NVKE version than the subject's is
refused unless the dispatch allows the skew, and the summary then records it; a release's own node image is at the
release's version, which is already held to the subject's. The deploy path, the imager EFI and
the site profiles are NVKE's, and the summary says so. A leg's result is its own stamp, staged record and coverage
record keyed by target; the lane runs no qualify tool and records no qualify result.

Unlike the nightly, the hardware E2E job holds credentials, scoped to a protected environment with required reviewers:
the hardware site's API key reaches only the suite's own step, the jump-host secrets only that step and the one that
redacts its files, and the Teleport join uses a provision token whose allow rule covers this repository. A real run
starts only from `refs/heads/main` and only as its first attempt: the plan job enforces both and each leg repeats the
attempt check. Code from the harness commit runs in the legs with those credentials, so every run, a dry run included, first
requires the dispatch's `subject-version` to be an NVKE tag that names `subject-commit`, and then admits only a
harness commit that NVKE's main branch holds or that is the subject commit itself. The plan job checks this and each
leg repeats it. Any other tag is not enough, because NVKE protects only its release tag families. This admits commits by
where NVKE keeps them: main needs a reviewed change, and the subject's version tag is the one tag the run depends on. A leg's artifacts are named by its target, which
no other target shares. Legs run one at a time, amd64 before arm64, never fail fast and are never cancelled,
because a cancelled leg dies before its teardown and leaks its machines.

A dry run joins no Teleport and takes no machine, but it is not credential-free. A job's permissions and
environment cannot depend on an input, so a dry run's leg still enters the protected environment and waits for its
approval, holds the permission to request an OIDC token, and reads the environment's variables. The workflow's own steps
never request that token, but the harness code a leg runs could, which is why a dry run is admitted like a real one.
It shows that the plan, the staged inputs, the configuration and the specs selected for the stage agree; it runs no
spec and reaches no hardware site.

Each leg lists the specs its label filter selects with a Ginkgo dry run and requires the real run's JUnit to contain
every one as passed, run nothing else, and use the same label filter. The dry-run list is checked before any machine
is taken: it must carry the filter the leg expects, and it must select at least one spec from each group the chosen
stage needs (provisioning for `provision` and `bootstrap`, provisioning and site checks for `deployment`, and also
the tenant group for `full`), so a stage cannot pass by selecting nothing that exercises it. At `full` every
selected spec must have passed and a skipped one is a shortfall. Below `full` the suite stops by design, so the
check requires no failure and at least one selected spec passed, and the record says it is not complete. The run
summary records, per leg, the selected and passed counts in total and per group, and its contract is refused if the
groups do not add up to the totals, if a group the stage needs was not selected, or if a `full` leg did not pass
everything it selected. This is a coverage check on a report; it does not judge a spec or prove anything about the
hardware. Which specs the suite registers at each stage is read from the pinned NVKE harness source, not exercised
by a recorded run.

Nothing in this lane publishes a node image. The plan names the URL each image is served at, which the planner derives
from the image's payload digest as `<cdn>/<prefix>/blobs/sha256/<hex>`, ADR-20's content-addressed key with no file suffix,
so the object has to be there before a run. NVKR's own boot-asset publication (the selective boot-asset contract in
ADR-20) is meant to put it there and is not yet integrated into the maintained producer, so until it is, an operator copies
the image by hand: pull the disk output of the release by exact digest, check that its SHA-256 is the plan's `payloadDigest`
and that it is a plain qcow2, upload it create-only to that key, and read it back through the CDN. A hand copy is not an
NVKR publication. It has no signature or record of its own, and its bytes are tied to the release only through the signed
payload digest. The node image check in the plan job's `verify-node-images` job fetches the URL anonymously, hashes the
bytes against the plan's `payloadDigest` and checks the qcow2 header before any machine is taken.

Deferred: serving boot assets through NVKR's own publication (the selective boot-asset contract in ADR-20),
binding an NVKR-built artifact to the NVKE commit it was built from, generating the validation plan from an authenticated
Release (`nvkr validate --plan`), authenticating the publication run an outputs
manifest cites, any automatic trigger, and any use of a result to gate a Release. The node image's HTTPS host is
operated outside NVKR; neither a fetch from a runner nor a recorded read-back shows that the hardware site's network or imager
can use it.

Status. No hardware run of this workflow is recorded, so provisioning, bootstrap, deployment, the tenant subtree and the leg-evidence flow are contract-tested only, and no GHCR pull of the controller or capi-provisioned image, and no `nvkr release pull` of nvkectl from the executable the plan job builds, has run in CI. No validation plan or node image manifest is committed, so no dispatch can run yet. The plan is written by a person until `nvkr validate --plan` generates it, and nothing authenticates the Release it names: the intake checks shape, pins and versions, and the plan's `testOrigin` is compared with the harness commit and the dispatch's `subject-version`, which is the plan's claim and not proof of what the Release's artifacts were built from. An `override` is a person's word and is only listed. The plan digest the summary records is the raw SHA-256 of the file's bytes, not a typed identity, and a target's optional `planDigest` is checked for shape only, not recomputed. The lane cannot tell that a release component was built for the dispatched subject beyond its version string, and node images carry `source.version`, which is compared with the plan's node image version and the subject's. A plan's node image `url` is `<cdn>/nvkr-packages/os-image/blobs/sha256/<hex>`, the content-addressed path of ADR-20 that the validation planner derives, with no file suffix; whether the imager boots an image from a URL without `.qcow2` is not established. No recorded run serves a node image at the plan's `url`, and the objects are not there until an operator copies them. When `harness-commit` is not `subject-commit`, the harness's suite and release policy come from the harness commit, not the subject's. NVKE v0.23.0 as the subject under the beta.12 harness has not been tried on hardware. The harness-commit and subject-tag admission is checked from a plain `git merge-base` and tag lookup, exercised against a scratch repository and the contract tests, and has not run on a hosted runner. Real runs need the `nvke-hardware-e2e` environment with reviewers, a Teleport provision token whose allow rule covers this repository, the hardware site's variables and secrets, `QUALIFY_E2E_NGC_ORG`, a producer run, and read access to the producer's packages. A dry run of the hardware workflow is not credential-free: its leg still enters the protected environment and waits for approval, holds the permission to request an OIDC token that the workflow's own steps never request, and reads the environment's variables, because a job's permissions and environment cannot depend on an input. A dry run never reaches the summary job, so the run summary is exercised by the offline contract tests alone. Which specs the suite registers at each stage (site checks from `deployment`, tenant specs only at `full`) and what NVKE's withholding step removes from the run files were read from NVKE source, the second from a local checkout rather than the pinned harness commit, and neither is exercised by a recorded run. The lane informs and gates nothing, is not a qualified or pipeline-attested claim, and does not bind NVKR-built artifacts to the subject commit. The operating system a target names is the plan's `ubuntu` capability; the contract tests use Ubuntu 24.04 and a pass says nothing about another release. A node image another CI run published, such as NVKE's own release image, is recorded as not NVKR-built, and no recorded run exercises a node image NVKR built. Whether the HTTPS host serves each key under `nvkr-packages/` at the URL the plan names is not established, and no recorded run copies a node image there. The lane does not authenticate the publication run an `s3-readback` entry cites, so the citation is a description. Node images are served from a host outside NVKR; the formal route is the [selective boot-asset contract](0020-artifact-publication-and-target-configuration.md#selective-boot-asset-publication-and-machineimage-binding). The node image check's HTTPS transport has run only against loopback servers in tests, so no recorded run has fetched a real image with it. Whether the hardware site's network and imager can fetch and trust a given image URL, and whether `docker save --platform` works on the runner's Docker, are not established. The matrix runs amd64 before arm64 with `max-parallel: 1`, which is GitHub's expansion order and not a scheduling guarantee; the summary records the order the legs started in

### 4. Runner provenance and conditional self-hosting bootstrap

- Qualified execution requires the exact runner bytes that execute from-source nodes to be measured and
  verified against the builder-profile runner pin.
- A self-hosting execution builds the runner **from pinned source** — its own pinned producer definition, because the tool is not a
  trusted pre-built binary — under a pinned bootstrap toolchain, producing a digest-pinned runner. Its stage-two
  observation records `bootstrapped`, measures that actual bootstrap toolchain, and verifies both identities.
- An execution that uses a preexisting runner records `preexisting`, hashes those exact bytes, and MUST NOT claim
  or require a bootstrap toolchain that did not participate. This prevents a profile declaration from becoming
  fabricated evidence.
- The runner is **output-affecting** (it executes the build), so its digest is a **fail-closed builder-identity attribute in the builder
  profile** (ADR-07), not part of `buildDigest`: a runner bump is an environment change, not a definition
  change.

The profile-free prebuilt artifact lane still executes a runner to acquire bytes, enforce the transport
allow-list, and perform terminal verification. That runner therefore needs authority even though the artifact
does not need a build-environment profile. Before a future qualified provider bundle reads a catalog or graph, its generator must
authenticate the exact canonical runner profile under `RoleBuilderProfile` with explicit signer, issuer,
trusted-root, and verifier pins, then derive its helper digest only from that opaque receipt. The emitted digest
authenticates the interpreter. It does **not** attach the profile to a prebuilt artifact, create a stage-two
build observation, or change the artifact's profile-free identity.

### 5. Hermetic execution

Every qualified build job runs under an **enforced network-deny capability** in its helper-launched pinned container, and
**least-privileged** (ADR-10's rootless-userns for `nix`). Anything needing the network — source fetch,
dependency vendoring, the `nix` locked-closure realize — runs in a **separate, explicit fetch job or pod before**
the offline build and crosses the `TransportPlan` with a runtime producer receipt plus consumer re-hash. Putting
fetch and compile in one network-enabled job and asking the compile command not to connect is nonconforming.
Isolation and the fixed environment/mount contract are identical across all engines and the local runner.

### 6. Lane lowering

- `oci-hermetic` and proposed `nix` build nodes use helper-launched pinned toolchains; unsupported execution adapters fail admission.
- `buildkit-rootless` is the networked wrapped OCI-export mode for generated lifecycle Runs (ADR-10).
  The shared Docker/Podman launcher owns its fixed non-root isolation settings and child-process cleanup.
  Authenticated source and output use separate attempt-owned volumes, not host bind mounts whose ownership
  happens to match UID 1000. A fixed, offline preparation stage preserves source modes and changes ownership
  only inside those volumes. It runs no producer command, mounts no host source or runtime socket, and grants
  the build no root privilege. The producer mounts source read-only; declared output is returned through bounded
  archive transport before ordinary host collection. Preparation, transfer and failure paths own bounded cleanup.
  Preparation and export inherit the caller's work context, including its deadline and cancellation;
  they impose no additional fixed duration based on assumptions about host speed or runtime load.
  Native compilation, source/input preparation and ordinary payload acquisition/transport likewise
  preserve a supplied caller deadline; their default limits apply only when the caller supplies none.
  The downstream owner passes its absolute RFC3339 deadline to child CLIs as private scheduling
  data; the CLI bounds its context before command work and cancels it on return. This neither
  changes authored inputs/build identity nor grants execution or persistent ownership authority.
  Small control requests remain independently bounded. This does not change authored producer execution
  limits, hosted provider policy, identity proof validity or cleanup/termination grace.
  Failure diagnostics, child-process joining and owned teardown retain independent finite cleanup bounds.
  During exit observation, a joined observer periodically reads the fixed helper's last phase report
  (archive verification, extraction, ownership, or ready). Reports are diagnostic only: silence,
  observation failure and a ready report do not establish a stall, failure or successful exit. Only the
  explicit helper exit status admits completion. Unknown/private output is excluded from public progress.
  Descriptive transport logs retain the operation count, caller time remaining and measured held-archive
  byte sizes, without private paths. No observation retries producer work. The local scheduler records
  the first worker error before canceling its batch and joins all workers before returning it; original caller
  cancellation still takes precedence. Run scheduler records reference the exact embedded producer instruction;
  network, container and platform are
  resolved from that instruction at execution or rendering, never serialized a second time. A future qualified
  pipeline emitter must reject this mode rather than silently render it as a network-denied build.
- `prebuilt` nodes lower to acquire-and-digest-verify.
- `exclusion` emits no node.

`vm-image` and `disk-image` have a compiler-only lowering contract. IR v4 records the disk contract, exactly one
command or Packer producer form, public Packer variables, and typed material bindings backed by exact build or
acquisition dependencies. An optional producer-owned material-manifest projection records its exact schema and
per-binding kind vocabulary in the Packer contract and logical Build identity; it cannot change the authenticated
material bytes, digest, component, architecture or deterministic staging path. The Plan selects an execution
class, uses its host architecture to select the pinned VM
toolchain, and projects the raw disk producer artifact into the named lifecycle output without ordinary binary
packaging. A material-bearing command producer remains unsupported because it has no typed manifest handoff.
The local direct-Packer adapter admits unencrypted disks and ADR-10's explicit public bootstrap; command,
secret-valued encrypted and qualified VM adapters
still fail before source, subprocess, or output work. Runner requirements are not VM-image-specific
metadata. The generic `execution.Requirements` shape carries minimum CPU, memory and ephemeral-storage capacity,
an optional sorted OR-set of eligible runner-host platforms, typed capability policies, and an exact
executor-owned wall-time budget. `kvm` is the first admitted capability with `required`, `preferred`, and
`forbidden` policies. Host platform is distinct from the IR target/toolchain platform. Network mode remains the
existing T1 IR field and is not duplicated in execution requirements.

The producer may additionally author `buildNetwork: none|default`; omission is effective `none`. Only a direct
Packer VM producer may request `default`, and compilation admits it only when the exact Environment independently
authors `runtime.buildNetworkPolicy: producer-declared`. Omission or `offline-only` denies the request. The
resolved mode is carried once in the identity-bearing IR node and is not duplicated in execution requirements.
Before runtime preparation, the local adapter issues a process-local receipt binding that validated Environment
authorization to the exact canonical bytes of every networked Packer node. A raw IR node cannot grant itself
network access at the exported pipeline boundary.

The currently admitted authoring path is deliberately narrower: a from-source catalog producer authors
`buildRequirements`, and compilation copies it unchanged into the corresponding build node in the full IR embedded in the
Plan. The scheduler holds only its exact producer reference. It changes catalog and Plan identity but is structurally excluded from logical build identity. Other node kinds
reject the field until their compiler projection and admission semantics exist. The request is optional for
ordinary from-source builders. A `vm-image` producer requires positive values for all three resources, at least
one eligible host platform, an explicit KVM policy, and a positive timeout. Host-platform and capability sets are
sorted and duplicate-free. Unknown platforms, capability names, and policies fail closed.
For a `vm-image` build, required KVM also requires an eligible host platform with the resolved guest
architecture. Preferred or forbidden KVM may retain a cross-architecture TCG route. Per-architecture VM
toolchain pins follow those eligible execution-host platforms, not the guest architecture. VM compilation
requires an exact pin for the selected host and binds that host platform into Build identity; it does not use
the scalar source toolchain as a cross-host fallback.

An Environment may advertise a canonical, nonempty inventory of named execution classes. Each class binds one
unique route label to a host platform, allocatable resources, exposed capabilities, and a maximum executor
timeout. Omission preserves the existing `runsOn` path for unconstrained nodes; an explicitly empty inventory is
invalid. Class names and capability sets are sorted and duplicate-free, route labels are unique, and unknown or
unrepresentable values fail validation.

Compilation filters by every hard request, prefers classes exposing each `preferred` capability, and breaks equal
scores by canonical class name. It records the selected class and resolved capability choice once in the full IR embedded in the
Plan and resolves scheduling through that selected class. In a `native-kvm-v1` Environment the compiler
matches a timeout-only ordinary build to its own platform. ARC admission requires that platform and
the selected runner to match the disk job. Plan admission recomputes the
deterministic selection from the exact Environment inventory and
rejects a substituted class, route, request, or binding. The class inventory affects Environment and Plan identities; the selected binding affects full-IR bytes and Plan identity. Neither
enters logical build identity.

Execution-class declarations are planning input, not runtime proof. Local execution and the native ARC
disk job enforce timeout-only non-VM builds under the earlier of the caller's deadline and the declared
limit. Ordinary GitHub jobs, GitLab (including disks) and Tekton reject these declarations. Local
direct-Packer execution and the explicit native ARC disk route perform the VM admission described here.
A runtime adapter must authenticate the realized host platform, capacity, capability exposure, and enforced
deadline before work; a provider's outer job timeout must permit the authored executor budget.

The execution owner provides a narrower diagnostic local Linux observation helper. The caller supplies an
already-open workspace-directory capability. The helper duplicates that descriptor while its lifetime is
protected by the runtime, checks effective write and traversal access, observes host platform, process CPU
affinity capped by the complete cgroup-v2 quota ancestry, host-available memory capped by complete cgroup-v2
headroom, available workspace capacity and KVM API exposure, then closes every retained
workspace and KVM handle before returning. It never resolves a replaceable workspace pathname.

The diagnostic host-platform domain additionally admits Darwin ARM64 with an explicit `hvf` capability.
Darwin classes cannot advertise KVM, and Linux classes cannot advertise HVF. The Darwin observer retains the
workspace descriptor and reads effective access and available filesystem space through that handle. It reads
logical CPU count and kernel hypervisor availability through native sysctls. Bounded, locale-fixed `vm_stat`
output supplies free, inactive and speculative page counts; their sum is a reclaimable-memory estimate,
checked against physical RAM, not a reservation or pressure policy. Purgeable pages are not added because
those pages overlap other queues. Native command cancellation and join use the existing process owner.
HVF observation establishes kernel availability; it does not establish a selected QEMU executable's
Hypervisor entitlement or a successful VM launch. Other host platforms reject observation. This diagnostic
extension does not by itself admit source compilation, hosted execution or signing.

This helper accepts neither an execution request nor a selected binding. It does not authenticate Environment
membership or deterministic selection, own or enforce an execution deadline, reserve observed resources, prove a
provider allocation, or authorize execution.

The explicit captured-local-Run conformance diagnostic also admits native Darwin ARM64 tools.
It retains authenticated executable bytes, copies each selected tool once to a private executable
snapshot, and checks the snapshot inode, mode, size and digest before and after commands.
A separate owner-only kubeconfig snapshot belongs to each command. Owned process-group
cancellation and join precede snapshot cleanup. The same upstream suite and original-report
capture run on both hosts; conformance images remain Linux OCI subjects. The native demo selects
private temporary storage beneath its attempt output for local Run capture; the factory still
requires writable disk backing and sufficient headroom. It does not inherit a memory-backed
host temporary directory or relax capture admission. This local diagnostic has the pathname-execution
limitation described below and issues no qualification receipt.
Published-source validation and global held-executable/signing admission stay Linux-only.

The local Mac demo bridges NICo's address-discovery contract to Apple vmnet with
observed kernel neighbor records. The existing pinned `x/net/route` library owns
the kernel RIB codec; the system SQLite CLI reads the private NICo database in
read-only safe mode with its startup configuration disabled. Only MACs recorded
by that fresh database, on the observed vmnet interface and allocation range,
can enter the private address file. Initial discovery requires one eligible
address per owned MAC. Once NICo records its primary interface address, only
that address can be projected, and only while it is still observed for the same
MAC. Additional aliases cannot replace it. Missing bindings remain pending;
malformed or ambiguous initial bindings fail closed. No DHCP packets, peer-authentication claim,
simulator DB writes or host-network changes are introduced. Observation failure
cancels the runtime; cancellation and join precede service/network cleanup. This
is local diagnostic observation under the existing host trust boundary, not a
qualification receipt or an authenticated DHCP lease. Linux retains its existing
owned dnsmasq address source.

The existing direct-Packer driver separates host mechanics through one private execution-class interface.
Validation/build arguments, authenticated material staging, plugin closure, exact output collection and
toolchain lifetime stay shared. Linux retains its sealed executable descriptors and held-directory procfs
paths. The Mac implementation uses digest-pinned, read-only private Mach-O executable snapshots, a private
PATH/plugin closure and the existing owned-process cancellation/join helper. Noninteractive Mac Packer
commands run in a private session without the caller's controlling terminal, retaining their private group
for cancellation and join. It validates the native executable
architecture and rejects KVM or cross-architecture HVF. TCG remains explicit. Native input preparation
defaults to its existing HVF contract; an explicit TCG request instead forbids HVF on the Darwin-only producer
and must match an independently authored TCG execution class. Packer CPU variables and source-owned
kernels remain part of the exact selected producer identity. Snapshot verification before and
after commands detects substitution between operations; pathname execution on Mac does not provide Linux's
sealed-descriptor guarantee against a hostile same-UID process. Dynamic-loader/library realization remains an
outer toolchain responsibility. This implementation is restricted to local unqualified execution; qualified
subprocess and signing boundaries are unchanged. Shared driver contracts and a pinned native Packer version
probe exercise this primitive. The local factory resolver can instead authenticate an existing local binary
bundle by its exact semantic digest, host platform and `packer-toolchain` purpose. The independently selected
Environment supplies only the local layout and bundle name in `runtime.nativeToolchains`; the map key must
be the exact toolchain digest frozen in the Plan. Bundle roles identify Packer, declared host tools and the
private plugin closure. Source/material admission, runtime deadline, output observation and cleanup use the
existing Run/session path. The native driver retains a declared acquisition carrier from the same build's
private output tree before cleanup, using the shared resource limit and material archive validator. Missing,
malformed, symlinked or over-budget carriers reject the disk output; closing that output revokes its carrier.
Native execution requires explicit producer-declared host networking; it does not
claim network isolation. A session cannot mix native and container toolchains. Hosted rendering rejects this
local configuration before output. A controlled native session test covers exact-node binding, host admission,
source/material handoff and output collection, but is not evidence of a fresh Mac QCOW Run, deployment or
conformance. Local `native-go` source compilation is separately admitted under ADR-10 with an independently
measured installed SDK/compiler, private source/caches, and explicit host-network semantics. It cannot
render hosted jobs, sign, publish, or claim qualified execution. Full demo dependency and runtime acceptance
remain unverified.

Apple's platform-signed `/usr/bin/ssh-keygen` cannot be relocated into a private executable snapshot. The Mac
adapter admits only this exact root-owned system path with root-owned, non-writable parent directories and
bytes matching the selected bundle pin. It rechecks that condition before and after commands. Other tools
retain private snapshots. This explicitly trusts the installed system owner and changes no SIP, signing or
global security setting. The pinned tool generates and validates private attempt-local SSH keys when the
producer declares those bindings; keys are removed with the owned execution tree.

The local VM admission primitive builds on the same observer without promoting diagnostic values into durable
evidence. The factory owner validates the complete Plan and identifies one exact `vm-image` build. An opaque,
same-process capability then binds both logical identity and the exact current Plan bytes, the selected node,
compiler-selected request and binding, and a current Linux observation. CPU capacity is the smaller of process
affinity and every cgroup-v2 ancestor quota. Memory capacity is the smaller of host-available memory and headroom
under every cgroup-v2 ancestor limit. The observer resolves a unique cgroup2 mount root and mountpoint from the
process mount table, maps the process membership beneath that root, and rejects absent, ambiguous, or escaping
mappings. Admission fails closed where that effective capacity cannot be established.
It rejects a host-platform mismatch, insufficient CPU, memory or held-workspace capacity, and an enabled KVM
resolution when KVM is unavailable. The capability retains its duplicated workspace directory and any selected,
opened, API-validated KVM device until one callback completes or the unused capability is closed. A disabled
preferred or forbidden resolution exposes no KVM handle to the callback even when the host has KVM; driver
isolation must withhold the device from the subprocess.

The callback is single-use and receives the authored executor deadline plus descriptor capabilities, never the
caller workspace or KVM pathname. CPU, memory, held-workspace capacity and KVM availability are re-observed inside
that deadline immediately before work. Request, binding, any current Plan-byte mutation, or node substitution
fails before the callback. Every retained and callback-borrowed handle closes on return. This primitive performs
no source, subprocess, output, or workspace mutation during admission. The local runner has a private typed
direct-Packer dispatch boundary that requires this exact admission before Packer selection. A separate run-owned
resolver contract binds the exact Plan, producer session, runtime, daemon and digest-pinned OCI toolchain images
after pure Plan/workspace-shape validation but before workspace mutation. The resulting executor may perform source,
material and output work only inside the single-use VM callback. The local production resolver is connected for
the direct-Packer unencrypted or explicitly public-bootstrap form only. The exact full-Plan subject is checked independently by resolver
admission, local VM admission and dispatch; a valid Plan-only change with unchanged producer IR fails before the
driver. Command/Make `vm-image` authoring still lowers into the Plan, but local execution rejects it before resolver
or workspace mutation until a held-output adapter exists. Encrypted forms other than ADR-10's explicit
public `luks_passphrase: changeit` diagnostic input are rejected before source, material, toolchain or VM
work until a typed non-public secret channel exists. Public bootstrap values grant no confidentiality claim.

Direct-Packer execution authenticates one already-local digest-pinned OCI toolchain for the selected host platform;
it never pulls an image or invokes `packer init`. The image may declare at most one inherited `PATH`, which NVKR
overrides with a fixed value; declared image volumes and every other inherited environment entry are rejected.
Every consumer container after input extraction has a fixed hostname, the host UID/GID, disabled health check, read-only
root, no new privileges and all capabilities dropped. OpenSSH must be able to resolve that numeric identity.
Podman therefore generates exact passwd/group rows for the invoking UID/GID. Docker receives read-only mounts of
attempt-owned public passwd/group projections containing only that numeric identity, so it does not depend on the
host's NSS or account-file configuration. Shadow databases are never mounted. These public identity projections do
not change the process's numeric authority. Preparation, extraction, version checking, SSH-key
generation and `packer validate` always use network-none. Only `packer build` receives the exact admitted node
mode. `default` grants egress to the whole build container, including plugins and local provisioners, as well as
the QEMU guest through NAT. It selects the container runtime's default bridge, which also permits addressing the
host gateway and unrelated containers on that bridge; it is not an outbound-only firewall, guest-only networking,
or authenticated dependency acquisition. No Docker
socket or ambient credentials are injected. Source, configuration, manifest and material inputs are packed into one
deterministic bounded tar preserving directories, modes and symlink targets. Docker transports only a one-file
outer carrier. The pinned toolchain verifies the held inner-tar digest before extracting that same opened inode;
Packer then sees the input volume read-only. Before transport, the runner derives the material manifest only from
the authenticated Plan-selected observations. A producer-owned projection may relabel its schema and per-binding
kind, but the runner retains the observed component, architecture, digest and canonical staged path. The work
volume remains private to the attempt.

The local unqualified adapter does not configure a subordinate container UID or Docker user-namespace remap.
An escape from its Packer/QEMU consumer would therefore act as the invoking host user against resources already
available to that user, despite the container's network, filesystem, capability and privilege restrictions. This
is an explicit limitation of the unqualified local lane, not an accepted hosted or qualified isolation boundary.
Qualified adapters require an authenticated subordinate identity, user namespace or stronger provider sandbox.
The pipeline-attested native ARC exception instead explicitly trusts the operator-managed ephemeral runner and
daemon under §3; interoperability evidence remains required before claiming operational acceptance.
For network-enabled ARC builds, the pool operator must also document and enforce isolation from cloud/cluster
metadata, workload and credential services, permitting only the outbound acquisition traffic required by the
producer. Container bridge networking does not establish these restrictions. Network-isolation configuration
and a fresh native negative-reachability demonstration are external acceptance evidence, not implied by the
Environment declaration; that evidence is not recorded here.

Fresh Docker volumes and `docker cp` content are root-owned. One fixed input-extraction container runs as root
with only `CAP_CHOWN` and `CAP_DAC_OVERRIDE`, mounts only the attempt's input and work volumes, and has no network
or KVM device. It authenticates the held inner archive before extraction, preserves sealed directory modes, then
assigns both volumes to the observed host UID/GID. DAC override permits traversal and population of sealed
directories; it is not passed to consumers. This container executes no source-owned command or Packer operation
and is removed before consumer execution. Version checking, SSH-key generation, validation and build all run as
the host UID/GID with all capabilities dropped. Only the build receives the admitted network mode, KVM device and
its observed supplemental group when the exact binding enables KVM.

The runtime sets a fixed `PACKER_PLUGIN_PATH`, requires the exact Plan-authored Packer version, generates and checks
an attempt-local SSH key pair when the source contract declares its variables, runs `packer validate` with the exact
selector and clean-output rule, then runs `packer build -on-error=cleanup` with that same selector. Validation is the
authoritative compatibility check for the exact source-declared plugin constraint against the authenticated
toolchain closure. Exactly one declared QCOW2 is collected into a held inode and re-hashed. All containers, volumes,
held inputs and private workspace state are reaped on success, returned failure or context cancellation. This
in-process cleanup cannot run after `SIGKILL`, a process crash or host loss. Cross-process orphan recovery remains
deferred until NVKR has an authenticated owner-liveness protocol; a label-only startup sweep must not delete volumes
that may belong to another live attempt.

This is current-availability authority for the current local direct-Packer VM adapter, not a resource reservation, authenticated
provider allocation, cross-process receipt, or qualification evidence. Holding the validated KVM descriptor
proves availability through the callback lifetime; it does not prove Packer or QEMU consumed that exact
descriptor. Driver dispatch must enforce the selected device mode and use the supplied deadline context. The native ARC exception measures cgroup-capped availability and enforces the authored deadline without
claiming authenticated provider allocation. Qualified adapters still require independent allocation evidence.

For the local Docker adapter, the daemon may occupy a different PID/mount namespace from NVKR. A client-side
`/proc/<pid>/fd/<fd>` therefore is not a portable daemon device path. The adapter retains and API-validates the
admitted KVM descriptor, observes its character-device major/minor numbers and the caller's procfs kernel boot ID,
and requests only the daemon's fixed `/dev/kvm` with read/write access. A fixed guard in the pinned build container
requires the same kernel boot ID and device numbers before it execs Packer. Missing or mismatched observations
fail closed; no source-owned command runs in that build container before the guard. This is a same-kernel device projection, not transfer
of the open descriptor or qualified consumption evidence. The container projection itself adds no privilege,
host PID namespace, arbitrary device selection or network grant; the fixed ARC access bootstrap above is a
separate operator-trusted permission operation. The local Podman route retains its existing procfs descriptor path.

`vm-image` execution dispatches the typed producer driver owned by ADR-10. The connected `packer` driver invokes the
authenticated containerized Packer against the selected source-owned HCL project without parsing or generating
HCL. A future `command` driver will execute the exact authored argument vector and can therefore invoke Make after
it gains an equivalent held-output adapter. Both forms must receive only authenticated staged materials and
declared variable bindings, use the same admitted execution class and network policy, write into a private output
location, and return the declared disk through the same collection boundary. The shared runner owns driver
lowering. A CI adapter may transport typed inputs and outputs, but it may not render an independent Make or Packer
command.

VM topology beyond the required-KVM same-architecture invariant, arbitrary devices, nested virtualization, NUMA,
accelerators, requirements on non-build nodes, general hosted VM adapters, qualified runtime authentication, and
provider-specific lowering remain deferred. The narrowly scoped input-extraction stage above is the only local
direct-Packer root exception; it grants no general privileged producer lane. Produced-artifact size remains an
artifact and transport budget. An adapter may not reconstruct producer commands, invoke an upstream workflow, or
weaken a request; a grouped provider job must satisfy every member node.

Generated Docker utility containers run with the host runner's UID/GID and a temporary home, matching the local
runner's ownership contract. Direct-Packer input extraction and BuildKit private-volume preparation are the
narrow exceptions described above; neither permits privileged producer execution. Private package layouts must
remain reopenable by later host transport steps. Rootless Podman's existing user mapping is retained; the
BuildKit producer keeps its fixed UID and volume-transport contract.

Each fetched source transports its exact receipt file, using the pipeline module's destination-to-receipt
path mapping. A receipt carrier must not include the shared receipt directory: independent fetch jobs can
otherwise claim the same immutable destination during finalization. The path is a transport description;
receipt authentication and no-replace restoration remain mandatory.
Source and workspace-carrier symlinks are stored, hashed and restored as exact UTF-8 link text, including absolute,
escaping and dangling targets. Acquisition, export, hashing and restoration never resolve those targets.
Invalid UTF-8 link text is refused at source entry admission before canonical serialization.
Directory traversal and restore writes still refuse symlinked parent components; archive member names
must remain beneath their declared roots. A stored link grants no authority to read its target.
Helm chart extraction separately retains confined targets because Helm consumes those files.

GitHub may share source acquisition within one Run. The projection selects one network-fetch owner for
each exact repository URL, commit and tree, and one prepared-closure owner for each additional vendor
specification and native platform. These are transport dependencies between the existing fetch operations; the Plan, producer
IR and Build identities remain unchanged. Every consumer still admits its own source environment and
native vendor runtime before writing its private checkout. A source owner needed by another consumer
finishes in a source-only job before producer work starts. Same-target source fetches may share that
job when their combined seed prerequisites remain acyclic; credentialed fetches retain separate jobs.
Consumers depend on the selected owner completing its vendor operation and transport its whole closure,
even when they only reuse Git metadata. This deliberate same-Run scheduling/failure coupling does not
replace each consumer's own admission. Owner selection is deterministic from the current Plan; adding a
consumer can change the selected owner. Prepared closure sharing additionally requires the same native platform; cross-platform consumers
reconstruct the pristine Git tree and run their own vendor operation.

Ordinary source carriers omit the checkout's immediate Git administrative directory. A shared owner's
carrier explicitly includes only its Git object store and optional shallow boundary beside the closure;
the archive refuses missing object stores and symlinked Git metadata. It does not carry config, hooks,
refs, attributes or index state. These additional transport bytes do not enter logical Build identity.
The source module authenticates the restored owner's receipt and complete closure. It copies only the
Git object store and shallow boundary into a fresh repository, refuses alternate object sources, and
uses Git's full object-integrity check before binding the pinned commit/tree. Seed config, attributes,
refs, grafts, hooks and index state are not imported.
An equal vendor specification and native platform permit copying the closure and issuing the same byte-bound receipt in
the consumer's own slot after verification. A different specification or native platform reconstructs the pristine pinned tree from those verified
objects; the consumer then runs its own vendor operation
and issues its own receipt. The normal fetch and downstream build rehash their exact inputs in both
cases. Missing, corrupt, mismatched or unsafe seed inputs fail closed without a network fallback.
This is same-Run source preparation, not reuse of producer results or output evidence under ADR-30.

### 7. Terminal verify + granularity

Every admitted Run retains component operations and an **unconditional terminal verify** (GitHub
`if: always()`), so verification runs even after a build failure (SEC-06). A future provider must enforce the
same failure behavior before it is admitted. Equal logical build identities do not collapse named output executions
or their evidence slots. The current Definition path performs no general reuse of prior builds or verification;
any future reuse needs an authenticated prior result bound to the exact output, members, policy, status and time.
ADR-30 designs that pipeline-attested contract, including a distinct `reused` execution outcome and one
frozen reuse decision set shared by every partition; it is not implemented.

The terminal signature verifier is itself an authenticated execution input. An emitted qualified pipeline must
name a committed workspace-relative `cosign` executable and carry its exact lowercase `sha256` byte digest. The
stock verifier privately snapshots and executes only bytes matching that pin. An adapter that omits either value,
or cannot make the executable available to the terminal job, fails emission before writing provider syntax.


An unintegrated `exec-node` process cannot turn its own declarations about a container into a provider-authenticated runtime observation. Its result is therefore explicitly **unqualified**. Only a provider attestation adapter may
attach a stage-two receipt and convert exact-node results into qualified terminal evidence; the finalizer rejects
missing, zero, changed-selection, or forged bindings.

### 8. Pipeline-attested generation and credential admission

The factory emitter shares the local node-execution primitive and renders from-source production for GitHub
at the pipeline-attested tier without a qualified provider receipt. The unused single-graph qualified emitters
are removed; future qualified provider work must satisfy §1 before reintroducing an adapter.
Self-reported isolation is recorded, never promoted to qualification. Wrapped production uses ADR-10's deferred
fused-job contract. Invoking an upstream reusable workflow needs a separate execution and evidence contract;
v1 invokes pinned source entrypoints instead.

Maintained local and hosted Runs share the factory producer operation and `pipeline.Local.ExecNode` launcher.
A producer reference resolves the exact embedded IR instruction. Offline utility operations retain their pinned
execution containers except ordinary local non-disk terminal observation: it reopens and hashes produced bytes
in the host process, sharing collection's filesystem view after bounded BuildKit output collection. That step
executes no producer code or signature verifier and retains a static-unqualified observation; it does not claim
container isolation or runtime authentication. Disk observation retains its original held-owner path, and
hosted utility jobs are unchanged.

By default, local execution schedules the whole Run graph once in bounded ready batches, retains source receipts
through `pipeline.NodeSession`, and cancels and joins pending operations on failure. Local scheduling, hosted build
and utility steps and `factory execute-node` dispatch each exact operation through one factory ordinary-operation
session.
Placement chooses only the producer runtime, workspace and whether an offline utility launches its pinned
`execute-node` child; every in-process operation that the opening Run did not already admit passes the same
complete-Plan execute-node admission. Hosted source fetch delegates through a private factory source owner to the
same producer primitive. Neither path converts a whole producer report into a second scheduling result model.
Source receipts remain reusable; result slots and completeness still belong to each exact named output.

`run local --native-only` opts into build-only execution on `linux/amd64` or `linux/arm64`.
Factory validates the full unchanged Plan before computing a pure selection for the host. Invalid records in
skipped branches still fail validation. `Plan.ExecutionFor` is the only owner of execution platform, including
cross-target producers whose output platform differs from their toolchain platform. Classification applies in
this order:

| Class | Rule | Execution |
|---|---|---|
| Publication | Publish, sign, verify-publication or attest-sboms operation | Skipped; publication is disabled |
| Foreign | Nonempty execution platform differs from the host | Skipped; reason names the required and host platforms |
| Blocked | Otherwise eligible operation consumes an input from any skipped operation | Skipped; reason names the lexically first directly skipped input producer by ID |
| Native | Execution platform matches the host or is empty, and no input comes from a skipped operation | Runs through the ordinary operation owner |

Selection visits operations in dependency order, then sorts the returned descriptions by operation ID.
During execution admission, host checks, runtime capability checks and
helper preparation cover only native operations, including selected Run-built runtimes. The scheduler marks
every other operation skipped before its first batch. Container producers still require their native runtime
even if all utility helpers are skipped. `--native-only` keeps each producer's declared
toolchain or Run-built runtime on its declared platform and introduces neither runtime substitution nor
emulation. A Run-built runtime and its consumers remain in the same process. The full Plan, Build Digests
and generated bundles do not change.

Whole-Plan preparation remains separate: built-in local Environment compilation and catalog-maintenance
`local-run` planning check every internal runtime's OCI format, supported consumer shape and declared Docker
requirement. These static checks do not compare runtime architectures to the invoking host and cannot be
bypassed by later native selection. For example, whole-Plan local planning refuses a package-inspection runtime
shared by independent outputs. With an explicit Environment, native-only execution skips that consumer-shape
check when the runtime is foreign. Full Definition and Plan validation still applies with either Environment;
selection does not admit runtime declarations the compiler refuses.

Admission returns `engine-capability` before reserving an attempt for `--publish` with this flag, non-Linux
hosts, Plans with VM builds or disk outputs, or selections with no native producer. Fetches and tool downloads
alone do not count as a producer. Dry-run applies these selection refusals too, then lists every operation as
run or skipped with its reason without execution or attempt storage. After option and host admission, input
preparation authenticates catalog pin sets before Plan-dependent selection. It may fetch sources and create
temporary Git stores; offline preparation is deferred to
[issue #841](https://github.com/dsx-ai-factory/nvkr/issues/841). The local summary reports the host,
counts by class and unobserved outputs; ADR-17 §6 owns the partial record and its authority limits.

Use §3's per-platform `utilityContainers` for multi-platform local checks. With a single utility platform,
another host can execute a producer while its observation, SBOM or packaging stays foreign. Such an output is
not observed. An aggregate that requires a missing child and any dependent package cannot complete. A foreign
execution platform takes precedence over the blocked classification; neither the
aggregate's declared platform set nor its required output is reduced. These selection, scheduling and record
rules are implemented and contract-tested. Native producer execution on both architectures remains separate
external acceptance work.

Authenticated source patches are checked, applied and reverse-checked by Git in the private build snapshot.
Each Git child uses a fixed creation mask of `022`, without changing the parent process's mask, so newly
created executable files, ordinary files and parent directories do not depend on the operator's mask.
Unchanged admitted source modes remain intact. Exact patch bytes and the resulting filesystem closure,
including its actual modes, remain part of source authentication; this is not a new patch parser or receipt lane.
The generated Plan is the single executable input document; separate per-build graph files are retired.

An unqualified local Plan may select both direct-Packer disks and ordinary outputs.
Its offline utility child admits only non-disk observation, SBOM and ordinary packaging;
the complete Plan is checked and the local launcher binds its child invocation to the
original Plan digest. This flag is not mandatory on a manually invoked helper.
It cannot execute a producer, consume a held disk, publish or sign. Ordinary builds may request
only a timeout. The local Run rejects other requirements and unsupported VM drivers before work;
the original Run owner retains VM admission.
Local static-unqualified and restored pipeline-attested lifecycle image observation
relocate the validated Plan and descriptive paths together,
preserving compiled identity and exact acquired-payload/result comparisons. Other ordinary
formats retain their existing descriptive workspace-path support. Relocation is not authority.

For the unqualified local diagnostic lane only, the maintained developer launcher
may bind a freshly measured Packer toolchain image ID through an attempt-scoped
catalog substitution after native tool/binary/platform validation. The substitution
is not a maintained pin, publication input or qualified execution claim. Native
Docker TCG is an explicit local diagnostic execution class; contract tests do not
establish a successful complete OS smoke or tenant deployment.

The hosted source owner admits the complete Plan and exact selected Git helper/environment, then requests a
pipeline-issued source-workspace capability. Linux admission precedes opening the workspace; zero or closed
handles cannot launch work. Close cancels and joins registered fetch calls before releasing the directory.
Git receives retained checkout/metadata descriptors with explicit Git directory/work-tree selection, disabled
repository hooks/filesystem monitors and no submodule recursion, never an upward-discovered repository. A shared
closed child-environment owner admits the selected absolute Git search path and only the existing exact public
baseline or repository-specific credential-helper configuration. Only network fetch receives that helper/token;
init, checkout and status receive the public baseline. An empty descriptor-owned child HOME/XDG configuration
prevents ambient home or netrc lookup without changing the host process environment. The new held route admits
HTTPS and absolute local/file repositories; selected private credentials require the configured HTTPS mirror.
Git's package-owned protocol override refuses repository-configured external transports, and held fetch fixes
the upload-pack program, disables recursive fetching and requests the exact selected repository rather than a
retained origin. Before operational Git work, Git's own bounded local-configuration query rejects filter,
include/includeIf, local URL rewriting and delegated worktree/promisor/callback configuration. The query has no
source token, reads no included configuration, and cancellation remains a timeout. Directory identity rechecks
do not claim immutable configuration bytes against a concurrent hostile host writer. Unsupported held Git/SSH transports fail capability
admission before work. Ordinary Local retains HTTPS/SSH and local/file transport under the closed configuration
and bounded credential projection described below, not unrestricted ambient Git behavior.
Original checkout and receipt directories are rechecked
through the held workspace before receipt reuse or commit. This capability grants filesystem access only, not
producer observation, installed-content, publication or qualification authority. Ordinary Local fetch retains
developer HTTPS/SSH transport without the held workspace guarantees. Cleartext HTTP and Git transports are
not admitted. Clone and ref discovery fix the upload-pack program; clone disables local-path optimization
with `--no-local` so transferred-object checks also apply to local installer copies, and
disables recursive submodules; neither receives developer credentials. Its shared Git-command owner excludes
ambient global callbacks, templates and line-ending conversion, projects selected developer credential and
proxy/TLS trust settings into network fetch, and admits explicit absolute local-repository redirects. Arbitrary
SSH command overrides remain excluded. Checkout/status receive no
developer HOME or helper. The projected global credential keys are helper, username and useHttpPath;
system helpers, GH/GCM/keyring environment, arbitrary SSH commands and global SSH/URL configuration are
not inherited. This is bounded helper compatibility, not a claim that every developer login works.
Explicit redirects admit canonical absolute filesystem paths (including one terminal slash), not file URIs.
Repository-local filters, includes, HTTP/SSH callbacks, delegated worktrees and object sources fail admission.
For ordinary sources without catalog-declared preparation, source inspection admits a regular tracked `.gitmodules` descriptor only when its exact
HEAD blob, index entry and worktree bytes match. Git parses its path entries without includes. Their
sorted set must equal the indexed gitlinks. Gitlinks in either the index or HEAD without a descriptor
are refused. For local repositories with a descriptor in the worktree, index or HEAD, or any gitlink,
`submodule.*` configuration, `.git/modules` and a `.git` file remain capability refusals.
Submodule-free local worktree checkouts and leftover submodule metadata or configuration retain their
ordinary admission. Populated or initialized gitlink paths, symlinks and path escapes remain capability
refusals. Gitlink paths may be absent or empty directories. Fetch and clone disable recursion, and
`submodule.recurse=false` remains set. Submodules are never fetched or initialized, and inspection receives no source credentials.

Ordinary source snapshots omit every gitlink path. Hashing and copying also omit empty gitlink directories
and ancestors containing only omitted directories, so absent and empty paths have identical identities.
The pinned tree hash still binds each gitlink path and commit. No gitlink member may appear in an ordinary closure
or vendor result. Vendoring may not change `.gitmodules` bytes or mode. Parent-tree path and symlink
escape checks remain in force. There is no scan of build declarations and no submodule-specific producer
restriction. A build may fail on missing files or succeed without the omitted content. The warning line
and receipt record are the signals. Admission does not prove that a build will avoid those paths.

Receipts record the sorted omitted paths in `ignoredSubmodules`. Checkout, seed and carrier validation
preserve that record. Populating an omitted gitlink directory after receipt issuance now fails at
submodule admission with `NVKR-E-ENGINE-CAPABILITY` (`is populated`). Previously it failed at closure
verification with `NVKR-E-BUILD-FAILED` (`source changed after fetch`). Other closure-digest mismatches
retain their existing codes. Seed carriers are checked against reconstructed pinned Git metadata,
including when the seed owner's own build consumes the carrier. Objects-only metadata is copied into a
private Git database and authenticated against the build's commit and tree before checking descriptor
correspondence and closure bytes. The build rehashes its private snapshot; the shared seed is not changed.
Without Git metadata, a recorded omission is admitted only when Git parses the descriptor bytes to exactly the
recorded sorted paths and every path is absent. An empty descriptor without Git metadata or recorded
omissions remains admitted. A nonempty descriptor without metadata or a matching record is refused.
The prepared-source cache validates the receipt pins and keys on its closure digest and omission record.
Each successful source preparation,
including a cache hit, emits exactly one line naming the source destination, commit and sorted paths:
`source <dest>@<commit> has submodules <p1,p2> that are not fetched; their paths are omitted from the build`.
These behaviors are contract-tested only. They establish no successful source build, hosted acceptance
or qualified claim.

Git owns the bounded nonrecursive index-mode query. Its `ls-files --format` capability requires Git 2.38+.
A failed capability query names that floor without interpreting private Git output. Disabling submodule
recursion or ignoring submodules during status does not authenticate nested source cleanliness.

The explicit pinned-submodule preparation contract admits each child as its own source material: exact
repository, commit and tree pins, with the commit matching the immediate parent's gitlink and the repository
matching that parent's pinned descriptor. Every gitlink must be declared; nested children repeat the same
check against their own parent. Relative repositories, unpinned branch selections, custom updates, includes and
ambiguous declarations fail closed. Acquisition never delegates to `git submodule update` or recursive fetch.
An upstream descriptor's branch label is descriptive only; acquisition always fetches the independently locked
commit that matches the gitlink, even when that branch has moved or does not exist.
The read-only metadata inspector checks parent commit/tree pin correspondence, the complete gitlink set, descriptor
bytes/mode and index correspondence through bounded Git queries and the existing callback admission.
This synchronous metadata check grants no acquisition authority; child tree pins remain descriptions until
separate acquisition and source-closure authentication. Catalog sources explicitly map each child path to an
independently locked source. Acquisition fetches those exact child commits separately and verifies their trees;
only their closure bytes enter the parent gitlink paths. Child Git databases remain beneath the parent's
excluded metadata directory. Hosted children use the public source baseline, without the parent's credential;
private child credentials are not an admitted capability. Prepared sources do not use shared source seeds.
Source preparation authenticates ordered upstream patch bytes through the catalog's patch provider and applies
them to each source's own tracked tree before closure hashing, separate from private-build patches. Vendoring
and catalog-fragment preparation are not combined with this lane. Source preparation identity binds child paths,
commit/tree pins and ordered patches into fetch identity, consumer instructions, receipts and provenance;
repository transport remains outside logical Build identity. Restore reconstructs the expected tracked trees
from their pinned Git objects, applies the declared patches and compares the complete resulting closure.
Each export first re-hashes the parent or child's complete object database through Git fsck; restored object
names alone do not authenticate their bytes. A nonzero fsck exit rejects the objects; warning-only diagnostics
do not invalidate their hashes. Whole-tree fsck and tracked-byte checkout operations each have a five-minute ceiling, shortened
by any earlier caller deadline; metadata queries retain their thirty-second ceiling. Checkout and reconstruction
fix the Git child process umask to 022 only for prepared sources and their children; ordinary local
checkouts retain the caller's mask. Child-placement directories use mode 0755. Reconstruction
disables system Git attributes and reads tracked attributes from its pinned index in a private empty worktree.
Untracked Git attributes, common-directory redirects, grafts, alternate object stores and local fsck overrides are refused. Symlink targets
remain upstream link text, including links intended for an installed image root. Complete prepared checkouts
without a receipt can be recovered only by independently reconstructing and comparing their pinned closure;
partial preparation or unrelated edits fail closed. The receipt retains the digest that passed this comparison,
so a later hash cannot bless different bytes. Receipt reuse and restored-source inspection also require the
reconstructed digest to equal that receipt. Private build output mountpoints are created through held
directory components without following preserved source links. The preparation description is bounded to eight nested levels
and 256 child materials.
Prepared receipts cannot also record ignored submodules. Build admission binds the preparation identity
to the complete graph and receipt, then authenticates every closure byte before and after private copying.
Carrier preparation selects this exception from the validated fetch instruction and reconstructs the
pinned closure before packing; a descriptor or receipt alone cannot select it. Transport omits Git metadata
and consumers recheck the bound preparation identity and complete closure. These exceptions do not enable
recursive Git or admit undeclared or unpinned populated gitlinks.
Real Git fixtures exercise exact checkout bytes, callback exclusion, authenticated fetch and local redirects;
they do not establish current private-source access or a held workspace receipt.

Dependency vendoring authenticates the selected runtime/daemon and exact native pinned image before source work.
A bounded, Git-metadata-free archive enters a fresh private volume; the pinned entrypoint, exact vendor arguments
and declared fetch network remain. Neither source credentials nor host bind mounts enter that container. Its
bounded return is decoded by the existing archive owner, rejects Git metadata at every depth and unsafe members
before copy-back, and must preserve the original source binding. Container/transport cleanup and the admitted
runtime's closure finish before source receipt issuance; cleanup failures remain coded errors. Docker and Podman
use their respective existing private-volume no-copy syntax. Local rootless Podman networking uses a source-only
trusted-system helper admission: the runtime selects pasta
or slirp4netns, and no-follow descriptor checks require `/`, `/usr`, `/usr/bin` and that executable to be root-owned,
executable and not group/world writable before selecting that helper directory. Shared closed PATH/config
defaults and qualified runtime admission remain unchanged. This is host-system trust for the unqualified source
lane, not a digest-pinned helper closure or protection against the host administrator. Fetch-stage deadlines, declared networking and
observed return-carrier headroom are separate from container capacity enforcement: fetch IR currently declares
no CPU, memory or PIDs budget, so the vendor container has no such caps or tmpfs byte-size cap. This capacity
enhancement remains deferred, not a provider reservation or a claim made by the timeout. Local fixtures
model the daemon; cross-compilation is not native descriptor execution, and real pinned Docker/Helm execution
requires separate runtime evidence. An opt-in native smoke test requires an explicitly selected installed runtime
and already-local exact native image ID; absence of those inputs skips it, not proves the backend works.
No generated disk executor or stronger evidence lane is implied.

Maintained lifecycle targets are local, GitHub and the explicit native Tekton cluster contract. The bounded
ordinary unsigned GitLab implementation follows the accepted contract above. Argo selection returns `CodeEngineCapability` before reading authored inputs or producing output.
No fallback renderer exists.

| Event | Admitted work and credentials |
|---|---|
| Fork pull request | Regeneration/schema checks; no credentials |
| In-repository pull request | Build/package; read-only mirror credential on fetch steps only; no OIDC, push or environment access |
| Default-branch push or manual dispatch on that ref | Stage by digest on producers; attest/sign/release inside a protected environment; phase-scoped registry access and release-only OIDC |
| Explicitly allowed branch manual dispatch | Same publication lane; exact Environment allowlist, deployment policy and signing identity must admit the branch |
| Development Environment branch manual dispatch | Unsigned hosted builds, or full signed publication using development environments/credentials, the admitted native ARC route, and disposable attempt namespaces |
| Git tag | No signing trigger |

Generated GitHub Run workflows are manual-only. Production execution admits the default branch plus exact branch
names explicitly listed in `Environment.githubDispatchBranches`. The optional list is sorted and unique;
wildcards, tag/PR refs and expression syntax are rejected. It is bound into Environment and Plan identity,
cloned with its owner, and enforced in every helper bootstrap, source access, execution and finalization guard.
Bootstrap admission applies before checkout, helper compilation and CI-storage writes, including when no
catalog credential is required. The bundle validator rejects missing or broadened bootstrap guards. Local execution
rejects this GitHub-only option. Omitting it preserves default-branch-only execution.
Pull-request regeneration checks run in the separate repository Merge Gate workflow when generator inputs
or outputs change. Default-branch push
publication and in-repository PR builds remain deferred. Live release jobs name the
`nvkr-release` GitHub deployment environment; operators must configure its deployment policy to admit only
the default branch and any explicitly authorized dispatch branches. The signing identity policy must also
recognize those exact workflow refs. Only a release job that signs or attests receives OIDC minting permission, at job scope.
Its SBOM-attestation step receives no product-publication credentials. The producer's fixed stage step receives
the admitted destination writer, while release writes use their own job token or environment-scoped writer.
Verification performs only registry reads. The independent profile supplies its read credential; the platform-token profile retains
the release job token's write grant because provider permissions cannot narrow per step. Legacy private carriers keep their dedicated
storage credentials until their edges migrate unless `githubCarrier: platform-token-v1` explicitly selects
the private/internal repository carrier contract above. Job timeouts are
bounded, and workflow concurrency does not cancel an in-progress publication. Terminal observation and Run
finalization still run after failures within an admitted execution. The generated Run workflow does not
start on pull requests.

`Environment.githubDevelopment: true` selects the separate `nvkr-dev.yml` workflow and admits manual
branch refs only. Tags and pull requests remain closed. It shares the compiler, complete graph, helper,
output requirements and finalizer with production; no selected outputs are filtered out. Local execution
rejects this GitHub-only setting. Arbitrary runtime setup/variables and a second dispatch-branch allowlist
are rejected. Legacy runner overrides must name an admitted generic hosted label; disks use only the
explicit native ARC policy and fixed execution-class labels above.
Combining this fixed development workflow with a nonempty `githubBundle` is
unsupported and returns `CodeEngineCapability` before catalog resolution or
generated-output work; optional named bundles select production workflows only.

Unsigned development omits both publication and signing, remains `static-unqualified`, and cannot use
ARC or disk evidence. Signed development requires real cosign, the GitHub issuer, `per-output-v1`, the
reserved development namespace and exact development workflow identity in ADR-20. It retains the
`pipeline-attested` lane and all output-local signing, evidence, verification and completeness gates.
The Environment cannot select a production signer, anonymous/plain-HTTP registry, or arbitrary publication
credential. Development verification is a separate consumer trust decision, not production acceptance or
qualified reproduction. The current hosted repository/workflow identity is admitted before execution.
Development finalization emits its Run record without a production qualification handoff; explicit handoff
admission rejects development before qualification evidence collection.

Development publication and signing jobs use `nvkr-dev-release`; native disk jobs use `nvkr-dev-arc`.
They never inherit the production deployment environments. Signed development requires the dedicated
credential profile; platform-token development publication remains deferred under ADR-20.
Fixed-package and carrier seeding do not admit that route. The dedicated development
profile keeps separate read, stage-write and release-write bindings. Only the
fixed stage step receives the stage writer. Only a release job that signs or attests receives OIDC minting
permission, at job scope. Read-only toolchain preparation requires the Environment-declared independent reader for its private
roots; credentials are removed before producer execution. ARC jobs never receive source credentials, the
release-environment writer or OIDC authority. The accepted target design adds destination staging as their
bounded write exception; this stage-writer path remains implementation follow-up. Source-read credentials
remain confined to the existing fixed source-fetch and catalog-validation steps. Branch code must be
reviewed before dispatch. In the independent-credential profile, provider ACLs must exclude production write
access from development principals; a namespace or protected environment alone cannot enforce token scope.
Any future platform-token development route must retain distinct development namespaces and signing
identities but does not promise separate package principals.

Development and production have separate generated layouts and concurrency groups (ADR-21). Unsigned
development cancels superseded same-branch Runs and retains helpers/carriers for one day. Signed development,
like production, is non-canceling and retains helpers/carriers for seven days to cover native disk budgets.
Final Run records and production qualification handoffs retain seven days and disk diagnostics one day.
The dispatch-frozen multi-source candidate retains every generated upload for 14 days, including
helpers, carriers, runtime inputs, Run records, qualification handoffs, outcomes and diagnostics;
existing production and development retention remains unchanged. The production qualifier's
unsigned qualification outcome (ADR-17 §4) otherwise retains seven days. It is uploaded
as `nvkr-qualification-outcome-<run>-<attempt>` for any result except a canceled job (`!cancelled()`), and
the job output `outcome-written` reports whether the command wrote it. The upload is best effort and never
fails the job. When the Environment declares `qualificationResults`, the job also reports `qualify-attempt`,
and the workflow gains the ADR-31 publish job. It requests OIDC only for the results store, in its own GitHub
Environment, and receives no registry credential. Any errored outcome it
builds is uploaded as `nvkr-qualification-outcome-<run>-<attempt>-built` with the same retention. In a public repository anyone who can read the repository can download the artifact while it
is kept, so redaction, not retention, protects it. Provider cancellation or runner loss can
prevent finalization. Release finalizers have a dedicated two-hour job budget for bootstrap, bounded
carrier acquisition/restoration, complete-release authentication and record uploads; the fifteen-minute
utility-job budget does not apply. This bound is not evidence of successful hosted completion.
Expired carriers require a complete new Run. Object-store copies use immutable content keys and original
proofs under ADR-20; a new Run does not overwrite an earlier copy or imply its removal. Signed development uses
per-attempt registry namespaces and the same authenticated earlier-attempt reuse as production.
Apart from the qualification outcome and ADR-33 signed exports, which are the records themselves, these
retention periods govern provider locator records. Signed exports retain the file and Sigstore bundle for
seven days for every admitted credential profile. They may name private export and output packages; anyone
who can read a public repository can download these files during retention. Templates must not contain
secrets, and package-reference visibility must be reviewed before dispatch. Private carrier blobs have no
automatic expiry in this implementation; registry retention must be managed separately, without removing active Run inputs.
ADR-20 owns the separate default-branch registry cleanup protocol. Actual dispatch, credential/pool
isolation, provider expiry and remote deletion require external evidence.

Production identity is one committed workflow path and explicitly admitted branch refs; verification rejects PR refs. Protect workflow,
generator, helper and signing code with branch protection and code ownership. Hosted source access uses a mirror
with vendored inputs. The renderer must reject guards it cannot express, including OIDC outside the signing job
family or credentials in build phases. These are testable contracts; current rendering is not proof that a
provider or protected environment has exercised them.

The production M3 qualification contract authenticates the successful completion attempt of the originating build from
the intended repository and default branch. Source Run, original output attempts, commit, workflow identity,
Definition, Environment and Plan bindings are authenticated separately from the qualification invocation.
Earlier successful output publications may be retained within the same producer run under ADR-20; earlier
successful native workers may be retained within the same qualifier run under ADR-16. Each keeps its original
authenticated invocation and unchanged inputs. A manually dispatched qualification workflow
does not itself prove that its source build succeeded or came from the approved branch. The NVKE validation-branch
exception cannot authorize qualification. Any later workflow adapter must reject unrelated or unsuccessful
Runs before downloading executable subjects or requesting qualification signing credentials.

The separately selected development policy fixes the producer to `nvkr-dev.yml`, qualifier to
`nvkr-dev-qualify.yml` and same-commit reusable worker to `nvkr-dev-smoke.yml`. Its manual dispatch selects
an exact `source_run_url` including `/attempts/N`; GitHub authenticates a successful manual source Run
on a nondefault branch and an independent active qualifier Run on a nondefault branch. The branches may
differ. The source commit is checked out as data only, after provider authentication; current reviewed
qualifier code replays the original inputs and verifies the original Plan digest. Provider-authenticated,
digest-checked bounded ZIPs restore only the Plan-selected public metadata controls through the existing
metadata transport owner. Missing, expired, ambiguous or private-only controls fail closed before smoke.

Development qualification requires the dedicated development credential profile; the default platform-token
publication profile does not authorize this qualification pair.
Both development qualification jobs use `nvkr-dev-release`. Workers receive the dedicated development
reader and OIDC for their own reports; only the final qualifier receives the development writer and OIDC
for qualification attachments. Repository-token package permissions remain read-only. All worker certificate,
caller commit/attempt, exact artifact, source and complete-set checks remain mandatory. The development
qualifier may retain earlier successful workers from the same qualification run under ADR-16; their original
branch, report/certificate invocation and private-carrier attempt remain bound. This does not relax the
development producer's exact source-attempt namespace. The development workflow must be registered on the
default branch before a feature-branch dispatch; registration grants no
production identity and the workflow refuses execution on the default branch.

Delivered-tool smoke execution receives the exact authenticated payloads, has networking disabled and has no
qualification OIDC or attachment authority. The qualification publisher consumes authenticated results only
after the complete required set passes, and uses a committed workflow identity distinct from the build
workflow. Missing required smoke or external-suite results fail closed; declared suites outside MVP scope are
reported as not evaluated. Source/build authentication and all verdict collection precede signing. A signing
or attachment failure can leave earlier attachments but never produces successful qualification. ADR-16 owns the evidence and publication contract.
The fixed smoke environment disables clusterctl's optional post-command update check with
`CLUSTERCTL_DISABLE_VERSIONCHECK=true`. This constant is owned by the executor, not caller input;
network isolation, exact version/source checks and the command timeout remain unchanged.
Both NICoSim profiles use the executor-owned `version --output=json` arguments. ADR-16 owns their
source-patch and tree-state requirements; neither profile permits caller-supplied executable arguments.

A GitHub job is one runner and one token scope, so the GitHub adapter sets job boundaries by authority and
runner, not by operation kind. Each operation has one authority class. A producer operation (source fetch
without a credential, build, acquisition, terminal observation, SBOM, packaging) receives no identity token
or registry credential; its job holds no release deployment environment. The explicit ARC group retains its
separate pool environment. A private toolchain reader stays on its preparation step. Destination staging is a
separate fixed push step permitted at the end of the producer job after packaging and before release work.
It receives only the admitted stage writer. A release operation (SBOM attestation, release publication,
signing, publication verification, release assembly) runs only NVKR's own code inside the protected release
environment. A source fetch that holds a source credential, an object publication and the explicit native
ARC disk group above each keep their own job.

An ordinary operation joins an existing ordinary job only when it has the same class, runner label and native platform,
serves the same Build target (producer) or publication route (release), and adds no prerequisite: every input comes from that
job, from a job it already awaits, or from an independent root tool acquisition (`pipeline-tool` produced by
`NodeAcquire` with no BuildTarget, IR instruction or inputs). Input-free operations of one Build target on
one runner start in one job. A root tool acquisition never gains members; a job that uses the tool waits
for it and restores it first, and a failed acquisition prevents that job. Contraction therefore cannot
create a cycle or make one output wait for another, and the projected provider graph must remain acyclic.
An ordinary job holds at most sixteen operations, and the sum of each operation's declared or default 60-minute budget
must fit the provider ceiling; an operation that does not fit starts a new job. Ordinary producer membership
does not depend on adjacency in the global topological order.

For Run-built runtimes (ADR-34 §6), the runtime owner is the named producer. Each runtime job invokes
`run-runtime` once so each owner in the job, its evidence and every consumer of its live receipt share one process.
A forward path follows artifact dependencies from producer to consumer. GitHub selects one job for
each runtime-owner platform when its owners, their evidence and live-receipt consumers, and all
intervening operations on forward paths between them fit within sixteen operations.

The scheduler splits a platform's runtime group only when that group exceeds sixteen operations.
In the scheduling graph only, it links each owner in both directions with its evidence and the consumers
of its live receipt. Ordinary artifact consumers gain no such links. Each strongly connected component
containing an owner is indivisible. This keeps intervening operations together where splitting a forward
path would create a cycle between jobs, even though the operation graph is acyclic. When the scheduler
splits the runtime group, it assigns each such component its own job.
One-way dependencies use ordinary artifact transport; receipts never cross jobs. Generation fails if an
indivisible group exceeds sixteen operations.

After selecting the groups, the GitHub adapter checks that all operations in each job, including intervening
operations, share the same native platform and runner and have credential-free producer authority. Incompatible
placement or authority fails generation; it does not trigger a split. Each runtime job shares one six-hour
deadline across its operations, which also retain their individual timeouts.

Single-platform OCI image publication operations may additionally share a release job across output
routes when their runner, platform and publication credential reference match. A batch contains at most
two output routes, and scheduling drains each output's ready chain before starting the next, limiting
payload fan-in without shortening any operation budget. A deterministic first-fit
projection retains the same operation and duration ceilings and refuses any added dependency that would
create a cycle. At the default per-operation budget a job holds at most six operations; an output's chain
continues in another job when the current job is full. This introduces bounded cross-output waiting and
failure coupling and may change image-batch membership when an output is added. Disk publications,
image indexes, other output formats and aggregate release assembly retain their existing boundaries.
No operation's timeout, command, evidence slot, signing subject or step-scoped credential changes.

Every operation keeps its pinned execution, exact command, isolation, carrier and result slot. A job's
token scope is exactly the union of its operations' scopes. Registry credentials and the repository token
are bound only to the execution step of the operation that uses them; the attestation step receives none
and verification performs only reads. The platform-token profile's token remains write-capable throughout a release-write job;
step binding is not a permission reduction. No producer operation shares a job with the
release environment, an identity token or the environment-scoped release writer. The stage-writer exception
does not grant attestation or signing authority. A job that starts with its own source
or producer runs after success. A terminal observation outside its producer's job keeps the unconditional
schedule of §7. Failure of any operation marks the whole provider job unsuccessful for finalization, and
complete finalization still requires every required provider job to succeed. Scheduling does not change the
logical graph, Plan identity or Build identity.

An output's attestation, release publication, signing and verification can share a job and a machine,
separate from candidate execution. Bounded image batches may serve several output routes under the
constraints above. Each release job consumes bounded controls and immutable destination references and
authenticates served bytes; it does not restore and repush a payload carrier. OIDC remains job-scoped, so a
fused producer/release job is rejected. Step-scoped credentials limit what each operation is given; they are
not a machine boundary between operations in one job. A compromised producer may add unsigned destination
objects or move non-authoritative tags. Under ADR-20, private/internal publishing repositories may retain
workflow-created package-admin authority and inherited access, including deletion/restoration risk.
Public publishing repositories retain their operator-managed Write-only setup. NVKR does not verify
roles or inheritance or probe deletion/restoration; package identity, association and visibility are still
authenticated before payload writes. Only the signed release root and subject-bound evidence can authorize
consumer acceptance; stage presence and tags cannot.

Tekton keeps the earlier grouping. Offline terminal observation, SBOM and packaging join one Build or
Acquire stage only when every input is produced inside that stage, effective runner/platform agree and
Build targets are compatible. Otherwise a terminal observation pairs with its directly dependent SBOM for
the same exact BuildTarget, with identical runner, container and platform and offline execution, and may
wait for a root tool acquisition. Other operations each own a task, and task roles are unchanged.

GitHub job and step labels describe the operation and selected component or output. A producer job is named
for its Build target and a release job for its publication route; jobs that split one subject are numbered.
Packaging jobs name their
outputs and disclose Helm image binding when present; stable execution step IDs and exact commands
retain the graph binding independently of display names. Each execution step logs its operation, node and
producer instruction, component and selected output where applicable, platform/network, declared inputs and
expected outputs. The host helper reports successful outputs, elapsed seconds, primary exit
status and the last phase; failed execution cannot print a successful completion. Per-operation details stay in
job logs. Closed log streams cannot change the operation's exit status. Descriptions are emitted as one-line
runtime data and escaped for control lines and Markdown;
arbitrary recipe arguments, source/destination URLs, file contents and environment values are not dumped.
The exact producer argv remains in the canonical Plan for deliberate local inspection. Packaging reports the
actual bound image digest, and publication reports its persisted immutable reference. Logs and summaries remain
diagnostics, not authority receipts, completion evidence or qualification.

Generated workflows write at most two optional summaries per Run attempt. One deterministic runner-bootstrap
job writes a brief opening after native admission and before checkout. The existing always-run lifecycle
finalizer writes the closing summary as its last step, after the final Run record upload. Its standalone shell
uses provider job and step outcomes without requiring a checkout or helper. It counts required jobs by
`success`, `failure`, `cancelled` and `skipped`, and reports the finalization outcome without claiming an
authenticated Run or Release verdict. Missing or unwritable summary files cannot change the result. Runner
loss, force cancellation or a pending deployment environment may prevent the final summary from running;
two summaries are a ceiling, not an availability guarantee.

The retired out-of-band disk inspection mode and its diagnostic upload are absent. Guest inventory is
collected during Packer provisioning and retained through the existing bounded producer output path.
Neither diagnostic logs nor a successful provisioner independently authenticate the final filesystem.

The compiler creates a private release preparation, a production SBOM-attestation operation, and a
publish/sign/verify route. The attestation operation binds and verifies each CycloneDX document before final
release identity is derived. In `per-output-v1`, that operation reads and returns only bounded controls and
evidence. The producer stages unchanged payload manifests and blobs in their final repositories. The release
owner authenticates their complete served bytes and combines verified references with signed evidence under
ADR-20 §6. It exports exact-root-bound metadata for the signer; the signer
re-derives subjects and verifies SBOMs without downloading payloads. The post-sign verifier independently
reads back the complete served payload closure and authenticates its final signed root and evidence.
It cannot consume another step's process-local readback receipt or a persisted success flag. This retains
the verifier's own payload pass in addition to the release publisher's pre-root readback.
Signer and verifier take their own inputs and credentials on their own steps of
the output's release job, under the job boundaries above; they are not separate machines. Legacy
full-layout attestation retains its existing ownership and retry contract. These handoffs are internal
transfers, not additional deliverables.

Generated steps invoke `factory github run-node`, `restore-inputs`, `pack-outputs`, or `recover` against
the complete canonical Plan and an exact node or derived stage selector. The factory module admits the
complete graph and capabilities before work, derives carrier membership and paths, and owns progress,
optional per-operation summaries for explicit API callers and utility-container launch. Generated CLI
operations do not write per-operation summaries. Utility nodes share a launcher with local execution; the
inner helper checks the outer helper's exact Plan digest before executing. Provider YAML retains topology,
permissions, source credential scope, pinned actions and explicit operator setup. Packing remains a separate
step from source fetch so it receives no source credential. No authored transport manifest or arbitrary
command argument is added.

During migration, each stage using legacy carriers selects one exact set of external inputs from its admitted
Plan. Its split transfer
operation admits the complete provider record index before payload work: missing, extra or duplicate
locators fail, as do mismatched carrier members and overlapping or pre-existing destination roots.
The generated semantic download/restore pair executes as one scoped transfer operation. It streams the
outer private-registry TAR's single exact factory-TAR member into private extracted roots, without storing
either archive on disk. Before root publication, it checks all chunk digests, both TAR boundaries, complete
outer size/digest and actual source EOF. Bounded extraction recovery discards failed staging before a fresh
read; final destination publication remains outside retry. The existing transport owner performs checked
no-replace renames and rollback, so staging-to-destination publication does not copy payload files.
Archive traversal, entry and byte limits, no-follow access and exact Plan-selected roots remain mandatory.
Carrier consistency is transport validation, not artifact or release authority; consumers still authenticate
their own exact closures. Inversion of the fixed private template preserves the logical download/restore
pair for graph validation, and complete regeneration checks the executable projection and invocation data.
Public metadata reconstructs its small deterministic archive in memory and uses the same no-replace
restoration owner. The finalizer materializes that small carrier only to retain its existing per-artifact
recovery interface. The standalone local carrier restorer and finalizer recovery retain their held-inode extraction paths.
Successful local restoration removes its exact regular carrier; failed and unrequested carriers remain untouched.
Each operation prepares only outputs needed outside its stage or by finalization, with an independent upload
for each selected carrier. Carrier-name/path collisions fail before rendering; no wildcard imports unrelated
artifacts. Logical commands, transport authentication and isolation remain unchanged.

The legacy finalizer batches downloads with the exact set of all planned carrier names. One recovery helper visits
every carrier and records its producer and restore outcome separately; it continues after missing carriers,
failed producer jobs and returned restore failures. The recovery log names every outcome. A successful batch
download or recovery step proves no completeness: the finalizer consumes those unchanged per-carrier records
and authenticates the complete output and evidence closure. The helper accepts bounded `toJSON(needs)` data
through a step environment value, with an exact stage/bootstrap job set, known statuses, duplicate rejection
and bounded parsing before filesystem work. Unknown, missing or malformed job results fail closed. Individual
carrier failure does not stop later recovery; cancellation or failed outcome persistence does.
With `publication.mode: per-output-v1`, the compiler emits independent output publication routes and a
metadata-only aggregate operation (ADR-20 §6). An output's publication package joins only that output's
producer job, so grouping cannot recreate an all-output payload download. Offline packaging receives only
the public GitHub workflow/run identity variables, never registry, source or OIDC credentials. Each output's
verification exports a bounded metadata carrier. The finalizer downloads the aggregate metadata,
published reference, signing record, predicate, verification record and pinned cosign tool. For the complete
qualification handoff it also restores each output's original publication reference, signing record and
predicate; these bounded metadata carriers do not download output payloads. Provider-result
admission still covers every stage and bootstrap job; any failed, skipped or missing required job prevents
completion. Assembly and finalization perform only registry reads. The independent profile supplies its reader;
under the platform-token profile, assembly shares the aggregate release job's write-capable token,
while the finalizer has a read-only token. The finalizer
job has no OIDC minting or package-write permission; assembly shares the aggregate route's release job with
its publication, signing and verification. Signing and release-environment credentials remain outside ARC
producer jobs; only the fixed destination stage step receives a writer there.

The top-level workflow keeps each named job, prerequisite closure and execution condition visible.
All jobs retain their runner, timeout, permissions and protected Environment inline. Native-platform preflight
remains before checkout. After checkout, shared local composite actions expose fixed semantic interfaces for node execution, source
execution, input preparation, image preparation, output collection and individual carrier transfer.
`execute-node`, `execute-source`, `prepare-inputs`, `prepare-images` and `collect-node-outputs` describe
operations owned by the factory. The generator selects these interfaces directly; it does not create a new
template for each observed step shape, group size or output count. A shared preparation action downloads the
selected same-Run helper and immediately restores its execute bit. The production templates live under
`.github/nvkr-run/actions/`; invocation values keyed by stable job/segment selectors are regenerated
in memory from the Plan at the point of use. The development layout uses corresponding templates under
`.github/nvkr-dev/`. Templates are exact manifest-owned members; invocation data is neither committed
nor transported as a separate file (ADR-21). Templates retain fixed helper commands and literal catalog-pinned
provider actions; invocation data contains selected node IDs, carrier names, paths and other parameters,
never executable scripts or credentials. Parameters use named operation roles such as `execute_selector`
and `upload_with_name` rather than numbered step positions. They add no authored operation, new scheduling
authority or independently selectable execution input.

The internal `factory github describe-action` operation admits the complete Plan and recomputes the selected
invocation from the renderer before emitting bounded canonical JSON to the provider's step-output channel.
Each job's output is limited to 200,000 UTF-8 bytes, including `data=` and the terminating newline; this is
not a limit on the complete in-memory invocation-data projection. Generation and runtime reject oversized output before
opening the provider output file.
Shared preparation selects the stable provider job through the exact `github.job` context binding in each
inline job.
Templates
map the recomputed parameters through explicit environment values or action inputs; fixed shell commands
quote their parameter variables instead of evaluating generated command text. Caller-only expressions and
credentials retain explicit bindings outside this data. Bootstrap uses a shared family that does not depend
on the helper it is building. Host and job-container shells and distinct credential roles have explicit
interfaces. Grouped jobs invoke the same node interface repeatedly in execution order. Contiguous input
download/restore and image preparation occupy declared optional node slots; preparation separated from
execution retains its own interface. Folding cannot cross inline setup or provider-control boundaries.
Execution and output collection provide two optional carrier slots;
additional carriers use the same individual upload interface before the next node executes. Every planned
output retains its own ordered upload. Neither group size nor output cardinality produces another action
file. Absent optional work does not execute; supported transport defaults preserve the pinned provider
interface, while static materialization restores original field presence. Missing required work,
unsupported bindings or reordered operations fail closed through expanded-graph admission.

The workflow header points to fixed Plan and manifest paths instead of embedding a changing Plan digest.
Source-fetch scheduling keys and ordering derive from the build target and its actual consuming component
cohort. The exact Plan, producer IR, source identities and execution selectors retain their pin-bound IDs;
the node-to-job mapping connects them to the provider projection. Missing consumers, collisions and
incomplete projected graphs fail closed. Updating a source pin cannot reorder otherwise unchanged jobs or
regroup utilities merely because its content-derived fetch ID sorts differently.

Routine source, artifact, toolchain and generator-version updates preserve top-level
workflow bytes when the scheduling projection, labels, action interface and visible policy are unchanged.
Transport-action pin changes preserve workflow bytes only when every affected transport is extracted.
The closing summary reads the finalization outcome and final Run upload's outcome/artifact URL, so those
steps remain inline; changing that upload action's pin changes the maintained workflow.
Plan and manifest identities still change, with invocation data or shared action bodies changing when their
exact parameters, commands or pins change. Template selection does not depend on changing node/carrier IDs
or transport-action commits. Topology changes, including source-cohort splits/merges, and changes to the
checkout pin, runtime job containers/services, runner/capability routes, permissions, secret references,
timeouts, qualification or
inline operator setup may require a workflow diff. Ordinary bundles still regenerate and pass their
byte-exact check after every input update.

A named production Environment may explicitly select `githubRuntimePlan: true`. Its first bootstrap
compiles the current repository's pinned inputs, validates the complete committed baseline against its
embedded Plan, and compares every workflow/action byte and member path. The Environment digest and
authored input paths remain fixed. Only Plan data and its derived manifest
may refresh. Changed scheduling, action templates or Environment policy fails before output and requires
reviewed regeneration. This does not resolve latest versions or silently alter pins.

That bootstrap publishes the frozen data once as `nvkr-runtime-inputs`. Other native helper bootstraps
depend on it and restore its two JSON files into a fresh staging directory. ADR-21's compact carrier
interns repeated build catalogs and restores the unchanged canonical Plan before validation and
identity calculation. ADR-21's GitHub tree is reconstructed locally from that Plan. The v5 tree uses
stable Plan-record filenames, derives the artifact graph at load, and keeps inventory output bindings
in its per-bundle targets record. The v2 manifest records path/mode ownership; exact regeneration
checks generated bytes. Legacy manifests retain their hash checks. Runtime-plan Environments scope
all stable records by bundle, so
nightly dispatch refresh and carrier installation preserve production records in the same checkout.
Catalog/script variants retain their content suffixes. Graph node bindings are derived from the joined
Environment and producer records. This storage projection restores the original
canonical bytes and does not change the Plan, graph or Build identity.
The generation owner admits
the complete committed baseline, exact staged Plan/manifest and current authored inputs before
installing freshly rendered bytes through the existing manifest-last writer. The generic private transport
continues to reject existing destinations. The bootstrap then runs the ordinary complete generation check
against the same repository inputs. Every helper artifact carries the same Plan and manifest alongside the native
helper; ordinary jobs, ARC jobs, recovery and finalization stage those inputs and invoke the same
installer before execution. They do not copy packed wire bytes over the tree root. This retains the
existing trusted bootstrap and same-Run artifact boundary and issues
no new execution receipt. CI uses `run generate --runtime --check` to admit unchanged scheduling and
policy without requiring current source pins in the committed baseline. Ordinary `--check` remains
byte-exact, including after bootstrap restoration. Default and development generation remain unchanged.

An optional `githubRuntimeSource` policy names one canonical GitHub repository and
`refs/heads/main` for the workflow caller's selection. That caller resolves the ref once;
the generated producer requires its full commit as dispatch input. The catalog owner
fetches the configured main ref and admits only equality or Git-proven ancestry of the
selected commit, allowing main to advance between selection and replay. Equality uses
a depth-one acquisition; ancestry is bounded to 64 commits and retains the existing Git
byte and time limits. An off-main commit or unavailable bounded proof fails closed.
The owner authenticates that exact Git tree and applies it after existing catalog overlays to every
matching source-built producer, retaining reviewed commands, toolchains and independent
acquisition pins. The Plan records the frozen commit. Bootstrap and finalization replay
that same revision; a missing or mixed revision fails before producer acceptance.
Finalization repeats the proof against the then-current `main`. A delayed retry outside
the 64-commit fetch window, or a ref rewrite that removes the frozen commit, fails closed
before a Run record is issued even if signing and publication already completed. This
changes frozen Plan data, not the authored catalog files or workflow between source pins.
The committed baseline is generation input, not an executable source selection. Ordinary
input capture and qualification handoff have no replay contract for this lane and reject it;
published artifact authentication remains separate from downstream runtime acceptance.

Alternatively, `githubRuntimeSources` declares a sorted, unique allowlist of at most
16 canonical GitHub repositories, each selecting `refs/heads/main`. It is mutually
exclusive with the single-source dispatch-input policy. The first trusted bootstrap
admits the complete committed bundle and all selected producers before fetching each
allowed main ref once. Catalog owns the resulting commit, tree and source timestamp
and applies exact-source overlays across every matching source-built producer. Commands,
intentional variants, toolchains, patches and independent acquisitions retain their
reviewed contracts. Every allowed repository must match a selected source producer.

The frozen Plan binds a compile-input snapshot containing the original member,
Definition, Environment, catalog, overlay and patch bytes plus the sorted resolution
record. The two-file runtime transport carries that Plan to every partition.
Additional native bootstraps check the restored inputs, never resolve main. Coordinator
retries restore the original same-Run runtime-input artifact before generation and do
not replace it. Missing or expired input transport fails closed; a new dispatch is a new
selection. Finalization and complete-composite qualification recompile the snapshot,
authenticate its exact Git commits and metadata, and compare the entire Plan identity.
Replay does not prove current-main membership and is not bounded by main's later ancestry.
The trusted producer invocation authenticates the original observation; a caller's
resolution record alone grants no main-membership or publication authority.

Replay still requires exact upstream source and independently pinned material availability.
Operators must retain those objects, through authenticated mirrors where necessary, for
at least the candidate's 14-day retention window. Missing objects fail without selecting replacements.
The captured snapshot is an input identity and replay recipe, not an offline source archive
or proof of exact-byte reproduction. Workflow/action bytes, scheduling, input paths and
Environment identity remain fixed under the runtime-generation check.

The maintained GPU-site floating candidate selects NVKE, OVN Kubernetes, CAPNICO and
NVIDIA AICR main in this lane, publishes only below
`ghcr.io/dsx-ai-factory/nvkr/nightly/nvke`, and has an independent qualifier/smoke
policy. Its production GPU-site sibling retains its existing pins and namespace.
The generated producer is manual-only; this decision adds no scheduled dispatch.
Complete artifact qualification remains `pipeline-attested`, not GPU deployment acceptance
or the `qualified` evidence lane. Provider configuration and hosted execution evidence
remain separate requirements.

Native preflight and pinned checkout remain explicit steps in their entry-workflow execution job.
Operator-authored environment setup, timed producer execution and steps whose outcomes or outputs are
referenced by the caller remain inline. Keeping setup inline preserves its caller contexts and action-path environment; arbitrary setup
expressions do not become composite inputs. A controlled upload/download may use a local wrapper containing
exactly one pinned transport step. Its ID, condition, timeout and continue-on-error policy remain on the
caller, while carrier selections come from generated invocation values and transport pins live in the
shared action. Transfer parameters are resolved before the caller's controlled boundary; descriptor
preparation cannot disappear after a producer failure and silently suppress its diagnostic transfer.
A caller step-output expression, such as the sealed disk diagnostic path, is passed explicitly into that
transport's original input.
An always-run transport also retains `always()` on its inner step because GitHub re-evaluates embedded
conditions during cancellation; other wrappers keep the default inner success condition and remain
cancellable. Transfers whose own outcomes or outputs are referenced remain inline. Recovery uses the
standalone `recover-inputs` interface before referenced inline finalization; unreferenced adjacent recovery
and finalization can use `finalize-run`. This retains the provider boundary
for bounded disk execution and failure/always-run diagnostic transport; controls cannot hide a multi-step producer
sequence behind a different outcome. Remaining sequences preserve logical operation order and fail on the
same mandatory execution or transfer errors. Composite shell steps explicitly preserve the original Linux
default (`bash -e {0}` on the host, `sh -e {0}` in a job container), without
introducing `pipefail`. Job policies and the source checkout are not hidden inside generated actions.

The caller passes secrets and provider-result expressions as explicit action inputs. Each input is mapped
only to the original inner step field that consumes it: source credentials remain on source execution,
registry credentials and the repository token remain on their exact stage or release execution step, private-image credentials remain
on preparation, and catalog credentials remain on catalog validation or finalization. A release job starts
a new action where its registry credential changes, so one action never carries two values for one input.
Packing and uploads gain no credential environment through extraction. Recovery receives the
caller's exact `toJSON(needs)` value. It contains either the original job results or the closed collector
reports below; normalization preserves the complete original job-to-result mapping. No matrix aggregate
stands in for a required producer result.
Actions are statically selected from the generated bundle, with no arbitrary command or action-path input.

Validation checks the closed shared-template and invocation-data set and expands its admitted references
and input bindings before applying the existing graph, transport, permission, credential and execution-order
checks. Invocation data is recomputed from the Plan for expansion. Exact regeneration
compares every generated member's bytes, including templates. An unknown, missing or changed template
cannot be accepted merely because the top-level workflow is unchanged. This lowering replaces numbered YAML anchors and inline-map compaction;
top-level policy and dependencies remain
ordinary readable YAML. Complete, identical native-platform preflight, pinned checkout and shared job
preparation steps may use descriptive aliases: `check-native-linux-amd64`, `check-native-linux-arm64`,
`checkout-workflow-source` and `prepare-stage-<runner-artifact>`. Complete uncontrolled semantic operation
calls may also share an alias after structural equality, including their parameter and credential bindings.
Preparation retains the same caller step ID and binds its job selector through `github.job` in each job.
An entire identical host step sequence may share a descriptive `steps-<runner>-node` or
`steps-<runner>-two-nodes` anchor when it contains only the exact native preflight, credential-free pinned
checkout, current-job helper preparation and one or two uncontrolled `execute-node` calls. Source calls,
additional credential inputs, authored setup and controlled transfers are outside this sequence form.
Aliases resolve into independent nodes before per-job parameter substitution. Scalar values, job permissions,
conditions and dependency sets remain inline. This presentation change retains the exact provider-job set.

Each original provider job retains its result slot. Scheduling removes a direct dependency
only when another retained path reaches that prerequisite; complete ancestor sets and original job
conditions are unchanged. This reduction applies to execution and release assembly, without changing
artifact selection or restoration. Authored setup, runtime variables, runtime images or services that
mention the `needs` context retain their original direct dependency lists. Validation derives both dependency maps from the Plan,
requires the exact emitted map, then restores logical dependencies in memory for the existing artifact,
credential and execution checks. It never repairs an arbitrary omitted edge from supplied YAML.

Finalizers with at most 64 required jobs retain direct result collection. Larger finalizers use 16, 32 or 64
fixed buckets selected by FNV-1a over the stable provider job ID modulo the bucket count, with at most 64
members per bucket. Generation selects the narrowest of those widths whose fullest bucket fits, so a
finalizer that fits 16 buckets keeps the original 16-bucket membership and collector IDs. This hash
selects diagnostic placement only; it is not an artifact or authority identity. Overflow at 64 buckets
fails with `engine-capability` before returning generated output, as does a layout whose all-success
reports would exceed the finalizer's 32,768-token budget below. At a given width, addition or removal
does not rebalance existing members; a change that crosses to another width reassigns every member once.
Only finalizer accounting depends on collectors; no producer or release job acquires a new cross-output
execution barrier.

Each collector is a closed, five-minute hosted Ubuntu job with no token permissions, checkout, credentials,
artifacts or helper execution. Its `always()` condition retains the entry workflow's dispatch policy.
It forwards `toJSON(needs)` and a diagnostic string of member result values. The finalizer requires the
exact Plan-derived collector set, successful collectors, and an exact disjoint partition of the original
job set. A bounded, duplicate-rejecting parser admits one report layer, shares a 1 MiB decoded-byte and
32,768-token budget, and rejects missing, extra, malformed or inconsistent reports before carrier recovery.
Summary result counts must match the reported per-job result multiset. Failure, cancellation and skipping
remain original producer results; successful collection never changes them to success. The closing summary
counts forwarded producer results rather than collector success. Provider descriptions remain diagnostic;
existing completeness and artifact authentication gates retain authority.

Local expansion is contract evidence; provider dispatch and result propagation require separately recorded
hosted evidence. GitHub's internal graph-processing limits are not inferred as a numerical contract from
successful diagnostic dispatches.

The Environment setting `githubExecutionPartitions: true` permits generated same-commit `workflow_call`
workers as a fallback. The generator renders the flat workflow first and projects producer jobs into
workers only when that workflow exceeds one of the two per-file limits below: 500,000 bytes or 50,000
parser events. An oversized expression or script is not relieved by splitting a file, so it stays an
ordinary admission error. An Environment without the setting fails closed on an oversized flat workflow.
No maintained bundle currently engages the fallback; it remains for Definitions large enough to exceed a
per-file limit.

Job count is not a trigger. GitHub's [limits page](https://docs.github.com/en/actions/reference/limits),
as read on 2026-11-14, states a job-count limit only for matrices ("A job matrix can generate a maximum of
256 jobs per workflow run") and one per-file limit, size ("Each workflow file in the `.github/workflows`
directory must be 500 KB or smaller to trigger a run"). It states no limit on explicitly listed jobs, on
`needs` or on reusable-workflow calls. The generator emits no matrix.
[Run 39673173322](https://github.com/dsx-ai-factory/nvkr/actions/runs/39673173322) of the flat production
workflow completed on the default branch with 580 explicitly listed jobs in one file.

A partitioned Run is one Definition, complete Plan, provider Run and final Release;
workers do not publish independent family Releases. Local generation contracts are implemented. A minimal
hosted diagnostic at commit `902f3febd10cd61abecb82571f66283857169851` exercised the earlier member-by-member
result forwarding on success, failure and cancellation. Hosted execution of
per-worker fragment forwarding (§8) is unrecorded, and qualification remains unestablished for this topology. The retained flat mode
remains the default and is the form every maintained bundle uses.

The provider-independent execution graph in `pkg/nvkr/internal/runir` owns operation membership, admitted success/completion
conditions, prerequisite results through recovery, and exact outcome accounting. GitHub derives this model
from typed stages before rendering; rendered YAML supplies execution bodies, not scheduling semantics.
The core validates the final worker and inline layout as an exact disjoint cover with independent members
and an acyclic contracted dependency graph. Semantic equivalence tests compare flat ancestor evaluation
with partitioned prerequisite-result evaluation under failure and cancellation. These are local contracts,
not proof of provider cancellation timing or support for another CI adapter.

The compiler groups jobs by dependency depth and orders each depth by bounded finish time, the longest
path of declared job timeouts. It chunks each depth at 64 original jobs, then splits each chunk wherever
adjacent bounded finish times differ by at least 30 minutes. Each split is local: adding a depth does not consume a global
worker budget or merge other depths. More than 50 workers fails closed before emission. Timeouts only
shape scheduling; they never change the original operation set, conditions or identities. A local
[scheduling harness](../execution-partition-scheduling.md) over the maintained Plans motivated this
grouping with estimated durations; hosted wall time remains unmeasured. Jobs requesting `id-token: write` remain in the entry workflow: Fulcio uses the
reusable workflow path for the certificate signer identity, so moving them would change the authored signer
policy (see the proposed migration below). Dependencies and result reports project both inline jobs and worker
jobs without widening that policy.
Worker paths are `<entry>__w-<lowest member job id>.yml`; caller job IDs and cross-worker
result exports use the same `w-<lowest member job id>` key. Display names summarize members without
a positional prefix. The template portion stays within 64 characters. Original job IDs, operations, runner
admission, per-job permissions and output slots remain intact. A partition may wait for unrelated jobs sharing an earlier partition; it must not turn their
failure into a false prerequisite failure. Ordinary jobs require `!cancelled()` and check their original
prerequisites' reported success, including ancestors reached through `always()` recovery jobs. A successful
recovery must not hide an earlier failure from an ordinary descendant. Jobs with the admitted `always()`
policy retain that policy. Arbitrary authored `needs` observations are
refused until their context can be projected exactly. Matrix scheduling remains deferred.

Workers have no concurrency group competing with the entry workflow. Callers pass explicit required
secrets and sufficient permissions; individual jobs retain their original narrower permissions. Secret references
must name a static secret through dot or quoted bracket syntax; dynamic selection is refused before emission. Each worker
has a credential-free, unconditional result collector. That collector also exports one fragment per entry
consumer: for each original result collector, worker caller or collector-free finalizer, the exact
`toJSON` results and statuses of only its members owned by that worker. The entry reconstructs each
original collector report and worker dependency input by joining one fragment per worker with inline
jobs' direct results, retaining failure, cancellation and skipping. If a worker never reports, its fragment
falls back to null member results and empty statuses. These are the values the per-member projection
produced, so dependency admission and collector accounting are unchanged. Missing or malformed reports
cannot authorize publication. The original finalizer, complete Plan, same-Run transfer authentication and
artifact/evidence acceptance gates remain unchanged. Generated worker membership and caller wiring must
match deterministic regeneration exactly before the existing flat semantic validator admits the logical graph.
Lowering refuses any worker or worker caller that declares `id-token`, and maintained-bundle contracts
require every committed producer's OIDC jobs to remain in the entry workflow named by its signer policy.

#### Proposed: release export jobs

ADR-33's generated export signer runs after successful lifecycle finalization in `nvkr-release`,
with job-scoped OIDC and registry reads on the signing step. Platform-token exports use `packages: read` there;
a separate protected push job has `packages: write` and no OIDC. Only its push step receives the writer.
The signer exports the exact uploaded artifact ID as a job output. A push-only retry consumes that retained
output from the successful signer; a signing retry supplies its new artifact ID. This public two-file
transfer exemption does not change runtime Plan input admission or finalizer completeness.
Scoped production exports use `NVKR_REGISTRY_READ` only on verification/signing and
`NVKR_REGISTRY_WRITE` only on an optional final push step in the same job, with no `packages` grant.
Anonymous exports receive neither registry credentials nor a `packages` grant. Checkout does not persist
credentials; bootstrap and cosign acquisition receive no registry writer. Each job retains runner admission,
a bounded timeout and dispatch guard; export jobs require successful lifecycle finalization. Complete Run
record uploads and any enabled qualification handoff upload precede export reference exposure in the finalizer.
Development and build-only GitHub Plans retain export captures without these jobs. Keyed, unsigned and
local-publication publishing routes and GitLab/Tekton exports remain unsupported. Generation admits the
route before fetching exports and applies the same rule in check mode.
These generated export jobs are contract-tested under the proposed ADR-33 scope, not externally exercised.

#### Local publication profile

`Environment.localPublication` selects real publication, signing and verification from a local Run. It
requires local execution, on Linux except for a dry run, a literal-loopback registry with anonymous access and, when configured,
literal-loopback object stores. A host name such as `localhost` is not a literal loopback address. It rejects
every GitHub, GitLab and Tekton field, source credentials and generation for any engine. Unsupported
combinations return `CodeEngineCapability` before work and produce no partial output.

The profile selects exactly one signer: an ephemeral local key, a throwaway private Sigstore, or interactive
public-good keyless signing. Signing identity and issuer are fixed by that selection and cannot name a
hosted workflow: the ephemeral key uses the fixed local key identity, the private Sigstore uses the harness
ServiceAccount identity and in-cluster issuer, and public-good keyless signing names one exact developer email
under a public-good sign-in issuer. Private keys, identity tokens and object-store credentials are runtime
inputs and never enter the Environment or Plan; the profile rejects authored runtime setup and runtime
variables. The ephemeral key's public half and the private Sigstore trusted root digest are bound in the
Environment.

The production predicate always names the local builder and records the signer selection. The profile
never reads a provider run identity from the process environment. The Run remains
`unqualified-local-execution`: a profile Plan claims that tier, never `pipeline-attested`; it grants no
qualification handoff and cannot issue a release manifest. Consumer verification in this lane is limited to
artifact-publication and selected-boot scopes and never admits release scope. Among Run publications, an
unattested nvkr build may sign only under this profile. ADR-16's local qualification rehearsal is a separate
`unqualified-local-execution` path: it signs its rehearsal evidence with local keys under its own registry
rules, which this profile does not change.

Status: Environment admission, generation refusal for every engine and the `unqualified-local-execution` Plan
tier are implemented. A publishing Linux local Run under the ephemeral-key signer signs with the key named at
run time, and refuses a missing key and a GitHub Actions host before work; a directly executed sign operation
shares those refusals. Its predicate names the local builder whatever the process environment holds. Consumer
verification in this lane admits only that signer's fixed key identity and issuer. Full-mirror copies,
per-output publication and both selective boot phases run in the local Run (ADR-20). The private Sigstore and
public-keyless signers are deferred and fail closed. Recording the signer selection in provenance is also
deferred; its absence blocks no ephemeral-key publication.

#### Proposed: signer relocation requires an explicit identity migration

This subsection is proposed design, not implemented behavior. Today every `id-token: write` job stays
inline, and no code path relocates a signer. Local measurements of the earlier per-kind job layout showed
where those jobs fell. In the then-partitioned development entry, the 139 inline signing and
SBOM-attestation jobs accounted for 10,984 of 13,308 expanded YAML parsing events and 104,357 of 264,038
bytes. The release producer's entry had 13,333 events and 272,696 bytes, and its flat workflow had reached
47,731 events, above the maintained 95% headroom threshold. Authority grouping has since removed that
pressure: no maintained bundle is partitioned. These are local generation measurements, not provider evidence.

Relocation is not a scheduling change. For GitHub OIDC, Fulcio sets the certificate SAN and Build Signer
URI from `job_workflow_ref`, which names the called reusable workflow, not the entry workflow. Build Config
URI carries the top-level `workflow_ref`. Moving a signer into a worker therefore changes the identity
that every current signer policy (`^https://github.com/<repo>/.github/workflows/<entry>.yml@<ref>$`) and every
consumer verification policy authenticates. Worker paths use the lowest member job ID, but changing
that member or its grouping can still change a worker-path identity. Any relocation must ship together
with all of the following:

1. **One fixed signer workflow.** A generator-owned `<entry-stem>__signer.yml` would be the only file that
   requests `id-token`, whatever the partition count. Each signing operation would call it with an explicit
   Plan-derived operation selector, because `github.job` no longer names the original job. Signer jobs would
   never share a file with producer jobs.
2. **Caller binding in the trust policy.** Any workflow allowed to call a reusable workflow can mint the same
   SAN. The policy must therefore pin the signer workflow SAN, the Build Config URI of the exact entry
   workflow and ref, the `workflow_dispatch` trigger and the issuer. Verification must reject a certificate
   whose caller differs. Current OCI signature verification matches SAN and issuer only, so this verifier
   capability (ADR-04) must be implemented for the OCI path and contract-tested first. Detached-document
   verification already checks the exact Build Config URI, Build Config digest and Run invocation (ADR-04); it
   is the owning context to extend, but it does not implement this trigger and caller policy or signer relocation. Provenance `builder.id` comes from `GITHUB_WORKFLOW_REF`,
   which stays the caller's entry workflow (ADR-09). Development publication admission matches its workflow identity
   against that `builder.id` and would then diverge from the SAN. The migration must define `builder.id` as the
   Build Config URI and match the caller and signer identities separately, in the same change.
3. **An authored Environment migration.** The signer and caller identities become distinct, anchored
   Environment fields. They enter Environment and Plan identity but not logical Build identity. Generation
   relocates signers only when the admitted Environment selects that policy, and it refuses a policy that
   also admits the entry, any worker or any other workflow file.
4. **No silent dual acceptance.** Each Release remains bound to the identity that signed it. Consumers adopt
   the new identity by an explicit verification-policy change (ADR-16). Previously verified Releases keep
   their original policy, and no verifier widens a regex to accept both identities.
5. **Evidence before adoption.** A signed development Run must be verified under the new policy, including a
   negative check that a foreign caller's certificate is refused. Production adoption then needs its own
   recorded Run and qualification decision. Until then, the flat production producer and the inline-signer
   partition layout remain the only admitted forms.

Relocation would leave one Definition, one complete Plan, one logical Run and one Release. It changes only
who mints certificates, which is why it is a signer-identity decision rather than an execution-organization
decision. Selecting partitioned execution for the flat producer is a separate Environment decision that does
not move signers.

Every generated run script, including scripts inside composite actions, remains checked against GitHub's
21,000-character ceiling, conservatively measured as UTF-8 bytes, including explicit operator setup and
bootstrap commands. The generator also rejects a workflow file over 500,000 UTF-8 bytes before returning a
bundle or writing generated files; validation and bundle persistence enforce the same bound. The limit follows GitHub's
[500 KB workflow-file ceiling](https://docs.github.com/en/actions/reference/limits#workflow-file-size);
files that remain oversized fail closed instead of generating an unstartable workflow. Admission also
bounds expanded YAML parsing events to 50,000, counting repeated aliases and container start/end events
without materializing alias expansion. This follows the [public parser implementation](https://github.com/actions/runner/blob/796cc18ffaaafd5cea525d6231f5a8c93c11c603/src/Sdk/WorkflowParser/Conversion/YamlObjectReader.cs#L420),
not a permanent service contract. Maintained rendering tests reserve five percent headroom for both bounds.
Local rendering and expanded-graph validation do not establish provider execution of the composite layout.
Provider outage or failed local outcome storage can
still prevent finalization.

Finalizers are scheduled unconditionally and fail on failed/missing producers, failed restore, omitted required
artifacts, malformed or substituted observations/SBOMs, and wrong production predicates. The platform may prevent
the finalizer itself from starting; inspect provider status when no Run record exists (ADR-17).
For GitHub per-output publication, recovery retains one original unsuccessful provider job in the failed
closure description. Actual failure takes precedence over cancellation and skipped dependents. Within
each outcome, ancestors with that outcome precede their dependents, including through successful
intermediate jobs; independent roots use job-ID order because the provider result schema carries no
timestamps. Recovery logs and the finalizer's existing `provenance-missing` failure name that admitted job
and, for execution stages, its Plan-derived display label, directing
operators to its log for the original error. These descriptions cannot select an upstream error code or
authorize completion. Missing, legacy, malformed or foreign diagnostics retain the generic completeness
error; successful closure still requires every original job and exact restored evidence.

ADR-20's [object-store publication contract](0020-artifact-publication-and-target-configuration.md#s3-file-delivery-contract)
adds one ordinary required publish operation per configured destination after the original aggregate
verification. The existing hosted admission, protected Environment, allowed source/signing branch and
producer isolation remain required. The operation independently authenticates the whole-Plan source,
all output-local descriptors and original proofs, copies and fully verifies immutable objects, and records
the final content-bound transport inventory. Every destination operation is included in existing provider-job
completion accounting; failed, skipped, missing or indeterminate required publication prevents Run success.

The renderer passes the explicit protected role variable only to the required publisher; source, build and
ARC jobs receive no S3 session. Development Environments reject these destinations before work. Signing
jobs also request OIDC permission and may use the same protected Environment: generator placement alone
cannot prevent another trusted job from attempting role assumption. The operator must enforce the exact
repository, protected release Environment and default-branch role trust and GitHub protection policy in
ADR-20. Registry access for the publisher is read-only when the scoped `GITHUB_TOKEN` or a separate read
credential is selected; reusing a generic registry credential does not reduce its effective grants. The OIDC
token is exchanged synchronously for one bounded temporary session, without refresh workers or ambient
fallback. Secret values never enter a Plan, artifact, command argument or log. Consumers supply their own
read-only credentials and signer policy.

Immutable content keys and conditional writes permit independent Runs to share a prefix without a mutable
namespace coordinator or new delivery signature. Bounded SDK requests, sequential multipart calls, owned
response bodies and cleanup remain within the operation owner. No new self-exec supervisor or absolute
terminal-publication cutoff is introduced. Runner loss can leave immutable remote bytes; producer success
requires the completed required job, and consumers always authenticate the original closure independently.
Actual provider execution, downstream serving, boot and package installation remain separately recorded
acceptance, not a new generated provisioning or qualification workflow.

## Consequences

**Positive**
- Shared execution code removes parallel build implementations; independent observations and comparison still
  establish byte identity.
- Helper-owned isolation shares the local execution path across hosted providers.
- When self-hosting is selected, the tool itself is built from source and pinned and verified, so "trust nothing
  pre-built" extends to `nvkr-exec` without pretending every execution performed a bootstrap.
- Adapters are genuinely thin (topology and transport); a new engine is a small adapter.

**Negative / costs**
- A self-hosting bootstrap adds startup time and a bootstrap-toolchain dependency.
- The runner must be a static binary that runs in any toolchain image and needs no network during a build.
- Passing the runner, the node file, and inputs/outputs between jobs is the adapter's transport responsibility.
- Some nominal CI configurations cannot meet the capability contract without operator-provided network policy or
  artifact storage; emission correctly fails for those configurations.

**Neutral**
- The runner is a mode/subset of `nvkr`. Maintained hosted steps use `nvkr-exec factory github`; its utility-container
  child uses `factory execute-node` bound to the expected Plan digest. Producer execution is shared with local Runs. Qualified graph protocols retain the separate `exec-node` entry point.

## Alternatives considered

- **Engine-owned isolation per provider.** Rejected as the shared execution model because provider-specific network control duplicates the local launcher and can require bespoke executors.
- **Emitter renders the build command per node.** Rejected — byte-identity would be *asserted*, since rendered
  strings must match the local runner; that is the fragile parallel implementation this ADR avoids.
- **A fat runner image bundling every toolchain.** Rejected — loses per-component toolchain pinning and bloats the
  image; keep toolchains pinned per component and launched by the helper.

## De-risking spikes

1. **Helper isolation** — exercise the same local and hosted launch path with real pinned containers, network-egress probes, read-only inputs, UID ownership, cancellation and nested-runtime capability failures.
2. **Runner provenance** — prove both allowed origins: a self-hosted runner is reproduced as its own exact
   qualified subject and binds its actual bootstrap toolchain, while a preexisting runner binds its exact bytes
   and no bootstrap identity. Neither statement reproduces the producer output that the runner later executes.
3. **Transport/failure matrix** — for every engine, prove the runner, inputs, outputs, node receipts, and the
   ValidationVector reach their consumers, and that an intentionally omitted or corrupted item fails closed.

## Follow-ups

- **ADR-03:** owns the stable coded `engine-capability` failure used by this contract.
- **ADR-07:** the runner digest is a fail-closed builder-identity attribute in the builder profile.
- **ADR-19:** downstream deployment owns topology and placement; generated Run pipelines build and publish named outputs.

## Acceptance evidence

Current contract evidence in `pkg/nvkr/pipeline/execnode_test.go` and `pkg/nvkr/pipeline/results_test.go`
retains exact-node execution, explicit unqualified results and terminal receipt enforcement. Factory generation
and lifecycle tests cover GitHub semantic validation and fail-before-input/output rejection of retired engines.
The qualified renderers, their bundle/transport-plan models, and self-referential renderer tests are removed.
The shared archive transport, source receipts and local execution contracts remain. These tests do not establish
new provider execution or qualified acceptance.

Qualified external acceptance requires each implemented provider independently; adding another provider requires
the same evidence before its capability can be admitted:

1. schema/provider validation of the emitted document and a fixture run that transports the runner, fetched
   source, outputs, node receipts, and the ValidationVector through separate jobs or pods;
2. an egress probe proving the build node cannot connect while the fetch node can, plus assertions for read-only
   source, private output, sanitized environment, and absent ambient credentials;
3. corruption/omission tests at every transport edge and a failed-build test proving the terminal verifier still
   runs and reports every missing node;
4. negative capability fixtures proving emission itself fails when offline isolation, finalization, or actual
   stage-two observation cannot be supplied; and
5. an adversarial provider-receipt fixture proving a zero receipt, changed profile/node set, missing observation,
   or result from outside the selected build set cannot reach a qualified terminal report.
