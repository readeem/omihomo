# pacman runs these before its own daemon-reload hook, so each reloads first.
# A chroot still permits unit enable/disable and owned-file cleanup.

booted() {
  [ -d /run/systemd/system ]
}

post_install() {
  /usr/lib/omixoro/migrate-state.sh || return
  if [ ! -f /var/lib/omixoro/owner ]; then
    echo '==> Run "sudo omixoro claim" from the account that will use Omixoro.'
  fi
}

# The new binary only runs once the service restarts.
post_upgrade() {
  booted || return 0
  systemctl daemon-reload
  systemctl try-restart omixoro.service
}

# /var/lib/omixoro stays: removing the package keeps subscriptions, settings
# and the owner. Deleting it is a manual step.
pre_remove() {
  systemctl disable omixoro.socket omixoro.service
  if booted; then
    systemctl stop omixoro.service omixoro.socket
  fi
  if [ -f /etc/systemd/system/tailscaled.service.d/omixoro.conf ]; then
    rm /etc/systemd/system/tailscaled.service.d/omixoro.conf
    if booted; then
      systemctl daemon-reload
      systemctl try-restart tailscaled.service
    fi
  fi
}
