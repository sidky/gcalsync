#!/usr/bin/env bash
set -euo pipefail
export GCAL_LOCAL="${1:-demo}"
export FIRESTORE_EMULATOR_HOST=127.0.0.1:8787
export GOFLAGS="${GOFLAGS:-} -buildvcs=false"
cache="${XDG_CACHE_HOME:-$HOME/.cache}/gcalsync"
mkdir -p "$cache"
jar="$cache/firestore-1.19.8.jar"
if [[ ! -f "$jar" ]]; then
  curl -fsSL https://storage.googleapis.com/firebase-preview-drop/emulator/cloud-firestore-emulator-v1.19.8.jar -o "$jar.tmp"
  mv "$jar.tmp" "$jar"
fi
echo "9d43599ed6151199e8d604dc87fac51218e49e5f3a48519b1ae560bbe5e3382d  $jar" | sha256sum --check
go build -o "$cache/local-server" .
java -jar "$jar" --host 127.0.0.1 --port 8787 >"$cache/emulator.log" 2>&1 &
emulator=$!
function stop_local_server() {
  if [[ -n "${server:-}" ]]; then kill "$server" 2>/dev/null || true; fi
  kill "$emulator" 2>/dev/null || true
}
trap stop_local_server EXIT
for attempt in {1..60}; do
  if ! kill -0 "$emulator" 2>/dev/null; then cat "$cache/emulator.log"; exit 1; fi
  if grep -q 'Dev App Server is now running' "$cache/emulator.log"; then
    "$cache/local-server" &
    server=$!
    wait "$server"
    exit
  fi
  sleep 0.5
done
echo "Firestore emulator startup timed out. See $cache/emulator.log" >&2
exit 1
