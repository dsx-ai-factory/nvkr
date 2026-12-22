# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

# Consume jq --slurp input so a stream of JSON values cannot masquerade as one
# pin list. Admit exactly one release identity before any handoff work.
def nvke_source_pin_rows:
  def sha40: type == "string" and length == 40 and test("^[0-9a-f]{40}$");
  if length != 1 then error("expected exactly one source pin array")
  else .[0] |
    if type == "array" and length == 1 and
      all(.[]; type == "object" and (.commit | sha40) and (.treeHash | sha40))
    then .[] | [.commit, .treeHash] | @tsv
    else error("expected one exact release commit/tree pin") end
  end;

def disk_root:
  [.builds[0].executionGraph.nodes[] |
    select(.kind == "build" and .builderType == "vm-image") | .component] |
  if length == 1 then .[0] else error("expected exactly one disk root") end;

# Relocate authored references and attach factory-compiled, predecessor-bound overlays.
def local_toolchain_definition($definition_dir; $repository_prefix; $scopes):
  def relocate: if startswith("/") then error("local demo catalog references must be repository-relative")
    else $repository_prefix + $definition_dir + "/" + . end;
  def locate: .base |= relocate | if .overlays then .overlays |= map(relocate) else . end;
  .catalog |= locate |
  .catalog as $default |
  [.outputs[].runtimeTools // {} | .[]] as $previous_tools |
  .outputs |= map(.name as $name |
    if .catalog then .catalog |= locate else .catalog = $default end |
    [$scopes[] | select(.outputs | index($name)) | .overlay.components // {} | keys[]] as $replaced |
    if .runtimeTools then .runtimeTools |= with_entries(select(.key as $key | $replaced | index($key) | not)) else . end |
    if .runtimeTools == {} then del(.runtimeTools) else . end |
    .catalog.overlays = ((.catalog.overlays // []) +
      [$scopes | to_entries[] | select(.value.outputs | index($name)) |
        "./toolchain-attempt" + (if .key == 0 then "" else "-" + (.key | tostring) end) + ".json"])) |
  [.outputs[].runtimeTools // {} | .[]] as $current_tools |
  if .internalTools then
    .internalTools |= map(select(.name as $name | (($previous_tools | index($name) | not) or ($current_tools | index($name)))) |
      if .catalog then .catalog |= locate else . end) |
    if .internalTools == [] then del(.internalTools) else . end
  else . end;

# Conservatively recognize the NVKE project path before enforcing the one exact
# transport URL served by the private-source handoff. This lexical diagnostic
# also rejects that project path on other hosts; it does not parse or authenticate
# Git URLs. Catalog and Git still own source admission and byte verification.
def nvke_source_closure($pin):
  def nvke_alias:
    ascii_downcase | split("?")[0] | split("#")[0] |
    split(":") | join("/") | split("/") | map(select(length > 0)) |
    .[-2:] | . == ["dsx-ai-factory", "nvke"] or . == ["dsx-ai-factory", "nvke.git"];
  ([.builds[].executionGraph.nodes[] |
    select(.kind == "fetch" and (.repo | nvke_alias))] | length) > 0 and
  all(.builds[]; .executionGraph.nodes as $nodes |
    all($nodes[] | select(.kind == "fetch" and (.repo | nvke_alias));
      . as $source |
      [$nodes[] | select(.kind == "build" and .sourceDest == $source.dest)] as $consumers |
      .repo == "https://github.com/dsx-ai-factory/nvke.git" and
      ($consumers | length) > 0 and
      $source.commit == $pin.commit and $source.treeHash == $pin.treeHash));
