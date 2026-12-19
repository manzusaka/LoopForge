#!/usr/bin/env bash
set -euo pipefail

cd "$(dirname "${BASH_SOURCE[0]}")/.."

export LOOPFORGE_BIND="${LOOPFORGE_BIND:-127.0.0.1}"
export LOOPFORGE_PUBLIC_URL="${LOOPFORGE_PUBLIC_URL:-http://platform.loopforge.orb.local}"

exec ./start.sh dev
