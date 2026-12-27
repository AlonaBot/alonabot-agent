#!/bin/sh
set -eu
exec sh "$(dirname "$0")/../alonabot-agent-live-test/evals.sh" alonabot-agent-roleplay-eval "$@"
