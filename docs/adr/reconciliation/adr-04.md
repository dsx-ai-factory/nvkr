## Support by owner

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
| 04 Local publication signers | Consumer policy recognizes the `unqualified-local-execution` lane and rejects `release` and `authenticity` scopes. For `artifact-publication` and `selected-boot-artifacts` it admits only an explicit-key policy naming the ephemeral-key signer's fixed key identity and issuer, and a pipeline-attested policy naming that key is refused (`TestLocalExecutionLaneAdmitsOnlyTheLocalKey`). Verified Releases carry the local lane (`TestConsumerVerifiesLocalKeyPublicationInTheLocalLane`). A publishing local Run under the ephemeral-key signer signs with the key named by `NVKR_LOCAL_SIGNING_KEY` through the Tekton key path (`TestLocalPublicationSignerUsesTheEphemeralKey`, `TestLocalPublicationRunAdmission`). `make e2e-local-publication` signs the hello output with the pinned cosign and a fresh key and verifies it in the local lane; the pipeline lane and an unrelated key are refused | Disabled paths: local-lane keyless policies return `CodeEngineCapability`; the private-Sigstore and public-keyless signers are refused before work. External evidence: one local Linux AMD64 run of the harness on 2026-12-03, in Docker-in-Docker under emulation on a macOS host; no CI run is recorded yet. The pinned cosign is Linux AMD64 only, so the profile signs only there |
