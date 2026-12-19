#!/usr/bin/env bash

# Generates Open Graph images into public/og by starting a local Astro preview
# server (serving the dist built by the `build` target), waiting until it responds, and running actions/open-graph.ts.
# This is the exact flow used by .github/workflows/jairusjoer-com-open-graph.yml.

set -um # job control, so the server and its children share one process group

SERVER_PID=

cleanup() {
  if [ -n "$SERVER_PID" ] && kill -0 "$SERVER_PID" 2>/dev/null; then
    kill -- "-$SERVER_PID" 2>/dev/null || kill "$SERVER_PID" || true
    wait "$SERVER_PID" || true
  fi
}
trap cleanup EXIT

if curl --silent --output /dev/null http://localhost:4321; then
  echo "Port 4321 is already in use; stop the running server first" >&2
  exit 1
fi

pnpm exec astro preview --port 4321 &
SERVER_PID=$!

for _ in {1..60}; do
  if curl --silent --fail http://localhost:4321/rss.xml > /dev/null; then
    break
  fi
  sleep 1
done

if ! curl --silent --fail http://localhost:4321/rss.xml > /dev/null; then
  echo "Preview server did not start in time" >&2
  exit 1
fi

node actions/open-graph.ts
