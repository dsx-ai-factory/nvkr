# Cluster observation and artifact attribution

**Status:** `nvkr observe`, snapshot import, bounded live reads, lifecycle-authenticated comparison and private descriptive serialization are implemented and contract-tested. The comparison and operator command extension was accepted by njhensley (2026-12-09). Kind acceptance of scoped live reads is recorded; acceptance on a real selected target remains pending. Further AICR integration and non-OCI installation joins remain proposed.

**Updated:** 2026-12-09

[ADR-29](adr/0029-cluster-observation-and-artifact-attribution.md) owns the decision. This design covers
information gathering, Go API integration, descriptive comparison rules, examples and delivery prerequisites.
It describes the implemented `nvkr observe` command and private descriptive text and JSON output. It defines no public wire or trust
protocol, digest family or approved AICR dependency version.

## User outcome

Show what is deployed in an existing cluster, where each fact came from and what could not be read.
Optionally compare the observation with selected NVKR artifacts and their SBOMs. A build baseline is not
required to collect information.

The scope is unsigned, descriptive diagnostics, lane none. Test execution, test-result interpretation,
signed runtime evidence, public/TestGrid publication, qualification and release-gate acceptance are separate
work. This design does not add a verdict parser, signer role or consumer trust protocol.

## Records and workflow

1. Admit an explicit kubeconfig, target, namespace/selector scope, required measurements and resource/time
   limits. If comparison is requested, authenticate the Release through `lifecycle`, then admit and freeze
   selected outputs, placements and counts, platform constraints, non-applicable declarations, expected
   cluster UID, mapping, profile and required collection scope before collection. Invalid admission makes
   zero collector calls. These settings are distinct from the public Verification Policy used to authenticate
   the baseline. For an import, compare independently frozen requirements to its documented capture scope.
2. Gather bounded API observations and any separately admitted installation or host records. Preserve
   raw runtime imageIDs and their digest kind; do not reduce them to names/tags. Record each request's
   scope, available resourceVersion, start/end time, objects/nodes and failed or omitted reads.
3. Produce a **cluster observation** containing facts and coverage only. It may be useful and complete
   for its requested information scope without proving artifact identity.
4. If requested, produce an **artifact comparison** from those facts and the exact selected baseline.
   The comparison owner accepts a `lifecycle`-issued authenticated Release receipt through its verification
   boundary and makes an immutable projection of its selection. A caller-set authentication flag, path,
   decoded SBOM, reporter digest or pass value is not a receipt. An invalid or unauthenticated baseline
   fails admission before collection.
5. Display or privately export the observation and optional comparison, with sources and limits. Do not
   rewrite the publisher SBOM, a Build identity or a Release.

Deployment owners supply expected output-to-deployment mappings and applicable installation/boot records.
Their pinned declarations describe intent, not observed state. The [pin-set import](nvke-pin-set-usage.md)
may supply a read-only cross-check of existing build inputs; do not extend its catalog/lock data with
runtime topology or placement. Distinguish deployed outputs, contained libraries, build-only tools and
unused platforms; not every SBOM component is a separate workload. These remain downstream comparison inputs under
[ADR-19](adr/0019-clusterdefinition-and-provisioning-adapter-boundary.md).

## Go API integration

Contribution policy directs reuse of AICR patterns through source adaptation unless an ADR admits the import.
The proposed AICR Go libraries sit behind an NVKR adapter, not a second user-facing CLI. Direct AICR imports
still need an explicit reviewed exception, permitted licenses and provenance/compatibility/security checks.
The decision on those imports remains open. If admission fails, revisit the decision with owners. Do not
silently substitute a CLI or copied collectors. Pin and review the actual module revision and linked dependency
closure before implementation. Pin agent images separately by digest. ADR-29 admits client-go independently
of the AICR import decision. The implementing pull request adds it at v0.37.3 and raises `k8s.io/api` and
`k8s.io/apimachinery` to v0.37.3. No module or executable pin is added by ADR-29 itself.

| Source | Reuse and required work |
| --- | --- |
| Existing NVKR OCI rules | `pkg/nvkr/conformance/deployment.go` owns native-child selection and runtime-reference interpretation inside a strict execution gate. Extract shared pure identity classification there. Preserve all existing validate checks; do not call its `New`/`Produce` route or claim it already exposes an observation API. |
| Live Kubernetes reads | NVKR's client-go `rest` client at v0.37.3, admitted by ADR-29 and added by the implementing pull request, owns bounded kube-system namespace, Node and scoped Pod reads under ADR-29's transport controls. |
| AICR installed inventory | [Read](https://github.com/NVIDIA/aicr/blob/935e0746dc54da890a23c1ecca998244b3a25de7/pkg/inventory/read.go) / [ReadReleases](https://github.com/NVIDIA/aicr/blob/935e0746dc54da890a23c1ecca998244b3a25de7/pkg/inventory/releases.go) supply scoped component/release metadata. Current reads can require cluster-wide Secret access; see admission below. They do not prove original archive bytes. |
| Captured AICR input | `pkg/nvkr/observation.LoadSnapshotFile` decodes a bounded local capture into NVKR's own allowlisted projection without importing AICR. Read source bytes once, then retain only the permitted projection and original byte digest/length. Reject URL and ConfigMap inputs. |
| Opt-in AICR agent | [Client.CollectSnapshot](https://github.com/NVIDIA/aicr/blob/935e0746dc54da890a23c1ecca998244b3a25de7/pkg/client/v1/aicr.go#L2233) deploys a Job. Project permitted facts, target/node identities and gaps; do not persist `Snapshot.Raw`. Its hard-coded agent-log streaming to process stderr needs upstream request-scoped log control or reviewed containment before admission. Success proves neither complete collection nor cleanup. |
| Missing host/package information | The inspected AICR OS collector supplies OS/kernel configuration, not a complete installed-package or payload inventory. Select a reviewed upstream provider/extension before offering that capability. Do not claim a general node inventory from one agent's host facts. |

AICR inventory matching needs caller-supplied component/deployer scope; it is not automatic discovery of
every unrelated chart. Missing whole-scope discovery must remain a coverage gap until an admitted API
or provider supplies it.

The implemented operator-host route uses bounded in-process Kubernetes reads through the NVKR-owned client-go
`rest` client that [ADR-29 §2](adr/0029-cluster-observation-and-artifact-attribution.md#2-reuse-the-existing-owners)
defines, not AICR's [GetKubeClientWithConfig](https://github.com/NVIDIA/aicr/blob/935e0746dc54da890a23c1ecca998244b3a25de7/pkg/k8s/client/client.go#L339)
or its image collector. That AICR owner stays with the later inventory and agent routes. It needs GET of the kube-system namespace identity, LIST nodes and scoped
LIST Pods. This route extends ADR-18 §3's operator-host model with bounded context, resources and
owned resource cleanup. Its in-process transport does not inherit conformance's restricted subprocess
environment; the access section defines the separate ADR-29 controls. It has
no generated-CI lane, product/tools Release, suite inputs or disposable-cluster acknowledgement. Existing
conformance keeps its held-kubectl transport and its own full admission.
This implemented read-only extension of ADR-18's host model has no real-cluster acceptance; it supplies no filesystem, network or privilege sandbox.

Share pure native-child/digest interpretation in conformance, rather than a second OCI join in the adapter.
For observation, keep a tagged PodSpec as requested-reference metadata; identity comes from a supported raw
runtime imageID and authenticated native platform child. An established wrong native manifest is mismatched; an unsupported
digest kind is unverified; a missing required replica after a successful read is not observed. Failed reads
remain gaps. Preserve other items and partial facts. Existing `validate` additionally requires its exact
PodSpec reference, replica count, running/Ready state, IDs and restart checks; a matched identity cannot relax it.

Keep index, native-manifest and config digests distinct. Resolve the selected authenticated index to the
expected native child for the node platform. A requested reference naming that index is a matching request,
not proof of running bytes. If the supported runtime imageID names the same authenticated index, report
matched index-level identity and the expected child, without claiming independent native-child measurement.
A different observed native child is mismatched even when the requested index matches. A config digest
cannot substitute for either identity; unsupported or ambiguous forms remain unverified.

Fact parsing extracts a named digest from imageIDs with no scheme or with `docker-pullable://`,
`containerd://`, `cri-o://` or `docker://`; a bare digest is a local config ID and leaves `Digest` empty.
The implemented observation comparison admits only named references with no scheme or `docker-pullable://`,
as does unchanged `validate`. Other forms remain facts, not comparable identity. A named digest whose kind
cannot be established from authenticated known manifests or indexes is unverified. An expected platform is
a constraint on the observed node platform, never a substitute for it. A conflict is mismatched; a missing
node platform or authenticated child is unverified.

## Access, collection and privacy

Every live route runs without signing/publication credentials. Reuse the existing static kubeconfig admission
profile: one exact context, HTTPS with embedded CA and one embedded token or certificate/key pair. Conformance
and observation share it through one internal owner, and live reads require the kubeconfig digest pin. Reject
ambient lookup, exec/auth-provider plugins, external credential files and insecure TLS before client creation.
For AICR routes, pass the admitted capture to AICR at a fresh 0600 path in a private 0700 directory for each admission. Its
client cache is path-keyed and unbounded, and retains the credential-bearing `rest.Config` after the file
is removed. Never rewrite/reuse that path for another target. Restrict this cached entry point to one-shot
CLI processes with one target admission. Join calls before removing owned credential files; residual cached
credentials live until process exit, so file removal is not memory erasure. Long-lived SDK live collection
requires an upstream uncached/config-taking or bounded, evicting client owner with an admitted credential
and transport lifetime. It is not enabled by this path workaround. Imported-file processing does not need
that live client. Exec-based EKS/GKE configurations require a separately reviewed profile; none is admitted here.

The in-process transport has explicit ADR-29 requirements rather than an inherited restricted environment:

- Use direct connections with an explicitly disabled transport proxy. Reject nonempty `HTTP_PROXY`,
  `HTTPS_PROXY`, `ALL_PROXY`, `NO_PROXY` and their lowercase forms, and kubeconfig proxy URLs before
  client construction. An explicit proxy needs separate admission; Kubernetes API proxy verbs remain excluded.
- Reject redirects. Freeze positive per-response byte, page/item, total-request and time budgets before
  reads, including error bodies and list pagination. Stream under those limits and close every response.
- Use a bounded request-owned warning handler that projects permitted diagnostics before retention. Never
  emit raw API warning text to process stderr or install a process-global handler.

The NVKR live client enforces these controls itself. The named AICR APIs do not, so require upstream
configuration or client injection before enabling each AICR read route, including inventory calls.
Reject an interface that cannot enforce the profile before network work; do not change process-global
environment or transport state around a library call. All live routes run without signing/publication credentials.
Live collection requires bounded get/list permissions for declared resources.
No ambient credential fallback, exec, attach, port-forward, proxy, Secret read or watch is enabled by default.
Record the actual verbs and scopes used. Unsupported requested capabilities fail with `engine-capability`
before collection or output. Admitted reads can still fail; retain their partial facts and coded failure
with incomplete coverage instead of presenting successful complete collection.

Current AICR Helm reads list Secrets across all namespaces; its ConfigMap and Argo Application reads are
also cluster-wide. Argo named-destination resolution can read cluster Secrets. Namespace-scoped Roles cannot
turn these current calls into namespace-scoped reads. Require separately admitted read scope, including
any Secret access, or an upstream namespace-aware API. Otherwise chart inventory is unavailable. Persist
only permitted decoded metadata/digests, not raw Secret objects or credential-bearing release values.

Agent/host collection is opt-in and separate from signing/publication credentials. Admission requires an
explicit target, kubeconfig, namespace and node selection, digest-pinned image, positive limits, explicit tolerations and a
service-account mode. Privilege is off unless separately admitted. An existing service account must match the
expected UID before and after collection and remain in existing-account mode, with no unexpected run-owned RBAC.
Current AICR treats a missing named account as a prefix for managed creation. Prevent that fallback with credentials
unable to create ServiceAccounts or RBAC, or require an upstream existing-only/expected-UID capability before enabling the mode.
Pre/post checks alone only detect a deletion race with broad credentials. Managed mode needs separate explicit
grants. Record UID-bound ownership of created resources; preserve shared resources.

At the inspected AICR revision, host filesystem/SystemD measurements require hostPID, hostNetwork, hostIPC,
root/privileged execution, `SYS_ADMIN`/`SYS_CHROOT` and host mounts. Restricted mode lacks those mounts;
its container-local OS readings must not be reported as node-host facts. Retain only Kubernetes readings in
that mode, mark host measurements not collected, and keep API NodeInfo clearly identified as an API source.

Require `Cleanup=true`, bounded stop/join and confirmation that all run-owned resources are gone, including
Jobs, RBAC and staging ConfigMaps. Preserve caller-owned output ConfigMaps and shared service accounts. AICR currently
logs cleanup errors while returning success. Its flag alone cannot establish cleanup: require an upstream
surfaced result or independent UID-bound verification before declaring complete collection. Until the
route is implemented and exercised with these controls, it remains unavailable before resource creation.
The pinned [agent collector](https://github.com/NVIDIA/aicr/blob/935e0746dc54da890a23c1ecca998244b3a25de7/pkg/snapshotter/agent.go#L362)
streams normal and failed-Job logs directly to process stderr. Require an upstream request-scoped writer or
suppression control, or reviewed containment, before enabling it. Do not redirect process-global stderr.

Imported AICR snapshots are reporter-asserted inputs, not fresh cluster measurements. The current
snapshot projection carries no target UID field; collection times are retained when present, and
unavailable identity or time stays unknown and separately supplied as reporter-asserted metadata.
Do not invent missing fields or perform live reads during local import. Live collection records
the observed kube-system namespace UID, caller-selected context and interval. Any expected UID
must come from the caller independently of the capture. Object inventory, absence of extras and
local timestamps are observation-source claims, not proof against a dishonest reporter, compromised
API/server or replay. Reporter-asserted provenance is separate from coverage: undocumented or
unknown required capture scope cannot yield `not observed` or an overall match. An imported
snapshot remains unverified for target identity and cannot produce an overall match, even when an SDK
caller supplies scope, a UID or live-looking metadata. Only the live collector issues the private provenance
marker, which serialization does not retain. Confirmed artifact mismatches remain mismatched overall.
Placement counts use distinct Pod UIDs, so multiple containers in one Pod cannot supply extra replicas.
A complete live capture with only non-applicable outputs and no expected UID reports explicitly
non-applicable overall. Extending
the reviewed projection with a target UID field is a proposed follow-up. A documented import
covering every frozen requirement without relevant gaps may report per-requirement matches with
`reporter-asserted` prominently displayed. This is a descriptive claim relative to the reporter, not authenticated
freshness.

Keep observations private. Parse bounded raw bytes transiently with NVKR's reader, then retain a reviewed
field-allowlisted projection, its projection/version description and, where permitted, the original byte
digest/length. Do not copy or durably retain raw snapshots. AICR's
[ClusterPolicy collector](https://github.com/NVIDIA/aicr/blob/935e0746dc54da890a23c1ecca998244b3a25de7/pkg/collector/k8s/policy.go#L120)
copies whole specs, including environment arrays, proxy and repository values that may carry credentials.
Exclude these and unknown fields before logging, export or durable capture; the projection is not byte-identical
to the raw snapshot. Never retain credentials, kubeconfigs, raw Secret/Pod payloads or provider/agent logs.
Permitted Secret reads stay transient inside the library. Sharing needs a separate field projection excluding
private endpoints/server identifiers and recording withheld fields. No public publication or freshness protocol is added.

## What can be compared?

| Class | Facts that remain useful without identity proof | Prerequisite for an exact artifact connection |
| --- | --- | --- |
| OCI workload image | Requested reference, raw imageID, digest kind, workload/container/node and native platform | Existing lifecycle baseline receipt and supported conformance native-manifest join. Preserve unsupported imageID forms as unverified. |
| Helm chart | Release/revision/status, chart name/version and available permitted metadata | Deployment-owner record tying exact archive and dependency digests to the installed release and allowed values/render inputs. Version agreement cannot reconstruct the archive. |
| OS image | Node OS/kernel/runtime/version/boot metadata | Deployment-owner disk-to-node boot/provisioning record and admitted build-side content evidence/measurements. A live mutable disk is not the original QCOW2 byte stream. |
| Package or host binary | Package/version metadata and separately supported file observations | Subject-bound package/file evidence, installed-path mapping and explicit configuration/generated-file/transformation rules. Names and versions alone are not installed-byte proof. |

The maintained [ADR-13 disk route](adr/0013-supply-chain-evidence.md) declares `nvkr:diskInspection` as
`producer-guest`: producer-reported inventory before shutdown, bound to the final QCOW2. It supplies no
independent final-filesystem inspection or published installed-file baseline. The strict out-of-band mode is
retired; narrower package/material diagnostics retain their own admission/receipt limits, which this
decision does not exercise or widen. General installed package/file attribution remains unverified
without a supported baseline. It does not prevent reporting observed OS or package metadata.

No supported deployment-owner installation/boot-record producer is established by this design. Before
claiming exact chart/disk attribution, name that owner, agree the record contract and verify its artifact,
install/node and configuration bindings through an admitted owner. Do not create an NVKR-owned installer
schema as a shortcut. Missing records permit useful inventory and negative comparisons, not invented positives.

Each comparison class needs an explicit rule for digest domain, permitted transformations and applicable
measurements. Where that rule is not yet admitted, the result is **unverified**, never matched. Version
agreement may be displayed as metadata agreement, not as an exact artifact match. Record build/acquired
identity, installation attribution and measured content as separate claims.

Use **matched**, **mismatched**, **not observed**, **unverified**, and **explicitly non-applicable** everywhere.
The comparison profile declares non-applicability before collection. Failed reads are gaps, not proof of absence. An overall
match requires every applicable required member to match with complete required coverage. The policy's
frozen scope and expected targets/counts cannot be narrowed to the reporter's successful subset. Retain
unknown software and unsupported joins. A recorded list remains a reporter/API observation, not independent
proof that it omitted nothing.

Evaluate each frozen requirement against its relevant list scope, node identities, omissions and gaps.
Only a successful relevant read can establish absence. A failed namespace does not erase a successful
read in another, but the capture remains incomplete. Count distinct Pod UIDs per placement; selected
containers in the same Pod contribute one replica. Overlapping selectors produce an ambiguous,
unverified join, and surplus at one placement cannot fill another's shortfall. Each instance is a selected container.
When the results differ, a mismatch takes precedence over an unverified result, followed by a missing
replica and then a match. On a tie, the placement keeps its more specific reason for an ambiguous join
or incomplete coverage. Each selected output is mapped, explicitly non-applicable or unverified.
For live collector evidence, a wrong independently
supplied target UID is mismatched; a missing required UID is unverified. The report identifies the exact
selected subject and digest domain separately from installation attribution and runtime measurement,
including an index, expected child and whether the child was measured when applicable.

[ADR-28](adr/0028-multi-platform-executable-indexes.md) separates executable delivery from runnable
images. Image-volume consumption uses an OCI identity comparison and needs a supported native-child/mount
observation; existing container
imageID checks do not cover it automatically. Copied/repackaged content needs downstream lineage to its
source; extracted executables use package/file measurements. Until those joins are supported, report
unverified. Transporting bytes in an OCI index does not make them a running workload.

## Operator command and output

`nvkr observe` runs on the operator host. It selects either a scoped live read with an explicit pinned
kubeconfig or a local `--snapshot`; an observation alone needs no Release. `--release` and `--profile`
must be supplied together. The profile provides the mapping and requirements; a mapping-free Release
cross-check is deferred. Text is the default and JSON is available. Output goes to stdout or to an
`observation`-owned private directory with mode `0700` and files mode `0600`. Both forms exclude raw
snapshots, kubeconfigs, credentials, raw Pod and Secret payloads, ClusterPolicy environment/proxy/repository fields
and raw API warning text. They retain permitted partial facts and gaps on a collection failure.

A completed descriptive diagnostic exits zero, including for mismatched or unverified outcomes. Admission
and collection failures exit nonzero with their ADR-03 code. Invalid request/profile admission uses `usage`;
an invalid or unauthenticated baseline receipt uses `unverified-ref`, while lifecycle verification retains
its specific trust codes. HTTP 401/403, HTTP 404 and exhausted byte/page/request budgets use the implemented
`observation-denied`, `observation-not-found` and `observation-budget-exceeded` codes respectively.
Non-retryable causes take precedence over `unavailable` or `timeout`; ADR-03 policy ratification remains open.
The command and library implement both output forms and private directory export as unsigned
lane-none diagnostics. They are contract-tested with no real-cluster acceptance, public protocol or gate.

## Worked examples

```mermaid
flowchart LR
    K["NVKR Pod and node observation rules"] --> O["Cluster observation: facts and gaps"]
    A["Admitted AICR Go APIs and host records"] --> O
    O --> V["Private inventory view or export"]
    O --> C["Optional artifact comparison"]
    B["Selected NVKR artifacts and SBOMs"] --> C
    D["Deployment-owner mapping and records"] --> C
    C --> V
```

### AICR fixture excerpt

This shortened excerpt preserves values from AICR's checked-in
[snapshot fixture](https://github.com/NVIDIA/aicr/blob/935e0746dc54da890a23c1ecca998244b3a25de7/pkg/operator/aicrjob/testdata/v1.0.0/snapshot-eks-amazonlinux.json).
It is a test fixture, not a fresh cluster capture or NVKE acceptance result:

```yaml
kind: Snapshot
apiVersion: aicr.run/v1
measurements:
  - type: K8s
    subtypes:
      - subtype: server
        data:
          version: v1.37.0
          platform: linux/arm64
      - subtype: image
        data:
          coredns: v1.14.6
          etcd: 3.7.0-0
  - type: OS
    subtypes:
      - subtype: release
        data:
          PRETTY_NAME: Amazon Linux 2023.9.20260901
  - type: SystemD
    subtypes:
      - subtype: kubelet.service
        data:
          ActiveState: active
          SubState: running
```

This supplies useful facts about versions, configuration and service state. The separate AICR Helm/Argo
inventory API supplies installed-release observations; it is not implicitly part of this snapshot excerpt.
Neither a reported version nor an active service joins those facts to an NVKR output's exact bytes.

The public [NodeSnapshotter](https://github.com/NVIDIA/aicr/blob/935e0746dc54da890a23c1ecca998244b3a25de7/pkg/snapshotter/snapshot.go)
coordinates local node collectors or opt-in agent-job execution. The caller must establish which nodes
were measured: cluster-wide Kubernetes facts do not make local host facts a measurement of every node.
A successful collection call also does not prove every collector succeeded: individual failures can be
logged and skipped. Where structured status is unavailable, retain unknown coverage or extend the upstream
interface; do not infer successful complete collection from the call returning without an error.

### Running image compared with a selected output

The following is proposed pseudodata, not a wire schema, real capture or executable command. Digest
placeholders stand for complete values and the digest domains remain explicit:

```yaml
selected:
  output: nvke-controller
  platform: linux/arm64
  imageIndex: <index-I>
  nativeManifest: <native-A>
observed:
  source: kubernetes-api
  kubeSystemNamespaceUID: <observed-target-UID>
  podUID: <observed-Pod-UID>
  nodeUID: <observed-node-UID>
  requestedImage: registry.example/nvke-controller@sha256:<index-I>
  rawImageID: docker-pullable://registry.example/nvke-controller@sha256:<digest-B>
  digestKind: unknown
comparison:
  outcome: unverified
  reason: Digest B has no authenticated manifest-kind evidence
```

The comparison owner consumes a receipt from existing lifecycle owners for the selected output/platform;
it does not authenticate a reporter-supplied digest. Preserve the original runtime imageID. An unsupported
runtime digest kind leaves identity unverified. Live API reads do not read registries and leave the observed
digest kind unknown. In this example B is absent from the authenticated baseline, so its difference from A
alone cannot establish a native-manifest mismatch. If B were identified as a native manifest by the
authenticated selected baseline (for example, as I's child for another platform), comparison would report
`mismatched`; the requested index I would not mask that wrong native child. For a supported runtime imageID
naming index I itself, the comparison instead
reports `matched` with identity level `index`, expected child A, and native-child measurement unavailable.
That is an index-level identity observation, not a claim that config, index and native digests are interchangeable.
A matching image manifest still does not measure writable
layers, mounts, configuration or process memory.

### Chart and host information without false identity claims

Reuse the AICR installed-release reader rather than another Helm decoder. It reads a subset of release
metadata and does not retain full values/rendered manifests in its decoded shape. A hypothetical report:

```text
Installed chart version: 0.22.0
Selected chart archive: C
Installation record connecting this release to archive C: unavailable
Artifact comparison: unverified
```

The release metadata is useful inventory. To claim archive attribution, the deployment owner must supply
an admitted record binding archive C and its dependencies to the exact release/revision and install inputs.
If chart configuration names the selected authenticated index I, select its expected child A for the node
platform. A runtime native manifest A matches; a runtime index I matches only at index level. A runtime
native manifest B that differs from A is mismatched, even with the correct requested index. Resource/configuration drift remains a
separate field comparison under an explicit rule.

Similarly, an observed OS release is not disk-image identity. An installed package version is not a
measurement of its executable files. Report both facts even when their corresponding artifact connection
is unverified. A missing required node is incomplete capture, not evidence that its software is absent.

## Run the operator command

Read a local AICR snapshot without contacting a cluster or selecting a Release:

```sh
nvkr observe --snapshot capture.yaml
nvkr observe --snapshot capture.yaml --format json
```

For live reads, supply an owner-only static kubeconfig with embedded CA and token or
certificate/key pair, its SHA-256 pin, its single context and each namespace to inspect:

```sh
nvkr observe --kubeconfig operator.kubeconfig \
  --kubeconfig-digest sha256:<exact-kubeconfig-sha256> \
  --context tenant --namespace apps --namespace monitoring --selector app=web
```

An omitted selector selects all Pods in the named namespaces. Exec-based cloud login and
ambient kubeconfig lookup are unavailable. Use an operator process without proxy variables,
Kubernetes overrides or signing/publication credentials; the command refuses these before
live input or network work and never clears them for you.

To compare either mode, add both `--release` and `--profile`, plus signer policy and a pinned
static cosign executable. Lifecycle authenticates the complete Release metadata using the
`pipeline-attested` lane and `authenticity` scope; payload integrity is not checked. This
existing signature adapter requires Linux. Collection alone also works on macOS.

```sh
nvkr observe --snapshot capture.yaml \
  --release registry.example/releases@sha256:<release-root-sha256> \
  --profile comparison.json --identity-regexp '^<accepted-builder-identity>$' \
  --issuer https://token.actions.githubusercontent.com \
  --cosign /absolute/path/to/cosign --cosign-digest sha256:<cosign-sha256>
```

The profile is one local regular JSON file, at most 1 MiB, decoded into the existing
`ComparisonProfile` type. Unknown fields, duplicate keys and trailing documents are refused.
This example maps the Release output `controller` to one Pod in `apps`:

```json
{
  "ExpectedClusterUID": "independently-known-kube-system-uid",
  "Placements": [{
    "PlacementID": "controller",
    "OutputName": "controller",
    "Selector": {"Namespace": "apps", "PodNamePrefix": "controller-", "LabelSelector": "app=web", "ContainerName": "controller"},
    "ExpectedCount": 1,
    "ExpectedPlatform": "linux/amd64"
  }],
  "NonApplicable": []
}
```

`NonApplicable` entries use `OutputName` and a nonempty `Reason`. The profile freezes requirements
before collection. An optional placement `RequiredIdentityLevel` accepts `index` or `native-manifest`;
`index` and an omitted level both accept an index or native-manifest match. A native-manifest requirement
leaves an index-only observation unverified. Live scope must cover every placement. Profile `ExpectedClusterUID` compares
the UID diagnostically; live `--expected-cluster-uid` additionally restricts reads before Nodes
or Pods and must equal the profile's `ExpectedClusterUID`; it is refused when that profile field is
empty. Imported scope and target identity stay unverified.

The checked-in synthetic snapshot fixture produces this text excerpt:

```text
Source: reporter-asserted
Capture coverage: complete
Projection: workload-images/v1
```

Source-byte identity, capture time, container rows and gaps follow. Each text row states the observed
digest or that it is unavailable; an available digest has unknown kind. When an image ID has no derived
digest, the observation records a measurement gap without changing list coverage. Live output additionally
shows target, scope, list evidence and Nodes. Comparison adds the selected artifacts and digest
domains, separate installation/runtime claims and outcomes. JSON contains the projected observation;
with comparison it contains `Observation` and `Comparison` members. This is a private diagnostic,
not a stable wire protocol or real-cluster acceptance.

Use `--out-dir /canonical/absolute/new-directory` instead of stdout to retain the result. The
observation owner creates a `0700` directory and `0600` files named `observation.txt` and optionally
`comparison.txt`; `--format json` selects `.json` files. Existing destinations are refused. The
parent must belong to the operator or root and forbid group/other writes. Resolve directory
aliases such as macOS `/tmp` before selecting the path. Raw snapshots, credentials, kubeconfigs,
Pod/Secret payloads, ClusterPolicy env/proxy/repository fields and raw API warnings are excluded.
Sharing these private files requires a separate projection.

The command checks the destination without creating it and loads local snapshot/profile inputs
before cosign preflight or Release authentication. In live mode, it admits and retains the pinned
kubeconfig and its TLS connection fields first; collection uses those retained bytes. Requirements
that depend on authenticated Release membership are checked afterwards. Destination creation repeats
the safety and no-replace checks. Explicitly empty verification flags are usage errors.

`--timeout` bounds main work (default 2m). `--collection-timeout` bounds live reads (default 30s,
maximum 2m). `--max-requests`, `--max-bytes`, `--page-size` and `--max-pages` use the library's
bounded budgets; zero selects its defaults. After failed collection the library retains its
bounded final comparison, and the command allows 5s to write partial diagnostics, even after
cancellation. Live comparisons have a separate 30s comparison budget that can run after
`--timeout` expires, followed by up to 5s for partial output; `--timeout` does not bound the full command duration.
The final write to stdout is not interrupted by the timeout if the reader stops reading; use
`--out-dir` when that matters.

Completed diagnostics exit zero even when mismatched or unverified. Admission or collection
failure preserves its code, including denied 57, missing 58, budget exhausted 59, usage 2,
unverified reference 43, unsupported capability 29, unavailable 30 or timeout 31. Other causes include
signature invalid 19, missing trust policy 25, unpinned input 49, and destination conflict 53. Existing
lifecycle verification and kubeconfig-admission codes retain their meanings; these examples are not an
exhaustive list of their failures. Partial output
does not turn a failed read into success.

## Delivery and acceptance

`bash scripts/test-observe-kind.sh` and `.github/workflows/observe-kind.yml` provide a kind
acceptance harness for scoped live reads, private captured-snapshot import and a controlled image-digest
change. It requires the repository Go version, kind v0.31.0 (`go install sigs.k8s.io/kind@v0.31.0`),
kubectl, jq, sha256sum and a working container provider. For Podman, set
`KIND_EXPERIMENTAL_PROVIDER=podman`. Reports remain private and are not uploaded by the workflow.
The harness does not exercise authenticated Release comparison: that path requires a signed
`pipeline-attested` Release, signer policy and pinned static cosign on Linux, as described above.
The harness passed locally on kind and in the hosted workflow ([run](https://github.com/dsx-ai-factory/nvkr/actions/runs/49880145469)) on 2026-12-16.

| Slice | Deliverable | Dependency and acceptance |
| --- | --- | --- |
| API observation | Implemented, contract-tested observation owner and operator command sharing NVKR's existing Pod/node identity rules; no real-cluster acceptance | Real selected target, explicit access/scope, inventory without a build baseline; denied reads, wrong expected target, missing nodes and budgets remain explicit. No test run or API mutation. |
| Installed-release inventory | Admitted AICR Go reader integration | Import policy/dependency review and a bounded access contract. Exercise Helm and Argo permission cases, including named-destination Secret reads; retain permitted metadata only. |
| Host/package information | Separately admitted host provider or AICR extensions | Explicit agent/host admission and verified owned-resource cleanup, plus an actual package provider. Show useful real observations and denied/unsupported/cleanup-failure cases; do not describe one host as every node. |
| Artifact comparison | Optional supported joins against selected outputs | Lifecycle baseline receipts, existing OCI owner and deployment-owner records. Chart/disk positive claims wait for verified downstream records; installed-file positives wait for admitted build/host baselines. Demonstrate mismatches and unknown joins. |

For complete information-gathering support, exercise real observations and controlled metadata changes for
each of the four classes, plus its denied/missing-data cases. A required unavailable provider keeps that
collection slice partial. This does not require every observed artifact to have a provable build lineage.

Complete artifact attribution is a separate, stronger bar: each class needs a real matched positive, its
required negative cases and a controlled mismatch. An all-unverified or explicitly non-applicable class
cannot establish that capability. A caller may still receive a useful inventory while these joins remain
unimplemented. No live acceptance is established by this design or its examples.

## Follow-ups and ownership

The implemented `pkg/nvkr/observation` module owns request/profile admission, the frozen scope, the live read client,
observation records, comparison outcomes/coverage and descriptive serialization; the AICR adapter remains proposed. `conformance`
owns the shared pure OCI classification and its unchanged strict execution gate. `lifecycle` authenticates optional
artifact baselines. CLI and admitted SDK routes delegate. The cached AICR route is one-shot CLI only until the upstream
client-lifetime boundary supports long-lived callers. Deployment owners retain placement and installation records.

Before the remaining AICR integration, assign named deciders and review the ADR-17 package map, ADR-18 host admission, pinned AICR dependency,
shared client/kubeconfig admission, log and field controls, namespace/Secret access and host/package provider.
The comparison library uses the lifecycle receipt API, shared pure OCI classifier, bounded live collection
and shared static kubeconfig admission owners. Non-OCI installation joins and import capture-scope inputs
remain proposed follow-ups. The command is implemented and contract-tested; no real-cluster acceptance is recorded.
No signer, test adapter, verdict protocol or qualification handoff is added.
