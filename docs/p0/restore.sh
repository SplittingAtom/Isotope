#!/usr/bin/env bash
# Proves restore to a point in time from the object store that build.sh deployed.
# Needs the database from build.sh with a completed backup.
set -euo pipefail
ns=iso-p0
sql() { kubectl -n $ns exec "$1" -c postgres -- psql -d notes -v ON_ERROR_STOP=1 -Atqc "$2"; }

source=$(kubectl -n $ns get clusters.postgresql.cnpg.io notes -o jsonpath='{.status.currentPrimary}')
sql "$source" "create table if not exists pitr(row text); truncate pitr; insert into pitr values ('before')"
sleep 2; target=$(sql "$source" "select now()"); sleep 2
sql "$source" "insert into pitr values ('after')"
sql "$source" "select pg_switch_wal()" >/dev/null
kubectl -n $ns delete clusters.postgresql.cnpg.io notes-restored --ignore-not-found --wait >/dev/null
start=$SECONDS
kubectl apply -f - >/dev/null <<Y
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata: {name: notes-restored, namespace: $ns}
spec:
  instances: 1
  imageName: ghcr.io/cloudnative-pg/postgresql:18.4-minimal-trixie
  storage: {size: 2Gi}
  bootstrap:
    recovery: {source: notes, database: notes, owner: notes, recoveryTarget: {targetTime: "$target"}}
  externalClusters:
    - name: notes
      plugin:
        name: barman-cloud.cloudnative-pg.io
        parameters: {barmanObjectName: notes, serverName: notes}
Y
kubectl -n $ns wait --for=condition=Ready clusters.postgresql.cnpg.io/notes-restored --timeout=240s >/dev/null
echo "restored in $((SECONDS - start)) s"
rows=$(sql notes-restored-1 "select string_agg(row, ',') from pitr")
[ "$rows" = before ] && echo "ok    the restore has the row from before the target and not the one after" ||
  { echo "FAIL  restored rows: $rows"; exit 1; }
[ "$(sql "$source" "select count(*) from pitr")" = 2 ] && echo "ok    the source is untouched"
kubectl -n $ns delete clusters.postgresql.cnpg.io notes-restored --wait=false >/dev/null

