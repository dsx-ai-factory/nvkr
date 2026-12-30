#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Run via make changelog from a full clone with the canonical release tags.
set -euo pipefail
export LC_ALL=C
mkdir -p .nvkr
work=$(mktemp -d .nvkr/changelog.XXXXXX)
trap 'rm -rf "$work"' EXIT
rendered=$work/CHANGELOG.md
cliff=(tools/git-cliff/node_modules/.bin/git-cliff --offline --no-exec --config cliff.toml)

# Use the same single-quoted release pattern for Git's inventory and git-cliff.
pattern=$(sed -n "s/^tag_pattern = '\\([^']*\\)'$/\\1/p" cliff.toml)
[[ -n $pattern ]] || { echo "missing tag_pattern in cliff.toml" >&2; exit 1; }
# sort -V, unlike --sort=version:refname, ignores versionsort.suffix in Git config.
git for-each-ref --format='%(refname:strip=2)' refs/tags | sort -V > "$work/tags"
while IFS= read -r tag; do
    [[ $tag =~ $pattern ]] || continue
    commit=$(git rev-parse --verify "refs/tags/$tag^{commit}")
    printf '%s %s\n' "$commit" "$tag"
done < "$work/tags" > "$work/releases"

# git-cliff indexes tags by commit. It cannot render both an RC and a final
# release at the same commit, regardless of which tag it happens to keep.
awk '
    $1 in first { print "release tags " first[$1] " and " $2 " share commit " $1; failed = 1; next }
    { first[$1] = $2 }
    END { if (!NR) { print "no source releases found; fetch the release tags"; exit 1 } exit failed }
' "$work/releases" >&2

"${cliff[@]}" --output "$rendered"
# A maintenance branch need not be merged into main. Walk each such tag
# separately and append only its section, not its shared ancestor releases.
while read -r commit tag; do
    if git merge-base --is-ancestor "$commit" HEAD; then
        continue
    else
        [[ $? == 1 ]] || exit 1
    fi
    "${cliff[@]}" --output "$work/hotfix" "$commit"
    awk -F '[][]' -v tag="$tag" '
        /^## / { show = ($2 == tag); blank = 1 }
        show && !length { blank = 1; next }
        show { if (blank) print ""; print; blank = 0 }
    ' "$work/hotfix" >> "$rendered"
done < "$work/releases"

# Require all matching tags, the release being cut and every published heading.
previous=CHANGELOG.md
[[ -f $previous ]] || previous=/dev/null
awk '
    function requireTag(tag) {
        if (!(tag in seen) && !missing[tag]++) {
            print "missing release " tag "; fetch the release tags, or the tag has no conventional commits (git-cliff omits empty releases)"
            failed = 1
        }
    }
    FILENAME == ARGV[2] { requireTag($2); next }
    /^## \[v/ {
        split($0, fields, /[][]/)
        if (FILENAME == ARGV[1]) seen[fields[2]] = 1
        else requireTag(fields[2])
    }
    END { if (ENVIRON["RELEASE_TAG"] != "") requireTag(ENVIRON["RELEASE_TAG"]); exit failed }
' "$rendered" "$work/releases" "$previous" >&2
chmod 0644 "$rendered"
mv "$rendered" CHANGELOG.md
