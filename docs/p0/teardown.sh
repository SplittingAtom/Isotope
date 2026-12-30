#!/usr/bin/env bash
# Removes everything build.sh made, in an order that works. Roles go first: each is
# dropped in a live database before its resource goes. Then the database: Postgres
# archives its last log segment before it stops, and waits up to 30 minutes for a store
# that is gone.
set -euo pipefail
kubectl -n iso-p0 delete databaseroles.postgresql.cnpg.io --all --timeout=60s
kubectl -n iso-p0 delete clusters.postgresql.cnpg.io --all --cascade=foreground --timeout=100s
kubectl delete namespace iso-p0 iso-p0-app iso-p0-other --timeout=100s
