#!/usr/bin/env bash
# Runs the end-to-end tests: Isotope's controller and the real CloudNativePG on a throwaway
# three-node cluster. Arguments go to "go test", such as -run TestDatabases.
# KEEP=1 leaves the cluster for the next run, which then starts at once.
set -euo pipefail
cd "$(dirname "$0")/.."
name=isotope-e2e bin=$PWD/bin
node=${E2E_NODE_IMAGE:-kindest/node:v1.35.8}
operator=https://github.com/cloudnative-pg/cloudnative-pg/releases/download/v1.31.0/cnpg-1.31.0.yaml
operator_sha256=8c21ba315125dc9b32f7c7e91dd25afd417b13865d5d4b1fd924b3387a404520
export KUBECONFIG=$bin/e2e.kubeconfig

[ "${KEEP:-}" = 1 ] || trap '"$bin/kind" delete cluster --name $name -q' EXIT
if ! "$bin/kind" get clusters 2>/dev/null | grep -qx $name; then
  "$bin/kind" create cluster --name $name --image "$node" -q --wait 90s --config - <<'Y'
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes: [{role: control-plane}, {role: worker}, {role: worker}]
Y
fi
manifest=$(mktemp)
curl -fsSL --retry 3 "$operator" -o "$manifest"
echo "$operator_sha256  $manifest" | sha256sum -c --quiet
kubectl apply --server-side -f "$manifest" >/dev/null
rm "$manifest"
kubectl apply --server-side --force-conflicts -f config/crd >/dev/null
kubectl create priorityclass isotope-database --value=0 --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl create namespace isotope-system --dry-run=client -o yaml | kubectl apply -f - >/dev/null
kubectl -n cnpg-system rollout status deploy/cnpg-controller-manager --timeout=120s
go test -tags e2e -count=1 -timeout 20m -v "$@" ./test/e2e
