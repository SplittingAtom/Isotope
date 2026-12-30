#!/usr/bin/env bash
# Measures how long an application cannot write while a highly available database changes.
# Four writers in the application's namespace each write through the pooler, over a new
# connection every time, and note when a write was committed. The figure for a change is the
# longest time any one writer went without a commit, so it includes connecting again and one
# ordinary write (reported as "usual").
#   switchover.sh <rounds> <change>...     changes: minor cpu preset delete
set -uo pipefail
rounds=${1:-5}; shift || true
[ $# -gt 0 ] || set -- minor cpu preset delete
ns=iso-p0 app=iso-p0-app image=ghcr.io/cloudnative-pg/postgresql
k() { kubectl -n $ns "$@"; }
cluster() { k get clusters.postgresql.cnpg.io notes -o jsonpath="$1"; }
patch() { k patch clusters.postgresql.cnpg.io notes --type merge -p "$1" >/dev/null; }

# Each running pod's image, CPU and memory, and whether it is ready.
pods() { k get pods -l cnpg.io/cluster=notes,cnpg.io/podRole=instance -o jsonpath='{range .items[*]}{.spec.containers[?(@.name=="postgres")].image} {.spec.containers[?(@.name=="postgres")].resources.requests.cpu} {.spec.containers[?(@.name=="postgres")].resources.requests.memory} {.status.conditions[?(@.type=="Ready")].status}{"\n"}{end}'; }
settled() { # what every pod must look like
  [ "$(pods | sort -u)" = "$1 True" ] && [ "$(pods | wc -l)" = 2 ] &&
    [ "$(cluster '{.status.phase}')" = "Cluster in healthy state" ] &&
    [ "$(cluster '{.status.currentPrimary}')" = "$(cluster '{.status.targetPrimary}')" ] &&
    [ "$(k exec "$(cluster '{.status.currentPrimary}')" -c postgres -- psql -Atqc "select count(*) || ' ' || current_setting('shared_buffers') from pg_stat_replication where state = 'streaming'" 2>/dev/null)" = "1 $buffers" ]
}
wait_settled() { for _ in $(seq 1 150); do settled "$1" && return; sleep 2; done; echo "did not settle: $(pods)" >&2; exit 1; }

version=18.4 cpu=500m memory=1Gi buffers=256MB
want() { echo "$image:$version-minimal-trixie $cpu $memory"; }
apply() { patch "{\"spec\":{\"instances\":2,\"imageName\":\"$image:$version-minimal-trixie\",\"affinity\":{\"podAntiAffinityType\":\"required\"},\"resources\":{\"requests\":{\"cpu\":\"$cpu\",\"memory\":\"$memory\"},\"limits\":{\"cpu\":\"$cpu\",\"memory\":\"$memory\"}},\"postgresql\":{\"extensions\":[],\"parameters\":{\"shared_buffers\":\"$buffers\"}}}}"; }

change() {
  case $1 in
    minor) if [ $version = 18.4 ]; then version=18.3; else version=18.4; fi; apply ;;
    cpu) if [ $cpu = 500m ]; then cpu=750m; else cpu=500m; fi; apply ;;
    # What changing Isotope's compute preset does: memory and the Postgres settings that follow it.
    preset) if [ $memory = 1Gi ]; then memory=1536Mi buffers=384MB; else memory=1Gi buffers=256MB; fi; apply ;;
    delete) k delete pod "$(cluster '{.status.currentPrimary}')" --wait=false >/dev/null ;;
    *) echo "unknown change $1" >&2; exit 2 ;;
  esac
}

# The operator refuses a new image and new settings in one change, so whatever an earlier run
# left is put right in two.
start_image=$(cluster '{.spec.imageName}')
version=${start_image##*:}; version=${version%%-*}; apply || exit 1; wait_settled "$(want)"
version=18.4; apply || exit 1; wait_settled "$(want)"
echo "nodes: $(k get pods -l cnpg.io/cluster=notes,cnpg.io/podRole=instance -o jsonpath='{.items[*].spec.nodeName}' | tr ' ' '\n' | sort -u | wc -l) different"
kubectl -n $app delete pod writer --ignore-not-found --now >/dev/null
kubectl apply -f - >/dev/null <<Y
apiVersion: v1
kind: Pod
metadata: {name: writer, namespace: $app}
spec:
  terminationGracePeriodSeconds: 0
  containers:
    - name: writer
      image: $image:18.4-minimal-trixie
      command: [bash, -c]
      args:
        - |
          uri=\$(cat /etc/database/uri)
          # A new pod is refused until the network policy knows its address.
          until psql "\$uri" -qc 'create table if not exists written (at timestamptz default now())'; do sleep 0.2; done
          for w in 1 2 3 4; do
            while :; do
              PGCONNECT_TIMEOUT=2 timeout 3 psql "\$uri" -qc 'insert into written default values' 2>/dev/null && date +%s%N >>/tmp/\$w
            done &
          done
          wait
      volumeMounts: [{name: database, mountPath: /etc/database, readOnly: true}]
  volumes: [{name: database, secret: {secretName: notes-database}}]
Y
kubectl -n $app wait --for=condition=Ready pod/writer --timeout=90s >/dev/null
in_writer() { kubectl -n $app exec writer -- bash -c "$1"; }
sleep 5
[ "$(in_writer 'ls /tmp/[1-4] | wc -l')" = 4 ] || { echo "the writers do not write" >&2; exit 1; }
# The longest and the median time between commits of one writer since a moment, in ms.
gaps() { in_writer "for w in 1 2 3 4; do awk -v from=$1 '\$1 >= from { if (last) print int((\$1 - last) / 1e6); last = \$1 }' /tmp/\$w; done | sort -n | awk '{ g[NR] = \$1 } END { print g[NR], g[int((NR + 1) / 2)] }'"; }

for what in "$@"; do
  for round in $(seq 1 "$rounds"); do
    from=$(in_writer 'date +%s%N'); before=$(cluster '{.status.currentPrimary}') start=$(date +%s)
    change "$what"; sleep 6; wait_settled "$(want)"; sleep 5
    read -r longest usual <<<"$(gaps "$from")"
    after=$(cluster '{.status.currentPrimary}')
    echo "$what $round: longest ${longest} ms, usual ${usual} ms, primary $before -> $after, all of it $(($(date +%s) - start)) s"
  done
done
kubectl -n $app delete pod writer --now >/dev/null
