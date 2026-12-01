#!/usr/bin/env bash
set -euo pipefail
umask 077

fetch() {
  local url=$1 destination=$2 limit=$3 response status hop remaining result reason
  for ((hop=0; hop<5; hop++)); do
    remaining=$((release_deadline - SECONDS))
    (( remaining > 0 )) || { printf 'Release download timed out.\n' >&2; return 1; }
    if (( remaining > 90 )); then remaining=90; fi
    case "$url" in
      https://github.com/*|https://release-assets.githubusercontent.com/*|https://objects.githubusercontent.com/*) ;;
      *) printf 'Release redirect is outside the trusted download hosts.\n' >&2; return 1 ;;
    esac
    response=$(printf '%s' "$url" | curl -q --silent --fail --globoff --proto '=https' --proto-redir '=https' \
      --proxy '' --noproxy '*' --connect-timeout 10 --max-time "$remaining" --max-filesize "$limit" \
      --output "$destination" --write-out $'%{http_code}\n%{redirect_url}' \
      --variable url@- --expand-url '{{url}}') || {
      result=$?
      status=${response%%$'\n'*}
      case "$result" in
        3) reason='invalid download URL' ;;
        6) reason='could not resolve the download host' ;;
        7) reason='could not connect to the download host' ;;
        22) reason="server returned HTTP $status" ;;
        23) reason='could not write the downloaded file' ;;
        28) reason='download timed out' ;;
        35) reason='TLS handshake failed' ;;
        60) reason='TLS certificate verification failed' ;;
        63) reason='download exceeds the size limit' ;;
        *) reason="curl exited with code $result" ;;
      esac
      printf 'Release download failed: %s.\n' "$reason" >&2
      return 1
    }
    status=${response%%$'\n'*}
    if [[ $status == 200 ]]; then
      [[ $(stat -c %s "$destination") -le $limit ]] || {
        printf 'Release download exceeds the size limit.\n' >&2
        return 1
      }
      return 0
    fi
    [[ $status == 301 || $status == 302 || $status == 303 || $status == 307 || $status == 308 ]] || {
      printf 'Release download returned HTTP %s.\n' "$status" >&2
      return 1
    }
    url=${response#*$'\n'}
  done
  printf 'Release redirected too many times.\n' >&2
  return 1
}

bootstrap() (
  set -euo pipefail
  umask 077
  local mode=$1 public_key=$2 minimum=$3 work version pkgrel package_size installer_size installer_hash installed output
  local version_pattern='(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})'
  local repository=https://github.com/readeem/omihomo
  local release_deadline=$((SECONDS + 180))
  if [[ $mode == check ]]; then release_deadline=$((SECONDS + 20)); fi
  local -a fields
  work=$(mktemp -d /tmp/omihomo-bootstrap.XXXXXXXX) || return 1
  trap 'rm -r -- "$work"' EXIT
  printf '%s\n' "$public_key" > "$work/key.pub"
  fetch "$repository/releases/latest/download/omihomo-release.txt" "$work/release" 1024 || return 1
  fetch "$repository/releases/latest/download/omihomo-release.txt.sig" "$work/signature" 64 || return 1
  [[ $(stat -c %s "$work/signature") == 64 ]] || { printf 'Invalid release signature size.\n' >&2; return 1; }
  openssl pkeyutl -verify -pubin -inkey "$work/key.pub" -rawin -in "$work/release" \
    -sigfile "$work/signature" >/dev/null 2>&1 || {
    printf 'Release signature verification failed.\n' >&2
    return 1
  }
  mapfile -t fields < "$work/release"
  [[ ${#fields[@]} == 8 && ${fields[0]} == OMIHOMO-RELEASE-1 && ${fields[3]} == arch=x86_64 \
    && ${fields[1]} =~ ^version=$version_pattern$ && ${fields[2]} =~ ^pkgrel=[1-9][0-9]{0,8}$ \
    && ${fields[4]} =~ ^package-size=[1-9][0-9]{0,8}$ && ${fields[5]} =~ ^package-sha256=[a-f0-9]{64}$ \
    && ${fields[6]} =~ ^installer-size=[1-9][0-9]{0,8}$ && ${fields[7]} =~ ^installer-sha256=[a-f0-9]{64}$ ]] || {
    printf 'Invalid signed release metadata.\n' >&2
    return 1
  }
  [[ $(tail -c 1 "$work/release" | od -An -tu1) =~ ^[[:space:]]*10[[:space:]]*$ ]] || return 1
  version=${fields[1]#version=}
  pkgrel=${fields[2]#pkgrel=}
  package_size=${fields[4]#package-size=}
  installer_size=${fields[6]#installer-size=}
  installer_hash=${fields[7]#installer-sha256=}
  (( package_size <= 134217728 && installer_size <= 33554432 )) || {
    printf 'Release exceeds download size limits.\n' >&2
    return 1
  }
  installed=''
  if output=$(LC_ALL=C pacman -Q omihomo 2>"$work/pacman-error"); then
    [[ $output =~ ^omihomo\ ($version_pattern-[1-9][0-9]{0,8})$ ]] || return 1
    installed=${output#omihomo }
  elif [[ $(cat "$work/pacman-error") != "error: package 'omihomo' was not found" || -n $output ]]; then
    printf 'Cannot read installed package metadata.\n' >&2
    return 1
  fi
  if [[ $mode == check ]]; then
    local newer=false
    if [[ -n $installed && ( $(vercmp "$version-$pkgrel" "$installed") -gt 0 || $(vercmp "$version" "$minimum") -gt 0 ) ]]; then
      newer=true
    fi
    printf '{"installed":"%s","available":"%s-%s","plugin":"%s","update_available":%s,"release_url":"%s/releases/tag/v%s"}\n' \
      "$installed" "$version" "$pkgrel" "$minimum" "$newer" "$repository" "$version"
    return 0
  fi
  [[ $(vercmp "$version" "$minimum") -ge 0 ]] || { printf 'Release is older than this plugin.\n' >&2; return 1; }
  if [[ $mode == update ]]; then
    [[ -n $installed ]] || { printf 'Core is not installed. Choose Install core.\n' >&2; return 1; }
    if [[ $(vercmp "$version-$pkgrel" "$installed") -le 0 ]]; then
      printf 'Core %s is up to date.\n' "$installed"
      return 0
    fi
  else
    if [[ -n $installed ]]; then
      [[ $(vercmp "$version-$pkgrel" "$installed") -le 0 ]] || { printf 'An older package is installed. Choose Update, then retry Install to finish setup.\n' >&2; return 1; }
      printf 'Core %s is already installed; finishing setup.\n' "$installed"
      return 0
    fi
  fi
  fetch "$repository/releases/download/v$version/omihomo-update-$version-x86_64" "$work/installer" "$installer_size" || return 1
  [[ $(stat -c %s "$work/installer") == "$installer_size" \
    && $(sha256sum "$work/installer" | cut -d' ' -f1) == "$installer_hash" ]] || {
    printf 'Installer does not match the signed release.\n' >&2
    return 1
  }
  chmod 700 "$work/installer"
  "$work/installer" "$mode" "$version"
)

mode=${1:-install}
[[ $# -le 1 && ( $mode == check || $mode == install || $mode == claim || $mode == update || $mode == update-core ) ]] || {
  printf 'Usage: omihomo-install.sh [check|install|claim|update]\n' >&2
  exit 2
}
[[ $(uname -s) == Linux && $(uname -m) == x86_64 ]] || { printf 'GitHub packages require Linux x86_64.\n' >&2; exit 1; }
project_root=$(cd -P "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
config_home=${XDG_CONFIG_HOME:-$HOME/.config}
if [[ $config_home != /* ]]; then config_home=$HOME/.config; fi

plugins=$(cd -P "$HOME/.config/omarchy/plugins" 2>/dev/null && pwd) || plugins=''
managed=false
if [[ -n $plugins && $project_root == "$plugins/dev.readeem.omihomo" ]]; then managed=true; fi

# Omarchy's plugin rescan reuses the cached QML, so only a new shell loads the updated widget.
reload_widget() {
  $managed || return 0
  omarchy restart shell || printf 'Run omarchy restart shell to load the updated widget.\n' >&2
}

# The widget goes first, through Omarchy, so the core is then verified with the
# updated checkout's key and installer. A linked development checkout is left alone.
if [[ $mode == update ]]; then
  if $managed; then
    omarchy plugin update dev.readeem.omihomo
    # Omarchy reports a declined update as success; a new core would then strand the old widget.
    [[ $(git -C "$project_root" rev-parse HEAD) == "$(git -C "$project_root" rev-parse FETCH_HEAD)" ]] || {
      printf 'The widget was not updated, so the core is left alone.\n' >&2
      exit 1
    }
  else
    printf 'Skipping the widget: Omarchy does not manage this checkout.\n'
  fi
  exec "$project_root/bin/omihomo-install.sh" update-core
fi

public_key=$(cat "$project_root/internal/update/release.pub")
minimum=$(sed -n 's/^  "version": "\([0-9.]*\)",$/\1/p' "$project_root/manifest.json")
[[ $minimum =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || exit 1

if [[ $mode == check || $mode == update-core ]]; then
  check_errors=$(mktemp)
  trap 'rm -f -- "$check_errors"' EXIT
  status=$(bootstrap check "$public_key" "$minimum" 2>"$check_errors") || {
    detail=$(<"$check_errors")
    detail=${detail:-Could not verify the latest release.}
    printf '%s\n' "$detail" >&2
    [[ $mode == update-core ]] || printf '%s' "$detail" | jq -Rs '{error: .}'
    exit 1
  }
  cat "$check_errors" >&2
  if [[ $mode == check ]]; then
    printf '%s\n' "$status"
    exit 0
  fi
  # Ask for a password only when the core has something to install.
  [[ $status =~ ^\{\"installed\":\"([^\"]*)\",\"available\":\"([^\"]*)\" ]] || exit 1
  if [[ -n ${BASH_REMATCH[1]} && $(vercmp "${BASH_REMATCH[2]}" "${BASH_REMATCH[1]}") -le 0 ]]; then
    printf 'Core %s is up to date.\n' "${BASH_REMATCH[1]}"
    reload_widget
    exit 0
  fi
  mode=update
fi

# The authenticated shell receives code and a public key, never user-writable
# script paths. Every downloaded executable is verified in its own root-owned directory.
if [[ $mode != claim ]]; then
  root_script="$(declare -f fetch bootstrap)"$'\nbootstrap "$@"'
  sudo /usr/bin/env -i PATH=/usr/bin:/bin HOME=/root TERM="${TERM:-dumb}" \
    /usr/bin/bash -c "$root_script" omihomo-bootstrap "$mode" "$public_key" "$minimum"
fi
if [[ $mode == update ]]; then reload_widget; fi
# Install finishes setup without taking over another account's core; claim is
# the explicit transfer. Both pass this shell's XDG paths and start settings sync.
if [[ $mode == install || $mode == claim ]]; then
  systemctl --user daemon-reload
  systemctl --user show --property=Id --value omihomo-apply.service >/dev/null
  manager_config=$(timeout 15s busctl --user --json=short get-property org.freedesktop.systemd1 \
    /org/freedesktop/systemd1/unit/omihomo_2dapply_2eservice org.freedesktop.systemd1.Service Environment |
    jq -er '.data | map(select(startswith("XDG_CONFIG_HOME="))) | if length == 1 then .[0] | ltrimstr("XDG_CONFIG_HOME=") else error("missing or duplicate config directory") end') || {
    printf 'Cannot verify the settings-sync config directory; claim and automatic sync were not started.\n' >&2
    exit 1
  }
  [[ $manager_config == /* && $(realpath -m -- "$manager_config") == "$(realpath -m -- "$config_home")" ]] || {
    printf 'The shell and settings-sync unit use different config directories; claim and automatic sync were not started. Use the manager config directory for XDG_CONFIG_HOME, or configure the user manager before retrying.\n' >&2
    exit 1
  }
  # Claim needs an existing config root to write imported settings before sync starts.
  mkdir -p -- "$config_home"
  keep_owner=(--keep-owner)
  if [[ $mode == claim ]]; then keep_owner=(); fi
  sudo /usr/bin/omihomo claim "${keep_owner[@]}" \
    --legacy-data "${XDG_DATA_HOME:-$HOME/.local/share}/omihomo" \
    --legacy-config "$config_home"
  systemctl --user enable --now omihomo-apply.path omihomo-apply.service
fi
