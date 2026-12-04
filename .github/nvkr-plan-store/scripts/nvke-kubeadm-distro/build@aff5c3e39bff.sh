mkdir -p /src/nvkr-output/work /src/nvkr-output/kubeadm-distro
cp -a os-image/packages/kubeadm-distro /src/nvkr-output/work/
# NVKE owns the Debian revision; take it from the checked-out source, as its Makefile does.
# Only one unconditional `DEB_REVISION ?= N` is read. The Makefile may use no conditional or define directive, with
# or without modifiers, and no computed assignment name; no line may continue into the declaration; and no other
# line may mention DEB_REVISION except as the whole word `DEB_REVISION="$(DEB_REVISION)"` in a tab-led recipe line.
# Assignments in included files are not detected. A scan that fails to run refuses the build.
problem=$(awk '
  function refuse(why) { if (problem == "") problem = why }
  /^[[:space:]]*((override|export|unexport|private)[[:space:]]+)*(ifdef|ifndef|ifeq|ifneq|define)([^[:alnum:]_]|$)/ { refuse("a conditional or define directive") }
  !/^\t/ && /^[^=#]*\$[^=#]*=/ { refuse("a computed assignment name") }
  {
    for (i = 1; i <= NF; i++) if ($i ~ /DEB_REVISION/ && !(/^\t/ && $i == "DEB_REVISION=\"$(DEB_REVISION)\"")) {
      mentions++
      if (continued) refuse("a declaration continued from the previous line")
      break
    }
    continued = /\\$/
  }
  END {
    if (mentions != 1) refuse(mentions + 0 " lines mentioning DEB_REVISION outside recipe pass-throughs; only its declaration may")
    print (problem == "" ? "none" : problem)
  }' os-image/packages/kubeadm-distro/Makefile) || { echo "kubeadm-distro DEB_REVISION must be one positive integer; the Makefile scan failed" >&2; exit 1; }
test "$problem" = none || { echo "kubeadm-distro DEB_REVISION must be one positive integer; the Makefile has $problem" >&2; exit 1; }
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
