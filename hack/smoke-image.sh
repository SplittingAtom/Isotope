#!/usr/bin/env bash
# Runs an image the way the chart will: non-root, read-only root filesystem, no
# capabilities. Usage: hack/smoke-image.sh <image> [expected output of "version"]
set -euo pipefail
image=$1 expected=${2:-}

user=$(docker inspect --format '{{.Config.User}}' "$image")
case "$user" in "" | 0 | 0:* | root | root:*) echo "$image runs as root (User=$user)" >&2; exit 1 ;; esac

locked=(--read-only --tmpfs /tmp --cap-drop ALL --security-opt no-new-privileges)
if [ -n "$expected" ]; then
  actual=$(docker run --rm "${locked[@]}" "$image" version)
  [ "$actual" = "$expected" ] || { echo "version is \"$actual\", want \"$expected\"" >&2; exit 1; }
fi

# The API server needs addresses to start, and nothing behind them.
settings=(-e ISOTOPE_CATALYST_URL=http://127.0.0.1:1 -e ISOTOPE_PUBLIC_URL=http://127.0.0.1:2 -e ISOTOPE_CONSOLE_CLIENT_ID=smoke
  -e ISOTOPE_CATALYST_DIRECTORY_KEY=smoke -e ISOTOPE_HISTORY_DATABASE_URL=postgres://127.0.0.1:1/smoke)
# The controller needs to know of a cluster to start. This one does not answer, and the process
# has to be alive all the same.
kubeconfig=$(mktemp)
trap 'rm -f "$kubeconfig"' EXIT
cat >"$kubeconfig" <<'EOF'
{"apiVersion": "v1", "kind": "Config", "current-context": "none",
 "clusters": [{"name": "none", "cluster": {"server": "http://127.0.0.1:1"}}],
 "contexts": [{"name": "none", "context": {"cluster": "none", "user": ""}}]}
EOF
chmod 644 "$kubeconfig"
container=$(docker run -d "${locked[@]}" -v "$kubeconfig:/kubeconfig:ro" -e KUBECONFIG=/kubeconfig "${settings[@]}" -p 127.0.0.1::8080 "$image")
trap 'docker rm -f "$container" >/dev/null; rm -f "$kubeconfig"' EXIT
address=$(docker port "$container" 8080/tcp)
for _ in $(seq 1 50); do
  if curl -fsS -m 2 "http://$address/healthz" 2>/dev/null; then exit 0; fi
  sleep 0.2
done
docker logs "$container" >&2
echo "$image did not answer /healthz within 10 seconds" >&2
exit 1
