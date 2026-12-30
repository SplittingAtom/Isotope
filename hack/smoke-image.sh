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

container=$(docker run -d "${locked[@]}" -p 127.0.0.1::8080 "$image")
trap 'docker rm -f "$container" >/dev/null' EXIT
address=$(docker port "$container" 8080/tcp)
for _ in $(seq 1 50); do
  if curl -fsS -m 2 "http://$address/healthz" 2>/dev/null; then exit 0; fi
  sleep 0.2
done
docker logs "$container" >&2
echo "$image did not answer /healthz within 10 seconds" >&2
exit 1
