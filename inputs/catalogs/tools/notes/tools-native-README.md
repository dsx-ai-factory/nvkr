# Native NVKE tool selections

The parent tools catalog owns one source registry and machine-managed lock for Mac ARM64 and Linux ARM64/AMD64. The Mac and Linux Definitions select platform-specific outputs from this same catalog. Deployment orchestration remains shared Go code.

The retired standalone simulator catalog is consolidated here: Linux and Mac demo selections use the same producer and source lock. The SQLite server requires CGO. Linux uses its static source build; local Mac preparation binds the installed Go SDK and Apple Clang through NVKR before the same tool Run. The demo dependency owner invokes that preparation automatically on Mac. It downloads no compiler, and the native Go execution lane cannot publish or sign. The API-only simulator CLI remains CGO-free. The source-owned installer archive and Linux site runtime are shared. Source producers consume their pinned upstream code and module files unchanged; dependency preparation verifies those module files before and after vendoring.

Upstream acquired executables share platform-neutral producer IDs (`clusterctl`, `helm`, `kind`, `kubectl`,
`oras`). Each source declares its available platforms and locks each exact native asset. After NVKR verifies
and extracts the selected bundle, the downstream adapter creates its private command view and verifies every
copied file against the bundle entry. Immutable Run outputs are never rewritten. Mac-only vmnet producers
are not selected by Linux outputs.

The installer archive includes NVKE’s shipped site-spec template. The native adapter reads its Kubernetes default from the verified installer payload and rechecks the original bytes before site startup and tenant operations; the version is not a CLI constant. Site packages, tenant requests, node readiness and the conformance configuration use that same selection.

Native bootstrap and tenant requests use the selected unmodified NVKE interfaces. The Mac site adds a real QEMU software TPM through NICoSim’s supported executable override, using installed QEMU, swtpm and libtpms. Linux retains libvirt’s TPM device. Catalog validation and bounded device/network probes do not establish guest attestation or full native runtime acceptance.

The selected Darwin NICoSim requires the genuine `vmnet-client` command and its `--unprivileged` option.
The vmnet pair therefore uses upstream v0.10.0: [v0.11.0](https://github.com/nirs/vmnet-helper/releases/tag/v0.11.0)
renamed that command to `vmnet-run` and removed the option. Private extraction does not satisfy NICoSim's
installed-path lookup. It searches `/opt/vmnet-helper/bin/vmnet-client` and Homebrew's `libexec` locations;
the upstream client itself requires `/opt/vmnet-helper/bin/vmnet-helper`. This unprivileged route requires
macOS 26 or later. Host installation and a successful guest-network test remain separate prerequisites.
Before starting the bridge or NICoSim, the demo compares that first installed client and its helper
against the selected verified tool-bundle bytes. A missing, unsafe or mismatched installed pair returns
a capability error; it does not fall back to a later installation or install host tools.

Use the existing CLI to change pins. QEMU, firmware, ISO utilities and host privileges are prerequisites; these tool bundles do not install them. See the [operational guide](../../../../docs/local-nvke-demo.md#native-linux-and-mac-path) and its runtime evidence limits.

`nvkr-site-identity` is an exact commit self-pin to this repository. `catalog bump`
rejects commit-mode pins; update it explicitly with `catalog pin --commit` after
the helper changes. Preserve the pinned commit when updating a PR branch. After a
squash merge, re-pin it to that commit on `main` in a follow-up change so the helper
has canonical-main provenance. A PR-branch self-pin does not establish that provenance.
The selected canonical-main revision uses Go 1.27.4 and the `demos/nvke` module.
Both dependency preparation and compilation require its exact `.go-version`.
Vendoring runs in that nested module and checks both module files and the root
module files used by its local replacement before and after preparation. The
build writes the helper to the repository-root `bin/` artifact path.

Packer 1.15.4 and its QEMU plugin 1.1.6 have separate Darwin and Linux ARM64 acquisitions in this same catalog, using the versions already selected by the Packer toolchain lock. Their ZIP carriers and selected executable bytes have independent CLI-managed pins. These acquisitions do not by themselves admit native Mac image execution or establish a successful QCOW build. They do not install tools globally or publish artifacts.

The same pinned `nerdctl` source producer supports Darwin ARM64 and Linux ARM64/AMD64. Both host tool bundles
select it under its conventional command name; the site-startup bundle separately selects Linux guest bytes.
The native CLI requires a containerd endpoint. Both hosts use an owned private Lima backend through
its upstream `nerdctl.lima` entry point for temporary bootstrap; NVKE and Kind orchestration remain on the host.
The Linux Lima candidate remains restricted to the explicitly approved private diagnostic pilot; its outstanding
binary-scan finding is not cleared by tool compilation or demo checks. Installing the CLI does not create a
containerd daemon or make Docker's API a containerd endpoint. Tool acquisition, native compilation and daemon
readiness remain separate from complete demo acceptance.

The tagged-release `native-capi-exec-init-image` pins the CAPI init image parent that NVKE v0.23.0
selects. NVKE main pins its own parent, so the separately reviewed `native-capi-exec-init-image-main`
acquisition follows current main, and exact-main local source preparation for the nightly selects it in
place of the tagged acquisition. The runtime still verifies the source-owned image parent exactly. The
`-main` lock entry keeps the `nvke-deploy` tag, `v0.23.0`, so it does not record which NVKE main commit
selects the parent; each repin change records that commit instead. A nightly that freezes a commit from
before a parent change still selects the newer acquisition and fails the runtime comparison.

When NVKE main changes that parent, repin it in one change:

1. Set the `native-capi-exec-init-image-main` image in `registry.yaml` to NVKE main's index digest.
   Name the full NVKE main commit whose overlays select it in the commit message.
   First read all four `controller/deploy/k8s/capi-spiffe-exec-auth/*.yaml` overlays at that commit:
   every `install-spiffe-exec-plugin` image must name the new repository and index digest, and every
   `spiffe-exec-plugin` volume reference must still match `native-capi-exec-plugin-image`.
2. Run `nvkr catalog pin-artifacts --catalog inputs/catalogs/tools native-capi-exec-init-image-main`.
   It admits the stale lock entry, resolves the new image and rewrites the entry only after resolution
   succeeds; do not delete the entry first.
3. Run `make producer-overlays-generate` to refresh `variants/nightly-go.json`.
4. Run `make maintained-bundles-generate`, then `make workflows-check`.
5. Run both generators again and confirm that nothing under `.github/` or `inputs/` changes.
   `workflows-check` admits refreshed runtime Plan data, so it does not by itself prove byte-for-byte
   regeneration.
6. Update the reviewed parent in `pkg/nvkr/catalog/native_catalog_platforms_test.go`.

`native-capi-exec-plugin-image` has no current-main counterpart, so an NVKE main change to the plugin
image still fails the nightly until both lanes agree again.
