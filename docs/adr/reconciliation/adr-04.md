## Support by owner

The maintained catalog signer, five qualification policies and ARM64 demo verifier now select cosign
v3.1.6. The Linux AMD64 and ARM64 executable digests were resolved through `catalog bump`/`catalog pin`
and match the upstream release asset metadata. No hosted Run or fresh real-signing exercise is recorded
for this pin; earlier v3.1.3 evidence retains its original scope. Consumer signature instructions select
the explicit `https://sigstore.dev/cosign/sign/v1` predicate.

Concurrent bundle verification uses per-subprocess private TUF caches unless the metered path supplies
its authenticated root snapshot. `TestConcurrentBundleVerificationIsolatesTUFCache` exercises four
overlapping verifier calls, distinct cache contents, cleanup on success/failure/cancellation and unchanged
ambient state through an injected runner. This is a local concurrency contract, not a live Sigstore or
Linux held-executable exercise. The triggering [release assembly failure](https://github.com/dsx-ai-factory/nvkr/actions/runs/44577627888/job/135836897140)
reported TUF metadata persistence failure with four workers; no corrected hosted Run is recorded yet.

The Tekton change adds explicit OCI public-key trust, role-key snapshots and separate keyless/keyed bundle
admission. Focused controlled tests cover policy separation, credential scrubbing and error redaction.
On 2026-11-09, `TestTektonKeyedCosignInteroperability` passed against a loopback OCI registry with the real
Cosign v3.1.3 Darwin ARM64 executable (SHA-256 `5cf948c2f4dfe59687bdd0b8523709067383e03982cc543475c8a7dc70e92a76`).
It used the adapter's unmodified explicit-key arguments for signature/provenance, SBOM, qualification and
manifest signing and verification, and rejected another key and changed predicates. The injected process
runner permits macOS testing; this does not establish Linux held-executable execution or complete cluster
publication acceptance. See [ADR-18](adr-18.md).

| Owner | Implemented and contract-tested | Remaining capability or acceptance |
|---|---|---|
| 04 Signing and consumption | Linux held-executable exact-byte signing/verification, pinned cosign keyless OCI adapter, policy-bound authenticity and artifact-publication consumers with separate capabilities; authenticity checks root/output signatures, production provenance and SBOM bundles without payloads; qualification predicate attachment/read-back verification with real local-key cosign interoperability | Authenticity has contract coverage only; one recorded external consumer attempt failed closed before authentication. `release verify` reads signature bundles anonymously, so a private-registry Release fails closed, as recorded in [output-local publication](output-local-publication-and-metadata-assembly.md#output-local-publication-and-metadata-assembly). Earlier independent cosign and public/private artifact-publication acceptance is recorded; qualification hosted OIDC, NVKE independent full-payload disk consumption and root rotation remain unproved. Full release and qualified scopes remain closed |
| 04 Local publication signers | Consumer policy recognizes the `unqualified-local-execution` lane, rejects `release` and `authenticity` scopes and accepts key or keyless policy shape only for `artifact-publication` and `selected-boot-artifacts` (`TestLocalExecutionLaneIsNeverReleaseAndNotYetConsumable`) | Disabled path: policy validation runs before any consumer. It refuses a local-lane policy for the `release` or `authenticity` scope, or an explicit-key policy with an inexact key identity or invalid key material, with `CodeTrustPolicyMissing`. Every other local-lane policy for the two permitted scopes returns `CodeEngineCapability` from the same validation until the local signer and builder cross-check land; local keyless identity and issuer checks are deferred with it, so such a policy is refused even with both fields empty. No local-lane policy verifies anything or produces a policy digest yet; the local key, private-Sigstore and public-keyless signing modes are not implemented ([ADR-18 status](adr-18.md)) |
