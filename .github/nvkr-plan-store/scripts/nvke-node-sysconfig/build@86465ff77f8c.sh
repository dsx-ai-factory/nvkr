mkdir -p /src/nvkr-output/work/os-image/packages /src/nvkr-output/sysconfig
cp -a os-image/packages/nvke-node-sysconfig /src/nvkr-output/work/os-image/packages/
cp -a os-image/files /src/nvkr-output/work/os-image/
DEB_VERSION=0.1.0 NFPM_BIN=/usr/local/bin/nfpm \
  /src/nvkr-output/work/os-image/packages/nvke-node-sysconfig/packaging/build-deb.sh \
  /src/nvkr-output/sysconfig
packages=(/src/nvkr-output/sysconfig/*.deb)
test "${#packages[@]}" -eq 1
package=/src/nvkr-output/sysconfig/nvke-node-sysconfig_0.1.0_all.deb
test -f "$package"
test ! -L "$package"
test "$(dpkg-deb --field "$package" Package)" = nvke-node-sysconfig
test "$(dpkg-deb --field "$package" Architecture)" = all
test "$(dpkg-deb --field "$package" Version)" = 0.1.0
# Only .debs enter the composer; exclude indexes and staging directories.
cd /src/nvkr-output/sysconfig
tar --format=ustar --sort=name --mtime="@$SOURCE_DATE_EPOCH" \
  --owner=0 --group=0 --numeric-owner \
  -cf /src/nvkr-output/nvke-node-sysconfig.tar -- *.deb
