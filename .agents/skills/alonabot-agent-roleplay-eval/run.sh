#!/bin/sh
set -eu
LIVE_CASES=$(cd "$(dirname "$0")" && pwd -P)
export LIVE_CASES
export LIVE_FISH='' LIVE_ORIGINAL=''
if [ -f "${4:-}" ] && [ -s "$4" ]; then export LIVE_FISH=1; fi
if [ -f "${5:-}" ] && [ -s "$5" ]; then export LIVE_ORIGINAL=1; fi
export ROLE_CARD=${4:-} ROLE_ORIGINAL=${5:-}
exec sh "$LIVE_CASES/../alonabot-agent-live-test/run.sh" "${1:?plan or run}" "${2:-all}" "${3:-3}"
