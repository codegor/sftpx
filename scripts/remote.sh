#!/usr/bin/env bash
# Mirror this tree to a build host over ssh, run a command there, pull the results back.
# Usage: scripts/remote.sh [command...]     default command: sh scripts/build.sh
# Settings come from .env in the project root (see .env.example); .env is not under git.
set -euo pipefail
cd "$(dirname "$0")/.."

if [ ! -f .env ]; then
  echo "scripts/remote.sh: no .env file. Copy .env.example to .env and set BUILD_HOST, BUILD_DIR and BUILD_RUN." >&2
  exit 2
fi
set -a; . ./.env; set +a
for key in BUILD_HOST BUILD_DIR BUILD_RUN; do
  if [ -z "${!key:-}" ]; then
    echo "scripts/remote.sh: $key is empty in .env (see .env.example)" >&2
    exit 2
  fi
done
if [ $# -eq 0 ]; then set -- sh scripts/build.sh; fi

echo "== sync -> $BUILD_HOST:$BUILD_DIR"
tar -cf - --exclude=./dist --exclude=./.git --exclude=./.sftpx --exclude=./.env . |
  ssh -o BatchMode=yes "$BUILD_HOST" "mkdir -p $BUILD_DIR && cd $BUILD_DIR || exit 1
    find . -mindepth 1 -maxdepth 1 ! -name dist -exec rm -rf {} +
    tar -xf -"

echo "== run: $*"
status=0
ssh -o BatchMode=yes "$BUILD_HOST" "$BUILD_RUN $*" || status=$?

echo "== pull back: go.mod go.sum dist/"
ssh -o BatchMode=yes "$BUILD_HOST" "cd $BUILD_DIR && tar -cf - \$(ls -d go.mod go.sum dist 2>/dev/null)" | tar -xf -

exit $status
