#!/usr/bin/env bash
# Removes everything build.sh made. The databases go first: Postgres archives its last
# log segment before it stops, and waits up to 30 minutes for a store that is gone.
set -euo pipefail
kubectl -n iso-p0 delete clusters.postgresql.cnpg.io --all --cascade=foreground --timeout=100s
kubectl delete namespace iso-p0 iso-p0-app iso-p0-other --timeout=100s
