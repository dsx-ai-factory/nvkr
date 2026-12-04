## Support by owner

| Owner | Implemented and contract-tested | Remaining capability or acceptance |
|---|---|---|
| 17 Public lifecycle | Compiler-owned output joins, immutable attempts, failure records, process-owned snapshots, exact observations, deterministic disk and raw Debian archive retention, diagnostic output pulling, bounded descriptive progress, typed result browsers for interactive commands, read-only stored Run inspection and SDK/CLI delegation; destination-relative starters for all seven declared formats and captured build-only local defaults (compilation/replay and CLI routing contracts); Linux M3-A Run/policy CLI, captured-input replay and retained file diagnostic orchestration; M3-C policy-only qualification orchestration with generated-policy admission; deprecated-name helper, coded required-flag admission, complete visible flag help, and visible CLI convention checks with per-violation migration exceptions; document-specific maintenance and validation flags and six stdout encoding selectors with legacy compatibility contracts; output-format, identity-regexp and retained-Run aliases; scalar catalog filters and platform-to-architecture CLI mapping | The `client/v1` facade remains experimental; renamed APIs follow ADR-17's two-minor-release window. Individual command, flag and authored-header migrations remain pending. No general resume protocol or authority restored by serialization; actual M3 candidate/provider acceptance remains unexercised. Strict local publication, private-passphrase/strict FDE publication and qualified lifecycle remain unavailable. Fresh execution using the built-in local default remains unexercised. Fresh live dashboard Run, native Linux race acceptance and human usability validation remain unexercised |

`TestDeprecatedNames`, `TestDeprecatedNamesHelpAndHookFailure` and
`TestDeprecatedNamesInvocationIsolation` exercise required aliases, command aliases, argument spelling,
help, unchanged stdout, hook errors and advisory stderr failure.
`TestDeprecatedNamesClosedStderr` reproduces the real closed-fd2 failure in a subprocess and checks
that notice handling preserves action execution and ordinary stdout SIGPIPE behavior.
Unsupported parser modes and flags without arity metadata are rejected before command work. `TestInterfaceConventions` walks the
visible command tree; `TestInterfaceConventionDetection` checks the rule detector. These are local
contract tests. The migrated document flags and six stdout encoding selectors use the helper.
Catalog inspection also uses the helper for its deprecated command spellings, with output-byte
and notice coverage in `TestCatalogInspectCompatibility`.
Output-format, signing-identity and retained-Run flag aliases use the helper.
CLI fixtures compare starter bytes on linux/amd64 and linux/arm64, check platform conversion and
mixed-name refusal, and preserve owner status through plain and terminal summary views.
Other migrations, release-window completion and human usability validation remain pending.

`TestRequiredFlagsCodedWithoutStdout`, `TestRequiredFlagAdapterParsing` and
`TestDefinitionInitMissingFlagIsCodedAndPrintsNothing` cover missing required inputs,
usage exit 2, empty stdout, alias and repeated-value parsing, and explicit help.
Required flag declarations are adapted before CLI dispatch because the pinned parser
otherwise writes help to stdout and returns an uncoded error. Hidden internal commands retain
their parser behavior; the deprecated public `catalog source-pin` spelling retains coded admission,
covered by `TestCatalogInspectLegacyRequiredCatalog` and `TestRequiredFlagAdapterCoverage`. These tests establish the local CLI contract only.
