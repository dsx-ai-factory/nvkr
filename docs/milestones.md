# NVKR v1 milestones

This roadmap summarizes the `pipeline-attested` delivery milestones. The
[acceptance specification](epics-v1-spec.md) owns artifact scope, numbered acceptance criteria,
approved fallbacks and completion requirements. A plan, local dry run or contract test does
not complete a milestone.

| Milestone | Outcome | Acceptance owner |
|---|---|---|
| M1 — Vertical slice | One pinned NVKE CLI built, published, signed and independently verified through a generated default-branch workflow | [M1 criteria](epics-v1-spec.md#epic-m1--vertical-slice) |
| Artifact breadth | The complete required artifact set, including the NVKE OS image, with exact output membership and source-bound production evidence | [NVKE criteria](epics-v1-spec.md#artifact-breadth) |
| M3 — Qualification | Complete-set build/evidence checks, delivered-tool smoke and signed pass/fail evidence under an independent identity | [M3 criteria](epics-v1-spec.md#epic-m3--qualification) |
| M4 — Automated releases | Reviewed pin updates, signed immutable release manifests, safe channel/tag behavior and revocation | [M4 criteria](epics-v1-spec.md#epic-m4--automated-releases) |

NVKE disk delivery binds the exact produced disk and traced materials. Maintained disks add producer-reported
guest inventory before shutdown. The evidence mode is selected before execution; an omitted selection
defaults to provenance-only evidence. Guest-inventory collection failures or missing or malformed reports
fail the Run rather than switching to the provenance-only fallback. Independent final-disk
inspection, material reconciliation, waivers, offline
pull-request qualification, a dedicated verify-only dispatch and cross-run qualification reuse remain deferred. Authenticated
partial retries within one producer or qualification workflow run preserve original evidence and attempt
identities while keeping complete-output, exact-input and policy checks mandatory.

The current scope makes embedded-component declarations optional. Omission is not
applicable, while authored declarations must match their referenced
pinned upstream metadata. This comparison does not establish customized or installed composition. Exact source,
patch, configuration and material bindings remain required. A stronger input claim does not reproduce the
aggregate disk. M3 qualification is a build/evidence gate; cluster conformance and exact-byte reproduction
remain outside it. M4 does not grant the separate qualified-lane clearance.

Generated execution defaults to generic GitHub-hosted runners. ADR-18 admits only the explicit native
KVM ARC disk route; it does not permit arbitrary self-hosted labels or qualified claims. The
[34-output NVKE candidate](https://github.com/dsx-ai-factory/nvkr/blob/a187d6b702cbc1a70452760c606c2c4de1ed6618/docs/evidence/2026-10-06-team-demo-pipeline.md) succeeded under that route and an
explicit validation-branch signing exception. It does not establish main-only execution, independent
full-payload disk consumption, full inventory, organizational approval or complete milestone acceptance.

V1 acceptance targets amd64. Additional native-architecture candidate evidence remains scoped to its
recorded inputs. NVKE owns embedded-software correctness and runtime validation; downstream consumers
own deployment topology and placement. The acceptance specification retains the full dependencies,
artifact matrix obligations and exclusions.

The separately authored [NVKE nightly E2E adapter](nvke-nightly.md) builds and tests
on a public GitHub-hosted AMD64 runner under ADR-18's separate test-adapter
contract, outside product milestones and qualification. Its complete site/tenant
lifecycle includes natural deletion and joined cleanup. NVKE owns guest/cluster
provisioning and teardown; the parent harness owns outer host/network restoration.
The former ARM64 published-artifact cycle is retired.

NVKE’s product floor remains AMD64 producer provenance. Independent final-disk inspection and material
reconciliation remain deferred. Scope approval is not organizational ADR ratification.
ARM64 is an implementation extension; every additional
output explicitly selected by a Definition remains mandatory for that Run and Release.
