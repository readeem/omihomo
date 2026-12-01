#!/usr/bin/env bash
set -euo pipefail
umask 077

root=$(cd -P -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
plugins="$HOME/.config/omarchy/plugins"
plugin="$plugins/dev.readeem.omixoro"
mkdir -p -- "$plugins"
exec 9<"$plugins"
flock -x 9
[[ ! $plugin -ef $root ]] || exit 0

backup=''
if [[ -e $plugin || -L $plugin ]]; then
  backup=$(mktemp -d "$plugins/.omixoro-before-cutover.XXXXXX")
  trap 'if [[ ! -e $plugin && ! -L $plugin && ( -e $backup/plugin || -L $backup/plugin ) ]]; then
    mv -T -- "$backup/plugin" "$plugin"
    rmdir -- "$backup"
  fi' EXIT
  mv -T -- "$plugin" "$backup/plugin"
fi
ln -sT -- "$root" "$plugin"
if [[ -n $backup ]]; then
  printf 'Previous plugin retained at %s/plugin\n' "$backup"
fi
