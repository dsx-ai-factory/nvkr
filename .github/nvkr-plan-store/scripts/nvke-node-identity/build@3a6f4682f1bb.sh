# The package is Architecture: all. Its Makefile owns the version and
# also writes a flat apt index, which the composer rejects, so archive
# only the deb.
mkdir -p /src/nvkr-output/nvke-node-identity
make -C /src/os-image/packages/nvke-node-identity debs \
  NFPM_BIN=/usr/local/bin/nfpm OUT_DIR=/src/nvkr-output/nvke-node-identity
packages=(/src/nvkr-output/nvke-node-identity/nvke-node-identity_*_all.deb)
test "${#packages[@]}" -eq 1
test -f "${packages[0]}"
test "$(dpkg-deb --field "${packages[0]}" Package)" = nvke-node-identity
test "$(dpkg-deb --field "${packages[0]}" Architecture)" = all
tar --format=ustar --sort=name --mtime="@$SOURCE_DATE_EPOCH" \
  --owner=0 --group=0 --numeric-owner --mode=0644 \
  -C /src/nvkr-output/nvke-node-identity \
  -cf /src/nvkr-output/nvke-node-identity.tar -- "$(basename "${packages[0]}")"
