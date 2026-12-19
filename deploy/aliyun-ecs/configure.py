#!/usr/bin/env python3
"""Create a private Compose configuration on the installation host."""
import base64
import datetime
import getpass
import os
from pathlib import Path
import re
import secrets


def ask(label, default=""):
    while True:
        value = input(f"{label}" + (f" [{default}]" if default else "") + ": ").strip() or default
        if value:
            return value


def secret():
    return base64.b64encode(secrets.token_bytes(32)).decode()


def quote(value):
    return '"' + value.replace('\\', '\\\\').replace('"', '\\"').replace('$', '$$') + '"'


path = Path('.env')
if path.exists():
    raise SystemExit('配置文件 .env 已存在；请直接编辑该文件或继续执行安装。')
host = ask('RDS MySQL 内网地址')
port = ask('RDS MySQL 端口', '3306')
database = ask('RDS 数据库名', 'loopforge')
user = ask('RDS 数据库账号')
password = getpass.getpass('RDS 数据库密码（输入不显示）: ')
http_port = ask('LoopForge 访问端口', '8090')
if not re.fullmatch(r'[A-Za-z0-9.-]+', host):
    raise SystemExit('RDS 地址必须是主机名或 IPv4 地址，不含端口。')
if not all(re.fullmatch(r'[A-Za-z0-9_]+', x) for x in (database, user)):
    raise SystemExit('数据库名和账号只能包含字母、数字和下划线。')
if not all(x.isdigit() and 1 <= int(x) <= 65535 for x in (port, http_port)):
    raise SystemExit('端口必须是 1 到 65535 的数字。')
if not password or any(c in password for c in '\r\n'):
    raise SystemExit('密码不能为空或包含换行。')
data_dir = str((Path.cwd() / '.data').resolve())
data = {
    'RDS_HOST': host, 'RDS_PORT': port, 'RDS_DATABASE': database,
    'RDS_USER': user, 'RDS_PASSWORD': password,
    'AGENTFLOW_MYSQL_DSN': f'{user}:{password}@tcp({host}:{port})/{database}',
    'AGENTFLOW_HTTP_PORT': http_port, 'LOOPFORGE_BIND': '0.0.0.0',
    'LOOPFORGE_DATA_DIR': data_dir, 'AGENTFLOW_SESSION_SECRET': secrets.token_hex(32),
    'AGENTFLOW_PROJECT_CREDENTIAL_KEY': secret(),
    'AGENTFLOW_CREDENTIAL_KEYS': f'k{datetime.date.today():%Y%m}:{secret()}',
}
fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
with os.fdopen(fd, 'w') as f:
    for key, value in data.items():
        f.write(f'{key}={quote(value)}\n')
print('已创建权限为 600 的 .env；请与数据库备份一起安全保存。')
