## Support by owner

| Owner | Implemented and contract-tested | Remaining capability or acceptance |
|---|---|---|
| 33 Management-cluster bundle inputs | Authored file capture, canonical manifest coverage in Build identity, compile-input replay, File tokens, nested authenticated regular-file staging and producer-owned discovery exclusions are implemented. Contract tests cover paths, collisions, bounds, mode and membership identity, replay, substitution and cancellation. Inventory file producers bind schema, publication prefix and exact material names, output names, kinds and Build Digests. Compiler edges order sibling packaging before inventory production. Ordinary composite outputs retain explicit catalogs, component closure and composite ownership; historical records retain their original identity. Compilation validates captured ArtifactBindings names and kinds against resolved inventory outputs, with missing, wrong-kind and extra binding tests for AMD64 and ARM64 selections. Tests also reject overlay mutation and saved-Plan tampering, and preserve architecture-neutral image-index membership. | Native in-Run toolchains remain a separate slice of [#614](https://github.com/dsx-ai-factory/nvkr/issues/614). Management-cluster rendering, hosted publication and independent consumer verification remain unrecorded. Seed PostgreSQL awaits NVKE input. Downstream chart archive verification, install-time values validation and installation remain outside the NVKR production claim. |

The owning contracts are updated in ADR-11/19/20/25/26/27. Their existing implementation and external
execution evidence are unchanged. In particular, a successful plan-time name check cannot establish AICR
selected-component coverage; the missing-binding counterexample in ADR-33 requires separate resolver tests.
Follow-up implementation belongs to [#614](https://github.com/dsx-ai-factory/nvkr/issues/614).
