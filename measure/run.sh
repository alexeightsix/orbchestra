#!/bin/sh
# Measures the daemon with a fake driver. Usage: measure/run.sh ORBS idle|ui|logs [SECONDS]
# idle: nobody asks. ui: a UI asks for the orbs and the pool every second, and the Rex
# watcher for the orbs every two seconds. logs: the same, and `orbs logs --api -f` too, with
# 20 MB of API log behind it. It prints one JSON line, taken after SECONDS (120).
# Built without C, as the nix package is: CGO_ENABLED=1 measure/run.sh ... shows the difference.
# Needs go, curl and jq. Linux only (it reads /proc).
set -eu
orbs=${1:?number of orbs}
mode=${2:?idle or ui}
seconds=${3:-120}
here=$(cd "$(dirname "$0")/.." && pwd)

work=$(mktemp -d)
trap 'kill $(jobs -p) 2>/dev/null || true; rm -rf "$work"' EXIT
(cd "$here" && CGO_ENABLED=${CGO_ENABLED:-0} go build -tags measure -o "$work/measure" ./measure)

export HOME="$work/home" ORBS_SOCKET="$work/api.sock" MEASURE_PORT_FILE="$work/port"
mkdir -p "$HOME"
if [ "$mode" = logs ]; then
	mkdir -p "$HOME/.local/state/orbs/logs"
	line='{"time":"2020-01-01T00:00:00Z","ms":3,"operation":"listOrbs","method":"GET","path":"/v1/orbs","status":200,"by":{"user":"someone","program":"orbs"}}'
	yes "$line" | head -c 20000000 >"$HOME/.local/state/orbs/logs/api.log"
fi
"$work/measure" -orbs "$orbs" 2>"$work/log" &
while [ ! -s "$work/port" ] || [ ! -S "$ORBS_SOCKET" ]; do sleep 0.1; done

api() { curl -s --unix-socket "$ORBS_SOCKET" -o /dev/null "http://orbs$1"; }
if [ "$mode" = ui ] || [ "$mode" = logs ]; then
	(while :; do api /v1/orbs; api /v1/pool; sleep 1; done) &
	(while :; do api /v1/orbs; sleep 2; done) &
fi
if [ "$mode" = logs ]; then
	(while :; do api "/v1/logs/api?since=1m&limit=100"; sleep 2; done) &
fi
# The most processes that the daemon has below it at once, and their memory, looked at
# from outside so that the daemon does no work for it.
daemon=$(pgrep -f "$work/measure" | head -1)
most=0 most_kb=0
end=$(($(date +%s) + seconds))
while [ "$(date +%s)" -lt "$end" ]; do
	set -- $(ps -o rss= --ppid "$daemon" 2>/dev/null || true)
	kb=0
	for n in "$@"; do kb=$((kb + n)); done
	[ $# -gt "$most" ] && most=$#
	[ "$kb" -gt "$most_kb" ] && most_kb=$kb
	sleep 0.2
done
curl -s "http://$(cat "$work/port")/stats" | jq -c --arg orbs "$orbs" --arg mode "$mode" --argjson most "$most" --argjson kb "$most_kb" \
	'{orbs: $orbs, mode: $mode, children_max: $most, children_max_rss_kb: $kb} + .'
# For a heap profile: curl http://$(cat "$work/port")/debug/pprof/heap?debug=1 before this ends.
