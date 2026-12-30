#!/usr/bin/env bash
# Adds pgvector to the hand-made database as a separate image, uses it, and takes it away again.
# Checks that Postgres' own image, its volume and the data stay as they were (property S1).
set -uo pipefail
ns=iso-p0 image=${1:-ghcr.io/cloudnative-pg/pgvector:0.8.7-18-trixie}
fails=0
check() { if [ "$2" = "$3" ]; then echo "ok    $1"; else echo "FAIL  $1 (got $2, want $3)"; fails=$((fails + 1)); fi; }
k() { kubectl -n $ns "$@"; }
sql() { k exec notes-1 -c postgres -- psql -d notes -v ON_ERROR_STOP=1 -Atqc "$1" 2>&1; }
attached() { k get pod notes-1 -o jsonpath='{.spec.volumes[?(@.image)].image.reference}' 2>/dev/null; }
server() { k get pod notes-1 -o jsonpath='{.spec.containers[?(@.name=="postgres")].image}'; }
volume() { k get pvc notes-1 -o jsonpath='{.metadata.uid} {.spec.volumeName}'; }
# system_identifier is made by initdb, so a copied or rebuilt database would have another.
data() { sql "select count(*), sum(id), (select system_identifier from pg_control_system()) from kept"; }
use() { # images, as JSON
  local want=$2 start
  start=$(date +%s)
  k patch clusters.postgresql.cnpg.io notes --type merge -p "{\"spec\":{\"postgresql\":{\"extensions\":$1}}}" >/dev/null
  for _ in $(seq 1 60); do
    if [ "$(attached)" = "$want" ] && [ "$(sql 'select 1')" = 1 ]; then echo "      took $(($(date +%s) - start)) s"; return; fi
    sleep 1
  done
  echo "FAIL  the image did not change within a minute"; exit 1
}

use '[]' ""
sql "drop extension if exists vector cascade; drop table if exists kept; create table kept as select generate_series(1, 1000) as id" >/dev/null
before="$(server) $(volume) $(data)"
check "without the image the extension is not on offer" "$(sql "select count(*) from pg_available_extensions where name = 'vector'")" 0

use "[{\"name\":\"pgvector\",\"image\":{\"reference\":\"$image\"}}]" "$image"
sql "create extension vector" >/dev/null
check "CREATE EXTENSION vector" "$(sql "select count(*) from pg_extension where extname = 'vector'")" 1
sql "create table items (id int, embedding vector(3));
  insert into items select i, array[i, i % 7, i % 11]::vector from generate_series(1, 2000) i;
  create index items_embedding on items using hnsw (embedding vector_l2_ops)" >/dev/null
check "a nearest-neighbor query is right" "$(sql "set enable_seqscan = off; select id from items order by embedding <-> '[500, 3, 5]' limit 1")" 500
check "and it uses the index" "$(sql "set enable_seqscan = off; explain select id from items order by embedding <-> '[500, 3, 5]' limit 1" | grep -c items_embedding)" 1
check "server image, volume and data are the same with it" "$(server) $(volume) $(data)" "$before"

# What happens to somebody who takes the image away while the extension is still in use.
use '[]' ""
check "without the image, vector data cannot be read" "$(sql "select embedding from items limit 1" | grep -c 'could not access file')" 1
check "and everything else can" "$(server) $(volume) $(data)" "$before"
use "[{\"name\":\"pgvector\",\"image\":{\"reference\":\"$image\"}}]" "$image"
check "putting the image back brings vector data back" "$(sql "select embedding from items where id = 1")" "[1,1,1]"
sql "drop table items; drop extension vector" >/dev/null
use '[]' ""
check "server image, volume and data are the same after it" "$(server) $(volume) $(data)" "$before"
sql "drop table kept" >/dev/null
[ $fails = 0 ]
