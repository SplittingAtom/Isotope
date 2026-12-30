#!/usr/bin/env bash
# Grows the volumes of a running pair from 1Gi to 2Gi on the cluster's own storage, while a writer
# commits over a new connection every time. Makes the namespace iso-growth, and deletes it.
set -euo pipefail
ns=iso-growth image=ghcr.io/cloudnative-pg/postgresql:18.4-minimal-trixie
k() { kubectl -n $ns "$@"; }
kubectl create namespace $ns >/dev/null
trap 'kubectl delete namespace $ns --wait=true >/dev/null && echo "deleted $ns"' EXIT
kubectl apply -f - >/dev/null <<Y
apiVersion: postgresql.cnpg.io/v1
kind: Cluster
metadata: {name: grows, namespace: $ns}
spec:
  instances: 2
  imageName: $image
  storage: {size: 1Gi}
  affinity: {podAntiAffinityType: required}
  resources: {requests: {cpu: 250m, memory: 512Mi}, limits: {cpu: 250m, memory: 512Mi}}
---
apiVersion: v1
kind: Pod
metadata: {name: writer, namespace: $ns}
spec:
  terminationGracePeriodSeconds: 0
  containers:
    - name: writer
      image: $image
      command: [bash, -c]
      args:
        - |
          until psql "\$uri" -qc 'create table if not exists written (at timestamptz default now())'; do sleep 1; done
          while :; do PGCONNECT_TIMEOUT=2 timeout 3 psql "\$uri" -qc 'insert into written default values' && date +%s%N >>/tmp/w; done
      env: [{name: uri, valueFrom: {secretKeyRef: {name: grows-app, key: uri}}}]
Y
for _ in $(seq 1 100); do [ "$(k get clusters.postgresql.cnpg.io grows -o jsonpath='{.status.readyInstances}')" = 2 ] && break; sleep 3; done
k wait --for=condition=Ready pod/writer --timeout=120s >/dev/null
sizes() { for i in 1 2; do echo "grows-$i: volume $(k get pvc grows-$i -o jsonpath='{.status.capacity.storage}'), file system $(k exec grows-$i -c postgres -- df -h --output=size /var/lib/postgresql/data | tail -1 | tr -d ' '), started $(k exec grows-$i -c postgres -- psql -Atqc 'select pg_postmaster_start_time()')"; done; }
sleep 10; sizes
from=$(k exec writer -- date +%s%N) began=$(date +%s)
k patch clusters.postgresql.cnpg.io grows --type merge -p '{"spec":{"storage":{"size":"2Gi"}}}' >/dev/null
for _ in $(seq 1 100); do [ "$(k get pvc -o jsonpath='{.items[*].status.capacity.storage}')" = "2Gi 2Gi" ] && break; sleep 2; done
echo "both volumes report their size after $(($(date +%s) - began)) s"
sleep 10; sizes
k exec writer -- awk -v from="$from" '$1 >= from { if (last) { g = int(($1 - last) / 1e6); n++; if (g > m) m = g }; last = $1 } END { print "longest time without a commit: " m " ms, of " n " commits" }' /tmp/w
