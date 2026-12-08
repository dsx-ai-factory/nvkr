# The package is Architecture: all. Its Makefile owns the version and
# also writes a flat apt index, which the composer rejects, so archive
# only the deb.
mkdir -p /src/nvkr-output/nvke-node-sysconfig
make -C /src/os-image/packages/nvke-node-sysconfig debs \
  NFPM_BIN=/usr/local/bin/nfpm OUT_DIR=/src/nvkr-output/nvke-node-sysconfig
packages=(/src/nvkr-output/nvke-node-sysconfig/nvke-node-sysconfig_*_all.deb)
test "${#packages[@]}" -eq 1
test -f "${packages[0]}"
test "$(dpkg-deb --field "${packages[0]}" Package)" = nvke-node-sysconfig
test "$(dpkg-deb --field "${packages[0]}" Architecture)" = all
tar --format=ustar --sort=name --mtime="@$SOURCE_DATE_EPOCH" \
  --owner=0 --group=0 --numeric-owner \
  -C /src/nvkr-output/nvke-node-sysconfig \
  -cf /src/nvkr-output/nvke-node-sysconfig.tar -- "$(basename "${packages[0]}")"
