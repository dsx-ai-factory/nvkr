# Pinned OVN chart fixtures

These archives contain complete, unmodified chart trees and all checked-in
subcharts from the catalog pins, plus the upstream license and notice (where
present). No Go code or executable is added to NVKR. Both sources use Apache-2.0;
their license and copyright notices are retained inside each archive.

| Archive | Immutable source | Chart subtree | Archive SHA-256 |
| --- | --- | --- | --- |
| `nvidia-8af51273d52dfa07454435d18d37230e582d797a.tar.gz` | [NVIDIA fork 8af51273](https://github.com/dsx-ai-factory/ovn-kubernetes/tree/8af51273d52dfa07454435d18d37230e582d797a) | `charts/ovn-kubernetes` | `4c44168bad472513ba19e20202edfbf34bee72de41edac0835b46b610201906a` |
| `upstream-d6a3812d1bc1c36bf24c7eda0e86e9b13d84907d.tar.gz` | [Upstream d6a3812d](https://github.com/ovn-kubernetes/ovn-kubernetes/tree/d6a3812d1bc1c36bf24c7eda0e86e9b13d84907d) | `helm/ovn-kubernetes` | `d7769d0b9b3cb2843b9aaab7fa867da8c6027009fff836301ad602df0d739ef8` |

`TestNVKEOVNIsolatedRealChart` runs in the default suite when `helm` is on PATH;
otherwise it reports an explicit skip. It needs no network, source checkout,
container runtime or Kubernetes API. The test derives the archive filename from
the catalog's exact source commit, so a pin change fails until its fixture is
reviewed and added. It executes the compiled chart producer and Debian packaging
script, then runs real `helm template` against the packaged chart with values in
the agent's order. Debian tooling and GNU tar/timestamp normalization use the
existing shell fixture; this is chart/render and packaging-contract evidence,
not a real Debian build, OS bake or isolated-cluster acceptance.

All three catalog selections must render two worker-only control-plane replicas
with required pod anti-affinity and the exact built-image reference. Rendering
without the isolated override, or overriding replicas/worker placement incorrectly,
must fail the scheduling assertion. The fork also renders a control-plane PDB;
upstream 1.4.0 has no PDB template, and its test explicitly expects none.

The isolated YAML is read from the maintained `node-images` producer template;
`TestNVKEOVNIsolatedValuesTemplatesAgree` checks all three templates byte for byte.
It matches [NVKE #2605, commit 2b72df43](https://github.com/dsx-ai-factory/nvke/commit/2b72df43),
`os-image/packages/cni-ovn/bundle.sh`. This local drift check does not track future
NVKE changes automatically. When updating the NVKE pin or the isolated-cluster
contract, compare the source-owned heredoc again, update the producer templates
together, and rerun the real-chart test.

To refresh a fixture, acquire the exact commit recorded in the owning catalog's
`pins.lock.yaml` from that source repository. Archive the entire chart subtree at
the path above, preserving file bytes, modes and symlink targets, and include the
root `LICENSE` and `NOTICE` if present. The current archives use sorted entries,
zero uid/gid/mtime, empty owner/group names and a gzip header with no filename and
mtime zero. Record the new archive hash here and review the upstream diff before
changing a pin; never rename an old fixture to impersonate a new revision.
