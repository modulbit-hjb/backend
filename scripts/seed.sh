#!/usr/bin/env bash
# Uploads every sample card through the API, the same path a nurse uses for a new card version.
set -euo pipefail
API_URL="${API_URL:-http://127.0.0.1:8080}"
dir="$(cd "$(dirname "$0")/../sample-patients" && pwd)"
for f in "$dir"/pacient_*.json; do
  printf '%s -> ' "$(basename "$f")"
  curl -fsS -X POST -H 'Content-Type: application/json' --data-binary "@$f" "$API_URL/api/karty"
done
