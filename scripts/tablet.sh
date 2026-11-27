#!/usr/bin/env bash
# Gets a patient ready for the tablet, doing what the nurse would: optionally
# moves the simulated time, approves the waiting concept and prints a pairing code.
#
#   ./scripts/tablet.sh FIKT-002                      # current time
#   ./scripts/tablet.sh FIKT-002 2026-11-23T21:00     # move to 23. 11. 21:00 first
#
# Needs curl and python3. API_URL defaults to the local backend.
set -euo pipefail
API_URL="${API_URL:-http://127.0.0.1:8080}"
karta="${1:?usage: $0 FIKT-00N [YYYY-MM-DDTHH:MM]}"
cas="${2:-}"

json() { python3 -c "import json,sys; d=json.load(sys.stdin); print($1)"; }
api() { curl -fsS -H 'Content-Type: application/json' "$@"; }

id=$(api "$API_URL/api/pacienti" | json "next((p['id'] for p in d['pacienti'] if p['karta_id']=='$karta'), '')")
if [[ -z "$id" ]]; then
  echo "no active patient $karta (run ./scripts/seed.sh first)" >&2
  exit 1
fi

if [[ -n "$cas" ]]; then
  [[ "$cas" == *:*:* ]] || cas="$cas:00"
  [[ "$cas" == *+* ]] || cas="$cas+01:00"
  vysledek=$(api -X PUT "$API_URL/api/pacienti/$id/sim-cas" -d "{\"sim_cas\":\"$cas\",\"kdo\":\"tablet.sh\"}" | json "d['prepocet']['vysledek']")
  echo "sim_cas $cas: $vysledek"
fi

koncept=$(api "$API_URL/api/pacienti/$id/plany" | json "(d['koncept'] or {}).get('id', '')")
if [[ -n "$koncept" ]]; then
  api -X POST "$API_URL/api/plany/$koncept/schvalit" -d '{"schvalil":"tablet.sh"}' >/dev/null
  echo "plan approved"
else
  echo "no concept waiting, the approved plan stays"
fi

kod=$(api -X POST "$API_URL/api/pacienti/$id/parovaci-kod" -d '{"kdo":"tablet.sh"}' | json "d['kod']")
echo "pairing code for $karta: $kod (valid 10 minutes)"
