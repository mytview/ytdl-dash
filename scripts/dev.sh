#!/bin/sh
# Try the tree before committing. Your own settings live in local/.env, which git ignores: AGENTS and TOKEN, plus LISTEN,
# POLL or TITLE if you want them, one KEY=value a line with the compose file's names.
#
#   scripts/dev.sh              the dashboard from the source over your agents, in seconds, no Docker (go run ./cmd/dash,
#                               reporting the VERSION file's number with -dev behind it)
#   scripts/dev.sh image        the same through the ytdl-dash:dev image scripts/build.sh just built, as a deployment runs it
#   scripts/dev.sh agent DIR    an agent on 127.0.0.1:9100 over a synthetic instance in DIR (scripts/fixture.py writes it
#                               the first time), for working without ytdl-sub: AGENTS=http://127.0.0.1:9100 in another shell
set -eu
cd "$(dirname "$0")/.."
if [ -f local/.env ]; then # KEY=value a line, as compose reads it: no quoting, # starts a comment
  while IFS= read -r line || [ -n "$line" ]; do
    case $line in ''|'#'*) ;; *) export "$line" ;; esac
  done < local/.env
fi
case ${1:-dash} in
  dash)
    export LISTEN="${LISTEN:-127.0.0.1:8089}"
    echo "dashboard on http://$LISTEN over ${AGENTS:-nothing: set AGENTS in local/.env}" >&2
    exec go run -ldflags "-X main.version=$(cat VERSION)-dev" ./cmd/dash ;;
  image)
    scripts/build.sh
    port=${LISTEN:-127.0.0.1:8089}; port=${port##*:}
    echo "dashboard image on http://127.0.0.1:$port" >&2
    exec docker run --rm --name ytdl-dash-dev ${AGENTS:+-e AGENTS} ${TOKEN:+-e TOKEN} ${POLL:+-e POLL} ${TITLE:+-e TITLE} -e LISTEN=:8089 -p "127.0.0.1:$port:8089" ytdl-dash:dev ;;
  agent)
    dir=${2:?usage: scripts/dev.sh agent DIR}
    [ -d "$dir/config" ] || python3 scripts/fixture.py "$dir"
    echo "agent ${INSTANCE:-main} on http://127.0.0.1:9100 over $dir" >&2
    INSTANCE=${INSTANCE:-main} CONFIG_DIR=$dir/config MEDIA_DIR=$dir/media STATE_DIR=$dir/state LISTEN=127.0.0.1:9100 \
      SUBSCRIPTIONS_IN_CONTAINER=none DOCKER_SOCKET=none TOKEN=${TOKEN:-dev} exec go run -ldflags "-X main.version=$(cat VERSION)-dev" ./cmd/agent ;;
  *) sed -n '2,8p' "$0" >&2; exit 2 ;;
esac
