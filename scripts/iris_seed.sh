#!/usr/bin/env bash
# Writes the sample cards to the IRIS FHIR server the way the backend writes
# back (cmd/iris-zapis): PUT what is new or changed, DELETE what a card no
# longer has. Running it again sends nothing.
#   scripts/iris_seed.sh                  all sample cards except the *_komplikace* versions
#   scripts/iris_seed.sh FILE...          only these cards (e.g. the complication, during the demo)
# IRIS_FHIR_URL, IRIS_USER, IRIS_PASSWORD default to the local IRIS.
set -euo pipefail
root="$(cd "$(dirname "$0")/.." && pwd)"
if [ $# -eq 0 ]; then
  set -- $(ls "$root"/sample-patients/pacient_*.json | grep -v _komplikace)
fi
cd "$root" && go run ./cmd/iris-zapis "$@"
