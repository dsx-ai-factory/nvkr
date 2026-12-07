# Conformance tools for Kubernetes 1.37

This variant keeps the four named ARM64 outputs of the parent Definition and
reuses its Hydrophone producer, bounded report-download patch, BusyBox image
and kubectl. It selects the Kubernetes v1.37.2 conformance suite, which NVKE
stages but does not yet support.

The suite's official image index is
`sha256:d503a15722ea23662c482b72ce01ee6e9efec1e8b9c2d3834aa0c51bb2d0832a`;
catalog resolution selects ARM64 manifest
`sha256:14f786d4ad0923ebb9e4fd523690190bb0623b6310ab2b09cb3ad7a81d773c00`.
The Kubernetes v1.37.2 source pin records suite selection provenance, rather
than authentication of the image's upstream build or signatures. The existing
`evidence: none` image limitations in the parent guide apply.

Kubectl is the parent's v1.36.3 source build. It is within the supported
kubectl version skew of a v1.37 `kube-apiserver`; this Definition does not
select or check the target cluster's version. When 1.37 becomes the supported
version, the parent kubectl moves to 1.37 with it.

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
