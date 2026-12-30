# Observation test data

`aicr-collector-snapshot.yaml` is a snapshot written by AICR's own Kubernetes collector and snapshot
writer, not by hand. It pins the format that `LoadSnapshotFile` reads.

It was produced at AICR commit `0864b54b73af` (module version
`aicr.run v1.4.1-0.20261201180546-0864b54b73af`) in a throwaway Go module outside this repository. The
module ran `pkg/collector/k8s.Collector.Collect` against a fake Kubernetes clientset with one node and two
Pods: a regular, an init and an ephemeral container with image IDs in the `name@sha256:`, `docker-pullable://`
and bare `sha256:` forms, and a Pod with no container status. It wrapped the result with `pkg/snapshotter`
and `pkg/serializer` (YAML) and a fixed header timestamp. All digests and names are synthetic.

To refresh it, repeat that run at a newer AICR commit and also re-check `observedImageDigest` in
`snapshot.go` against the collector at that commit.
