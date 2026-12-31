#!/usr/bin/env bash
# Installs the chart, with images built from this tree, on throwaway clusters: an empty one, and
# one that has CloudNativePG already. With "journeys" as its first argument it installs it on one
# cluster instead, and does there what people and agents do. Other arguments go to "go test", such
# as -run TestInstall.
# KEEP=1 leaves the clusters, to look at. The next run starts with new ones.
set -euo pipefail
cd "$(dirname "$0")/.."
bin=$PWD/bin node=${E2E_NODE_IMAGE:-kindest/node:v1.35.8} clusters=(isotope-chart-empty isotope-chart-existing) tests='^Test(Install|Existing)$'
if [ "${1:-}" = journeys ]; then
  shift
  clusters=(isotope-chart-journeys) tests='^TestJourneys$'
fi
remove() { for name in "${clusters[@]}"; do "$bin/kind" delete cluster --name "$name" -q; done; }
remove
[ "${KEEP:-}" = 1 ] || trap remove EXIT
images=()
for name in isotope-controller isotope-api isotope-mcp isotope-console; do
  file=build/Dockerfile
  [ $name != isotope-console ] || file=build/console.Dockerfile
  docker build -q -f $file --build-arg BINARY=$name -t "example.com/chart-test/$name:one" . >/dev/null
  docker tag "example.com/chart-test/$name:one" "example.com/chart-test/$name:two"
  images+=("example.com/chart-test/$name:one" "example.com/chart-test/$name:two")
done
for name in "${clusters[@]}"; do
  "$bin/kind" create cluster --name "$name" --kubeconfig "$bin/$name.kubeconfig" --image "$node" -q --wait 90s --config - <<'Y'
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
nodes: [{role: control-plane}, {role: worker}, {role: worker}]
Y
  "$bin/kind" load docker-image --name "$name" "${images[@]}" -q
done
if [ "${clusters[0]}" = isotope-chart-journeys ]; then
  # Access from outside goes through Traefik. Its resource types are enough here, as nobody connects.
  traefik=https://raw.githubusercontent.com/traefik/traefik/v3.8.1/docs/content/reference/dynamic-configuration/kubernetes-crd-definition-v1.yml
  manifest=$(mktemp)
  curl -fsSL --retry 3 "$traefik" -o "$manifest"
  echo "bd5d1fe7fd51d2c16c03fb102b13c83f6e0286d76ab5d0d6d097445c4133a483  $manifest" | sha256sum -c --quiet
  kubectl --kubeconfig "$bin/isotope-chart-journeys.kubeconfig" apply --server-side -f "$manifest" >/dev/null
  rm "$manifest"
fi
# This machine, as pods see it. The stand-in for Catalyst listens there.
CHART_HOST=$(docker network inspect kind -f '{{range .IPAM.Config}}{{println .Gateway}}{{end}}' | grep -m1 '^[0-9.]\+$')
export CHART_HOST CHART_OPERATOR_BEFORE=${CHART_OPERATOR_BEFORE-1.30.2} CHART_PLUGIN_BEFORE=${CHART_PLUGIN_BEFORE-v0.15.1}
go test -tags chart -count=1 -timeout 50m -v -run "$tests" "$@" ./test/chart
