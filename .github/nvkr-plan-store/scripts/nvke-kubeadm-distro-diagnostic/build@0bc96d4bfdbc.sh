mkdir -p /src/nvkr-output/work /src/nvkr-output/kubeadm-distro
cp -a os-image/packages/kubeadm-distro /src/nvkr-output/work/
# NVKE owns the Debian revision; take it from the checked-out source, as its Makefile does.
# Only one unconditional `DEB_REVISION ?= N` is read. The scan joins continued lines and treats a tab-led line as a
# recipe only after a rule line. The Makefile may use no conditional or define directive, with or without modifiers,
# no eval function and no .RECIPEPREFIX anywhere, and no `$` before `=` outside a recipe, which refuses computed
# assignment names and also target-specific assignments on computed targets. The declaration may not be continued
# from a previous line, and no other line may mention DEB_REVISION except as the whole word
# `DEB_REVISION="$(DEB_REVISION)"` in a recipe. Assignments in included files are not detected. A scan that fails
# to run refuses the build.
problem=$(awk '
  function refuse(why) { if (problem == "") problem = why }
  function scan(line, tab, joined,    i, n, word) {
    if (!tab && line !~ /^[[:space:]]*(#|$)/) inrule = line ~ /^[^=#]*:([^=]|$)/ && line !~ /^[^=#:]*:+=/
    recipe = tab && inrule
    if (line ~ /[$][({]eval([[:space:]]|$)/) refuse("an eval function")
    if (!recipe && line ~ /^[^=#]*\$[^=#]*=/) refuse("a $ reference before = outside a recipe")
    n = split(line, word, /[[:space:]]+/)
    for (i = 1; i <= n; i++) if (word[i] ~ /DEB_REVISION/ && !(recipe && word[i] == "DEB_REVISION=\"$(DEB_REVISION)\"")) {
      mentions++
      if (joined) refuse("a declaration continued from the previous line")
      break
    }
  }
  /^[[:space:]]*((override|export|unexport|private)[[:space:]]+)*(ifdef|ifndef|ifeq|ifneq|define)([[:space:](]|$)/ { refuse("a conditional or define directive") }
  /\.RECIPEPREFIX/ { refuse("a custom recipe prefix") }
  {
    if (held == "") { logical = $0; tab = /^\t/; joined = 0 } else { logical = held " " $0; joined = 1 }
    if (/\\$/) { held = substr(logical, 1, length(logical) - 1); next }
    held = ""
    scan(logical, tab, joined)
  }
  END {
    if (held != "") scan(held, tab, joined)
    if (mentions != 1) refuse(mentions + 0 " lines mentioning DEB_REVISION outside recipe pass-throughs; only its declaration may")
    print (problem == "" ? "none" : problem)
  }' os-image/packages/kubeadm-distro/Makefile) || { echo "kubeadm-distro DEB_REVISION must be one positive integer; the Makefile scan failed" >&2; exit 1; }
test "$problem" = none || { echo "kubeadm-distro DEB_REVISION must be one positive integer; the Makefile has $problem" >&2; exit 1; }
revision=$(sed -n 's/^DEB_REVISION ?= //p' os-image/packages/kubeadm-distro/Makefile)
case "$revision" in ''|*[!0-9]*|0*) echo "kubeadm-distro DEB_REVISION must be one positive integer declared exactly as 'DEB_REVISION ?= <N>': '$revision'" >&2; exit 1 ;; esac
versions=(v1.37.4 v1.36.8 v1.35.12)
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
