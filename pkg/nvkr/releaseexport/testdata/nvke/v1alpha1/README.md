# Proposed NVKE InstallManifest contract

`install-manifest.schema.yaml` and `install-manifest.yaml` are byte-identical copies,
including SPDX headers, from [lia-campbell/nvke](https://github.com/lia-campbell/nvke),
[PR #4](https://github.com/lia-campbell/nvke/pull/4), at commit
`c755bf09d7744badfb229606805737ffeaea8d4d`:

- [Schema](https://github.com/lia-campbell/nvke/blob/c755bf09d7744badfb229606805737ffeaea8d4d/cli/schemas/v1alpha1/install-manifest.schema.yaml)
- [Full example](https://github.com/lia-campbell/nvke/blob/c755bf09d7744badfb229606805737ffeaea8d4d/cli/examples/install-manifest.yaml)

SHA-256 of the exact bytes:

- Schema: `77fe13446d2ec623226ab3f2d931743b596a9be639e0e6c016954180cf590803`
- Example: `f3098e17a44179260ff2bff26a5a0a7d601d685420b349d767df7ba8e9b4ad3d`

This is NVKE's **proposed contract**. It lives in Lia Campbell's fork for now and is
expected to move into the NVKE repository; when it lands there, re-pin these files to
the NVKE commit and update the links above. These tests establish
NVKR export conformance to that proposal, not NVKE bootstrap or installation acceptance.
The example's schema comment retains its original upstream relative path.

To refresh, choose and record an exact source commit, check the PR's merge status,
and download those two paths from that repository's raw URL at `<commit>`
without reformatting or changing headers. Record the new digests here and in the test.
Update this provenance, the export spec and golden, and rerun the release-export tests.

`nvke-install.spec.yaml` is NVKR's test spec: the seed and management plane locations
and digests come from Release outputs; all install-time settings are literals from
the NVKE example. `nvke-install.golden.yaml` records the resulting file with synthetic
Release facts. The older fixtures in `testdata/` remain shared by existing package,
lifecycle and CLI tests; they are placeholders, not NVKE's contract.
