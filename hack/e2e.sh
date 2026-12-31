#!/usr/bin/env bash
# Runs the end-to-end tests: Isotope's controller and the real CloudNativePG on a throwaway
# three-node cluster. Arguments go to "go test", such as -run TestDatabases.
# KEEP=1 leaves the cluster for the next run, which then starts at once.
# E2E_STORE_MANIFEST is another object store to make than RustFS. With E2E_BUCKET none is made, and
# backups go to that bucket, below E2E_PREFIX, with the keys that are in the environment.
set -euo pipefail
cd "$(dirname "$0")/.."
name=${E2E_CLUSTER:-isotope-e2e} bin=$PWD/bin
node=${E2E_NODE_IMAGE:-kindest/node:v1.35.8}
operator=https://github.com/cloudnative-pg/cloudnative-pg/releases/download/v1.31.0/cnpg-1.31.0.yaml
operator_sha256=8c21ba315125dc9b32f7c7e91dd25afd417b13865d5d4b1fd924b3387a404520
plugin=https://github.com/cloudnative-pg/plugin-barman-cloud/releases/download/v0.16.0/manifest.yaml
plugin_sha256=aee614683892dd4b44ff9f7afaca55254f1c28de17abbaa0552bf2e1228f7155
traefik=https://raw.githubusercontent.com/traefik/traefik/v3.8.1/docs/content/reference/dynamic-configuration/kubernetes-crd-definition-v1.yml
traefik_sha256=bd5d1fe7fd51d2c16c03fb102b13c83f6e0286d76ab5d0d6d097445c4133a483
prometheus=https://github.com/prometheus-operator/prometheus-operator/releases/download/v0.95.2/bundle.yaml
prometheus_sha256=4bc269572c7b0a6849a6933eef2843bf2a0eaa6e55eb5d7b185efe1d2dc44335
export KUBECONFIG=$bin/${name#isotope-}.kubeconfig

ready=''
finish() {
  # The tests explain their own failures. Without this, one before them says nothing.
  if [ -z "$ready" ]; then
    kubectl get pods -A -o wide || true
    kubectl get events -A --field-selector type=Warning --sort-by=.lastTimestamp | tail -30 || true
  fi
  [ "${KEEP:-}" = 1 ] || "$bin/kind" delete cluster --name $name -q
}
trap finish EXIT
if ! "$bin/kind" get clusters 2>/dev/null | grep -qx $name; then
  # Each node has room for what the runners of CI have, however large this machine is.
  spare=$(($(nproc) > 4 ? $(nproc) - 4 : 0))
  "$bin/kind" create cluster --name $name --image "$node" -q --wait 90s --config - <<Y
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes: [{role: control-plane}, {role: worker}, {role: worker}]
kubeadmConfigPatches:
  - |
    kind: KubeletConfiguration
    systemReserved: {cpu: "$spare"}
Y
fi
install() { # url sha256
  local manifest; manifest=$(mktemp)
  curl -fsSL --retry 3 "$1" -o "$manifest"
  echo "$2  $manifest" | sha256sum -c --quiet
  # The plugin's manifest wants its certificates from cert-manager. They are made below instead.
  awk 'BEGIN {RS = ORS = "---\n"} !/\napiVersion: cert-manager.io\/|^apiVersion: cert-manager.io\//' "$manifest" >"$manifest.own"
  mv "$manifest.own" "$manifest"
  kubectl apply --server-side -f "$manifest" >/dev/null
  rm "$manifest"
}
install "$operator" $operator_sha256
# The operator and the plugin know each other by certificates that sign themselves, as in the chart.
for side in client:barman-cloud-client server:barman-cloud; do
  secret=barman-cloud-${side%%:*}-tls host=${side#*:}
  kubectl -n cnpg-system get secret "$secret" >/dev/null 2>&1 && continue
  files=$(mktemp -d)
  openssl req -x509 -newkey rsa:2048 -nodes -days 30 -subj "/CN=$host" -addext "subjectAltName=DNS:$host" -keyout "$files/key" -out "$files/crt" 2>/dev/null
  kubectl -n cnpg-system create secret tls "$secret" --cert="$files/crt" --key="$files/key" >/dev/null
  rm -r "$files"
done
install "$plugin" $plugin_sha256
install "$traefik" $traefik_sha256
install "$prometheus" $prometheus_sha256
kubectl apply --server-side --force-conflicts -f config/crd >/dev/null
kubectl create priorityclass isotope-database --value=0 --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl create namespace isotope-system --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl label namespace isotope-system splittingatom.io/monitoring=true --overwrite >/dev/null
kubectl create namespace iso-store --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n iso-store get secret object-store >/dev/null 2>&1 || kubectl -n iso-store create secret generic object-store \
  --from-literal=ACCESS_KEY_ID="e2e$(openssl rand -hex 8)" --from-literal=SECRET_ACCESS_KEY="$(openssl rand -hex 20)" >/dev/null
[ -n "${E2E_BUCKET:-}" ] || kubectl apply -f "${E2E_STORE_MANIFEST:-test/e2e/rustfs.yaml}" >/dev/null
kubectl apply -f test/e2e/traefik.yaml -f test/e2e/prometheus.yaml >/dev/null
# The controller runs on this machine, which the pods reach as the gateway of their network.
machine=$(docker network inspect kind -f '{{range .IPAM.Config}}{{println .Gateway}}{{end}}' | grep -m1 -F .)
kubectl apply -f - >/dev/null <<Y
apiVersion: monitoring.coreos.com/v1alpha1
kind: ScrapeConfig
metadata: {name: isotope-controller, namespace: iso-monitoring}
spec: {staticConfigs: [{targets: ["$machine:18081"]}]}
Y
for deployment in cnpg-system/cnpg-controller-manager cnpg-system/barman-cloud iso-traefik/traefik default/prometheus-operator; do
  kubectl -n "${deployment%/*}" rollout status "deploy/${deployment#*/}" --timeout=180s
done
# An address that both the pods and the tests on this machine can use.
node_address=$(kubectl get nodes -o jsonpath='{.items[0].status.addresses[?(@.type=="InternalIP")].address}')
E2E_PROMETHEUS=http://$node_address:30909
key() { kubectl -n iso-store get secret object-store -o jsonpath="{.data.$1}" | base64 -d; }
if [ -z "${E2E_BUCKET:-}" ]; then
  kubectl -n iso-store wait --for=condition=Available deployment --all --timeout=180s >/dev/null
  kubectl -n iso-store wait --for=condition=complete job/create-bucket --timeout=120s >/dev/null
  E2E_STORE=http://$node_address:30900 E2E_BUCKET=backups E2E_REGION=us-east-1
  E2E_ACCESS_KEY_ID=$(key ACCESS_KEY_ID) E2E_SECRET_ACCESS_KEY=$(key SECRET_ACCESS_KEY)
fi
export E2E_STORE E2E_BUCKET E2E_REGION E2E_PROMETHEUS E2E_ACCESS_KEY_ID E2E_SECRET_ACCESS_KEY
ready=1
go test -tags e2e -count=1 -timeout 45m -v "$@" ./test/e2e
