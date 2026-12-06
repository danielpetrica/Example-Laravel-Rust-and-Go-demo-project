#!/usr/bin/env bash
# Smoke-test a single-binary Laravel image without a database:
# build -> boot -> curl /up -> run one bounded worker -> stop.
#
# Usage:
#   IMAGE=example/app-go:local ./scripts/smoke.sh build go  /path/to/app
#   IMAGE=example/app-go:local ./scripts/smoke.sh run
set -euo pipefail

IMAGE="${IMAGE:-example/app:local}"
PORT="${PORT:-8088}"
HEALTH_PATH="${HEALTH_PATH:-/up}"

case "${1:-run}" in
  build)
    lang="${2:?go|rust}"
    dir="${3:?application directory}"
    file="Dockerfile.${lang}"
    echo "==> building $IMAGE from $file (context: $dir)"
    if [ "$lang" = "rust" ]; then
      bin="${APP_BIN:-app}"
      docker build -f "$file" --build-arg "APP_BIN=$bin" -t "$IMAGE" "$dir"
    else
      docker build -f "$file" -t "$IMAGE" "$dir"
    fi
    ;;

  run)
    echo "==> booting $IMAGE on 127.0.0.1:$PORT"
    docker rm -f single-binary-smoke >/dev/null 2>&1 || true
    docker run -d --name single-binary-smoke \
      -p "127.0.0.1:${PORT}:8000" \
      -e APP_ENV=production \
      -e APP_DEBUG=false \
      -e "APP_KEY=${APP_KEY:?set APP_KEY (generate with ./app key:generate --show)}" \
      -e "APP_URL=http://localhost:${PORT}" \
      -e "DATABASE_URL=sqlite:/app/storage/smoke.sqlite" \
      -e SESSION_DRIVER=cookie \
      -e CACHE_STORE=memory \
      -e QUEUE_CONNECTION=sync \
      --tmpfs /app/storage:rw,size=32m \
      "$IMAGE" >/dev/null

    echo "==> waiting for http://127.0.0.1:${PORT}${HEALTH_PATH}"
    code=""
    for _ in $(seq 1 100); do
      code="$(curl -s -o /dev/null -m 1 -w '%{http_code}' "http://127.0.0.1:${PORT}${HEALTH_PATH}" || true)"
      [ "$code" = "200" ] && break
      sleep 0.05
    done
    echo "health: HTTP $code"

    echo "==> worker role from the same image (bounded)"
    docker run --rm --entrypoint /app/app "$IMAGE" queue:work --max-time 2 || true

    echo "==> stopping"
    docker rm -f single-binary-smoke >/dev/null 2>&1 || true
    [ "$code" = "200" ] && echo "RESULT: PASS" || { echo "RESULT: FAIL (health $code)"; exit 1; }
    ;;

  *)
    echo "usage: $0 build <go|rust> <app-dir> | $0 run" >&2
    exit 64
    ;;
esac
