#!/usr/bin/env bash
set -euo pipefail

brokers=()
cleanup() {
  for broker in "${brokers[@]-}"; do
    if [[ -n "$broker" ]]; then
      docker stop --timeout 1 "$broker" >/dev/null
    fi
  done
}
trap cleanup EXIT

start_broker() {
  local broker attempt
  broker=$(docker run -d --rm -p 127.0.0.1::4222 nats:2.15.3-alpine -js -m 8222)
  brokers+=("$broker")
  for attempt in {1..20}; do
    docker exec "$broker" wget -qO /dev/null http://127.0.0.1:8222/healthz && break
    sleep 0.25
  done
  docker exec "$broker" wget -qO /dev/null http://127.0.0.1:8222/healthz
  broker_url="nats://$(docker port "$broker" 4222/tcp)"
}

export NATS_URL=$1 OUTBOX_TEST_NATS_URL=$2 DATABASE_URL=$3 REDIS_URL=$4
shift 4
if [[ -z "$NATS_URL" ]]; then start_broker; NATS_URL=$broker_url; fi
if [[ -z "$OUTBOX_TEST_NATS_URL" ]]; then start_broker; OUTBOX_TEST_NATS_URL=$broker_url; fi

for module in "$@"; do
  (cd "$module" && go test -tags integration -count=1 ./...)
done
