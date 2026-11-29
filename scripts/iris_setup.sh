#!/usr/bin/env bash
# Creates the FHIR server in the running iris container. Safe to run again.
#   docker compose --profile iris up -d iris && scripts/iris_setup.sh && scripts/iris_seed.sh
set -euo pipefail
C="${IRIS_CONTAINER:-hjb-iris}"
dir="$(cd "$(dirname "$0")/../iris" && pwd)"

for i in $(seq 1 150); do
  # The web server answers only once startup (incl. the first copy to /durable) is done;
  # installing a namespace before that fails with <CLASS DOES NOT EXIST>.
  curl -s -o /dev/null http://127.0.0.1:52773/csp/sys/UtilHome.csp && break
  [ "$i" = 150 ] && { echo "IRIS in $C did not start, see: docker logs $C" >&2; exit 1; }
  sleep 2
done
docker exec -i "$C" iris session IRIS -U %SYS < "$dir/install.script"
# Planno.Otazky (Vector Search for the tablet's "Zeptat se"), web app /planno.
docker exec -i "$C" iris session IRIS -U %SYS < "$dir/planno.script"
