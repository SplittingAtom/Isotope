#!/usr/bin/env bash
# Checks the hand-made database: who can connect, who cannot, and that TLS is required.
set -uo pipefail
image=ghcr.io/cloudnative-pg/postgresql:18.4-minimal-trixie
fails=0
check() { if [ "$2" = "$3" ]; then echo "ok    $1"; else echo "FAIL  $1 (got $2, want $3)"; fails=$((fails + 1)); fi; }

pod() { # namespace, extra spec JSON
  kubectl -n "$1" delete pod client --ignore-not-found --now >/dev/null
  kubectl -n "$1" apply -f - >/dev/null <<Y
apiVersion: v1
kind: Pod
metadata: {name: client}
spec:
  terminationGracePeriodSeconds: 0
  containers:
    - name: psql
      image: $image
      command: [sleep, "3600"]
$2
Y
}
pod iso-p0-app '      volumeMounts: [{name: database, mountPath: /etc/database, readOnly: true}]
  volumes: [{name: database, secret: {secretName: notes-database}}]' &
pod iso-p0-other '' &
wait
kubectl -n iso-p0-app wait --for=condition=Ready pod/client --timeout=90s >/dev/null &
kubectl -n iso-p0-other wait --for=condition=Ready pod/client --timeout=90s >/dev/null &
wait
inapp() { kubectl -n iso-p0-app exec client -- sh -c "$1" 2>&1; }
other() { kubectl -n iso-p0-other exec client -- sh -c "$1" 2>&1; }

out=$(inapp 'psql "$(cat /etc/database/uri)" -v ON_ERROR_STOP=1 -Atqc "begin; create table t(id int); insert into t values (1); select current_user; rollback"')
check "application connects through the pooler with only the Secret, verify-full" "$out" notes_web
out=$(inapp 'PGPASSWORD=$(cat /etc/database/password) psql "host=notes-pooled.iso-p0.svc user=notes_web dbname=notes sslmode=disable connect_timeout=5" -Atqc "select 1"')
check "pooler refuses a connection without TLS" "$(grep -ciE 'SSL required|TLS required' <<<"$out")" 1
out=$(inapp 'PGPASSWORD=$(cat /etc/database/password) psql "host=notes-rw.iso-p0.svc user=notes_web dbname=notes sslmode=disable connect_timeout=5" -Atqc "select 1"')
check "Postgres refuses a connection without TLS" "$(grep -c 'pg_hba.conf rejects connection' <<<"$out")" 1
out=$(inapp 'PGPASSWORD=$(cat /etc/database/password) psql "host=notes-rw.iso-p0.svc user=notes_web dbname=notes sslmode=verify-full sslrootcert=/etc/database/ca.crt" -Atqc "create database other"')
check "the role cannot create a database" "$(grep -c 'permission denied to create database' <<<"$out")" 1
# Both wait for a timeout, so they run side by side.
unreachable() { other "psql 'host=$1.iso-p0.svc user=notes_web dbname=notes connect_timeout=5' -Atqc 'select 1'" | grep -cE 'timeout expired|Connection refused'; }
exec 3< <(unreachable notes-pooled) 4< <(unreachable notes-rw)
check "a pod in another namespace cannot reach the pooler" "$(cat <&3)" 1
check "a pod in another namespace cannot reach Postgres" "$(cat <&4)" 1
if [ "${WITHOUT_BACKUPS:-}" = 1 ]; then echo "skip  archiving and backup: built without them"; else
check "continuous archiving works" "$(kubectl -n iso-p0 get clusters.postgresql.cnpg.io notes -o jsonpath='{.status.conditions[?(@.type=="ContinuousArchiving")].status}')" True
# The first backup is asked for before the database is up, and is retried every 30 seconds.
backup=$(kubectl -n iso-p0 get backups.postgresql.cnpg.io -o name | head -1)
kubectl -n iso-p0 wait --for=jsonpath='{.status.phase}'=completed "$backup" --timeout=90s >/dev/null
check "a base backup completed" "$(kubectl -n iso-p0 get "$backup" -o jsonpath='{.status.phase}')" completed
fi
kubectl -n iso-p0-app delete pod client --now >/dev/null & kubectl -n iso-p0-other delete pod client --now >/dev/null & wait
[ $fails = 0 ]
