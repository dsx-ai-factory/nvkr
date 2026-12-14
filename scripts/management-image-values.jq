# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# The shell supplies one reviewed image mapping and its producer catalog/lock.
($catalog[0].components[$mapping.component]) as $component |
($lock[0].artifacts[$mapping.component]) as $pin |
if ($component.source | type) != "string" or
   ($lock[0].pins[$component.source].tag | type) != "string" or
   $pin.tag != $lock[0].pins[$component.source].tag or
   ($component.platforms | sort) != ["linux/amd64", "linux/arm64"] or
   ($component.prebuilt.image | type) != "string" or
   ($pin.imageParentDigest | type) != "string" or
   ($pin.imageParentDigest | test("^sha256:[0-9a-f]{64}$") | not) or
   (["amd64", "arm64"] | all(.[]; . as $arch |
      ($pin.digests[$arch] | type == "string" and test("^sha256:[0-9a-f]{64}$"))) | not)
then error("image requires a pinned two-platform acquired index") else . end |
($component.prebuilt.image | capture("^(?<repository>[^@]+):(?<tag>[A-Za-z0-9_][A-Za-z0-9_.-]{0,127})$")) as $image |
($image.repository | split("/")) as $parts |
(if ($parts | length) == 1 then "docker.io/library/" + $image.repository
 elif ($parts[0] | contains(".") or contains(":")) or $parts[0] == "localhost" then $image.repository
 else "docker.io/" + $image.repository end) as $repository |
(if $mapping.format == "tag-digest" then
   {repository: $repository, tag: ($image.tag + "@" + $pin.imageParentDigest)}
 elif $mapping.format == "digest" then
   {repository: $repository, tag: "", digest: $pin.imageParentDigest}
 else error("unknown chart image format") end) as $fields |
(if $mapping.registryField then ($repository | split("/")) as $qualified |
   $fields + {registry: $qualified[0], repository: ($qualified[1:] | join("/"))}
 else $fields end) as $fields |
{values: (. | setpath($mapping.valuesPath; ((getpath($mapping.valuesPath) // {}) + $fields))),
 artifact: {name: $mapping.component, type: "image", reference: ("oci://" + $repository),
            version: $image.tag, manifestDigest: $pin.imageParentDigest}}
