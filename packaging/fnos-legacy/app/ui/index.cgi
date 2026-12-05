#!/bin/sh
set -eu

ui_dir="$(CDPATH='' cd -- "$(dirname -- "$0")" && pwd)"
app_var="${TRIM_PKGVAR:-/var/apps/gitworkbench/var}"
exec "$ui_dir/../git-workbench" -cgi-socket "$app_var/cgi.sock" -legacy-config "$app_var/legacy.json"
