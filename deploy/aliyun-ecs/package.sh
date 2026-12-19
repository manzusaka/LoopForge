#!/usr/bin/env bash
# Package a previously built loopforge-platform:server-amd64 image.
set -euo pipefail
root=$(cd "$(dirname "$0")/../.." && pwd)
output=${1:-"$root/.local/loopforge-aliyun-ecs-amd64.tar.gz"}
mkdir -p "$(dirname "$output")"
output=$(cd "$(dirname "$output")" && pwd)/$(basename "$output")
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
bundle="$tmp/loopforge-aliyun-ecs"
mkdir -p "$bundle/migrations/seed"
cp "$root/deploy/aliyun-ecs/"{README.md,compose.yaml,configure.py,install.sh} "$bundle/"
cp "$root/migrations/"{001_run_obs_generated_columns.sql,033_generic_sop_mr_node.sql,038_generic_sop_host_credentials.sql,042_run_artifacts_content_mediumtext.sql,043_loop_terminology.sql,044_product_delivery_review_rework.sql} "$bundle/migrations/"
cp "$root"/migrations/seed/*.sql "$bundle/migrations/seed/"
docker image inspect loopforge-platform:server-amd64 --format '{{.Os}}/{{.Architecture}}' | grep -qx linux/amd64
docker save loopforge-platform:server-amd64 | gzip -1 > "$bundle/loopforge-platform-amd64.tar.gz"
tar -czf "$output" -C "$tmp" loopforge-aliyun-ecs
printf '安装包：%s\n' "$output"
