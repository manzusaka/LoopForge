#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")"

fail() { printf '\n错误：%s\n' "$1" >&2; exit 1; }
[[ $(uname -s) == Linux && $(uname -m) == x86_64 ]] || fail '此安装包仅支持 Linux x86_64。'
command -v docker >/dev/null || fail '请先安装 Docker Engine 和 Docker Compose。'
command -v python3 >/dev/null || fail '请先安装 Python 3。'
command -v mysql >/dev/null || fail '请先安装 MySQL 客户端。'
docker info >/dev/null 2>&1 || fail '无法访问 Docker，请启动 Docker 并以有权限的用户执行。'
docker compose version >/dev/null 2>&1 || fail '请先安装 Docker Compose 插件。'
[[ -f .env ]] || python3 configure.py
[[ -f loopforge-platform-amd64.tar.gz ]] || fail '缺少 loopforge-platform-amd64.tar.gz 镜像文件。'

echo '正在导入 LoopForge 镜像……'
docker load -i loopforge-platform-amd64.tar.gz
umask 077
mysql_config=$(mktemp)
trap 'rm -f "$mysql_config"' EXIT
database_id=$(docker compose --profile tools config --format json | python3 -c '
import hashlib, json, sys
env = json.load(sys.stdin)["services"]["db-client"]["environment"]
# Compose escapes literal dollar signs when rendering config; undo this for
# the native MySQL client, which does not perform Compose interpolation.
env = {key: value.replace("$$", "$") for key, value in env.items()}
def quote(value):
    return chr(34) + value.replace(chr(92), chr(92) * 2).replace(chr(34), chr(92) + chr(34)) + chr(34)
with open(sys.argv[1], "w") as config:
    config.write("[client]\n")
    for key, name in (("RDS_HOST", "host"), ("RDS_PORT", "port"),
                      ("RDS_USER", "user"), ("MYSQL_PWD", "password"),
                      ("RDS_DATABASE", "database")):
        config.write(name + "=" + quote(env[key]) + "\n")
identity = "\0".join(env[k] for k in ("RDS_HOST", "RDS_PORT", "RDS_DATABASE"))
print(hashlib.sha256(identity.encode()).hexdigest())
' "$mysql_config")
mysql_query() { mysql --defaults-extra-file="$mysql_config" --batch --skip-column-names; }

echo '正在检查 RDS 连接……'
mysql_query <<<'SELECT 1;' >/dev/null || fail '无法连接 RDS；请检查内网地址、白名单、账号和数据库权限。'
if [[ ! -f .install-started ]]; then
  tables=$(mysql_query <<<'SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE();')
  [[ "$tables" == 0 ]] || fail '首次安装要求独立的空数据库；当前数据库已有表，未执行初始化。'
  printf '%s\n' "$database_id" > .install-started
elif [[ $(cat .install-started) != "$database_id" ]]; then
  fail 'RDS 地址或数据库名与本次安装记录不同，请使用新的安装目录。'
else
  echo '正在停止现有平台，准备执行数据库迁移……'
  docker compose stop platform
fi

mysql_query < migrations/042_run_artifacts_content_mediumtext.sql
mkdir -p .data/home .data/workspaces
echo '正在启动 LoopForge 并创建基础表……'
docker compose up -d --no-build --wait --wait-timeout 300 platform
for entry in 'run_telemetry adapter' 'run_logs level'; do
  read -r table_name column_name <<< "$entry"
  count=$(printf "SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='%s' AND column_name='%s';\n" "$table_name" "$column_name" | mysql_query)
  if [[ "$count" == 0 ]]; then
    python3 - "$table_name" <<'PY' | mysql_query
from pathlib import Path
import re, sys
sql = Path('migrations/001_run_obs_generated_columns.sql').read_text()
match = re.search(r'ALTER TABLE ' + re.escape(sys.argv[1]) + r'\b.*?;', sql, re.S)
if not match:
    raise SystemExit('缺少生成列 SQL')
print(match.group())
PY
  elif [[ "$count" != 1 ]]; then
    fail "无法检查 $table_name.$column_name。"
  fi
done
cat migrations/seed/*.sql migrations/033_generic_sop_mr_node.sql \
  migrations/038_generic_sop_host_credentials.sql migrations/043_loop_terminology.sql \
  migrations/044_product_delivery_review_rework.sql | mysql_query
echo '安装完成。请访问 http://ECS公网IP:端口，创建第一个管理员账号。'
echo '查看日志：docker compose logs -f platform'
