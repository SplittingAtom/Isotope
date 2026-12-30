#!/usr/bin/env bash
# Builds the hand-made database with the current kubectl context. Each step here is
# one the controller will do. Prints no secret.
# WITHOUT_BACKUPS=1 leaves out archiving and backups, for a cluster without the
# Barman Cloud plugin.
set -euo pipefail
cd "$(dirname "$0")/manifests"
db=iso-p0 app=iso-p0-app

kubectl apply -f 00-namespaces.yaml
# The store's keys, made once and never shown.
[ "${WITHOUT_BACKUPS:-}" = 1 ] || kubectl -n $db get secret object-store >/dev/null 2>&1 ||
  kubectl -n $db create secret generic object-store \
    --from-literal=ACCESS_KEY_ID="$(openssl rand -hex 10)" \
    --from-literal=SECRET_ACCESS_KEY="$(openssl rand -hex 20)"
kubectl apply -f 60-network-policy.yaml
if [ "${WITHOUT_BACKUPS:-}" = 1 ]; then
  # The Cluster without its plugins section, and no ScheduledBackup.
  sed -e '/^  plugins:/,$d' 30-cluster.yaml | kubectl apply -f -
else
  kubectl apply -f 10-rustfs.yaml -f 20-object-store.yaml
  kubectl -n $db wait --for=condition=complete job/create-bucket --timeout=180s
  kubectl apply -f 30-cluster.yaml
fi
kubectl apply -f 40-pooler.yaml
kubectl -n $db wait --for=condition=Ready clusters.postgresql.cnpg.io/notes --timeout=300s
kubectl apply -f 50-role.yaml
kubectl -n $db wait --for=jsonpath='{.status.applied}'=true databaseroles.postgresql.cnpg.io/notes-web --timeout=60s
kubectl -n $db rollout status deploy/notes-pooled --timeout=120s

# The application's Secret, written into the application's namespace.
python3 - <<'PY' | kubectl apply -f - >/dev/null
import base64, json, subprocess
from urllib.parse import quote
def secret(name):
    out = subprocess.check_output(["kubectl", "-n", "iso-p0", "get", "secret", name, "-o", "json"])
    return {k: base64.b64decode(v).decode() for k, v in json.loads(out)["data"].items()}
role, ca = secret("notes-web-password"), secret("notes-ca")["ca.crt"]
host = "notes-pooled.iso-p0.svc"
print(json.dumps({"apiVersion": "v1", "kind": "Secret",
  "metadata": {"name": "notes-database", "namespace": "iso-p0-app"},
  "stringData": {"host": host, "port": "5432", "database": "notes",
    "user": role["username"], "password": role["password"], "ca.crt": ca,
    "uri": f"postgresql://{quote(role['username'])}:{quote(role['password'], safe='')}@{host}:5432/notes?sslmode=verify-full&sslrootcert=/etc/database/ca.crt"}}))
PY
echo "built; the application's Secret is $app/notes-database"
