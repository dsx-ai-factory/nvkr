#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -Eeuo pipefail
fail() { printf 'NVKR-E-USAGE: merge-main: %s\n' "$*" >&2; exit 2; }
trap 'fail "command failed; inspect git status. Resume a started helper merge with --continue, or follow abort recovery in DEVELOPMENT.md"' ERR

# A success sentinel preserves NUL-delimited names without hiding a subprocess error.
# paths and git_status are local to main and shared with these helpers by Bash scope.
read_paths() {
  local item complete=0
  paths=()
  while IFS= read -r -d '' item; do
    if [ -z "$item" ]; then complete=1; break; fi
    paths+=("$item")
  done < <("$@" && printf '\0')
  [ "$complete" -eq 1 ] || fail 'cannot enumerate Git paths; no further changes attempted'
}
inspect_status() {
  git_status=$(git status --porcelain=v1 --untracked-files=all) || fail 'cannot inspect Git status'
}
require_no_untracked() {
  case $'\n'"$git_status" in *$'\n?? '*) fail "$1" ;; esac
}
paths_overlap() {
  [[ "$1" = "$2" || "$1" = "$2/"* || "$2" = "$1/"* ]]
}
protect_ignored() {
  local entry ignored path
  local -a entries=() relevant=()
  # Prune unrelated caches before expanding their files. For overlapping
  # directories, compare individual files so ignored siblings remain permitted.
  read_paths git ls-files --others --ignored --exclude-standard --directory --no-empty-directory -z
  [ "${#paths[@]}" -gt 0 ] || return 0
  entries=("${paths[@]}")
  for entry in "${entries[@]}"; do
    ignored=${entry%/}
    relevant=()
    for path in "${reset_paths[@]}"; do
      if paths_overlap "$path" "$ignored"; then relevant+=("$path"); fi
    done
    [ "${#relevant[@]}" -gt 0 ] || continue
    case "$entry" in
      */) read_paths git --literal-pathspecs ls-files --others --ignored --exclude-standard -z -- "$ignored" ;;
      *) paths=("$ignored") ;;
    esac
    if [ "${#paths[@]}" -gt 0 ]; then
      for ignored in "${paths[@]}"; do
        for path in "${relevant[@]}"; do
          if paths_overlap "$path" "$ignored"; then
            fail "ignored path obstructs merge or generated restore; set it aside first: $ignored"
          fi
        done
      done
    fi
  done
}

check_pipeline() {
  # Keep these globs identical to the merge gate's pipeline filter.
  local -a pipeline=(
    'inputs/**'
    '.github/workflows/nvkr-run-*.yml'
    '.github/nvkr-run-*/**'
    '.github/nvkr-plan-store/**'
    '.github/workflows/nvkr-qualify-*.yml'
    '.github/workflows/nvkr-smoke-*.yml'
    '.github/nvkr-qualification-*/**'
    '.github/workflows/nvkr-dev.yml'
    '.github/nvkr-dev/**'
    '.github/workflows/nvkr-dev-qualify.yml'
    '.github/workflows/nvkr-dev-smoke.yml'
    '.github/nvkr-dev-qualification/**'
    '.github/workflows/catalog-refresh.yaml'
    'cmd/**' 'client/**' 'internal/**' 'pkg/**'
    'go.mod' 'go.sum' '.go-version' 'toolchains/**' 'Makefile'
    'scripts/gate-plan-identities.sh' 'scripts/check-plan-index.sh'
    'scripts/ci-download-modules.sh' 'scripts/ci-retry-fetch.sh'
    '.github/workflows/merge-gate.yaml'
  )
  local missing merge merges status
  # List every non-merge commit, including side-branch edits and reverts. A merge
  # counts only when it changes these paths against its first parent: a docs branch
  # forked before a pipeline commit differs from its second parent without changing main.
  missing=$(git --glob-pathspecs log --no-merges --full-history --format='%h %s' "$1..$2" -- "${pipeline[@]}") ||
    fail 'cannot inspect upstream main history'
  merges=$(git rev-list --merges "$1..$2") || fail 'cannot inspect upstream main history'
  for merge in $merges; do
    if git --glob-pathspecs diff --quiet "$merge^1" "$merge" -- "${pipeline[@]}"; then continue; else status=$?; fi
    [ "$status" -eq 1 ] || fail 'cannot inspect upstream main history'
    missing+=$'\n'$(git log -1 --format='%h %s' "$merge") || fail 'cannot inspect upstream main history'
  done
  missing=${missing#$'\n'}
  if [ -n "$missing" ]; then
    printf 'Missing upstream main commits that affect generation:\n%s\n' "$missing" >&2
    fail 'run make merge-main before pushing'
  fi
  printf 'No missing generation changes on upstream main at %s.\n' "$2"
}

main() {
  local resume=0 check=0 root branch branch_ref head base merge_head merge_message marker path pattern status git_status
  local -a generated=() reset_paths=() conflicts=() paths=()
  local usage='usage: merge-main.sh [--check|--continue]'
  [ "$#" -le 1 ] || fail "$usage"
  case "${1:-}" in
    '') [ "$#" -eq 0 ] || fail 'unexpected empty argument' ;;
    --check) check=1 ;;
    --continue) resume=1 ;;
    --help|-h) printf '%s\n' "$usage"; return ;;
    *) fail "$usage" ;;
  esac
  root=$(git rev-parse --show-toplevel)
  cd "$root"
  branch_ref=$(git symbolic-ref --quiet HEAD) || fail 'check out a named feature branch first'
  [ "$branch_ref" != refs/heads/main ] || fail 'refusing to merge into main; check out a feature branch'
  case "$branch_ref" in refs/heads/*) branch=${branch_ref#refs/heads/} ;; *) fail 'check out a named feature branch first' ;; esac
  head=$(git rev-parse --verify 'HEAD^{commit}')
  [ "$check" -eq 1 ] || command -v jq >/dev/null || fail 'jq is required'
  local timer
  if command -v timeout >/dev/null; then timer=timeout
  elif command -v gtimeout >/dev/null; then timer=gtimeout
  else fail 'timeout or gtimeout is required'; fi
  local base_ref=refs/worktree/nvkr-merge-main-base
  merge_head=$(git rev-parse --git-path MERGE_HEAD)
  merge_message=$(git rev-parse --git-path MERGE_MSG)
  if [ "$resume" -eq 0 ]; then
    [ ! -f "$merge_head" ] || fail 'merge already in progress; resolve and use --continue, or follow abort recovery in DEVELOPMENT.md'
    if [ "$check" -eq 0 ]; then
      inspect_status
      [ -z "$git_status" ] || fail 'commit or set aside all tracked and untracked changes first'
    fi
    for path in rebase-merge rebase-apply CHERRY_PICK_HEAD REVERT_HEAD; do
      [ ! -e "$(git rev-parse --git-path "$path")" ] || fail 'finish the existing Git operation first'
    done
    # A shallow boundary makes inherited upstream commits look missing; a plain fetch keeps it.
    [ "$(git rev-parse --is-shallow-repository)" = false ] ||
      fail 'shallow clone; run git fetch --unshallow, then rerun'
    if [ "$check" -eq 1 ]; then
      # Reserve a private ref without replacing a saved merge base. EXIT runs after main returns.
      check_ref=refs/worktree/nvkr-prepush-$$
      git update-ref "$check_ref" "$head" '' || fail 'cannot reserve pre-push ref'
      trap 'git update-ref -d "$check_ref" || fail "cannot remove $check_ref"' EXIT
      base_ref=$check_ref
    fi
    # This ref and MERGE_HEAD belong to this worktree; shared FETCH_HEAD is not a snapshot.
    GIT_TERMINAL_PROMPT=0 "$timer" --kill-after=5s 120 git fetch --no-tags --no-recurse-submodules --no-write-fetch-head \
      https://github.com/dsx-ai-factory/nvkr.git "+refs/heads/main:$base_ref" || fail 'upstream fetch failed; no merge started'
    base=$(git rev-parse --verify "$base_ref^{commit}")
    if git merge-base --is-ancestor "$base" "$head"; then
      printf 'Already contains upstream main at %s; no merge needed.\n' "$base"
      return
    elif [ "$?" -ne 1 ]; then
      fail 'cannot determine upstream main ancestry'
    fi
    if [ "$check" -eq 1 ]; then
      check_pipeline "$head" "$base"
      return
    fi
    # Git's overwrite-ignore option is not sufficient for every merge strategy.
    # Protect ignored obstructions before Git can turn them into tracked files.
    read_paths git ls-tree -r --name-only -z "$base"
    reset_paths=("${paths[@]}")
    protect_ignored
    # Disable rerere so remembered resolutions cannot silently decide authored conflicts.
    if git -c rerere.enabled=false merge --no-commit --no-ff --no-gpg-sign --no-overwrite-ignore "$base"; then :
    else
      status=$?
      [ "$status" -eq 1 ] && [ -f "$merge_head" ] || fail 'merge failed; inspect git status before retrying'
    fi
    [ -f "$merge_head" ] && [ "$(cat "$merge_head")" = "$base" ] && [ "$(git rev-parse HEAD)" = "$head" ] ||
      fail 'merge state changed; finish this merge manually'
    # Git removes MERGE_MSG on abort/commit. A later manual merge at the same base
    # cannot reuse the worktree base ref as authorization to reset generated files.
    marker="# nvkr-merge-main: $branch_ref $head $base"
    printf '\n%s\n' "$marker" >> "$merge_message"
  else
    [ -f "$merge_head" ] || fail 'no merge to continue'
    base=$(git rev-parse --verify "$base_ref^{commit}") || fail 'no helper base recorded; finish this merge manually'
    [ "$(cat "$merge_head")" = "$base" ] || fail 'merge does not match the helper base; finish it manually'
    marker="# nvkr-merge-main: $branch_ref $head $base"
    if [ ! -f "$merge_message" ] || ! grep -Fqx -- "$marker" "$merge_message"; then
      fail 'merge is not the active helper operation; finish it manually'
    fi
    inspect_status
    require_no_untracked 'set aside untracked files before continuing, including outputs of a failed generation; see DEVELOPMENT.md'
  fi
  printf 'Merging upstream main %s into %s.\n' "$base" "$branch"
  # Read the shared inventory only after its authored conflicts have been resolved.
  for path in .gitattributes inputs/policies/ovn-producer-overlays.json; do
    read_paths git ls-files --unmerged -z -- "$path"
    [ "${#paths[@]}" -eq 0 ] || fail "resolve and git add $path, then rerun with --continue; or follow abort recovery in DEVELOPMENT.md"
  done
  local patterns
  patterns=$(awk '!/^#/ { for (i=2; i<=NF; i++) if ($i == "nvkr-regenerate") print $1 }' .gitattributes) || fail 'cannot read generated inventory'
  [ -n "$patterns" ] || fail 'missing nvkr-regenerate inventory in .gitattributes'
  while IFS= read -r pattern; do generated+=(":(top,glob)$pattern"); done <<<"$patterns"
  # Only exact declared overlay destinations are derived; locks and other variants are authored.
  local overlays
  overlays=$(jq -er '.overlays | if type == "array" and length > 0 then .[] |
    .destination | if type == "string" and test("^inputs/catalogs/[A-Za-z0-9_./-]+\\.(json|yaml)$") and
    (split("/") | all(. != ".." and . != "." and . != "")) then . else error("invalid destination") end
    else error("invalid overlays") end' inputs/policies/ovn-producer-overlays.json) || fail 'cannot read overlay destinations'
  local ref entry found item
  while IFS= read -r path; do
    if [ -L "$path" ] || { [ -e "$path" ] && [ ! -f "$path" ]; }; then
      fail "overlay destination is not an exact regular file: $path"
    fi
    found=0
    for ref in HEAD "$base"; do
      entry=$(git --literal-pathspecs ls-tree "$ref" -- "$path") || fail "cannot inspect overlay destination: $path"
      case "$entry" in
        '') ;;
        '100644 blob '*|'100755 blob '*) found=1 ;;
        *) fail "overlay destination is not an exact regular file: $path" ;;
      esac
    done
    [ "$found" -eq 1 ] || fail "overlay destination has no regular-file baseline: $path"
    read_paths git ls-files --cached --deduplicate -z -- ":(top,literal)$path"
    if [ "${#paths[@]}" -gt 0 ]; then
      for item in "${paths[@]}"; do
        [ "$item" = "$path" ] || fail "overlay destination matches a directory: $path"
      done
    fi
    generated+=(":(top,literal)$path")
  done <<<"$overlays"
  # Exclude generated paths using the same pathspecs as reset/staging, never a broad inputs/ add.
  local -a authored=()
  for pattern in "${generated[@]}"; do authored+=("${pattern/:(top,/:(top,exclude,}"); done
  read_paths git diff --name-only --diff-filter=U -z -- . "${authored[@]}"
  if [ "${#paths[@]}" -gt 0 ]; then conflicts=("${paths[@]}"); fi
  if [ "${#conflicts[@]}" -gt 0 ]; then
    printf 'Hand-written conflicts; resolve and git add each file:\n' >&2
    printf '  %q\n' "${conflicts[@]}" >&2
    fail 'then rerun make merge-main ARGS=--continue, or follow abort recovery in DEVELOPMENT.md; no generation or commit attempted'
  fi
  git diff --quiet -- . "${authored[@]}" || fail 'stage hand-written resolutions before --continue; unstaged edits would be omitted'
  # Restore the entire prior ownership closure, including cleanly merged members. Use the
  # union so branch-only generated files are removed and main-only members are restored.
  read_paths git ls-files --cached --deduplicate --with-tree="$base" -z -- "${generated[@]}"
  [ "${#paths[@]}" -gt 0 ] || fail 'no generated baseline found'
  reset_paths=("${paths[@]}")
  # Also check the generated restore, including obstructions added before --continue.
  protect_ignored
  printf '%s\0' "${reset_paths[@]}" | git --literal-pathspecs restore --source="$base" --staged --worktree --pathspec-from-file=- --pathspec-file-nul
  # Overlay generation requires an existing typed document. A branch-added overlay
  # has no main baseline, so seed that exact destination from the branch parent.
  while IFS= read -r path; do
    if ! git cat-file -e "$base:$path" 2>/dev/null; then
      git --literal-pathspecs restore --source=HEAD --staged --worktree -- "$path"
    fi
  done <<<"$overlays"
  # Order matters: overlays feed the catalog index and maintained bundles. Never inherit -j/-n.
  for target in producer-overlays-generate catalog-index-generate workflows-generate workflows-check; do
    if ! env MAKEFLAGS= MFLAGS= MAKELEVEL= GNUMAKEFLAGS= MAKEOVERRIDES= make -j1 "$target"; then
      fail "$target failed; merge remains uncommitted. Retry with --continue, or restore only modified tracked generated files from the index before git merge --abort; see DEVELOPMENT.md"
    fi
  done
  # Local ignore rules must not hide a newly generated member from the commit.
  # Bundle owners reserve manifest.json.lease for their persistent writer guard.
  read_paths git ls-files --others --ignored --exclude-standard -z -- "${generated[@]}" \
    ':(top,glob,exclude).github/nvkr-*/manifest.json.lease'
  if [ "${#paths[@]}" -gt 0 ]; then
    printf 'Ignored generated paths; adjust local ignore rules before retrying:\n' >&2
    printf '  %q\n' "${paths[@]}" >&2
    fail 'ignored generated output would be omitted from the commit; merge remains uncommitted'
  fi
  read_paths git ls-files --cached --others --exclude-standard --deduplicate -z -- "${generated[@]}"
  [ "${#paths[@]}" -gt 0 ] || fail 'no generated paths to stage'
  printf '%s\0' "${paths[@]}" | git --literal-pathspecs add -A --pathspec-from-file=- --pathspec-file-nul
  inspect_status
  require_no_untracked 'unexpected untracked files; inspect before committing'
  git diff --quiet || fail 'generation changed files outside the generated inventory; inspect before committing'
  git diff --cached --check || fail 'staged merge has whitespace errors or conflict markers'
  git -c core.editor=true commit -S -s --cleanup=strip -m "chore: merge upstream main into $branch" ||
    fail 'signed commit failed; fix signing and rerun with --continue'
  printf 'Signed DCO merge complete. Review git show, then push your feature branch when ready.\n'
}

# Parse the implementation before Git can replace this script during the merge.
main "$@"
