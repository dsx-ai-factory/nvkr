#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Admit only literal HTTPS locations. APT owns URL parsing and archive signatures.
# Exclude escapes, queries and fragments as well as credentials and shell syntax.
nvkr_validate_ubuntu_snapshot_base() {
    [ "${#1}" -le 2048 ] || { echo 'invalid Ubuntu snapshot base URL' >&2; return 1; }
    case "$1" in https://[a-zA-Z0-9]*) ;; *) echo 'invalid Ubuntu snapshot base URL' >&2; return 1 ;; esac
    case "$1" in *[!a-zA-Z0-9._~:/-]*) echo 'invalid Ubuntu snapshot base URL' >&2; return 1 ;; esac
}

# Arguments are source mode, native acquisition architecture, suite and snapshot.
nvkr_ubuntu_sources() {
    case "$2" in amd64|arm64) ;; *) echo 'unsupported Ubuntu architecture' >&2; return 1 ;; esac
    case "$3" in noble|resolute) ;; *) echo 'unsupported Ubuntu suite' >&2; return 1 ;; esac
    case "$1" in
        snapshot)
            case "$4" in
                [0-9][0-9][0-9][0-9][0-9][0-9][0-9][0-9]T[0-9][0-9][0-9][0-9][0-9][0-9]Z) ;;
                *) echo 'invalid Ubuntu snapshot timestamp' >&2; return 1 ;;
            esac
            snapshot_base=https://snapshot.ubuntu.com/ubuntu
            if [ -r /run/secrets/nvkr_ubuntu_snapshot_base ]; then
                snapshot_base="$(cat /run/secrets/nvkr_ubuntu_snapshot_base; printf .)"
                snapshot_base="${snapshot_base%.}"
            fi
            nvkr_validate_ubuntu_snapshot_base "${snapshot_base}" || return 1
            printf '%s\n' 'Types: deb' "URIs: ${snapshot_base%/}/$4" \
                "Suites: $3 $3-updates $3-security" 'Components: main universe' \
                'Signed-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg'
            ;;
        archive)
            if [ -e /run/secrets/nvkr_ubuntu_snapshot_base ]; then
                echo 'archive mode refuses a snapshot mirror secret' >&2; return 1
            fi
            case "$2" in
                amd64) archive_base=https://archive.ubuntu.com/ubuntu; security_base=https://security.ubuntu.com/ubuntu ;;
                arm64) archive_base=https://ports.ubuntu.com/ubuntu-ports; security_base=${archive_base} ;;
            esac
            printf '%s\n' 'Types: deb' "URIs: ${archive_base}" "Suites: $3 $3-updates" \
                'Components: main universe' 'Signed-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg' \
                '' 'Types: deb' "URIs: ${security_base}" "Suites: $3-security" \
                'Components: main universe' 'Signed-By: /usr/share/keyrings/ubuntu-archive-keyring.gpg'
            ;;
        *) echo 'unsupported Ubuntu source mode' >&2; return 1 ;;
    esac
}

# APT diagnostics can repeat token-bearing mirror paths. Capture the complete
# apt_get retry loop, including every failed attempt. Never export that log.
nvkr_ubuntu_apt() {
    if ! apt_get "$@" >/tmp/nvkr-ubuntu-apt.log 2>&1; then
        rm -f /tmp/nvkr-ubuntu-apt.log
        echo 'Ubuntu package acquisition failed; check the selected source service' >&2
        return 1
    fi
    rm -f /tmp/nvkr-ubuntu-apt.log
}
