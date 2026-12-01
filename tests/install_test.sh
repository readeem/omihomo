#!/usr/bin/env bash
set -euo pipefail
umask 077

project_root=$(cd "$(dirname "$0")/.." && pwd)
test_root=$(mktemp -d "$project_root/.install-test.XXXXXXXX")
trap 'rm -r -- "$test_root"' EXIT
mkdir -p "$test_root/bin" "$test_root/project/bin" "$test_root/project/internal/update"
cp -P "$project_root/bin/omixoro-install.sh" "$test_root/project/bin/"
jq '.version = "1.0.0"' "$project_root/manifest.json" > "$test_root/project/manifest.json"
export INSTALL_TEST_ROOT="$test_root" INSTALL_TEST_LOG="$test_root/commands"
export HOME="$test_root/home"
export XDG_CONFIG_HOME="$test_root/home/.config"
export XDG_DATA_HOME="$test_root/home/.local/share"
openssl genpkey -algorithm ED25519 -out "$test_root/private.pem"
openssl pkey -in "$test_root/private.pem" -pubout -out "$test_root/project/internal/update/release.pub"
cat > "$test_root/installer" <<'MOCK'
#!/usr/bin/env bash
printf 'package %s %s\n' "$1" "$2" >> "$INSTALL_TEST_LOG"
exit "${INSTALL_TEST_PACKAGE_EXIT:-0}"
MOCK
size=$(stat -c %s "$test_root/installer")
hash=$(sha256sum "$test_root/installer" | cut -d' ' -f1)
printf '%s\n' OMIXORO-RELEASE-1 version=1.0.0 pkgrel=1 arch=x86_64 package-size=1 \
  "package-sha256=$(printf '%064d' 0)" "installer-size=$size" "installer-sha256=$hash" > "$test_root/release"
openssl pkeyutl -sign -rawin -inkey "$test_root/private.pem" -in "$test_root/release" -out "$test_root/signature"

cat > "$test_root/bin/curl" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
destination=''
while (($#)); do
  case "$1" in
    --output) destination=$2; shift 2 ;;
    --variable) [[ $2 == url@- ]]; url=$(cat); shift 2 ;;
    *) shift ;;
  esac
done
if [[ ${INSTALL_TEST_REDIRECT:-0} == 1 ]]; then
  printf '302\nhttps://example.org/untrusted'
  exit
fi
if [[ ${INSTALL_TEST_HTTP_ERROR:-0} == 1 ]]; then
  printf '403\n'
  exit 22
fi
case "$url" in
  */omihomo-release.txt) cp "$INSTALL_TEST_ROOT/legacy-release" "$destination" ;;
  */omihomo-release.txt.sig) cp "$INSTALL_TEST_ROOT/legacy-signature" "$destination" ;;
  */omixoro-release.txt) cp "$INSTALL_TEST_ROOT/release" "$destination" ;;
  */omixoro-release.txt.sig) cp "$INSTALL_TEST_ROOT/signature" "$destination" ;;
  */omixoro-update-1.0.0-x86_64) cp "$INSTALL_TEST_ROOT/installer" "$destination" ;;
  *) exit 2 ;;
esac
printf '200\n'
MOCK
cat > "$test_root/bin/pacman" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
[[ $# == 2 && $1 == -Q && ( $2 == omixoro || $2 == omihomo ) ]] || exit 99
if [[ $2 == "${INSTALL_TEST_PACKAGE_NAME:-omixoro}" && -n ${INSTALL_TEST_INSTALLED:-} ]]; then
  printf '%s %s\n' "$2" "$INSTALL_TEST_INSTALLED"
else
  printf "error: package '%s' was not found\n" "$2" >&2
  exit 1
fi
MOCK
cat > "$test_root/bin/sudo" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
if [[ $1 == /usr/bin/env ]]; then
  [[ $2 == -i && $3 == PATH=/usr/bin:/bin && $4 == HOME=/root && $5 == TERM=* ]] || exit 98
  shift 5
  # Run the authenticated shell under the ordinary test account. Its only
  # executable download is the fixture above; pacman and network are fakes.
  "$@"
else
  [[ $1 == /usr/bin/omixoro && $2 == claim ]] || exit 97
  shift 2
  keep=''
  if [[ $1 == --keep-owner ]]; then keep=' --keep-owner'; shift; fi
  config=${XDG_CONFIG_HOME:-$HOME/.config}
  if [[ $config != /* ]]; then config=$HOME/.config; fi
  [[ $# == 4 && $1 == --legacy-data && $2 == "${XDG_DATA_HOME:-$HOME/.local/share}/omihomo" \
    && $3 == --legacy-config && $4 == "$config" && -d $config ]] || exit 95
  printf 'claim%s\n' "$keep" >> "$INSTALL_TEST_LOG"
  exit "${INSTALL_TEST_CLAIM_EXIT:-0}"
fi
MOCK
cat > "$test_root/bin/systemctl" <<'MOCK'
#!/usr/bin/env bash
if [[ $* == '--user show --property=Id --value omixoro-apply.service' ]]; then exit 0; fi
case "$*" in
  'is-active --quiet omixoro.socket'|'is-active --quiet omixoro.service') exit 0 ;;
  '--user is-active --quiet omihomo-apply.'*) exit 3 ;;
esac
printf 'systemctl %s\n' "$*" >> "$INSTALL_TEST_LOG"
MOCK
cat > "$test_root/bin/busctl" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
[[ $* == '--user --json=short get-property org.freedesktop.systemd1 /org/freedesktop/systemd1/unit/omixoro_2dapply_2eservice org.freedesktop.systemd1.Service Environment' ]] || exit 96
[[ ${INSTALL_TEST_MANAGER_FAIL:-0} == 0 ]] || exit 1
config=${XDG_CONFIG_HOME:-$HOME/.config}
if [[ $config != /* ]]; then config=$HOME/.config; fi
[[ $config == "$INSTALL_TEST_ROOT/"* ]] || exit 96
jq -cn --arg config "${INSTALL_TEST_MANAGER_CONFIG:-$config}" '{type:"as",data:[("XDG_CONFIG_HOME="+$config)]}'
MOCK
# Like git, the update replaces the script rather than rewriting it in place.
# Like Omarchy, a declined update fetches but leaves HEAD and exits 0.
cat > "$test_root/bin/omarchy" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
printf 'omarchy %s\n' "$*" >> "$INSTALL_TEST_LOG"
if [[ $* == 'restart shell' ]]; then exit "${INSTALL_TEST_RESTART_EXIT:-0}"; fi
if [[ $* == 'plugin update dev.readeem.omihomo' ]]; then
  git -C "$HOME/.config/omarchy/plugins/dev.readeem.omihomo" pull --ff-only origin HEAD >/dev/null
  exit
fi
plugin=$HOME/.config/omarchy/plugins/dev.readeem.omixoro
git=(git -C "$plugin" -c user.name=test -c user.email=test@example.org)
if [[ ${INSTALL_TEST_PLUGIN_DECLINE:-0} == 1 ]]; then
  "${git[@]}" commit-tree -p HEAD -m fetched 'HEAD^{tree}' > "$plugin/.git/FETCH_HEAD"
  exit 0
fi
printf '#!/usr/bin/env bash\nprintf "updated script %%s\\n" "$*" >> "$INSTALL_TEST_LOG"\n' > "$plugin/bin/omixoro-install.sh.new"
chmod +x "$plugin/bin/omixoro-install.sh.new"
mv "$plugin/bin/omixoro-install.sh.new" "$plugin/bin/omixoro-install.sh"
"${git[@]}" commit -qam update
"${git[@]}" rev-parse HEAD > "$plugin/.git/FETCH_HEAD"
exit "${INSTALL_TEST_PLUGIN_EXIT:-0}"
MOCK
cat > "$test_root/bin/mv" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
/usr/bin/mv "$@"
args=("$@")
plugins="$HOME/.config/omarchy/plugins"
if [[ ${INSTALL_TEST_INTERRUPT_MOVE:-0} == 1 &&
  ${args[-2]} == "$plugins/dev.readeem.omihomo" && ${args[-1]} == "$plugins/dev.readeem.omixoro" ]]; then
  kill -KILL "$PPID"
fi
MOCK
chmod +x "$test_root/bin/"* "$test_root/installer"
export PATH="$test_root/bin:$PATH"
installer="$test_root/project/bin/omixoro-install.sh"

run_install() {
  local expected_exit=$1 mode=$2 expected_commands=$3 actual_exit=0
  : > "$INSTALL_TEST_LOG"
  "${INSTALL_TEST_SCRIPT:-$installer}" "$mode" >"$test_root/out" 2>"$test_root/err" || actual_exit=$?
  if [[ $actual_exit != "$expected_exit" || $(cat "$INSTALL_TEST_LOG") != "$expected_commands" ]]; then
    printf 'FAIL installer %s: expected exit %s, got %s\n' "$mode" "$expected_exit" "$actual_exit" >&2
    cat "$test_root/err" "$INSTALL_TEST_LOG" >&2
    exit 1
  fi
}

commands=$'package install 1.0.0\nsystemctl --user daemon-reload\nclaim --keep-owner\nsystemctl --user enable --now omixoro-apply.path omixoro-apply.service'
XDG_CONFIG_HOME="$test_root/custom" INSTALL_TEST_MANAGER_CONFIG="$test_root/manager" run_install 1 install $'package install 1.0.0\nsystemctl --user daemon-reload'
grep -q 'config director' "$test_root/err"
INSTALL_TEST_MANAGER_FAIL=1 run_install 1 install $'package install 1.0.0\nsystemctl --user daemon-reload'
XDG_CONFIG_HOME="$test_root/custom" run_install 0 install "$commands"
[[ $(stat -c %a "$test_root/custom") == 700 ]]
XDG_CONFIG_HOME="$test_root/custom path" run_install 0 install "$commands"
XDG_CONFIG_HOME=relative run_install 0 install "$commands"
run_install 0 install "$commands"
INSTALL_TEST_PACKAGE_EXIT=42 run_install 42 install 'package install 1.0.0'
INSTALL_TEST_CLAIM_EXIT=43 run_install 43 install $'package install 1.0.0\nsystemctl --user daemon-reload\nclaim --keep-owner'
INSTALL_TEST_INSTALLED=1.0.0-1 run_install 0 install $'systemctl --user daemon-reload\nclaim --keep-owner\nsystemctl --user enable --now omixoro-apply.path omixoro-apply.service'
INSTALL_TEST_INSTALLED=1.0.0-1 INSTALL_TEST_MANAGER_FAIL=1 run_install 1 install 'systemctl --user daemon-reload'
INSTALL_TEST_INSTALLED=0.9.0-1 run_install 1 install ''
XDG_CONFIG_HOME="$test_root/custom" run_install 0 claim \
  $'systemctl --user daemon-reload\nclaim\nsystemctl --user enable --now omixoro-apply.path omixoro-apply.service'
INSTALL_TEST_INSTALLED=0.9.0-1 run_install 0 update 'package update 1.0.0'
INSTALL_TEST_PACKAGE_NAME=omihomo INSTALL_TEST_INSTALLED=0.9.0-1 run_install 0 update 'package update 1.0.0'
INSTALL_TEST_INSTALLED=1.0.0-1 run_install 0 update ''
INSTALL_TEST_INSTALLED=2.0.0-1 run_install 0 update ''
run_install 1 update ''
run_install 0 check ''
grep -q '"available":"1.0.0-1","plugin":"1.0.0","update_available":false' "$test_root/out"
INSTALL_TEST_INSTALLED=1.0.0-1 run_install 0 check ''
grep -q '"update_available":false' "$test_root/out"
sed -i 's/"version": "1.0.0"/"version": "0.9.0"/' "$test_root/project/manifest.json"
INSTALL_TEST_INSTALLED=1.0.0-1 run_install 0 check ''
grep -q '"plugin":"0.9.0","update_available":true' "$test_root/out"
sed -i 's/"version": "0.9.0"/"version": "1.0.0"/' "$test_root/project/manifest.json"

# A checkout Omarchy manages updates the widget first, then hands over to the new script.
export HOME="$test_root/home"
plugins="$HOME/.config/omarchy/plugins"
mkdir -p "$plugins"
managed_checkout() {
  rm -rf "$plugins/dev.readeem.omixoro"
  cp -r "$test_root/project" "$plugins/dev.readeem.omixoro"
  git -C "$plugins/dev.readeem.omixoro" init -q
  git -C "$plugins/dev.readeem.omixoro" add -A
  git -C "$plugins/dev.readeem.omixoro" -c user.name=test -c user.email=test@example.org commit -qm plugin
}
managed_checkout
INSTALL_TEST_SCRIPT="$plugins/dev.readeem.omixoro/bin/omixoro-install.sh" INSTALL_TEST_INSTALLED=0.9.0-1 \
  run_install 0 update $'omarchy plugin update dev.readeem.omixoro\nupdated script update-core'
managed_checkout
INSTALL_TEST_SCRIPT="$plugins/dev.readeem.omixoro/bin/omixoro-install.sh" INSTALL_TEST_PLUGIN_DECLINE=1 INSTALL_TEST_INSTALLED=0.9.0-1 \
  run_install 1 update 'omarchy plugin update dev.readeem.omixoro'
managed_checkout
INSTALL_TEST_SCRIPT="$plugins/dev.readeem.omixoro/bin/omixoro-install.sh" INSTALL_TEST_PLUGIN_EXIT=44 INSTALL_TEST_INSTALLED=0.9.0-1 \
  run_install 44 update 'omarchy plugin update dev.readeem.omixoro'
# The updated script restarts the shell, the only way Omarchy loads the new widget.
managed_checkout
managed="$plugins/dev.readeem.omixoro/bin/omixoro-install.sh"
INSTALL_TEST_SCRIPT=$managed INSTALL_TEST_INSTALLED=0.9.0-1 \
  run_install 0 update-core $'package update 1.0.0\nomarchy restart shell'
INSTALL_TEST_SCRIPT=$managed INSTALL_TEST_INSTALLED=1.0.0-1 INSTALL_TEST_RESTART_EXIT=1 \
  run_install 0 update-core 'omarchy restart shell'
grep -q 'omarchy restart shell' "$test_root/err"
INSTALL_TEST_SCRIPT=$managed INSTALL_TEST_INSTALLED=0.9.0-1 INSTALL_TEST_PACKAGE_EXIT=42 \
  run_install 42 update-core 'package update 1.0.0'
rm -r "$plugins/dev.readeem.omixoro"
ln -s "$test_root/project" "$plugins/dev.readeem.omixoro"
INSTALL_TEST_SCRIPT="$plugins/dev.readeem.omixoro/bin/omixoro-install.sh" INSTALL_TEST_INSTALLED=0.9.0-1 \
  run_install 0 update 'package update 1.0.0'
rm -- "$plugins/dev.readeem.omixoro"

old="$plugins/dev.readeem.omihomo"
new="$plugins/dev.readeem.omixoro"
upstream="$test_root/upstream"
mkdir -p "$upstream/bin"
git -C "$upstream" init -q
git -C "$upstream" config user.name test
git -C "$upstream" config user.email test@example.org
if git -C "$project_root" cat-file -e refs/tags/v1.2.1:bin/omihomo-install 2>/dev/null; then
  git -C "$project_root" show refs/tags/v1.2.1:bin/omihomo-install > "$upstream/bin/omihomo-install"
else
  cat > "$upstream/bin/omihomo-install" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
root=$(cd -P -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
omarchy plugin update dev.readeem.omihomo
exec "$root/bin/omihomo-install" update-core
MOCK
fi
chmod +x "$upstream/bin/omihomo-install"
jq '.id = "dev.readeem.omihomo" | .version = "0.9.0"' "$test_root/project/manifest.json" > "$upstream/manifest.json"
git -C "$upstream" add -A
git -C "$upstream" commit -qm omihomo
old_head=$(git -C "$upstream" rev-parse HEAD)
git clone -q "$upstream" "$old"
git -C "$old" config migration.fixture preserved
checkout_id=$(stat -c '%d:%i' "$old/.git")
cp -r "$test_root/project/." "$upstream/"
cp -P "$project_root/bin/omihomo-install" "$upstream/bin/"
[[ -f $upstream/bin/omihomo-install && ! -L $upstream/bin/omihomo-install ]]
git -C "$upstream" add -A
git -C "$upstream" commit -qm omixoro

mkdir -p "$HOME/.config/omihomo" "$new"
printf 'saved rules\n' > "$HOME/.config/omihomo/rules.json"
layout="$HOME/.config/omarchy/shell.json"
printf '%s\n' '{"version":1,"bar":{"layout":{"tray":[{"id":"dev.readeem.omihomo","settings":{"label":"keep"}}]}},"other":"dev.readeem.omihomo"}' > "$layout"
INSTALL_TEST_SCRIPT="$old/bin/omihomo-install" INSTALL_TEST_PACKAGE_NAME=omihomo INSTALL_TEST_INSTALLED=0.9.0-1 \
  run_install 1 update 'omarchy plugin update dev.readeem.omihomo'
[[ -d $old && -d $new && -f $HOME/.config/omihomo/rules.json ]]
[[ $(git -C "$old" rev-parse HEAD) == "$old_head" ]]
rmdir -- "$new"
INSTALL_TEST_SCRIPT="$old/bin/omihomo-install" INSTALL_TEST_PACKAGE_NAME=omihomo INSTALL_TEST_INSTALLED=0.9.0-1 INSTALL_TEST_PACKAGE_EXIT=42 \
  run_install 42 update $'omarchy plugin update dev.readeem.omihomo\npackage update 1.0.0'
[[ -d $old && ! -e $new && -f $HOME/.config/omihomo/rules.json ]]
[[ $(git -C "$old" rev-parse HEAD) == "$old_head" && $(jq -r .id "$old/manifest.json") == dev.readeem.omihomo ]]
wants="$HOME/.config/systemd/user/default.target.wants"
mkdir -p "$wants"
ln -s /usr/lib/systemd/user/omihomo-apply.path /usr/lib/systemd/user/omihomo-apply.service "$wants/"
INSTALL_TEST_SCRIPT="$old/bin/omihomo-install" INSTALL_TEST_PACKAGE_NAME=omihomo INSTALL_TEST_INSTALLED=0.9.0-1 INSTALL_TEST_INTERRUPT_MOVE=1 \
  run_install 137 update $'omarchy plugin update dev.readeem.omihomo\npackage update 1.0.0\nsystemctl --user daemon-reload\nsystemctl --user enable --now omixoro-apply.path'
[[ ! -e $old && $(stat -c '%d:%i' "$new/.git") == "$checkout_id" &&
  $(git -C "$new" config migration.fixture) == preserved &&
  ! -e $HOME/.config/omihomo && $(cat "$HOME/.config/omixoro/rules.json") == 'saved rules' &&
  ! -e $HOME/.config/omixoro/settings.json && ! -L $wants/omihomo-apply.path && ! -L $wants/omihomo-apply.service ]]
jq -e '.bar.layout.tray[0].id == "dev.readeem.omihomo"' "$layout" >/dev/null
INSTALL_TEST_SCRIPT="$new/bin/omixoro-install.sh" INSTALL_TEST_INSTALLED=1.0.0-1 \
  run_install 0 update-core 'omarchy restart shell'
jq -e '.bar.layout.tray == [{"id":"dev.readeem.omixoro","settings":{"label":"keep"}}] and .other == "dev.readeem.omihomo"' "$layout" >/dev/null
[[ ! -e $new/.git/omixoro-layout-pending ]]

INSTALL_TEST_REDIRECT=1 run_install 1 install ''
INSTALL_TEST_HTTP_ERROR=1 run_install 1 check ''
jq -e '.error | contains("HTTP 403")' "$test_root/out" >/dev/null
printf 'tampered\n' >> "$test_root/installer"
run_install 1 install ''
printf 'tampered\n' >> "$test_root/release"
run_install 1 install ''
run_install 1 check ''
grep -q '"error":' "$test_root/out"
printf 'PASS signed bootstrap, installation ordering, widget-first updates, shell reloads, upgrade guards, redirects, tampering and failure propagation\n'
