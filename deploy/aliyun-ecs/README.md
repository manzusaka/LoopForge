# 阿里云 ECS + RDS 安装

适用全新安装：Linux x86_64 ECS、MySQL 8.0/8.4 RDS。安装包包含本次构建的 LoopForge 镜像，安装通过 ECS 上的 MySQL 客户端连接 RDS，不会启动本地 MySQL。

## 准备

1. ECS 安装并启动 Docker Engine，安装 Docker Compose 插件、Python 3 和 MySQL 客户端，执行安装的用户需要 Docker 权限。运行 `uname -m` 确认输出 `x86_64`。
2. 在 RDS 上创建独立的空数据库（建议字符集 `utf8mb4`）和数据库账号，授予该数据库的数据读写、建表、修改表和索引等权限。将 ECS 内网 IP 加入 RDS 白名单，确保 VPC、路由和安全组允许 ECS 连接 RDS 内网地址及端口。此安装脚本不会创建数据库或账号。
3. 将安装包上传到 ECS，在目标目录解压并进入解压出的目录：

   ```bash
   tar -xzf loopforge-aliyun-ecs-amd64.tar.gz
   cd loopforge-aliyun-ecs
   bash install.sh
   ```

首次运行按提示输入 RDS 内网地址、端口、库名、账号和密码，以及网站端口（默认 8090）。密码不显示在屏幕上。脚本会创建权限为 600 的 `.env`、导入镜像、检测数据库、创建基础表并执行所需初始化 SQL；中断后可在同一目录重试。首次运行只接受空数据库。

## 从先前的 ECS 安装包升级

以下步骤适用于之前使用本 ECS 安装包、且保留原安装目录和 `.install-started` 的安装。先备份 RDS 数据库、原安装目录（包括 `.env`、`.data` 和 `.install-started`）及 Docker `platform-data` 卷，并确认备份可用；停止所有额外的平台实例和正在执行的任务。升级包含数据库 schema 和内置模板更新，可能影响回滚。若从更旧的其他安装方式升级，先核对对应版本发布说明和手动迁移，不要直接套用。

将新版压缩包上传到 ECS，进入**原来的** `loopforge-aliyun-ecs` 安装目录，再解压到该目录的上一级（替换下面的压缩包实际路径）：

```bash
docker compose stop platform
tar -xzf /路径/新版安装包.tar.gz -C "$(dirname "$PWD")"
bash install.sh
```

解压会更新脚本、配置模板、迁移 SQL 和镜像包，保留原目录中已有的 `.env`、`.data` 和 `.install-started`。安装脚本检查原数据库地址后会停止旧平台、执行需要的 SQL 并启动新镜像。升级后检查 `docker compose ps` 和 `docker compose logs -f platform`。如果 `.install-started` 缺失或数据库不匹配，脚本会拒绝将非空库当作全新安装；不要删除该记录来绕过检查。

安装完成后访问 `http://ECS公网IP:8090`（如修改端口则使用新端口），创建第一个管理员账号。开通 ECS 安全组对应端口；创建账号之前仅允许可信 IP 访问，随后建议限制注册并通过 HTTPS 反向代理访问。模型 API Key 和 Git 仓库授权在平台界面中配置。

## 日常操作

在安装目录中运行：

```bash
docker compose ps
docker compose logs -f platform
docker compose restart platform
docker compose stop platform
docker compose up -d platform
```

安装目录、`.data`、`.env`、`.install-started` 和 Docker 的 `platform-data` 卷需要保留。`.env` 中的加密密钥与 RDS 备份一起安全保存；更换密钥可能导致已有凭据无法解密。安装目录的绝对路径记录在 `.env` 中，安装后不要直接移动目录。RDS 负责数据库备份，Docker 卷和 `.data` 也需单独备份。

本配置使用宿主机 Docker socket 启动沙箱，具有较高宿主机权限，请只向可信用户开放。此包针对全新安装；升级已有 LoopForge 数据库时应先备份并按对应版本发布说明处理迁移。
