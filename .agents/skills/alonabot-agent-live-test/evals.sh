#!/bin/sh
set -eu
skill=$1
shift
repository=https://github.com/AlonaBot/agent-evals.git
revision=60cbefeab05e9fbdb4d0faa3582aea97e1f04e08
export AGENT_DIR=$(cd "$(dirname "$0")/../../.." && pwd -P)
if [ -n "${AGENT_EVALS_DIR:-}" ]; then
    root=$(cd "$AGENT_EVALS_DIR" && pwd -P)
else
    root=${XDG_CACHE_HOME:-$HOME/.cache}/alonabot/agent-evals/$revision
    if [ ! -d "$root/.git" ]; then
        git init -q "$root"
        git -C "$root" remote add origin "$repository"
    fi
    test "$(git -C "$root" remote get-url origin)" = "$repository" || { echo 'unexpected evaluation repository' >&2; exit 1; }
    if ! git -C "$root" rev-parse --verify --quiet HEAD >/dev/null; then
        git -C "$root" fetch -q --depth=1 origin "$revision"
        git -C "$root" checkout -q --detach "$revision"
    fi
    changes=$(git -C "$root" status --porcelain --untracked-files=all)
    if [ "$(git -C "$root" rev-parse HEAD)" != "$revision" ] || [ -n "$changes" ]; then
        echo "evaluation cache differs from $revision: $root" >&2
        exit 1
    fi
fi
exec sh "$root/.agents/skills/$skill/run.sh" "$@"
