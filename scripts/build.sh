#!/bin/sh
# Build both images. Local: scripts/build.sh loads ytdl-dash:dev and ytdl-dash-agent:dev, the binaries reporting the
# VERSION file's number with -dev behind it. Publishing is the workflow's job, on a push to main that raises VERSION;
# by hand it is REGISTRY=ghcr.io/mytview scripts/build.sh push.
set -eu
cd "$(dirname "$0")/.."
VERSION=${VERSION:-$(cat VERSION)}; REGISTRY=${REGISTRY:-}
for cmd in agent dash; do
  case $cmd in agent) name=ytdl-dash-agent;; dash) name=ytdl-dash;; esac
  if [ "${1:-}" = push ]; then
    [ -n "$REGISTRY" ] || { echo "set REGISTRY to push" >&2; exit 2; }
    docker buildx build --platform linux/amd64,linux/arm64 --build-arg CMD=$cmd --build-arg VERSION=$VERSION -t $REGISTRY/$name:$VERSION -t $REGISTRY/$name:latest --push .
  else
    docker buildx build --build-arg CMD=$cmd --build-arg VERSION=$VERSION-dev -t $name:dev --load .
  fi
done
