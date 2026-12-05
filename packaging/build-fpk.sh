#!/bin/sh
set -eu

root="$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)"
go_bin="${GO_BIN:-go}"
fnpack="${FNPACK_BIN:-fnpack}"
cache="${GIT_BUILD_CACHE:-$root/.cache/git}"
output="$root/dist"
version="2.56.1"
app_version="$(sed -n 's/^version=//p' "$root/packaging/fnos/manifest")"
variant=""
if [ "${1:-}" = "--legacy" ]; then
    variant="-legacy"
    shift
fi
asset_base="https://github.com/desktop/dugite-native/releases/download/v$version"
stage="$(mktemp -d)"
trap 'rm -rf "$stage"' EXIT
trap 'exit 1' HUP INT TERM

mkdir -p "$cache" "$output"
cd "$root"

download() {
    url="$1"
    location="$2"
    expected="$3"
    if [ ! -f "$location" ]; then
        curl --fail --location --silent --show-error --retry 2 -o "$location.part" "$url"
        mv "$location.part" "$location"
    fi
    if command -v sha256sum >/dev/null 2>&1; then
        actual="$(sha256sum "$location" | cut -d ' ' -f 1)"
    else
        actual="$(LC_ALL=C shasum -a 256 "$location" | cut -d ' ' -f 1)"
    fi
    if [ "$actual" != "$expected" ]; then
        printf 'SHA-256 不匹配：%s\n' "$location" >&2
        exit 1
    fi
}

download "https://codeload.github.com/git/git/tar.gz/refs/tags/v$version" "$cache/git-source-alternative.tar.gz" 7352791502f1b9745e7414e15e4ae9b7bb4773428b9a1b4f7beb3fdd1073aba4
download "https://codeload.github.com/desktop/dugite-native/tar.gz/refs/tags/v$version" "$cache/dugite-build-source.tar.gz" 5d02183296b2e3b711c71d23f495739359245ead00c36f810620dba653f5c936

if [ "$#" -eq 0 ]; then set -- amd64 arm64; fi
for arch in "$@"; do
    case "$arch" in
        amd64)
            platform=x86
            asset=x64
            checksum=e5bc3e8e80b57a5bcd8da18d59b23f5b39533d19019ac1d50b0bd34f051d111d
            ;;
        arm64)
            platform=arm
            asset=arm64
            checksum=8626f036e1235f5b209d8331c368d85a9790988fb21a443e5f61662a178abcb6
            ;;
        *) printf '未知架构：%s\n' "$arch" >&2; exit 1 ;;
    esac
    app="$stage/$arch/gitworkbench"
    mkdir -p "$app"
    cp -R "$root/packaging/fnos/." "$app/"
    manifest="$root/packaging/fnos/manifest"
    if [ "$variant" = "-legacy" ]; then
        cp -R "$root/packaging/fnos-legacy/." "$app/"
        sed -e '/^os_min_version=/d' \
            -e "s/^platform=.*/platform=$platform/" "$manifest" > "$app/manifest"
    else
        sed "s/^platform=.*/platform=$platform/" "$manifest" > "$app/manifest"
    fi
    mkdir -p "$app/app/git-runtime" "$app/app/git-runtime/source"
    download "$asset_base/dugite-native-v$version-238326e-ubuntu-$asset.tar.gz" "$cache/$arch.tar.gz" "$checksum"
    LC_ALL=C tar -xzf "$cache/$arch.tar.gz" -C "$app/app/git-runtime" ./bin/git         ./libexec/git-core/git-remote-http
    mv "$app/app/git-runtime/libexec/git-core/git-remote-http" "$app/app/git-runtime/libexec/git-core/git-remote-https"
    cp "$cache/git-source-alternative.tar.gz" "$app/app/git-runtime/source/git-$version.tar.gz"
    cp "$cache/dugite-build-source.tar.gz" "$app/app/git-runtime/source/dugite-native-$version.tar.gz"
    LC_ALL=C tar -xOf "$cache/git-source-alternative.tar.gz" "git-$version/COPYING" > "$app/app/git-runtime/COPYING"
    GOOS=linux GOARCH="$arch" CGO_ENABLED=0 "$go_bin" build -trimpath -ldflags='-s -w' -o "$app/app/git-workbench" .
    (
        cd "$stage/$arch"
        "$fnpack" build --nosign -d "$app"
        set -- ./*.fpk
        if [ ! -f "$1" ]; then set -- "$app"/*.fpk; fi
        if [ "$#" -ne 1 ] || [ ! -f "$1" ]; then
            printf '未生成唯一安装包\n' >&2
            exit 1
        fi
        mv "$1" "$output/git-workbench-$app_version$variant-$arch.fpk"
    )
done
