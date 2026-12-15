# Kubernetes conformance tools on ARM64

This ordinary Definition produces four named Linux ARM64 outputs: source-built
`hydrophone-arm64` and `kubectl-arm64` executable bundles, plus acquired
`conformance-image-arm64` and `busybox-image-arm64` OCI images. The existing
catalog, source preparation, offline build, observation and packaging machinery
owns acquisition. It does not require manually installed harness binaries.

Hydrophone retains upstream commit
`5fe47daaff5fe025215cb257118dc2a0e643e1d6`. Its declared vendor command updates
four existing modules before vendoring: `golang.org/x/net` 0.60.0, `x/text` 0.42.0,
`x/sys` 0.48.0 and `x/term` 0.46.0. Kubernetes selects v1.37.4 commit
`f1f5c455cad34a306c94bf844cc68f5feb1ee861` and retains its source-owned dependency
versions, including OpenTelemetry 1.44.0 and `golang.org/x/net` 0.62.0. The former
kubectl dependency overrides are removed because they would downgrade this source.
Hydrophone remains a transformed source recipe. The shared kubectl build recipe
conservatively reports version `v1.37.4-dirty` and tree state `dirty` in both
upstream version packages; that stamp does not claim pristine build execution.

Each source command checks exact module/workspace hashes (before and after preparation),
downloads the complete dependency closure, and vendors before the build runs
with network disabled. Run `go version` in the selected native toolchain image
and review the resulting dependency closure before admitting its outputs.
Generated locks are maintained by `catalog pin` and `catalog pin-artifacts`,
not edited by hand.

The Hydrophone component applies the hash-bound `patches/bounded-download.patch`
after source vendoring. It limits each downloaded log/report to 64 MiB and exec
stderr to 1 MiB, cancels the stream on overflow/write failure, and exposes a final
filename only after a successful transfer and file close. Staging and final files
use mode `0600`; staging files are removed after failed transfers, and late
client-go writes are rejected. The ordinary offline build runs the focused
patched client tests before compiling the binary. These limits cover this
maintained catalog producer, not arbitrary authenticated tools.
The adapter disables upstream progress-status collection, whose separate exec
buffer path is therefore unused by this invocation.

Before using newly produced tools, run the upstream Hydrophone tests, the
kubectl version/get/apply tests, and source and binary vulnerability scans against
the current database. Record the exact source, dependency closure, produced bytes,
scanner version and database revision with the Run artifacts. Repeat these checks
when a source, patch, dependency or toolchain pin changes. The commands below are
reproduction procedures, not a recorded acceptance result for either architecture
or for hosted publication.

The shared native demo's two ARM64 conformance Definitions select
`conformance-image-1-37` for the Kubernetes 1.37.4 suite and `kubectl` for the
source-built 1.37.4 clients. Both its NVIDIA and upstream OVN paths obtain the
site and tenant version from the rc.5 NVKE installer template, which selects
1.37.4. The default AMD64 `nightly-go` installer now follows the same release
pin and version, although its Definition does not select conformance. See the
[installer selections](../../../docs/local-nvke-demo.md#native-linux-and-mac-path).
The `demo-1.37` tool-only selection shares the repinned 1.37.4 suite and kubectl;
none of these input selections establishes a successful conformance run.
The parent tool-only Definition retains Hydrophone's original image selection.
The older `demo-1.34`, `conformance-image-1-36` and Hydrophone-selected image
producers retain their independent diagnostic scope; they are not selected by
the current native demo's conformance Definitions.

The parent Definition retains its original diagnostic image selection; the native
demo uses the versioned suite producer above. Acquired images carry no upstream
evidence (`evidence: none`) and retain their native manifest digests. Their generated SBOMs currently contain no package or
license inventory; acquisition and blob integrity do not establish image CVE or
license clearance. The Hydrophone source pin records selection recipe provenance,
not an upstream build/signature claim for those images.

```sh
bin/nvkr definition validate \
  --definition inputs/definitions/kubernetes-conformance-arm64/definition.yaml
bin/nvkr run plan \
  --definition inputs/definitions/kubernetes-conformance-arm64/definition.yaml \
  --environment inputs/environments/local-conformance-tools-arm64.yaml \
  --format json
bin/nvkr run local \
  --definition inputs/definitions/kubernetes-conformance-arm64/definition.yaml \
  --environment inputs/environments/local-conformance-tools-arm64.yaml \
  --attempt conformance-tools-arm64-01
```

Use a fresh attempt. Planning is `static-unqualified`; local execution produces
unqualified diagnostic artifacts. Running this Definition does not contact a
cluster, run Kubernetes conformance, publish, sign or issue qualification
receipts. The current validation adapter consumes authenticated published tool outputs; a
local Run description cannot restore that capability. To use these producers
with the published product source, select their catalog components as ordinary
outputs in the product Definition and publish them through its existing Run.
Validation may use the same publication root for product and tools, with exact
output/member/platform selection and the separate deployed-artifact mapping.
