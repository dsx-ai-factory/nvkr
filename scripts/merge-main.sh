#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -Eeuo pipefail
fail() { printf 'NVKR-E-USAGE: merge-main: %s\n' "$*" >&2; exit 2; }
trap 'fail "command failed; inspect git status. Resume a started helper merge with --continue, or git merge --abort"' ERR
main() {
  local resume=0 root branch base merge_head path pattern status
  local -a generated=() reset_paths=() conflicts=()
  case "${1:-}" in
    '') [ "$#" -eq 0 ] || fail 'unexpected empty argument' ;;
    --continue) [ "$#" -eq 1 ] || fail 'usage: merge-main.sh [--continue]'; resume=1 ;;
    --help|-h) printf 'Usage: merge-main.sh [--continue]\n'; return ;;
    *) fail 'usage: merge-main.sh [--continue]' ;;
  esac
  root=$(git rev-parse --show-toplevel)
  cd "$root"
  branch=$(git symbolic-ref --quiet --short HEAD) || fail 'check out a named feature branch first'
  [ "$branch" != main ] || fail 'refusing to merge into main; check out a feature branch'
  command -v jq >/dev/null || fail 'jq is required'
  local timer
  if command -v timeout >/dev/null; then timer=timeout
  elif command -v gtimeout >/dev/null; then timer=gtimeout
  else fail 'timeout or gtimeout is required'; fi
  local base_ref=refs/worktree/nvkr-merge-main-base
  merge_head=$(git rev-parse --git-path MERGE_HEAD)
  if [ "$resume" -eq 0 ]; then
    [ ! -f "$merge_head" ] || fail 'merge already in progress; resolve and use --continue, or git merge --abort'
    [ -z "$(git status --porcelain=v1 --untracked-files=all)" ] || fail 'commit or set aside all tracked and untracked changes first'
    for path in rebase-merge rebase-apply CHERRY_PICK_HEAD REVERT_HEAD; do
      [ ! -e "$(git rev-parse --git-path "$path")" ] || fail 'finish the existing Git operation first'
    done
    # This ref and MERGE_HEAD belong to this worktree; shared FETCH_HEAD is not a snapshot.
    GIT_TERMINAL_PROMPT=0 "$timer" --kill-after=5s 120 git fetch --no-tags --no-recurse-submodules --no-write-fetch-head \
      https://github.com/dsx-ai-factory/nvkr.git "+refs/heads/main:$base_ref" || fail 'upstream fetch failed; no merge started'
    base=$(git rev-parse --verify "$base_ref^{commit}")
    if git merge-base --is-ancestor "$base" HEAD; then
      printf 'Already contains upstream main at %s; no merge needed.\n' "$base"
      return
    fi
    # Disable rerere so remembered resolutions cannot silently decide authored conflicts.
    if git -c rerere.enabled=false merge --no-commit --no-ff --no-gpg-sign "$base"; then :
    else
      status=$?
      [ "$status" -eq 1 ] && [ -f "$merge_head" ] || fail 'merge failed; inspect git status before retrying'
    fi
  else
    [ -f "$merge_head" ] || fail 'no merge to continue'
    base=$(git rev-parse --verify "$base_ref^{commit}") || fail 'no helper base recorded; finish this merge manually'
    [ "$(cat "$merge_head")" = "$base" ] || fail 'merge does not match the helper base; finish it manually'
  fi
  printf 'Merging upstream main %s into %s.\n' "$base" "$branch"
  # Read the shared inventory only after its authored conflicts have been resolved.
  for path in .gitattributes inputs/policies/ovn-producer-overlays.json; do
    [ -z "$(git ls-files --unmerged -- "$path")" ] || fail "resolve and git add $path, then rerun with --continue; or git merge --abort"
  done
  while IFS= read -r pattern; do generated+=(":(top,glob)$pattern"); done < <(
    awk '!/^#/ { for (i=2; i<=NF; i++) if ($i == "nvkr-regenerate") print $1 }' .gitattributes
  )
  [ "${#generated[@]}" -gt 0 ] || fail 'missing nvkr-regenerate inventory in .gitattributes'
  # Only exact declared overlay destinations are derived; locks and other variants are authored.
  local overlays
  overlays=$(jq -er '.overlays | if type == "array" and length > 0 then .[] |
    .destination | if type == "string" and test("^inputs/catalogs/[A-Za-z0-9_./-]+$") and
    (split("/") | all(. != ".." and . != "." and . != "")) then . else error("invalid destination") end
    else error("invalid overlays") end' inputs/policies/ovn-producer-overlays.json) || fail 'cannot read overlay destinations'
  while IFS= read -r path; do generated+=(":(top,literal)$path"); done <<<"$overlays"
  # Exclude generated paths using the same pathspecs as reset/staging, never a broad inputs/ add.
  local -a authored=()
  for pattern in "${generated[@]}"; do authored+=("${pattern/:(top,/:(top,exclude,}"); done
  while IFS= read -r -d '' path; do conflicts+=("$path"); done < <(git diff --name-only --diff-filter=U -z -- . "${authored[@]}")
  if [ "${#conflicts[@]}" -gt 0 ]; then
    printf 'Hand-written conflicts; resolve and git add each file:\n' >&2
    printf '  %q\n' "${conflicts[@]}" >&2
    fail 'then rerun make merge-main ARGS=--continue, or git merge --abort; no generation or commit attempted'
  fi
  git diff --quiet -- . "${authored[@]}" || fail 'stage hand-written resolutions before --continue; unstaged edits would be omitted'
  # Restore the entire prior ownership closure, including cleanly merged members. Use the
  # union so branch-only generated files are removed and main-only members are restored.
  while IFS= read -r -d '' path; do reset_paths+=("$path"); done < <(
    git ls-files --cached --deduplicate --with-tree="$base" -z -- "${generated[@]}"
  )
  [ "${#reset_paths[@]}" -gt 0 ] || fail 'no generated baseline found'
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
      fail "$target failed; merge remains uncommitted. Inspect git status; retry with --continue or git merge --abort"
    fi
  done
  git ls-files --cached --others --exclude-standard --deduplicate -z -- "${generated[@]}" |
    git --literal-pathspecs add -A --pathspec-from-file=- --pathspec-file-nul
  [ -z "$(git status --porcelain=v1 --untracked-files=all | sed -n '/^??/p')" ] || fail 'unexpected untracked files; inspect before committing'
  git diff --quiet || fail 'generation changed files outside the generated inventory; inspect before committing'
  git diff --cached --check || fail 'staged merge has whitespace errors or conflict markers'
  git -c core.editor=true commit -S -s --cleanup=strip -m "chore: merge upstream main into $branch" ||
    fail 'signed commit failed; fix signing and rerun with --continue'
  printf 'Signed DCO merge complete. Review git show, then push your feature branch when ready.\n'
}

# Parse the implementation before Git can replace this script during the merge.
main "$@"
