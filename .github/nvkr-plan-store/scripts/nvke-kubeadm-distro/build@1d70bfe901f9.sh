mkdir -p /src/nvkr-output/work /src/nvkr-output/kubeadm-distro
cp -a os-image/packages/kubeadm-distro /src/nvkr-output/work/
versions=(v1.36.3 v1.35.3)
for version in "${versions[@]}"; do
  PEER_VERSIONS="${versions[*]}" DEB_REVISION=1 \
    NFPM_BIN=/usr/local/bin/nfpm ARCH={{.Arch}} \
    /src/nvkr-output/work/kubeadm-distro/packaging/build-deb.sh \
    "$version" "/src/os-image/packages/kubeadm-distro/dist/$version" \
    /src/nvkr-output/kubeadm-distro
done
packages=("/src/nvkr-output/kubeadm-distro"/*.deb)
test "${#packages[@]}" -eq "${#versions[@]}"
for version in "${versions[@]}"; do
  package="/src/nvkr-output/kubeadm-distro/nvke-kubeadm-distro-${version#v}_1_{{.Arch}}.deb"
  test -f "$package"
  test "$(dpkg-deb --field "$package" Package)" = "nvke-kubeadm-distro-${version#v}"
  test "$(dpkg-deb --field "$package" Architecture)" = "{{.Arch}}"
done
tar --sort=name --mtime="@$SOURCE_DATE_EPOCH" --owner=0 --group=0 \
  --numeric-owner -C /src/nvkr-output/kubeadm-distro \
  -cf /src/nvkr-output/nvke-kubeadm-distro.tar .
