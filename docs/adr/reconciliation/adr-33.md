## Support by owner

| Owner | Implemented and contract-tested | Remaining capability or acceptance |
|---|---|---|
| 33 Temporal rendered-image exception | `check-management-rendered-images.sh` requires explicit opt-in, the exact Temporal 0.74.0 archive digest and matching Helm chart labels before allowing `temporalio/server:1.30.3`, `temporalio/admin-tools:1.30.3` or `temporalio/ui:2.48.1`. `TestManagementTemporalException` covers the three allowed tags and refusals for other tags, registries, images, chart labels and archive digests; `TestManagementRenderedImages` retains the default digest-only behavior. | The exception does not bind deployed image bytes. [Issue 644](https://github.com/dsx-ai-factory/nvkr/issues/644) owns digest-capable chart selection and exception removal. These subprocess tests do not establish native Linux bundle, registry or installation acceptance. |
| 33 Management-cluster bundle inputs | Design only, accepted 2026-12-02 in [#615](https://github.com/dsx-ai-factory/nvkr/issues/615). This change executes no management producer or resolver. Existing inventory and pinned-tool contracts retain their separately recorded scope. | Catalog file capture and manifest identity, scanner ownership, nested regular-file staging, `release-inventory` components, package-before-build edges, composite ordinary-output schema migration, plan-time binding name/kind checks and native in-Run toolchains remain unimplemented. Native AMD64 and ARM64 rendering, complete image-index inputs, hosted publication and independent consumer verification remain unrecorded. Seed PostgreSQL awaits NVKE input. Downstream chart archive verification, install-time values validation and installation remain outside the NVKR production claim. |

The owning contracts are updated in ADR-11/19/20/25/26/27. Their existing implementation and external
execution evidence are unchanged. In particular, a successful plan-time name check cannot establish AICR
selected-component coverage; the missing-binding counterexample in ADR-33 requires separate resolver tests.
Follow-up implementation belongs to [#614](https://github.com/dsx-ai-factory/nvkr/issues/614).
