mkdir -p /src/nvkr-output/work /src/nvkr-output/kubeadm-distro
cp -a os-image/packages/kubeadm-distro /src/nvkr-output/work/
# NVKE owns the Debian revision; take it from the checked-out source, as its Makefile does.
# Only one unconditional `DEB_REVISION ?= N` is read: the Makefile may use no conditional or define directive and no
# computed assignment name, and may mention DEB_REVISION on no other line except its `DEB_REVISION="$(DEB_REVISION)"`
# pass-through in a tab-led recipe line. Assignments in included files and a declaration swallowed by a preceding
# line continuation are not detected.
! grep -qE '^[[:space:]]*(ifdef|ifndef|ifeq|ifneq|define)([[:space:]]|$)' os-image/packages/kubeadm-distro/Makefile || { echo "kubeadm-distro DEB_REVISION must be one positive integer in a Makefile without conditional or define directives" >&2; exit 1; }
! awk '!/^\t/ && /^[^=#]*\$[({][^=#]*=/ { found = 1 } END { exit !found }' os-image/packages/kubeadm-distro/Makefile || { echo "kubeadm-distro DEB_REVISION must be one positive integer in a Makefile without computed assignment names" >&2; exit 1; }
mentions=$(awk '{ line = $0; if (line ~ /^\t/) gsub(/DEB_REVISION="\$\(DEB_REVISION\)"/, "", line); if (line ~ /DEB_REVISION/) n++ } END { print n + 0 }' os-image/packages/kubeadm-distro/Makefile)
test "$mentions" = 1 || { echo "kubeadm-distro DEB_REVISION must be one positive integer assigned once; found $mentions mentions" >&2; exit 1; }
revision=$(sed -n 's/^DEB_REVISION ?= //p' os-image/packages/kubeadm-distro/Makefile)
case "$revision" in ''|*[!0-9]*|0*) echo "kubeadm-distro DEB_REVISION must be one positive integer declared exactly as 'DEB_REVISION ?= <N>': '$revision'" >&2; exit 1 ;; esac
versions=(v1.36.3 v1.35.3)
for version in "${versions[@]}"; do
  PEER_VERSIONS="${versions[*]}" DEB_REVISION="$revision" \
    NFPM_BIN=/usr/local/bin/nfpm ARCH={{.Arch}} \
    /src/nvkr-output/work/kubeadm-distro/packaging/build-deb.sh \
    "$version" "/src/os-image/packages/kubeadm-distro/dist/$version" \
    /src/nvkr-output/kubeadm-distro
done
packages=("/src/nvkr-output/kubeadm-distro"/*.deb)
test "${#packages[@]}" -eq "${#versions[@]}"
for version in "${versions[@]}"; do
  package="/src/nvkr-output/kubeadm-distro/nvke-kubeadm-distro-${version#v}_${revision}_{{.Arch}}.deb"
  test -f "$package"
  test "$(dpkg-deb --field "$package" Package)" = "nvke-kubeadm-distro-${version#v}"
  test "$(dpkg-deb --field "$package" Architecture)" = "{{.Arch}}"
  test "$(dpkg-deb --field "$package" Version)" = "$revision"
done
tar --sort=name --mtime="@$SOURCE_DATE_EPOCH" --owner=0 --group=0 \
  --numeric-owner -C /src/nvkr-output/kubeadm-distro \
  -cf /src/nvkr-output/nvke-kubeadm-distro.tar .
