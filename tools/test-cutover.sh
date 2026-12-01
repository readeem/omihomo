#!/usr/bin/env bash
set -euo pipefail
umask 077

[[ $EUID != 0 ]] || { printf 'Run as the account that should own Omixoro, without sudo around this script.\n' >&2; exit 1; }
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
version=$(jq -r .version "$root/manifest.json")
package="$root/dist/omixoro-$version-1-x86_64.pkg.tar.zst"
[[ -f $package ]] || { printf 'Build the package first with tools/build-package.sh.\n' >&2; exit 1; }
command -v omarchy >/dev/null || { printf 'This test needs an Omarchy installation.\n' >&2; exit 1; }

printf 'This installs the local test package and cuts over the proxy. Connections may briefly drop.\n'
printf 'The existing plugin will be kept as a backup before linking this checkout.\n'
sudo pacman -U "$package"
sudo /usr/bin/omixoro claim \
  --legacy-data "${XDG_DATA_HOME:-$HOME/.local/share}/omihomo" \
  --legacy-config "${XDG_CONFIG_HOME:-$HOME/.config}"

"$root/tools/link-widget.sh"
omarchy plugin enable dev.readeem.omixoro
omarchy bar move dev.readeem.omixoro
omarchy restart shell
/usr/bin/omixoro status
printf 'Follow tests/README.md to test subscriptions, routing, reboot and removal.\n'
