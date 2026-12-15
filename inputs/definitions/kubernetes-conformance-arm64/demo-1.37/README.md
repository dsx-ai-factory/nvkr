# Conformance tools for Kubernetes 1.37

This variant keeps the four named ARM64 outputs of the parent Definition and
reuses its Hydrophone producer, bounded report-download patch, BusyBox image
and kubectl. It selects the Kubernetes v1.37.4 conformance suite, matching the
rc.5 installer's Kubernetes version used by the native demo.

The suite's official image index is
`sha256:3ca82e54af4debd3cdfe34553932842bc7418f4c4a4e6a1415014005de5cbe31`;
catalog resolution selects ARM64 manifest
`sha256:b4d8c0171acfdad9fa1686c1298e4d6339c3059696e5a5f4f2f16e7c194f26a5`.
The Kubernetes v1.37.4 source pin records suite selection provenance, rather
than authentication of the image's upstream build or signatures. The existing
`evidence: none` image limitations in the parent guide apply.

Kubectl is the parent's v1.37.4 source build. This tool-only Definition does not
select or check a target cluster, and does not establish conformance success.

From the repository root:

```sh
bin/nvkr run plan \
  --definition inputs/definitions/kubernetes-conformance-arm64/demo-1.37/definition.yaml \
  --environment inputs/environments/local-conformance-tools-arm64.yaml \
  --format json
bin/nvkr run local \
  --definition inputs/definitions/kubernetes-conformance-arm64/demo-1.37/definition.yaml \
  --environment inputs/environments/local-conformance-tools-arm64.yaml \
  --capture-inputs-root . \
  --attempt conformance-tools-demo137-01
```

Use a fresh attempt name. This builds/acquires local diagnostic tools and retains
the original compiler inputs; it does not create a cluster, execute conformance,
publish or sign a Release, or establish passing tests or qualification.
