#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Steps of the qcow-imager nested build. The Dockerfile sets the network and
# privilege of each step; this script never widens them.
set -eu

packages=/nvkr/packages

# Retry the whole APT command a bounded number of times.
# toolchains/nvkr-packer owns this retry loop and the snapshot source entry
# (its Dockerfile and ubuntu-sources.sh). A catalog can inline only its own
# files, so both are copied here. The source entry below differs on purpose:
# all four components, one architecture, and no snapshot mirror override.
apt_get() {
    attempt=1
    until DEBIAN_FRONTEND=noninteractive /usr/bin/apt-get -o Acquire::Retries=3 \
        -o Acquire::http::Timeout=30 -o Acquire::https::Timeout=30 "$@"; do
        status=$?
        [ "$attempt" -lt 3 ] || return "$status"
        printf 'apt-get failed (exit %s); retry %s/3 in %ss\n' "$status" "$((attempt + 1))" "$((attempt * 15))" >&2
        sleep "$((attempt * 15))"
        attempt=$((attempt + 1))
    done
}

deb_file() {
    printf '%s_%s_%s.deb' "$1" "$(printf '%s' "$2" | sed 's/:/%3a/g')" "$3"
}

# Fetch exactly the inventory from the dated snapshot, then fail on any
# missing, extra, renamed or changed package.
acquire() {
    snapshot=$1
    arch=$2
    case "$snapshot" in
        [0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]T[0-9][0-9][0-9][0-9][0-9][0-9]Z) ;;
        *) echo 'invalid Ubuntu snapshot timestamp' >&2; exit 1 ;;
    esac
    case "$arch" in
        amd64|arm64) ;;
        *) echo 'unsupported imager architecture' >&2; exit 1 ;;
    esac

    work=$(mktemp -d)
    # One package per line: name version architecture sha256.
    grep -v '^#' /nvkr/inventory.lock >"$work/inventory" || true
    if [ ! -s "$work/inventory" ] ||
        grep -Evq "^[a-z0-9][a-z0-9+.-]+ [A-Za-z0-9.+~:-]+ ($arch|all) [0-9a-f]{64}\$" "$work/inventory" ||
        ! LC_ALL=C sort -c -u -k1,1 "$work/inventory"; then
        echo 'package inventory is empty, malformed, unsorted or names a package twice' >&2
        exit 1
    fi

    rm -f /etc/apt/sources.list /etc/apt/sources.list.d/*
    printf '%s\n' 'Types: deb' "URIs: https://snapshot.ubuntu.com/ubuntu/$snapshot" \
        'Suites: resolute resolute-updates resolute-security' \
        'Components: main restricted universe multiverse' "Architectures: $arch" \
        'Signed-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg' >/etc/apt/sources.list.d/snapshot.sources
    printf '%s\n' 'Acquire::https::CaInfo "/etc/ssl/certs/ca-certificates.crt";' >/etc/apt/apt.conf.d/99nvkr-ca
    apt_get update --error-on=any

    mkdir -p "$packages"
    cd "$packages"
    # shellcheck disable=SC2046 # one name=version word per inventory line
    set -- $(awk '{ print $1 "=" $2 }' "$work/inventory")
    apt_get download "$@"

    while read -r name version pkgarch sha256; do
        file=$(deb_file "$name" "$version" "$pkgarch")
        printf '%s  %s\n' "$sha256" "$file" >>"$work/sha256"
        printf '%s\n' "$file" >>"$work/expected"
    done <"$work/inventory"
    sha256sum -c --strict --quiet "$work/sha256"
    find . -mindepth 1 -maxdepth 1 | sed 's|^\./||' | LC_ALL=C sort >"$work/actual"
    LC_ALL=C sort "$work/expected" | cmp -s - "$work/actual" || {
        echo 'acquired packages differ from the inventory' >&2
        exit 1
    }

    # A flat index of the verified files, with the inventory digest of each.
    while read -r name version pkgarch sha256; do
        file=$(deb_file "$name" "$version" "$pkgarch")
        [ "$(dpkg-deb -f "$file" Package)" = "$name" ] &&
            [ "$(dpkg-deb -f "$file" Version)" = "$version" ] &&
            [ "$(dpkg-deb -f "$file" Architecture)" = "$pkgarch" ] || {
            echo "package $file differs from its inventory entry" >&2
            exit 1
        }
        dpkg-deb -f "$file"
        printf 'Filename: ./%s\nSize: %s\nSHA256: %s\n\n' "$file" "$(stat -c %s "$file")" "$sha256"
    done <"$work/inventory" >"$work/Packages"
    install -m 0644 "$work/Packages" "$packages/Packages"
    rm -rf "$work" /var/lib/apt/lists/* /etc/apt/sources.list.d/snapshot.sources /etc/apt/apt.conf.d/99nvkr-ca
}

# Install what mkosi needs on its host from the verified packages only.
runtime() {
    rm -f /etc/apt/sources.list /etc/apt/sources.list.d/*
    printf '%s\n' 'Types: deb' "URIs: file://$packages" 'Suites: ./' 'Trusted: yes' \
        >/etc/apt/sources.list.d/nvkr.sources
    apt_get update
    apt_get install --yes --no-install-recommends apt-utils python3
    rm -rf /var/lib/apt/lists/* /etc/apt/sources.list.d/nvkr.sources
}

# The same mkosi call as upstream's mkosi-build-qcow-imager task, without its task
# runner. Changed: no network, the verified packages as the only package source
# for the image and for mkosi's tools tree, no root password and no SSH server.
build() {
    profile=$1
    work=/nvkr/work
    stage=$work/stage/$profile
    mkdir -p "$stage/opt/forge" "$work/out" "$work/package-cache" "$work/cache" /nvkr/out
    cp -a /nvkr/source/pxe "$work/pxe"
    cp "$work/pxe/common_files/disk_imaging.sh" "$stage/opt/forge/disk_imaging.sh"
    cd "$work/pxe"
    # Take the SSH server out of upstream's package list.
    conf=mkosi.profiles/$profile/mkosi.conf
    grep -q '^ *openssh-server$' "$conf" || {
        echo 'upstream profile no longer lists openssh-server' >&2
        exit 1
    }
    sed -i '/^ *openssh-server$/d' "$conf"
    PATH=$PATH:/sbin mkosi/bin/mkosi --profile "$profile" --output-dir="$work/out" \
        --package-cache-directory="$work/package-cache" --extra-tree="$stage" \
        --with-network=no --cache-only=always --cache-directory="$work/cache" \
        --package-directory="$packages" --tools-tree-package-directory="$packages" \
        --manifest-format=json \
        --root-password= "--remove-files=/etc/ssh/ssh_host_*" build
    install -m 0644 "$work/out/qcow-imager.efi" /nvkr/out/qcow-imager.efi
    # Only the image's dpkg database belongs in the SBOM. The acquisition
    # lock also includes packages for the build host and mkosi's tools tree.
    test -s "$work/out/qcow-imager.manifest"
    (
        cd /nvkr/out
        sha256sum qcow-imager.efi
        cat "$work/out/qcow-imager.manifest"
    ) >/nvkr/out/qcow-imager.efi.manifest
    rm -rf "$work"
}

case "${1:-}" in
    acquire) acquire "$2" "$3" ;;
    runtime) runtime ;;
    build) build "$2" ;;
    *) echo 'unknown imager step' >&2; exit 1 ;;
esac
