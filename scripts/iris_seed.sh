#!/usr/bin/env bash
# Writes the sample cards to the IRIS FHIR server as transactions (PUT by id),
# the same way the backend will write back. Running it again updates, never duplicates.
#   scripts/iris_seed.sh                  all sample cards except the *_komplikace* versions
#   scripts/iris_seed.sh FILE...          only these cards or FHIR Bundles (e.g. the complication, during the demo)
set -euo pipefail
IRIS_FHIR_URL="${IRIS_FHIR_URL:-http://127.0.0.1:52773/fhir/r4}"
IRIS_USER="${IRIS_USER:-SuperUser}"
IRIS_PASSWORD="${IRIS_PASSWORD:-SYS}"
root="$(cd "$(dirname "$0")/.." && pwd)"

if [ $# -eq 0 ]; then
  set -- $(ls "$root"/sample-patients/pacient_*.json | grep -v _komplikace)
fi

bin="$(mktemp -d)/fhir-transakce"
(cd "$root" && go build -o "$bin" ./cmd/fhir-transakce)

for f in "$@"; do
  printf '%s -> ' "$(basename "$f")"
  "$bin" -base "$IRIS_FHIR_URL" "$f" |
    curl -fsS -u "$IRIS_USER:$IRIS_PASSWORD" -H 'Content-Type: application/fhir+json' \
      -H 'Accept: application/fhir+json' --data-binary @- "$IRIS_FHIR_URL/" |
    python3 -I -c 'import json,sys,collections; b=json.load(sys.stdin); print(b.get("type"), dict(collections.Counter(e.get("response",{}).get("status","?") for e in b.get("entry",[]))))'
done
