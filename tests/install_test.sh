#!/usr/bin/env bash
set -euo pipefail
umask 077

project_root=$(cd "$(dirname "$0")/.." && pwd)
test_root=$(mktemp -d)
trap 'rm -r -- "$test_root"' EXIT
mkdir -p "$test_root/bin" "$test_root/project/bin" "$test_root/project/internal/update"
cp -P "$project_root/bin/omihomo-install"{,.sh} "$test_root/project/bin/"
jq '.version = "1.0.0"' "$project_root/manifest.json" > "$test_root/project/manifest.json"
export INSTALL_TEST_ROOT="$test_root" INSTALL_TEST_LOG="$test_root/commands"
export HOME="$test_root/home"
openssl genpkey -algorithm ED25519 -out "$test_root/private.pem"
openssl pkey -in "$test_root/private.pem" -pubout -out "$test_root/project/internal/update/release.pub"
cat > "$test_root/installer" <<'MOCK'
#!/usr/bin/env bash
printf 'package %s %s\n' "$1" "$2" >> "$INSTALL_TEST_LOG"
exit "${INSTALL_TEST_PACKAGE_EXIT:-0}"
MOCK
size=$(stat -c %s "$test_root/installer")
hash=$(sha256sum "$test_root/installer" | cut -d' ' -f1)
printf '%s\n' OMIHOMO-RELEASE-1 version=1.0.0 pkgrel=1 arch=x86_64 package-size=1 \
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
  */omihomo-release.txt) cp "$INSTALL_TEST_ROOT/release" "$destination" ;;
  */omihomo-release.txt.sig) cp "$INSTALL_TEST_ROOT/signature" "$destination" ;;
  */omihomo-update-1.0.0-x86_64) cp "$INSTALL_TEST_ROOT/installer" "$destination" ;;
  *) exit 2 ;;
esac
printf '200\n'
MOCK
cat > "$test_root/bin/pacman" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
[[ $* == '-Q omihomo' ]] || exit 99
if [[ -n ${INSTALL_TEST_INSTALLED:-} ]]; then printf 'omihomo %s\n' "$INSTALL_TEST_INSTALLED"
else printf "error: package 'omihomo' was not found\n" >&2; exit 1; fi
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
  [[ $1 == /usr/bin/omihomo && $2 == claim ]] || exit 97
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
if [[ $* == '--user show --property=Id --value omihomo-apply.service' ]]; then exit 0; fi
printf 'systemctl %s\n' "$*" >> "$INSTALL_TEST_LOG"
MOCK
cat > "$test_root/bin/busctl" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
[[ $* == '--user --json=short get-property org.freedesktop.systemd1 /org/freedesktop/systemd1/unit/omihomo_2dapply_2eservice org.freedesktop.systemd1.Service Environment' ]] || exit 96
[[ ${INSTALL_TEST_MANAGER_FAIL:-0} == 0 ]] || exit 1
config=${XDG_CONFIG_HOME:-$HOME/.config}
if [[ $config != /* ]]; then config=$HOME/.config; fi
jq -cn --arg config "${INSTALL_TEST_MANAGER_CONFIG:-$config}" '{type:"as",data:[("XDG_CONFIG_HOME="+$config)]}'
MOCK
# Like git, the update replaces the script rather than rewriting it in place.
# Like Omarchy, a declined update fetches but leaves HEAD and exits 0.
cat > "$test_root/bin/omarchy" <<'MOCK'
#!/usr/bin/env bash
set -euo pipefail
printf 'omarchy %s\n' "$*" >> "$INSTALL_TEST_LOG"
if [[ $* == 'restart shell' ]]; then exit "${INSTALL_TEST_RESTART_EXIT:-0}"; fi
plugin=$HOME/.config/omarchy/plugins/dev.readeem.omihomo
git=(git -C "$plugin" -c user.name=test -c user.email=test@example.org)
if [[ ${INSTALL_TEST_PLUGIN_DECLINE:-0} == 1 ]]; then
  "${git[@]}" commit-tree -p HEAD -m fetched 'HEAD^{tree}' > "$plugin/.git/FETCH_HEAD"
  exit 0
fi
printf '#!/usr/bin/env bash\nprintf "updated script %%s\\n" "$*" >> "$INSTALL_TEST_LOG"\n' > "$plugin/bin/omihomo-install.sh.new"
chmod +x "$plugin/bin/omihomo-install.sh.new"
mv "$plugin/bin/omihomo-install.sh.new" "$plugin/bin/omihomo-install.sh"
"${git[@]}" commit -qam update
"${git[@]}" rev-parse HEAD > "$plugin/.git/FETCH_HEAD"
exit "${INSTALL_TEST_PLUGIN_EXIT:-0}"
MOCK
chmod +x "$test_root/bin/"* "$test_root/installer"
export PATH="$test_root/bin:$PATH"
installer="$test_root/project/bin/omihomo-install.sh"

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

commands=$'package install 1.0.0\nsystemctl --user daemon-reload\nclaim --keep-owner\nsystemctl --user enable --now omihomo-apply.path omihomo-apply.service'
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
INSTALL_TEST_INSTALLED=1.0.0-1 run_install 0 install $'systemctl --user daemon-reload\nclaim --keep-owner\nsystemctl --user enable --now omihomo-apply.path omihomo-apply.service'
INSTALL_TEST_INSTALLED=1.0.0-1 INSTALL_TEST_MANAGER_FAIL=1 run_install 1 install 'systemctl --user daemon-reload'
INSTALL_TEST_INSTALLED=0.9.0-1 run_install 1 install ''
XDG_CONFIG_HOME="$test_root/custom" run_install 0 claim \
  $'systemctl --user daemon-reload\nclaim\nsystemctl --user enable --now omihomo-apply.path omihomo-apply.service'
INSTALL_TEST_INSTALLED=0.9.0-1 run_install 0 update 'package update 1.0.0'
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
  rm -rf "$plugins/dev.readeem.omihomo"
  cp -r "$test_root/project" "$plugins/dev.readeem.omihomo"
  git -C "$plugins/dev.readeem.omihomo" init -q
  git -C "$plugins/dev.readeem.omihomo" add -A
  git -C "$plugins/dev.readeem.omihomo" -c user.name=test -c user.email=test@example.org commit -qm plugin
}
managed_checkout
INSTALL_TEST_SCRIPT="$plugins/dev.readeem.omihomo/bin/omihomo-install.sh" INSTALL_TEST_INSTALLED=0.9.0-1 \
  run_install 0 update $'omarchy plugin update dev.readeem.omihomo\nupdated script update-core'
managed_checkout
INSTALL_TEST_SCRIPT="$plugins/dev.readeem.omihomo/bin/omihomo-install.sh" INSTALL_TEST_PLUGIN_DECLINE=1 INSTALL_TEST_INSTALLED=0.9.0-1 \
  run_install 1 update 'omarchy plugin update dev.readeem.omihomo'
managed_checkout
INSTALL_TEST_SCRIPT="$plugins/dev.readeem.omihomo/bin/omihomo-install.sh" INSTALL_TEST_PLUGIN_EXIT=44 INSTALL_TEST_INSTALLED=0.9.0-1 \
  run_install 44 update 'omarchy plugin update dev.readeem.omihomo'
# The updated script restarts the shell, the only way Omarchy loads the new widget.
managed_checkout
managed="$plugins/dev.readeem.omihomo/bin/omihomo-install.sh"
INSTALL_TEST_SCRIPT=$managed INSTALL_TEST_INSTALLED=0.9.0-1 \
  run_install 0 update-core $'package update 1.0.0\nomarchy restart shell'
# Released installers hand off to this path after updating the plugin.
INSTALL_TEST_SCRIPT=${managed%.sh} INSTALL_TEST_INSTALLED=1.0.0-1 run_install 0 update-core 'omarchy restart shell'
INSTALL_TEST_SCRIPT=$managed INSTALL_TEST_INSTALLED=1.0.0-1 INSTALL_TEST_RESTART_EXIT=1 \
  run_install 0 update-core 'omarchy restart shell'
grep -q 'omarchy restart shell' "$test_root/err"
INSTALL_TEST_SCRIPT=$managed INSTALL_TEST_INSTALLED=0.9.0-1 INSTALL_TEST_PACKAGE_EXIT=42 \
  run_install 42 update-core 'package update 1.0.0'
rm -r "$plugins/dev.readeem.omihomo"
ln -s "$test_root/project" "$plugins/dev.readeem.omihomo"
INSTALL_TEST_SCRIPT="$plugins/dev.readeem.omihomo/bin/omihomo-install.sh" INSTALL_TEST_INSTALLED=0.9.0-1 \
  run_install 0 update 'package update 1.0.0'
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
