#!/usr/bin/env bash
# Proves that backups past retention leave the object store that build.sh deployed.
# Changes the age of every backup in the store, so run it last.
set -euo pipefail
ns=iso-p0 run=$(date +%s)
backup() {
  kubectl apply -f - >/dev/null <<Y
apiVersion: postgresql.cnpg.io/v1
kind: Backup
metadata: {name: $1, namespace: $ns}
spec: {cluster: {name: notes}, method: plugin, pluginConfiguration: {name: barman-cloud.cloudnative-pg.io}}
Y
  kubectl -n $ns wait --for=jsonpath='{.status.phase}'=completed "backups.postgresql.cnpg.io/$1" --timeout=90s >/dev/null
  kubectl -n $ns get backups.postgresql.cnpg.io "$1" -o jsonpath='{.status.backupId}'
}

kubectl apply -f - >/dev/null <<Y
apiVersion: v1
kind: Pod
metadata: {name: aws, namespace: $ns}
spec:
  terminationGracePeriodSeconds: 0
  containers:
    - name: aws
      image: docker.io/amazon/aws-cli:2.31.0
      command: [sleep, "3600"]
      env:
        - {name: AWS_DEFAULT_REGION, value: us-east-1}
        - {name: AWS_ACCESS_KEY_ID, valueFrom: {secretKeyRef: {name: object-store, key: ACCESS_KEY_ID}}}
        - {name: AWS_SECRET_ACCESS_KEY, valueFrom: {secretKeyRef: {name: object-store, key: SECRET_ACCESS_KEY}}}
Y
kubectl -n $ns wait --for=condition=Ready pod/aws --timeout=90s >/dev/null

# Retention is counted in days, so backups are made to look old by editing their
# backup.info. With a 7 day window, the newest backup older than the window is still
# needed to reach its start. Barman walks backups in the order of their ids, so every
# earlier one is aged too, or it would count as older than it says.
oldest=$(backup "expiry-a-$run"); old=$(backup "expiry-b-$run"); fresh=$(backup "expiry-c-$run")
aws() { kubectl -n $ns exec aws -- aws --endpoint-url http://rustfs:9000 "$@"; }
kubectl -n $ns exec aws -- sh -ec "
  s3='aws --endpoint-url http://rustfs:9000 s3'
  for id in \$(\$s3 ls s3://backups/notes/base/ | sed -n 's/^ *PRE \(.*\)\/\$/\1/p'); do
    case \$id in $fresh) continue ;; $old) days=9 ;; *) days=10 ;; esac
    \$s3 cp s3://backups/notes/base/\$id/backup.info /tmp/info >/dev/null
    sed -i -E \"s/^(begin_time|end_time)=[0-9-]+/\\1=\$(date -d \"-\$days days\" +%Y-%m-%d)/\" /tmp/info
    \$s3 cp /tmp/info s3://backups/notes/base/\$id/backup.info >/dev/null
  done"
# The plugin applies retention when the pod starts, and every 30 minutes after that.
kubectl -n $ns delete pod "$(kubectl -n $ns get clusters.postgresql.cnpg.io notes -o jsonpath='{.status.currentPrimary}')" >/dev/null
has() { [ -n "$(aws s3api list-objects-v2 --bucket backups --prefix "notes/base/$1/" --query 'Contents[].Key' --output text | grep -v None)" ]; }
for _ in $(seq 1 30); do has "$oldest" || break; sleep 1; done
has "$oldest" && { echo "FAIL  the 10 day old backup is still in the store"; exit 1; }
echo "ok    the 10 day old backup is gone from the store"
has "$old" && has "$fresh" || { echo "FAIL  a backup that is still needed was removed"; exit 1; }
echo "ok    the backup the window still needs, and the new one, are kept"
kubectl -n $ns delete pod aws --now >/dev/null
