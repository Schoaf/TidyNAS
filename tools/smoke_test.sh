#!/bin/sh
# Unpack an x86_64 package and run it through start, status and stop, as DSM would.
set -eu

work=$(mktemp -d)
mkdir "$work/target" "$work/var"
tar -xf "$1" -C "$work"
tar -xzf "$work/package.tgz" -C "$work/target"

export SYNOPKG_PKGDEST="$work/target" SYNOPKG_PKGVAR="$work/var" SYNOPKG_PKGPORT=18095
control="$work/scripts/start-stop-status"
trap '"$control" stop; rm -rf "$work"' EXIT

"$control" start
"$control" status
curl -fsS "http://127.0.0.1:$SYNOPKG_PKGPORT/healthz"
"$control" stop
if "$control" status; then
    echo "still running after stop" >&2
    exit 1
fi
echo "smoke test passed"
