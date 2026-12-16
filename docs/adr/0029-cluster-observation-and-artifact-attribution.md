# ADR-29 — Cluster observation and artifact attribution

- **Decision status:** Accepted (2026-11-14)
- **Comparison and operator command extension:** Accepted by njhensley (2026-12-09). Comparison library and operator command implemented and contract-tested; real-cluster acceptance pending.
- **Implementation maturity:** The captured-snapshot reader, bounded live read client, lifecycle-authenticated comparison, shared OCI classifier, per-placement identity-level requirement, private descriptive serialization and `nvkr observe` command are implemented and contract-tested. Text diagnostics explicitly show each observed digest or its unavailability; its kind remains unknown. A missing derived digest is recorded as a measurement gap without changing list coverage. Live read contract tests use fake TLS API servers only. There is no public wire schema or real-cluster acceptance. Further AICR inventory and agent integration remains proposed.
- **Acceptance-test maturity:** A kind acceptance harness exists in `scripts/test-observe-kind.sh` and `.github/workflows/observe-kind.yml` for live observation, private captured-snapshot import and a controlled image-digest change. It passed locally on kind (Podman provider) on 2026-12-16. It does not exercise authenticated Release comparison, and no CI pass is recorded yet.
- **Deciders:** njhensley
- **Index:** ADR-29 in the consolidated NVKR ADR set.
- **Relates to:** ADR-13 (build evidence), ADR-16/17 (observation ownership), ADR-18 §3
  (operator-host execution), ADR-19 (deployment mapping), ADR-27/28 (released tools).
- **Scope:** Gather cluster information and optionally correlate it with selected NVKR artifacts.
  Outputs are unsigned, descriptive diagnostics, lane none. Test execution, test verdicts, signing,
  publication, qualification and release gates are outside this decision.

## Context

A user needs to know what is deployed in a cluster: workloads, images, Helm releases, nodes, operating
systems and packages. When a build is selected, the user also wants to see which deployed items can be
connected to its artifacts and SBOMs, and where that connection cannot be established.

Collecting this information must be useful on its own. It must not require running a test suite or
supplying a build first.

## Decision

**Provide a scoped cluster observation, reuse AICR through Go APIs, and reuse NVKR's existing image
observation rules. Offer artifact comparison as a separate use of those facts.**

### 1. Keep facts and comparison separate

A **cluster observation** records discovered facts, their sources, collection interval and gaps.
An **artifact comparison** relates those facts to exact selected outputs and their evidence. It does
not change a Build identity, publisher SBOM or Release, or add another authored lifecycle object.

Report produced or acquired identity, installation attribution and measured runtime content as separate
claims. A matching version is useful information; it is not proof of matching artifact bytes.

| Information to gather | Limit on artifact comparison |
| --- | --- |
| Workloads, requested images, raw runtime imageIDs, node and platform | Share native-manifest classification in conformance; tags alone cannot establish identity. |
| Installed chart/release metadata | Exact archive identity also needs a deployment-owner installation record. |
| Node OS, kernel, runtime and boot metadata | These do not prove which disk image booted or its current file contents. |
| Installed package/binary metadata and supported file measurements | Exact content comparison needs subject-bound file evidence, not package versions alone. |

The maintained disk route records `nvkr:diskInspection=producer-guest`: producer-reported inventory before
shutdown, bound to the final QCOW2. This is not independent final-filesystem inspection or a published
installed-file baseline. ADR-13 retires strict out-of-band inspection; supported subject-bound package/file
evidence and installation records are still needed for stronger comparisons. Missing baselines do not prevent information gathering.

### 2. Reuse the existing owners

- **NVKR `observation`:** owns the live read client, observation records, request admission, frozen comparison
  scope, comparison outcomes/coverage and descriptive serialization. The implemented CLI delegates to this owner;
  the AICR adapter remains proposed. Its comparison
  profile is invocation settings, distinct from the public Verification Policy and not another lifecycle object.
- **NVKR `conformance`:** owns shared pure OCI identity classification, extracted from its current internal
  helpers. Observation reports each outcome and retains partial facts. Existing `validate` keeps its strict
  PodSpec reference, exact replicas, running/Ready state, IDs and restart checks in addition to identity checks.
  A matched runtime identity alone cannot satisfy that gate. Do not invoke `New`, `Produce` or a suite to collect facts.
- **AICR Go APIs:** use `pkg/inventory.Read` / `ReadReleases` for admitted installed-release reads,
  NVKR's own allowlisted projection of AICR's snapshot format for a captured local file (decoded by NVKR without
  importing AICR and contract-tested against a named collector output), and `Client.CollectSnapshot` only for
  separately admitted agent collection. Do not introduce an AICR CLI subprocess or duplicate AICR's non-image
  collectors. The bounded live read client below is the only NVKR-owned Kubernetes reader.
- **Deployment owners:** may supply pinned deployment declarations and installation/boot records as
  comparison inputs. These describe intended installation, not current state. They do not enter catalog
  locks or Build identity. NVKR consumes existing lifecycle receipts for any authenticated build baseline.

The implemented comparison owner accepts only an authenticated Release baseline issued through the
`lifecycle` verification boundary. It makes an immutable projection bound to the selected outputs and
their authenticated identities. A caller-set authentication flag, raw path, SBOM or reporter digest
cannot supply that authority. Invalid or unauthenticated baselines fail admission before collection.

AICR Go-library imports need the contribution-policy exception and pinned dependency/license/security
review described in the [design](../cluster-observation-and-artifact-attribution.md#go-api-integration).
That admission decision remains open. If it cannot be admitted, revisit this decision with owners; there is no silent CLI or copied-code fallback.

Standalone observation runs on the operator host under ADR-18 §3, using bounded in-process Kubernetes reads.
It needs no product/tools Release or disposable-cluster acknowledgement. Conformance retains its held-kubectl execution route unchanged.
Both require explicit target/TLS admission, bounded I/O and owned resource cleanup. In-process reads do not
inherit conformance's restricted subprocess environment; §4 defines their separate transport controls.
No generated-CI observation lane is admitted.
This read-only extension is implemented and contract-tested with no real-cluster acceptance.
It makes no filesystem, network or privilege sandbox claim.

Live reads of the kube-system namespace, Nodes and scoped Pods use an NVKR-owned client in `observation`.
It is built on `k8s.io/client-go` `rest` with NVKR's own `http.Client` and transport. It disables proxies,
trusts only the embedded CA, refuses redirects, uses only admitted credentials, and is never cached.
It sets both content and accept types to `application/json` and uses an explicit no-op backoff on every request.
It sends only GET requests whose method, path and query match an allowlist, so watch is refused. It enforces
byte, time and request budgets, and the request budget counts every transport-level attempt, including client-go retries.
AICR's `GetKubeClientWithConfig` and image collector are not used for these reads, for the reasons under
Alternatives considered, and AICR's client owner stays with the later inventory and agent routes under §4.

The live client imports only client-go `rest` and `util/flowcontrol` and the `k8s.io/api` core types, not the typed
clientset or AICR client packages. The response byte budget `MaxBytes` counts body bytes. The transport bounds
response headers separately with a fixed 64 KiB ceiling. The ADR-29 decider admits client-go because it is the
standard Kubernetes client library and is licensed under Apache-2.0. AICR also uses it. This admission does not
depend on the open decision on AICR Go-library imports. The pull request that implements the client adds client-go
at v0.37.3 and raises `k8s.io/api` and `k8s.io/apimachinery` to v0.37.3, matching
[AICR main at commit `5cd8d85f94ef0376a965f3d2b6e5fc3ece2382fe`](https://github.com/NVIDIA/aicr/blob/5cd8d85f94ef0376a965f3d2b6e5fc3ece2382fe/go.mod#L50-L53).
The [AICR revision used for the design's API links](https://github.com/NVIDIA/aicr/blob/935e0746dc54da890a23c1ecca998244b3a25de7/go.mod#L48-L51)
pins these three modules at v0.37.1. The pull request records the pin, license and security review.

As a proposed defensive allocation bound, each live list page admits at most 1,025 items, independently
of the requested page size (which Kubernetes may ignore). One item beyond the shared 1,024-container
projection limit lets row-budget failures retain preceding rows from the same page.
The standard JSON decoder counts items before full Kubernetes objects are allocated; exceeding the bound
fails the page with the same proposed non-retryable budget code as the other collection limits.
The body-byte ceiling separately bounds the bytes of an individual item.

### 3. Make collection scope and gaps visible

The release CLI may link client-go `rest` for observation. The cloud SDK stays excluded;
`golang.org/x/oauth2` may enter the release CLI only through client-go, including oauth2's own
internal imports. This is a dependency boundary, not permission to use ambient credentials.
ADR-31 §5 keeps the separate cloud publication helper outside this boundary.

The implemented comparison admits and freezes selected outputs, placements and counts, platform constraints,
non-applicable declarations, expected cluster UID and required collection scope before collection. Invalid
admission makes no collector calls. An imported snapshot is compared against independently frozen requirements,
not requirements chosen from its successful rows. Record the scope and available resourceVersion for each list, observed object/node identities,
denied reads, missing data and exclusions. Do not shrink scope after a failed read.

A live capture with a denied, missing, over-budget or interrupted read fails with its facts retained and
incomplete coverage, never an empty or complete result. Coverage is unavailable when no Pod list page
was read, including after a spent budget. A page contributes coverage only if it is a valid empty page
or at least one Pod on it passed the frozen selector and was successfully projected, or retained a
projected row before a later projection failure; decoded-page
metadata still records pages whose Pods were rejected. Under ADR-03, an interrupted read uses `unavailable`
for a 5xx, dial or EOF failure and `timeout` for a deadline, cancellation or exhausted time budget.
The implementation uses `CodeObservationDenied` (`NVKR-E-OBSERVATION-DENIED`, exit 57) for denied reads,
`CodeObservationNotFound` (`NVKR-E-OBSERVATION-NOT-FOUND`, exit 58) for missing reads, and
`CodeObservationBudgetExceeded` (`NVKR-E-OBSERVATION-BUDGET-EXCEEDED`, exit 59) for exhausted
byte, request, page or projection budgets. All three are non-retryable and retain partial facts.
These implemented mappings are separate from the pending ADR-03 policy ratification below.
When a capture has several causes, a non-retryable cause decides the code over `unavailable` or `timeout`,
because ADR-03 lets a gate retry only
the retryable class.
Valid imported captures return successfully with reporter-asserted coverage gaps, as the reader does.

Imported coverage requires a recorded capture scope independent of successful rows: captured namespaces,
the Pod selector (including an explicit all-Pod selection), and completed list evidence for each frozen
requirement. Capture metadata distinguishes an omitted Pod selector from an explicitly recorded empty
all-Pod selector; non-empty selectors record their own presence. The live reader records its selector
selection explicitly. A `complete` label or an observed row cannot establish that scope; a namespace with
no matching workload leaves no row. Without recorded scope, required coverage stays unknown and comparisons stay
unverified for coverage. Such an import cannot establish per-requirement absence or an overall match,
even when every selected output is explicitly non-applicable. Retain the reporter's coverage label and
available rows as descriptive facts.

The AICR `workload-images` format reviewed at commit `0864b54b73af` records coverage and image rows,
but no captured namespace or selector scope. `LoadSnapshotFile` therefore leaves capture metadata unset.
Adding reporter-asserted scope through a reviewed projection extension or an explicit import input is a
**proposed follow-up**, not an implemented import capability. Any future scope input must be checked
against every frozen requirement; it remains reporter-asserted rather than authenticated coverage.

An actual request or byte budget refusal takes precedence over cancellation. Merely using the final
request slot does not exhaust the budget for that response: a denied or missing response keeps its
specific code even if its body read is interrupted. An interrupted response or retry wait without a
budget refusal keeps the HTTP refusal or timeout code. A refused subsequent attempt retains the budget
failure and limited coverage when workload coverage is available. The transport's header-limit error is classified as
retryable `unavailable`, like other untyped connection failures; the owned body-budget failure is
non-retryable. No classification relies on matching the text of a transport error.

Use one comparison vocabulary: **matched**, **mismatched**, **not observed**, **unverified**, and
**explicitly non-applicable**. The comparison profile declares non-applicability. An overall match requires every required
item to match with complete required coverage from the live collector. When all outputs are explicitly
non-applicable and no expected cluster UID is supplied, a complete live capture reports explicitly
non-applicable overall; no comparison was required. Unsupported or ambiguous comparisons stay unverified.
Unknown joins remain unknown; unexpected software stays visible.

Evaluate coverage for each frozen requirement against its list scope, node identities, omissions and gaps.
Only a successful relevant read establishing absence supports `not observed`; failed or unknown coverage is
`unverified`. Counts are distinct, unambiguously joined Pod UIDs per placement. Multiple selected containers
in one Pod retain their individual image comparisons but contribute only one replica.
Evaluate each placement independently: overlapping joins are ambiguous,
and surplus at one placement cannot satisfy another. Duplicate container-instance keys, a Pod UID
associated with different names or namespaces, a Pod name associated with conflicting UIDs, missing
Pod UIDs, overlapping placements and unknown or conflicting selector facts are implemented ambiguity
causes. Ambiguous rows remain visible and do not count as replicas. Explicit selector facts take precedence
over capture-scope fallback; contradictory facts stay unknown regardless of repetition or order. A false
selector fact contradicting the same recorded capture selector is also unknown, never proof of exclusion.
Account for each selected output as mapped, explicitly non-applicable or unverified. A missing required node
is incomplete coverage. For live collector evidence, a mismatched independently supplied cluster UID makes
the overall outcome mismatched; a missing required UID is unverified. Retain an observed UID even when
an explicit target restriction stops collection before Nodes or Pods are read.

Keep index, native-manifest and config digests distinct. An authenticated selected index supplies the
expected child for the node platform. A matching runtime index ID supports index-level identity, not an
independent measurement of that child. A requested index reference alone proves no running identity;
an established different native child or manifest is mismatched. A platform constraint cannot replace the
observed node platform; a conflicting constraint is mismatched, while a missing node platform or authenticated
child is unverified. Unsupported or ambiguous runtime IDs stay unverified.

Each placement may require `native-manifest` identity before collection. An index-level observation then
remains unverified, while an established wrong child remains mismatched. An empty requirement or `index`
accepts either a supported index or native-manifest match. The requirement is retained in the diagnostic;
it does not change the strict conformance gate or establish a public wire schema.

Live image rows and imported AICR snapshot rows have the same meaning: the requested reference, the raw runtime imageID,
the digest derived from that imageID alone, and the row's gaps. When a container has no observed runtime image ID,
because it has not started, is pulling, or has an ambiguous status, a live or imported snapshot records one
`runtime-identity-unavailable` gap if any row has a status other than `observed`. A row with an observed imageID
but no derived digest adds a `runtime-digest-unavailable` gap. Each row keeps its status. These gaps
do not fail the capture or import, and they do not change coverage, so a live capture whose reads all succeeded
stays complete. Both set `Digest` only from a `name@digest` imageID after stripping a recognized scheme, if
present: no scheme, `docker-pullable://`, `containerd://`, `cri-o://`, or `docker://`. A bare digest, with or without a scheme, is recorded
as the runtime's local config ID and leaves `Digest` empty. The digest kind is recorded as unknown when it
cannot be established. Live reads do not read registries, so their digest kind stays unknown. For the implemented observation comparison, admit only
named `repository@digest` with no scheme or `docker-pullable://`, matching the unchanged conformance
`validate` admission. Other parsed forms remain facts but are unverified for comparison. A named digest of
unknown kind that cannot be identified against authenticated known manifests or indexes is unverified.

Observation coverage and artifact matching are different results. Scope, listed objects, absence of
extras and timestamps remain observation-source claims. A reporter-supplied digest or pass value carries
no authority. Record the observed kube-system namespace UID and caller-selected target when available; missing imported
identity/time stays unknown. Compare an expected UID only when independently supplied. Local collection times are not authenticated freshness or replay proof.
For the implemented comparison, `reporter-asserted` identifies source, not coverage proof. An import with
undocumented or unknown required scope is unverified, never `not observed` or overall matched. A documented
import that covers every frozen requirement and has no relevant gaps may report per-requirement matches
with `reporter-asserted` provenance prominently displayed, but stays unverified for target identity and
is never an overall match. Only the live collector sets the private in-process provenance marker;
exported `Live`, `Capture`, assertion strings and serialized projections cannot supply it. A caller-supplied
UID remains descriptive and cannot establish a target match. The file import projection carries no target
UID field; extending it is a proposed follow-up. Per-requirement results remain descriptive claims relative
to the reporter, not authenticated capture or freshness. Confirmed artifact mismatches remain mismatched
overall even without live provenance.

### 4. Admit access before collection

All live collection runs without signing/publication credentials and requires an explicit target and the
existing self-contained kubeconfig profile: one exact context, HTTPS with embedded CA, and one embedded
token or certificate/key pair. Live reads and conformance share that profile through one internal owner.
The live client receives the opaque admission and projects its retained connection fields; nil and
zero admissions are refused. Conformance retains its admitted-byte route. Neither rereads a caller path,
and live reads require its digest pin. Reject ambient fallback, exec/auth-provider plugins, external files and insecure
TLS before client creation. An admitted AICR route passes AICR a fresh owner-only captured path for each admission. Its client cache is
path-keyed and retains credential-bearing client configuration until process exit. That cached API is
limited to one-shot CLI processes with one target admission; deleting its file does not erase the cache.
Long-lived SDK collection requires an upstream uncached/config-taking or bounded, evicting client owner
and remains closed until its lifecycle is admitted. Existing exec-based EKS/GKE configurations need a separately reviewed profile.

The in-process transport must disable ambient proxy use explicitly, reject proxy environment variables and
kubeconfig proxy URLs, reject `KUBE_CLIENT_BACKOFF_*` and `KUBE_FEATURE_*` environment variables before
client creation, reject redirects, bound response bytes, pagination, total requests and deadlines,
and capture warnings through a bounded request-owned handler without raw stderr output. Run without a
client-side rate limiter so client-go's throttling log cannot emit full request URLs to process stderr.
These controls are ADR-29 requirements, not protections inherited from ADR-18.
The NVKR live client enforces them itself.
AICR routes need upstream configuration or client injection before reads, and an API that cannot enforce them fails admission. Do not mutate global environment,
transport or warning handlers. No signing/publication credentials are admitted to this route.
Live reads refuse to start when signing, publication or the generated qualify step's credentials are present in the environment.
The current live-admission mapping uses `engine-capability` for these ambient credentials, proxy and
Kubernetes overrides: this process cannot provide the required isolated read capability. It also refuses
an effective global logger that defeats request-local log suppression, before collecting private API data;
the embedding host must enable contextual logging or use a discard logger. The library never changes
global logging settings. These admission refusals differ from the implemented non-retryable read-failure
mappings in §3; ADR-03 policy ratification remains open below.
Server URLs with userinfo, query or fragment components are refused before client construction; safe path
prefixes remain supported. After client construction, the collection deadline is checked again before
capture metadata or the caller's clock is used.
Default reads are bounded get/list operations. Watch, Secret reads, exec, attach, port-forward and proxy are not admitted by default.
Record the resources and verbs used. Current AICR inventory APIs can read Secrets across namespaces,
including Argo destination resolution; they need separately admitted access or an upstream bounded API.

Agent/host collection is a separate capability. Require an
explicit namespace and node selection, digest-pinned image, limits, tolerations and service-account/RBAC mode, with
privilege off unless separately admitted. AICR host measurements require node-root privileges, hostPID/network/IPC,
privileged/root execution, capabilities and host mounts. Restricted agents contribute Kubernetes measurements only;
container-local OS/SystemD readings cannot stand for node-host facts. API NodeInfo remains useful without host access.
Existing-account mode requires expected UID checks and credentials unable to create ServiceAccounts or RBAC, or an upstream
existing-only/expected-UID capability; a precheck alone cannot prevent AICR's missing-account fallback. Verify mode
and absence of unexpected run-owned RBAC afterwards. Cleanup must be enabled and independently confirmed for owned
resources; AICR currently logs cleanup errors without failing the call. Until those boundaries are implemented
and exercised, the route fails with `engine-capability` before work. Current `CollectSnapshot` also writes agent
logs directly to process stderr; enabling it requires request-scoped upstream log control or reviewed containment,
not process-global stderr redirection. Do not delete preexisting shared RBAC.

Admit captured-snapshot loading only for a bounded, once-captured local file, not a URL or ConfigMap. Mark imported facts
as reporter-asserted. Keep observations private. Parse bounded raw bytes transiently and retain only a reviewed
field-allowlisted projection, its projection description and, where permitted, original byte digest/length.
Do not retain raw snapshots, Secret payloads, credentials, kubeconfigs, token-bearing values or provider logs.
AICR can include ClusterPolicy environment/proxy/repository values; exclude these and unknown fields before
logging, export or durable capture. The projection is not a byte-exact raw snapshot. Sharing requires a separate field projection.

The implemented and contract-tested operator-host command is `nvkr observe`. It accepts either an explicit pinned live kubeconfig
and scope or a local `--snapshot`; collection alone needs no Release. `--release` requires `--profile`,
and `--profile` requires `--release`. The profile supplies the mapping and frozen requirements; a
mapping-free Release cross-check is deferred. The private descriptive output is text (default)
or JSON, to stdout or an `observation`-owned private directory with mode `0700` and files mode `0600`.
It shows source, scope, coverage, gaps, exact selected artifact and digest domain, and separate installation
and runtime measurement claims. It excludes raw snapshots, kubeconfigs, credentials, raw Pod and Secret payloads,
ClusterPolicy environment/proxy/repository fields and raw API warning text. A completed diagnostic exits
zero even for mismatched or unverified outcomes; admission or collection failure returns its coded nonzero
status, retaining permitted partial facts and gaps on collection failure. This is not a public wire or trust
protocol, signed report, release gate or qualification result.

Before cosign preflight or Release authentication, admit the destination without creating it, load
the local snapshot and profile when selected, and admit and retain the live kubeconfig and TLS fields
when selected. Collection uses that retained target rather than reopening the input path. Profile
requirements that depend on Release membership are admitted after authentication. Destination creation
repeats the path, parent and no-replace checks to reject changes since initial admission.
The final stdout write is synchronous and cannot be interrupted by the timeout if the reader stops reading.

### Comparison evidence reconciliation

| Evidence | Status |
| --- | --- |
| Frozen placement identity level, index and native-child outcomes, and conformance regression cases | Contract tests; no cluster acceptance implied. |
| Controlled image change on a real cluster with an authenticated baseline and retained private reports | Not recorded; operational acceptance remains pending. |
| Profile spelling and diagnostic representation | Implementation subject to review; no stable public wire schema is established. |

## Consequences

Users can obtain useful cluster information even when image lineage, package measurements or a build
baseline are unavailable. Missing access and unsupported collectors remain visible instead of becoming a
complete match. AICR does not currently supply every measurement required for all four artifact classes.

[ADR-28](0028-multi-platform-executable-indexes.md) delivery needs explicit consumption handling: image
volumes need an OCI native-child/mount observer, copied or repackaged contents need downstream lineage, and
extracted executables use file comparison. Container imageID checks cannot cover these modes automatically.

## Alternatives considered

- **Build another collector framework or snapshot format:** duplicates AICR's snapshot and non-image collectors
  and NVKR observation owners. The bounded live read client in §2 is not such a framework.
- **Use AICR's client and image collector for live reads:** the collector lists Pods in all namespaces, keeps at
  most 256 rows and logs through the global `slog`. The client is a path-keyed cache with ambient fallback and
  no transport hooks. Neither can enforce the §4 transport controls.
- **Compare version labels only:** useful inventory, insufficient artifact identity.
- **Run conformance to gather cluster facts:** unnecessarily couples information gathering to tests and mutations.
- **Held pinned AICR executable (ADR-27/28):** useful for build producers, but adds a subprocess/tool-acquisition
  and serialization boundary to this typed Go integration. Not selected for observation; reconsider explicitly if dependency admission fails.
- **Adapt AICR source:** the contribution-policy route, and the one taken for the captured-snapshot reader. NVKR
  decodes its own allowlisted projection of AICR's snapshot format, contract-tested against a named collector
  output, without an import exception for the reader. An import exception is still requested for `inventory.Read`
  and `CollectSnapshot`. Copied helpers carry the AICR commit they were checked against.
- **Put deployment mapping in Definition:** violates ADR-19's downstream ownership boundary.

## Follow-ups

The [feature design](../cluster-observation-and-artifact-attribution.md) records source/API references,
collection modes, comparison prerequisites, examples and acceptance. Implementation must select and review
the actual dependency versions for the remaining AICR integration. The comparison library is implemented
through the `lifecycle` receipt API, shared OCI classifier, bounded live reader and static kubeconfig
admission owner. The operator command is implemented and contract-tested with no real-cluster acceptance.
Non-OCI installation joins remain proposed, not implemented.
No signed observation protocol or new qualification capability is admitted here.

## Open questions

1. **ADR-03 ratification of read-failure codes.** The implementation maps denied, missing and over-budget
   live reads to `CodeObservationDenied` (exit 57), `CodeObservationNotFound` (exit 58) and
   `CodeObservationBudgetExceeded` (exit 59), respectively. These codes are non-retryable. Ratification
   of these policy choices in ADR-03 remains open; the current implementation mapping is established.
