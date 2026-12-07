# 配置与命令行参考

AVDA 启动时读取环境变量作为初始配置，不自动加载 `.env` 文件。通过页面 **设置** 保存的目录、权限、服务连接和密钥会加密或持久化到 SQLite，并在运行时热更新，不再回退读取环境变量。

## 命令行二进制

`make build` 会在 `bin/` 目录生成三个二进制文件。

| 二进制文件 | 用途 |
| --- | --- |
| `avda` | 启动 Web 服务、HTTP API、工作流调度器与发行订阅轮询器 |
| `avda-mcp` | 通过 stdio 运行只读 MCP 服务器，连接正在运行的 `avda` 实例 |
| `avda-skills` | 向 Codex 或 Claude Code 预览、安装、查看和卸载内置 Skills |

## 服务与安全环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `AVDA_ADDR` | `127.0.0.1:8787` | HTTP 监听地址。监听非回环地址时必须设置 `AVDA_ADMIN_TOKEN` |
| `AVDA_BASE_PATH` | 空 | 反向代理挂载子路径，例如 `/avda` |
| `AVDA_DB_PATH` | `data/avda.db` | SQLite 数据库路径。同一数据库文件只允许一个实例运行 |
| `AVDA_ADMIN_TOKEN` | 空 | Bearer 管理令牌。回环部署可留空，写请求由同源校验保护 |
| `AVDA_TRUSTED_PROXY_CIDRS` | 空 | 逗号分隔的受信任反代网段。仅允许这些网段声明 `X-Forwarded-Proto: https` |
| `AVDA_ALLOW_HTTP_BROWSER_CONTROL` | `false` | 设为 `true` 时允许通过明文 HTTP 控制 JavDB 登录浏览器 |
| `AVDA_ALLOW_HTTP_COOKIE_IMPORT` | `false` | 设为 `true` 时允许在受信任网段通过明文 HTTP 导入 JavDB Cookie |
| `AVDA_HTTP_BROWSER_CONTROL_CIDRS` | 空 | 配合上面两项使用的客户端可信 TCP 来源网段 |

## 密钥与浏览器环境变量

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `AVDA_JAVDB_KEY_FILE` | `<AVDA_DB_PATH>.javdb.key` | 32 字节 Base64 密钥文件路径，用于加密 JavDB Cookie 与集成配置 |
| `AVDA_ARIA2_KEY_FILE` | `<AVDA_DB_PATH>.aria2.key` | 32 字节 Base64 密钥文件路径，用于 AES-256-GCM 加密 aria2 RPC Token |
| `AVDA_JAVDB_BROWSER_MODE` | 自动 | `system` 使用本机 Chromium，`docker` 连接远程调试端口。留空且设置 `AVDA_JAVDB_BROWSER_URL` 时使用 `docker` |
| `AVDA_JAVDB_BROWSER_URL` | `http://127.0.0.1:9222` | `docker` 模式下 Chromium 远程调试地址 |
| `AVDA_CHROMIUM_PATH` | 自动探测 | 显式指定本机 Chromium 或 Chrome 可执行文件路径 |
| `AVDA_JAVDB_PROFILE_DIR` | `<数据库目录>/javdb-profile` | 专用 JavDB 登录浏览器的持久化 profile 目录 |

未指定密钥文件时，AVDA 会在数据库同目录自动生成权限为 `0600` 的密钥文件。密钥丢失或不匹配时，已保存的密文不会降级为明文读取。

## 文件与权限初始环境变量

以下变量仅在数据库尚未初始化对应配置时生效，之后请在页面 **设置** 中修改。

| 变量 | 默认值 | 说明 |
| --- | --- | --- |
| `AVDA_IMPORT_ROOT` | 空 | 默认导入根目录的绝对路径 |
| `AVDA_LIBRARY_ROOT` | 空 | 默认媒体库根目录的绝对路径 |
| `AVDA_FILE_MODE` | `0644` | 新归档文件的八进制权限，必须包含属主读权限 |
| `AVDA_DIRECTORY_MODE` | `0755` | 新建目录的八进制权限，必须包含属主读写执行权限 |
| `AVDA_UID` | 保持进程用户 | 可选的目标文件属主数字 UID，设为 `-1` 时不修改 |
| `AVDA_GID` | 保持进程用户 | 可选的目标文件属组数字 GID，设为 `-1` 时不修改 |

## 外部服务初始环境变量

以下变量提供首次启动时的服务默认值，页面保存配置后优先使用数据库中的加密记录。

| 变量 | 说明 |
| --- | --- |
| `AVDA_METATUBE_URL` | MetaTube 服务基础 URL |
| `AVDA_METATUBE_TOKEN` | MetaTube 鉴权令牌 |
| `AVDA_JELLYFIN_URL` | 默认 Jellyfin 服务器地址 |
| `AVDA_JELLYFIN_API_KEY` | 默认 Jellyfin API Key（需同时设置 URL 才启用） |
| `AVDA_JELLYFIN_USER_ID` | 可选 Jellyfin 用户 ID，不影响路径通知与精确路径核对 |
| `AVDA_NOTION_TOKEN` | Notion 集成 Token |
| `AVDA_NOTION_DATA_SOURCE_ID` | 已有的 Notion data source UUID |
| `AVDA_NOTION_API_VERSION` | 可选 Notion API 版本（`YYYY-MM-DD` 格式） |
| `AVDA_JAVLIBRARY_COOKIE` | JavLibrary 会话 Cookie |

## MCP 与辅助脚本环境变量

| 变量 | 适用程序 | 说明 |
| --- | --- | --- |
| `AVDA_URL` | `avda-mcp` | AVDA HTTP 服务地址，默认 `http://127.0.0.1:8787` |
| `AVDA_ADMIN_TOKEN` | `avda-mcp` 与 `aria2-completion-hook.sh` | 访问受保护 AVDA 实例所需的 Bearer 令牌 |
| `CLAUDE_CONFIG_DIR` | `avda-skills` | 覆盖默认的 `~/.claude` 用户级配置目录 |
| `AVDA_WORKFLOW_COMPLETION_URL` | `scripts/aria2-completion-hook.sh` | AVDA 的 aria2 完成回调地址，例如 `http://127.0.0.1:8787/api/v1/workflows/aria2-complete` |
| `AVDA_ARIA2_INSTANCE_ID` | `scripts/aria2-completion-hook.sh` | 在 AVDA 中保存的 aria2 实例 ID |
| `AVDA_DEPLOY_TARGET` | `scripts/deploy-avda-native.sh` | 原生部署 SSH 目标，例如 `user@192.168.1.10` |
| `AVDA_HEALTH_URL` | `scripts/deploy-avda-native.sh` | 部署后健康检查 URL，默认 `http://<目标主机>:8789/` |
