## Support by owner

| Owner | Implemented and contract-tested | Remaining capability or acceptance |
|---|---|---|
| 32 Validation plan | `lifecycle.ReadReleaseBuild` reads a release's outputs under its signed root, each with the sources its SBOMs record, and is contract-tested with private fixtures, as the [ADR-16 row](adr-16.md) records. Nothing else is on `main`. The design is proposed, and the rest of its implementation is under review | The ADR is not ratified. No executor, hosted job or workflow consumes a plan. The test-origin derivation is not shared with ADR-24. Only the planners `config.yaml` is admitted before a release is acquired, and each planner reads its own files at plan time. The planner is not run in a child process that `nvkr` can stop. A planner does not yet refuse a test-origin component with the `override` origin. The target field is still `source.planDigest` and not `source.plannerPlanDigest` |
