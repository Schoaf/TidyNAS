#!/bin/sh
# Unpack an x86_64 package and run it through start, status and stop, as DSM would.
set -eu

work=$(mktemp -d)
mkdir "$work/target" "$work/var"
tar -xf "$1" -C "$work"
tar -xzf "$work/package.tgz" -C "$work/target"

export SYNOPKG_PKGDEST="$work/target" SYNOPKG_PKGVAR="$work/var"
control="$work/scripts/start-stop-status"
trap '"$control" stop; rm -rf "$work"' EXIT

"$control" start
"$control" status
curl -fsS --unix-socket "$work/var/tidynas.sock" http://tidynas/healthz
# Without a DSM session, the page must not get anything.
echo | REQUEST_METHOD=POST QUERY_STRING="route=shares&method=GET" HTTP_X_TIDYNAS=1 HTTP_COOKIE=id=x \
    "$work/target/bin/tidynas" cgi "$work/var/tidynas.sock" | grep '"status":401'
"$control" stop
if "$control" status; then
    echo "still running after stop" >&2
    exit 1
fi
echo "smoke test passed"
