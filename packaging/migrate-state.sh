#!/usr/bin/bash
set -euo pipefail
umask 077
export PATH=/usr/bin:/bin

[[ $EUID == 0 && $# == 0 ]] || exit 1
legacy=/var/lib/omihomo
current=/var/lib/omixoro
marker=.migrated-from-omihomo
drop_in=/etc/systemd/system/omixoro.socket.d
stage= temporary=
cleanup() {
  [[ -z $stage ]] || rm -rf -- "$stage"
  [[ -z $temporary ]] || rm -f -- "$temporary"
}
trap cleanup EXIT

fail() { printf '%s\n' "$1" >&2; exit 1; }
exists() { [[ -e $1 || -L $1 ]]; }
private_directory() { [[ ! -L $1 && -d $1 && $(stat -c '%u:%a' -- "$1") == 0:700 ]]; }
private_file() { [[ ! -L $1 && -f $1 && $(stat -c '%u:%a' -- "$1") == 0:600 ]]; }

exec 9</var/lib
flock -x 9
if exists "$legacy"; then
  private_directory "$legacy" || fail 'Omihomo state must be a root-owned 0700 directory.'
  source_state=$legacy
  if exists "$current"; then
    private_directory "$current" ||
      fail 'Both Omihomo and Omixoro have state. Resolve the conflict before continuing.'
    if private_file "$current/$marker"; then
      source_state=$current
    else
      rmdir -- "$current" 2>/dev/null ||
        fail 'Both Omihomo and Omixoro have state. Resolve the conflict before continuing.'
    fi
  fi
  if exists "$source_state/owner"; then
    private_file "$source_state/owner" && [[ $(stat -c %s -- "$source_state/owner") -le 11 ]] ||
      fail 'The recorded proxy owner is invalid.'
    uid=$(<"$source_state/owner")
    [[ $uid =~ ^[1-9][0-9]{0,9}$ ]] && (( uid <= 2147483647 )) ||
      fail 'The recorded proxy owner is invalid.'
    [[ ! -L $drop_in ]] || fail 'The Omixoro socket override directory is a symbolic link.'
  fi
  if [[ $source_state == "$legacy" ]]; then
    if [[ -d /run/systemd/system ]] &&
      { systemctl is-active --quiet omihomo.service || systemctl is-active --quiet omihomo.socket; }; then
      fail 'Stop the old Omihomo service and socket before migrating the daemon state.'
    fi
    stage=$(mktemp -d /var/lib/.omixoro-migration.XXXXXXXX)
    cp -a --reflink=auto -T -- "$legacy" "$stage"
    (set -o noclobber; : > "$stage/$marker")
    mv -T --no-copy --update=none-fail -- "$stage" "$current"
    stage=
  fi
  if [[ -n ${uid:-} ]]; then
    install -d -m755 -- "$drop_in"
    temporary=$(mktemp "$drop_in/.owner.XXXXXXXX")
    printf '[Socket]\nSocketUser=%s\n' "$uid" > "$temporary"
    chmod 644 "$temporary"
    mv -fT -- "$temporary" "$drop_in/owner.conf"
    temporary=
  fi
fi

systemctl enable omixoro.socket omixoro.service
if [[ -d /run/systemd/system ]]; then
  systemd-tmpfiles --create omixoro.conf
  systemctl daemon-reload
  systemctl start omixoro.socket omixoro.service
fi

if exists "$legacy"; then
  backup=$(mktemp -d /var/lib/.omihomo-backup.XXXXXXXX)
  if ! mv -T --no-copy --update=none-fail -- "$legacy" "$backup/state"; then
    rmdir -- "$backup"
    fail 'Cannot retire the old Omihomo state directory.'
  fi
fi
