#!/usr/bin/env bash
set -euo pipefail
umask 077
export GOWORK=off

stage=$(realpath -m "$1")
vendor=$(realpath -m "$2")
version=$3
mkdir -p "$stage"
source_dir=$(mktemp -d "${stage%/*}/.source-XXXXXXXX")
trap 'rm -rf -- "$source_dir"' EXIT
cp -R cmd internal go.mod go.sum "$source_dir/"
go mod vendor -o "$source_dir/vendor"
(
  cd "$source_dir"
  export GOFLAGS='' CGO_ENABLED=0 GOOS=linux GOARCH=amd64
  go build -mod=vendor -tags with_gvisor,no_easytier -trimpath \
    -ldflags "-s -w -X github.com/readeem/omixoro/internal/cli.Version=v$version" \
    -o "$stage/omixoro" ./cmd/omixoro
  go build -mod=vendor -trimpath -ldflags '-s -w' -o "$stage/omixoro-update" ./cmd/omixoro-update
  find vendor -type f \( -name 'LICEN[CS]E*' -o -name 'COPYING*' -o -name 'NOTICE*' -o -name 'PATENTS*' \) |
    LC_ALL=C sort | while read -r file; do printf '==> %s <==\n' "${file#vendor/}"; cat "$file"; echo; done
) > "$stage/THIRD_PARTY_LICENSES"
install -m644 packaging/omixoro.service packaging/omixoro.socket packaging/omixoro.tmpfiles packaging/omixoro-apply.path packaging/omixoro-apply.service LICENSE "$stage/"
install -m755 packaging/migrate-state.sh "$stage/"
mv "$source_dir/vendor" "$vendor"
