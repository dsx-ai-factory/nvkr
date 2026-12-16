# Shared catalog declarations

Edit a shared source or producer here, then update the exact `sha256` on every importing registry.
These files own instructions, not release selections. Each consumer retains its own machine-managed
`pins.lock.yaml`, so updating one cohort does not silently update another. Run `nvkr catalog validate --catalog`
for each consumer and `make workflows-check` after changing a shared declaration.

| Owner | Declarations | Consumers |
|---|---|---|
| [build-actions](build-actions.yaml) | `checkout`, `download-artifact`, `google-auth`, `setup-go`, `upload-artifact` | `nvke`, `nvidia-workload-identity` |
| [capnico](capnico.yaml) | `capnico` | `capnico`, `nvke` |
| [controller-profiles](controller-profiles.yaml) | `nvke-profiles` | `nvke` |
| [installer-tools](installer-tools.yaml) | `clusterctl`, `helm-linux` (source and component), `kind`, `kubectl`, `oras` | `tools` |
| [native-tools](native-tools.yaml) | `native-capi-exec-init-image` | `tools` |
| [node-images](node-images.yaml) | `nvke-os`, `nvke-cni-calico-source`, `nvke-kubeadm-distro-source`, `nvke-spire-agent-source`, `nvke-node-sysconfig-source`, `nvke-node-sysconfig`, `nvke-node-boot`, `nvke-node-identity`, `nvke-doca-ovs-source`, `nvke-doca-ovs`, `nvke-image-inputs`, `nvke-patched-installer-iso`, `nvke-patched-installer-iso-amd64`, `nvke-spire-agent`, `ubuntu-installer-iso`, `ubuntu-installer-iso-amd64` | `node-images` |
| [nvidia-workload-identity](nvidia-workload-identity.yaml) | `nvidia-workload-identity`, `dsx-imds-node-attestor-agent` | `nvidia-workload-identity`, `node-images` |
| [nvke](nvke.yaml) | `nvke-cli`, `nvke-cli-local-site-arm64`, `nvke-controller` (source and component), `nvkectl`, `nvkectl-release` | `nvke` |
| [syft](syft.yaml) | `syft-arm64`, `syft` | `nvke`, `tools` |
| [kubernetes-tools](kubernetes-tools.yaml) | `kubectl` | `kubernetes-conformance` |

Registries explicitly map local names to fragment names. `sourceNames` changes only an imported
component's source key; commands, stamps and material edges remain exact declarations. Names such as
`nvkectl-release` distinguish different recipes from the same upstream repository. Platform, packaging,
patch and version variants stay in their consuming registries when their recipes differ.

Fragments have no nested imports, overrides, wildcards, patches or pins. Duplicate selected names fail.
A digest mismatch fails before loading or pinning a catalog. To obtain the new file hash after an edit, use
`shasum -a 256 inputs/catalogs/shared/<owner>.yaml` from the repository root, and update every matching import.
The schema and bounds are specified in [ADR-22](../../../docs/adr/0022-catalog-pinning-and-the-lock-contract.md).

For example, a domain registry one directory below `catalogs/` can select the shared checkout source:

```yaml
imports:
  - path: ../shared/build-actions.yaml
    sha256: 9b03582303c0ee5f475c61f8e8fd2c755e1c1e70bba3434160bc412b832fbd51
    sources:
      checkout: checkout
```

Its lock continues to contain the exact `checkout` action pin. The fragment supplies the repository and
version constraint. Other sources in that fragment are not selected implicitly.
