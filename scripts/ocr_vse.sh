#!/usr/bin/env bash
# Reads all handwritten sheets (001–006) with cmd/rukopis, turns them into cards,
# and scores both steps against the organisers' transcripts and cards (001–005).
# usage: scripts/ocr_vse.sh [model] [out-dir]     (needs OPENROUTER_API_KEY, e.g. in .env)
#
#   OUT/prepis/   transcripts from the photos          → scored by ocr_eval.py
#   OUT/karty/    cards from those transcripts         → checked by cmd/karta-kontrola
#   OUT/karty-z-gt/ cards from the official transcripts → scored by karta_eval.py
# Sheet readings are cached in OUT/cache, so a re-run only pays for the conversion.
set -euo pipefail
cd "$(dirname "$0")/.."
[ -f .env ] && { set -a; . ./.env; set +a; }
export RUKOPIS_MODEL=${1:-anthropic/claude-haiku-5.5}
OUT=${2:-ocr-vystup/${RUKOPIS_MODEL//\//_}}
RUKOPIS=${RUKOPIS:-../dot-plan/Denni_plan_pacienta_podklady_pro_tymy/03_Rukopis}
mkdir -p "$OUT"/{prepis,karty,karty-z-gt,cache}
go build -o "$OUT/rukopis" ./cmd/rukopis

for d in "$RUKOPIS"/pacient_*; do
  jmeno=$(basename "$d"); jmeno=${jmeno%_BONUS}
  "$OUT/rukopis" precti -cache "$OUT/cache" "$OUT/prepis/$jmeno.json" "$d"/*_foto.jpg
  "$OUT/rukopis" karta "$OUT/prepis/$jmeno.json" "$OUT/karty/$jmeno.json" &
  gt=("$d"/*_rukopis_prepis.json)
  if [ -f "${gt[0]}" ]; then
    "$OUT/rukopis" karta -pacient-z "sample-patients/$jmeno.json" "${gt[0]}" "$OUT/karty-z-gt/$jmeno.json" &
  fi
done
wait

echo; echo "== Čtení (fotky → přepis), 001–005"
python3 -I scripts/ocr_eval.py --gt-dir "$RUKOPIS" "$OUT"/prepis/pacient_00[1-5]_*.json
echo; echo "== Převod (oficiální přepis → karta), 001–005"
python3 -I scripts/karta_eval.py --gt-dir "$RUKOPIS" --karty sample-patients "$OUT"/karty-z-gt/*.json
echo; echo "== Karty z fotek projdou backendem?"
go run ./cmd/karta-kontrola "$OUT"/karty/*.json | grep -v 'varování.*kod'
