#!/usr/bin/env bash
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
template=$root/docs/release-notes-template.md

usage() {
  printf 'usage: %s <render|check> <tag> [prev-tag]\n' "$0" >&2
  exit 2
}

normalize() {
  tr -d '\r' | sed -e 's/[[:space:]]*$//' | awk '
    NF { found = 1 }
    found { lines[++n] = $0; if (NF) last = n }
    END { for (i = 1; i <= last; i++) print lines[i] }
  '
}

resolve_prev() {
  local tag=$1
  if [[ $# -ge 2 && -n $2 ]]; then
    printf '%s\n' "$2"
    return
  fi
  git -C "$root" describe --tags --match 'v*' --abbrev=0 "${tag}^" 2>/dev/null || printf 'vPREV\n'
}

render() {
  local tag=$1 prev=$2 body
  body=$(<"$template")
  body=${body//vX.Y.Z/$tag}
  body=${body//vPREV/$prev}
  printf '%s\n' "$body"
}

[[ $# -ge 2 && $# -le 3 ]] || usage
action=$1
tag=$2
prev=$(resolve_prev "$tag" "${3:-}")

case $action in
  render)
    render "$tag" "$prev"
    ;;
  check)
    actual=$(normalize)
    if [[ -z $actual ]]; then
      printf 'Release draft for %s is empty. Write release notes before approving publication.\n' "$tag" >&2
      exit 1
    fi
    rendered=$(render "$tag" "$prev" | normalize)
    raw=$(normalize < "$template")
    if [[ $actual == "$rendered" || $actual == "$raw" ]]; then
      printf 'Release draft for %s still matches docs/release-notes-template.md. Edit the draft release notes before approving publication.\n' "$tag" >&2
      exit 1
    fi
    ;;
  *)
    usage
    ;;
esac
