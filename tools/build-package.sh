#!/usr/bin/env bash
set -euo pipefail
umask 077

[[ $# -eq 0 || ( $# -eq 1 && $1 == --install ) ]] || {
  printf 'Usage: %s [--install]\n' "$0" >&2
  exit 2
}
root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
cd "$root"
for tool in go makepkg jq zstd fakeroot; do
  command -v "$tool" >/dev/null || { printf 'build needs %s\n' "$tool" >&2; exit 1; }
done
version=$(jq -r .version manifest.json)
[[ $version =~ ^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$ ]]
name=omixoro-$version
mkdir -p dist
work=$(mktemp -d "$root/dist/.package-XXXXXX")
trap 'rm -rf -- "$work"' EXIT
mkdir -p "$work/$name" "$work/build"
tools/stage-release.sh "$work/$name" "$work/vendor" "$version"
archive=$name-x86_64.tar.gz
package=$name-1-x86_64.pkg.tar.zst
SOURCE_DATE_EPOCH=$(git log -1 --format=%ct)
export SOURCE_DATE_EPOCH
tar --sort=name --mtime="@$SOURCE_DATE_EPOCH" --owner=0 --group=0 --numeric-owner \
  -C "$work" -cf - "$name" | gzip -n > "$work/build/$archive"
checksum=$(sha256sum "$work/build/$archive" | cut -d' ' -f1)
cp packaging/PKGBUILD packaging/omixoro.install.sh "$work/build/"
sed -i -e "s/^pkgver=.*/pkgver=$version/" -e "s/^sha256sums=.*/sha256sums=('$checksum')/" "$work/build/PKGBUILD"
(cd "$work/build" &&
  BUILDDIR=$PWD SRCDEST=$PWD PKGDEST=$PWD PKGEXT=.pkg.tar.zst makepkg --nodeps --noconfirm)

if [[ ${1:-} == --install ]]; then
  sudo /usr/bin/pacman -U -- "$work/build/$package"
  if command -v omarchy >/dev/null; then
    tools/link-widget.sh
    omarchy restart shell || {
      printf 'Package installed. Run omarchy restart shell to refresh the widget.\n' >&2
      exit 1
    }
  fi
  exit
fi

cp "$work/build/$archive" "$work/build/$package" dist/
install -m755 "$work/$name/omixoro-update" "dist/omixoro-update-$version-x86_64"
tar --sort=name --mtime="@$SOURCE_DATE_EPOCH" --owner=0 --group=0 --numeric-owner \
  -C "$work" -cf - vendor | gzip -n > "dist/$name-vendor.tar.gz"
(cd dist &&
  for artifact in "$archive" "$package" "omixoro-update-$version-x86_64" "$name-vendor.tar.gz"; do
    sha256sum "$artifact" > "$artifact.sha256"
  done)
printf '\nBuilt %s/dist/%s\n' "$root" "$package"
printf 'Install and cut over after the current session: sudo pacman -U dist/%s\n' "$package"
printf 'Then: sudo /usr/bin/omixoro claim && omarchy restart shell\n'
