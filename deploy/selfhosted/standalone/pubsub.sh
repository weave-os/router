#!/bin/sh
set -eu

port=8085
topic="http://127.0.0.1:$port/v1/projects/$PUBSUB_PROJECT_ID/topics/$PUBSUB_TOPIC_ROUTER_INVALIDATION"
gcloud beta emulators pubsub start --quiet --host-port="0.0.0.0:$port" --project="$PUBSUB_PROJECT_ID" &
pid=$!
trap 'kill "$pid" 2>/dev/null || true' EXIT
trap 'exit 143' TERM
trap 'exit 130' INT

for _ in $(seq 1 30); do
    if ! kill -0 "$pid" 2>/dev/null; then
        echo 'Pub/Sub emulator exited before initializing' >&2
        exit 1
    fi
    if curl -fs -o /dev/null --max-time 2 "$topic" ||
        curl -fs -o /dev/null --max-time 2 -X PUT "$topic"; then
        wait "$pid"
        exit
    fi
    sleep 1
done

echo 'Pub/Sub emulator did not initialize its invalidation topic' >&2
exit 1
