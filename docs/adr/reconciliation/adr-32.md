## Support by owner

| Owner | Implemented and contract-tested | Remaining capability or acceptance |
|---|---|---|
| 32 Validation plan | Nothing on `main`. The design is proposed, and its first implementation is under review | The ADR is not ratified. No executor, hosted job or workflow consumes a plan. The test-origin derivation is not shared with ADR-24. Only the planners `config.yaml` is admitted before a release is acquired, and each planner reads its own files at plan time. The planner is not run in a child process that `nvkr` can stop. A planner does not yet refuse a test-origin component with the `override` origin. The target field is still `source.planDigest` and not `source.plannerPlanDigest` |
