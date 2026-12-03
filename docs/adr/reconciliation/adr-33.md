## Support by owner

| Owner | Implemented and contract-tested | Remaining capability or acceptance |
|---|---|---|
| 33 Management-cluster bundle inputs | Authored file capture, canonical manifest coverage in Build identity, compile-input replay, File tokens, nested authenticated regular-file staging, and producer-owned discovery exclusions are implemented. Contract tests cover unsafe paths, collisions, count and byte bounds, mode and membership identity, replay after checkout changes, staged substitution, and cancellation. Inventory producers bind schema, publication prefix and exact material names, output names, kinds and Build Digests. Compiler edges order authenticated sibling packaging before inventory production and downstream builds. Ordinary composite outputs retain explicit catalogs, component closure and composite ownership. Current authoring rejects retired derived syntax; historical replay retains its original identity. Inventory contracts cover both native platform declarations, exact AMD64/ARM64 index projection, package readback, provenance tampering and incomplete finalization. No management producer or AICR resolver is exercised by these tests. | Plan-time binding name/kind checks and native in-Run toolchains remain separate implementation work. Native AMD64 and ARM64 management rendering, hosted publication and independent consumer verification remain unrecorded. Seed PostgreSQL awaits NVKE input. Downstream chart archive verification, install-time values validation and installation remain outside the NVKR production claim. |

The owning contracts are updated in ADR-11/19/20/25/26/27. Their existing implementation and external
execution evidence are unchanged. In particular, a successful plan-time name check cannot establish AICR
selected-component coverage; the missing-binding counterexample in ADR-33 requires separate resolver tests.
Follow-up implementation belongs to [#614](https://github.com/dsx-ai-factory/nvkr/issues/614).
