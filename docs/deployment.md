# 部署指南

AVDA 支持 Docker Compose 与 Linux systemd 两种部署方式。两者都默认只发布到本机回环地址，需要公网访问时应配合 HTTPS 反向代理或 VPN。

## 使用 Docker Compose 部署

基础配置 [compose.yaml](../deploy/compose.yaml) 只挂载 `avda_data` 卷，以只读根文件系统、UID/GID `1000:1000` 和 `cap_drop: ALL` 运行。

### 启动基础容器

1. 复制环境模板并填写管理令牌 `AVDA_ADMIN_TOKEN`：

```sh
cp .env.example .env
```

2. 构建并启动容器：

```sh
docker compose --env-file .env -f deploy/compose.yaml up --build -d
```

如果要直接使用 GitHub Container Registry 的预构建镜像，可将镜像地址设为 `ghcr.io/monkeyagent-x/avda:latest`（不含 Chromium）或 `ghcr.io/monkeyagent-x/avda:latest-chromium`（内置 Chromium）。

### 按需叠加配置

| Overlay 文件 | 用途 | 必需变量或前置条件 |
| --- | --- | --- |
| `deploy/compose.preview.yaml` | 只读挂载宿主机导入目录与媒体库目录 | `AVDA_IMPORT_DIR` 与 `AVDA_LIBRARY_DIR` 必须为已存在目录 |
| `deploy/compose.javdb.yaml` | 挂载自管的 JavDB Cookie 加密密钥 | `AVDA_JAVDB_KEY_HOST` 指向 32 字节 Base64 密钥文件 |
| `deploy/compose.aria2.yaml` | 挂载自管的 aria2 RPC Token 加密密钥 | `AVDA_ARIA2_KEY_HOST` 指向 32 字节 Base64 密钥文件 |
| `deploy/compose.chromium.yaml` | 启用内置 Chromium 登录浏览器与持久 profile | 宿主机已安装 `deploy/seccomp.chromium.json` |
| `deploy/compose.proxy.yaml` | 接入 Nginx Proxy Manager 专用网络与 `/avda` 子路径 | 已创建 `avda-proxy` 外部网络 |

生成 32 字节 Base64 密钥文件：

```sh
umask 077
openssl rand -base64 32 > /path/to/avda-secret.key
```

Compose 的 file secret 使用 bind mount 挂载宿主机文件，不会自动改写文件属主。基础配置会把 `.env` 中的 `AVDA_SECRET_GID`（默认 `43500`）加入容器补充组，将密钥文件设为 `root:${AVDA_SECRET_GID}` 所有、权限 `0440` 即可让非 root 容器读取。密钥文件不放入数据库卷，需与 SQLite 分开备份。丢失后已加密的 Cookie 或 Token 无法恢复。

### 叠加只读媒体目录预览

在 `.env` 中把 `AVDA_IMPORT_DIR` 和 `AVDA_LIBRARY_DIR` 设为现有宿主机目录后启动：

```sh
docker compose --env-file .env -f deploy/compose.yaml -f deploy/compose.preview.yaml up --build -d
```

该叠加配置以 `read_only: true` 挂载目录到容器内 `/media/incoming` 和 `/media/library`，不允许容器写入媒体文件。

### 启用内置 Chromium 登录浏览器

1. 先在宿主机安装专用 seccomp 策略（在 Moby 默认规则基础上仅放行 Chromium sandbox 所需的 `clone`、`unshare` 和 `chroot` 调用）：

```sh
install -o root -g root -m 0644 deploy/seccomp.chromium.json /etc/docker/avda-chromium-seccomp.json
```

2. 叠加 Chromium 配置启动：

```sh
docker compose --env-file .env -f deploy/compose.yaml -f deploy/compose.chromium.yaml up --build -d
```

该覆盖层以 `AVDA_WITH_CHROMIUM=true` 构建 Alpine Chromium 镜像，将 `AVDA_JAVDB_PROFILE_DIR` 设为 `/data/javdb-chromium-profile`，并挂载独立命名卷 `javdb_chromium_profile`。容器仍以 `1000:1000` 用户运行，不加 `--no-sandbox`。`javdb_chromium_profile` 卷保存未受 AES 密钥保护的浏览器登录态，应限制宿主机与备份访问权限。

### 通过反向代理发布子路径

1. 创建专用桥接网络并接入反向代理容器（以 `nginx` 容器为例）：

```sh
docker network create --driver bridge --subnet 172.29.10.0/29 avda-proxy
docker network connect avda-proxy nginx
```

2. 叠加代理配置启动：

```sh
docker compose --env-file .env -f deploy/compose.yaml -f deploy/compose.chromium.yaml -f deploy/compose.javdb.yaml -f deploy/compose.proxy.yaml up --build -d
```

3. 在反向代理（例如 Nginx Proxy Manager）中添加位置 `/avda/`，协议选 `http`，转发主机填 `avda`，端口填 `8787`。

代理覆盖层会在构建前端时注入 `AVDA_WEB_BASE=/avda/`，并在运行时设置 `AVDA_BASE_PATH=/avda`、信任 `172.29.10.0/29` 网段以及允许来自该可信网段的 HTTP 浏览器控制。宿主机端口仍只绑定 `127.0.0.1:8787`。如果修改 `avda-proxy` 子网，需同步更新 `AVDA_TRUSTED_PROXY_CIDRS`。反代容器重建后需重新连接 `avda-proxy` 网络。

如果要在纯 HTTP 局域网环境下远程安全访问管理界面，可在客户端建立 SSH 隧道后打开 `http://127.0.0.1:8788/avda/`：

```sh
ssh -N -L 8788:127.0.0.1:8787 <user>@<host>
```

Cookie 导入与 aria2 Token 保存要求使用 HTTPS、localhost 访问，或在可信网络中通过显式环境变量开启例外。

## Linux 原生 systemd 部署

原生部署与 Docker 版本互相隔离，使用 `/opt/avda-native` 目录运行。systemd 服务模板见 [avda-native.service](../deploy/avda-native.service)，默认以 UID/GID `1000:1000` 运行并启用 `ProtectSystem=strict`。

### 使用部署脚本升级二进制

在开发机执行 [deploy-avda-native.sh](../scripts/deploy-avda-native.sh)：

```sh
AVDA_DEPLOY_TARGET=user@192.168.1.10 scripts/deploy-avda-native.sh
```

脚本按顺序执行以下步骤：

1. 构建前端并通过 `scripts/embed-web.mjs` 更新 Go 内嵌资源。
2. 交叉编译静态 Linux amd64 二进制 `bin/avda-linux-amd64`。
3. 通过 `scp` 上传二进制与 [cleanup-legacy-jellyfin-workflows.py](../scripts/cleanup-legacy-jellyfin-workflows.py)。
4. 使用 SQLite 在线备份 API 创建数据库快照，备份旧程序，写入 systemd drop-in 以允许访问 `/mnt/disk`，然后重启 `avda-native` 服务。
5. 检查 `AVDA_HEALTH_URL`（默认 `http://<目标主机>:8789/`）是否返回 HTML 页面，失败时自动回滚程序与数据库快照。

你可以在本地创建被 `.gitignore` 忽略的 `docs/local/deploy.env` 来预设 `AVDA_DEPLOY_TARGET` 和 `AVDA_HEALTH_URL`。

### 搭配外部 Chromium 登录容器

原生服务不内置桌面浏览器时，可使用 [avda-javdb-chrome.service](../deploy/avda-javdb-chrome.service) 启动监听 `127.0.0.1:9222` 的调试容器，并通过 [30-javdb-chrome.conf](../deploy/avda-native.service.d/30-javdb-chrome.conf) 为 `avda-native` 注入 `AVDA_JAVDB_BROWSER_MODE=docker` 和 `AVDA_JAVDB_BROWSER_URL=http://127.0.0.1:9222`。

### 服务器目录权限审计

在宿主机使用 root 运行 [audit-media-permissions.py](../scripts/audit-media-permissions.py)，可只读检查媒体库和导入目录对 Jellyfin 容器与 `avda-native` 服务的读写权限：

```sh
sudo python3 scripts/audit-media-permissions.py --target-root /path/to/library --import-root /path/to/import
```
