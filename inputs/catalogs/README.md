# Catalog ownership

Each maintained catalog entrypoint owns one `registry.yaml` and `pins.lock.yaml` pair.
Architecture, Kubernetes version and site flavor are explicit producer selections within these catalogs;
Definitions select the required producers and concrete platforms. Shared declaration owners remain in
[`shared/`](shared/README.md), with digest-pinned imports and independent consuming locks.

Catalog metadata names match slash-separated paths relative to this directory, for example `ovn/nvidia`.
Legacy names remain readable in old catalog releases and captured Plans. A metadata rename changes catalog
snapshot and dependent Plan identities, so overlays, name-keyed local toolchain bindings and generated
consumers move together. Producer keys and pins keep their existing contracts.

| Catalog | Pin cohort and ownership |
|---|---|
| [`accelerated-clusters`](accelerated-clusters/registry.yaml) | NVIDIA AICR source products and acquired CLI release; independent AICR releases |
| [`capnico`](capnico/registry.yaml) | Cluster API provider for NICo; its own upstream repository and release selection |
| [`kubernetes-conformance`](kubernetes-conformance/registry.yaml) | Kubernetes test-version cohorts and Hydrophone; selected independently of the NVKE controller release |
| [`local-path-provisioner`](local-path-provisioner/registry.yaml) | Rancher provisioner release, chart and helper-image pins |
| [`management-clusters`](management-clusters/README.md) | Shared management recipe tree, `site-capnico` config and native AICR v1.5.0 producers; the release composite selects `site-capnico`, while the seed config remains pending |
| [`nico`](nico/registry.yaml) | Infra-controller release with NICo/Core/Flow products; independent of NVKE |
| [`nvidia-workload-identity`](nvidia-workload-identity/registry.yaml) | DSX IMDS NodeAttestor agent executable; independently pinned WLI source and builders, shared action declarations; independent build-only bundle outside NVKE composite membership |
| [`node-images`](node-images/registry.yaml) | OS-image material and builder cohorts, with release and diagnostic variants and ordered overlays |
| [`nvke`](nvke/registry.yaml) | NVKE release, module-tag and site producer variants, including controller profiles |
| [`nvsentinel`](nvsentinel/registry.yaml) | NVSentinel release and development products; independent upstream cadence |
| [`ovn/nvidia`](ovn/nvidia/registry.yaml) | NVIDIA OVN fork release and patch cohort |
| [`ovn/upstream`](ovn/upstream/registry.yaml) | Upstream OVN release cohort; it cannot advance the NVIDIA fork's pins |
| [`runtime-dependencies`](runtime-dependencies/registry.yaml) | Acquired runtime-image cohort, independently pinned from source-built NVKE producers |
| [`tools`](tools/registry.yaml) | Native tools, operator release versions, installer packaging and simulator producers |

The two OVN catalogs remain separate because their upstream repositories and release constraints are
independent. The other domain boundaries retain independently selected pin cohorts. The experimental
public OS inputs remain under [`../experiments/public-os-sources`](../experiments/public-os-sources/README.md).

## Platforms and variants

Release tools with the same version and acquisition contract share one source and producer across their
available platforms. `tool.platforms` is a sorted list; URL and archive members render `{{.OS}}` and
`{{.Arch}}`. The lock's `tools` entries retain the exact archive, executable and companion digests for each
platform. A missing platform fails rather than borrowing another platform's asset. Definitions continue to
select concrete native outputs; this does not introduce executable image-index publication.

Native tool names are `clusterctl`, `helm`, `kind`, `kubectl`, `oras`, `packer` and `packer-plugin-qemu`.
Operator Helm and kubectl retain their different versions as `helm-operator` and `kubectl-operator`.
Installer source builds and raw-output variants remain distinct because their build recipes or packaging
contracts differ from acquired release executables. Site and Kubernetes-version variants likewise retain
explicit names and pins. Renaming a producer changes its Build Digest; it does not authorize changing its
source revision, build command, native toolchain or acquired bytes.

[`node-images/variants/`](node-images/variants/) contains predecessor-bound producer replacements and
runtime selections, not catalog entrypoints. The Ubuntu 24 overlay applies directly to the node-images
catalog. NVIDIA OVN producer copies are generated through `inputs/policies/ovn-producer-overlays.json`;
regenerate those copies and their predecessor bindings after editing their owner.

## Management-cluster ownership

[ADR-34](../../docs/adr/0034-management-cluster-bundle-inputs.md) assigns one shared external AICR tree to
`management-clusters/recipes/` and one config per bundle to `management-clusters/configs/`. The [catalog guide](management-clusters/README.md) describes the implemented site config
and its fixture checks. The producer registry and lock stay at that catalog's root;
a fixture inventory belongs in `testdata/`, outside captured recipe files.
[CODEOWNERS](../../.github/CODEOWNERS) requests review from `@dsx-ai-factory/nvke-write` for recipe
and config changes, including values, bindings, install order and roles. NVKR maintainers own tool pins and
execution contracts.

Declared `files` subtrees are excluded from producer-registry discovery, including maintenance. A non-NVKR
`recipes/registry.yaml` is read as AICR data; an NVKR registry inside an owned subtree is rejected as an
ownership error. Ordinary nested producer catalogs outside those subtrees remain discoverable.
An explicitly imported fragment already listed in the maintenance inventory remains a maintenance input
even inside a captured subtree; repinning may update its bytes and the importing registry's digest.
Discovery filtering, content capture and directory material staging are implemented and contract-tested.
The separate
`aicr` to `accelerated-clusters` rename must coordinate locators and generated Plans without renaming
Release members. No rename or generated-file change is made by the contract update.

## Declaration and file ownership

Fragments contain no locks or nested imports. Registries select exact named declarations with a file hash;
duplicate names fail rather than override. A fragment edit requires updating every consuming hash and
validating each consumer. Equal upstream URLs alone do not establish equal recipes or release cohorts.

Former leaf registry and lock files are merged into their domain pairs. Their handwritten patches and
notes are retained under the destination domain. Notes describe the relevant selection, while the domain
registry is the current entrypoint. The generated workflows and Definitions use the new domain paths.

Plan and graph comparisons establish preserved producer inputs and native pins. They do not establish a
fresh upstream build, exact-byte reproduction of a source build, hosted execution or runtime acceptance.

The [NVKE MachineImage candidate](nvke/machineimage/README.md) is a standalone catalog script and maintained
template checked against a CRD read from pinned NVKE source. It is not a registered producer and changes
no maintained output selection, Plan or Build identity. Production integration remains unavailable.

## Calico image acquisition

Calico's source-vendoring commands select `CNI_DOCKERHUB_MIRROR=mirror.gcr.io`
inside the vendor container. The node-image catalog imports this command from
the shared fragment for release and diagnostic producers; the NVSentinel
experiment declares its own copy.
Outer job environment variables are not forwarded into that container.
This is a best-effort mitigation for [Docker Hub rate limiting](https://github.com/dsx-ai-factory/nvkr/issues/403):
NVKE falls back to Docker Hub when an exact digest is missing, and retries the
canonical image set if the mirrored transfer fails. See the pinned
[node-image bundle helper](https://github.com/dsx-ai-factory/nvke/blob/2cfd00081b468d85a4894ec17e9deac13c9d8169/os-image/packages/cni-common/bundle-lib.sh#L257)
and [NVSentinel experiment bundle helper](https://github.com/dsx-ai-factory/nvke/blob/ff21ba8c07cafff74b68e238a8876af11e5beded/os-image/packages/cni-common/bundle-lib.sh#L167)
for digest selection and transfer fallback. Quay references are untouched;
locked image digests and installed names stay unchanged. The public mirror has
[no retention guarantee](https://docs.cloud.google.com/artifact-registry/docs/pull-cached-dockerhub-images).
[Issue 412](https://github.com/dsx-ai-factory/nvkr/issues/412)
tracks the durable NVKR-owned authenticated acquisition and NVKE offline bundle mode.
