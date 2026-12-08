# AVDA

AVDA 是一个个人媒体下载后整理与同步 Web 应用。后端使用 Go 和 SQLite，前端使用 React、TypeScript、Tailwind CSS、Base UI、Sonner 和 Framer Motion。

你可以用 AVDA 完成以下任务：

- 按番号或标题在本地目录、JavDB、MetaTube、R18.dev、DMM、Jellyfin、Emby 和 Notion 中检索作品。
- 生成只读文件整理计划，核对源目录与目标目录差异后再提交移动或覆盖。
- 对媒体库中已整理好的作品目录重新刮削，预览 NFO、海报和横版图差异，确认后只更新元数据文件并保留视频和 STRM 原字节。
- 编排多步骤工作流，组合元数据查询、文件整理、媒体服务器刷新、Notion 写入、SubtitleCat 字幕下载和 JavDB 清单移除。
- 监控多个 aria2 JSON-RPC 实例进度，并通过完成钩子触发整理工作流。
- 通过 `avda-mcp` 和内置 Skills 为智能体提供只读检索与运行状态查询。

所有写入操作都由人工提交或明确配置的工作流步骤触发。

## 本地运行

### 前置依赖

从源码构建需要 Go 1.26.0 或更高版本、Node.js 24（Dockerfile 与 CI 使用的版本）和 npm。

### 构建与启动

1. 构建前端资源、写入 Go 内嵌目录并编译全部三个二进制文件：

```sh
make build
```

2. 启动服务：

```sh
./bin/avda
```

3. 打开 `http://127.0.0.1:8787/`。默认数据库位于 `data/avda.db`，关闭浏览器页面不会中断正在执行的操作或工作流。

### 开发模式

分别启动后端与前端开发服务器（前端端口 5173 会将 `/api` 请求代理到后端 8787）：

```sh
make dev
```

```sh
cd web && npm run dev
```

未预先构建前端时直接启动 Go 服务，首页会提示先构建界面，`/api/v1` 接口仍可正常使用。

### 使用预构建产物

GitHub Releases 在每次发布 `v*` 标签时提供 `linux/amd64` 与 `linux/arm64` 压缩包，内含 `avda`、`avda-mcp` 和 `avda-skills` 二进制文件。容器镜像同时推送到 `ghcr.io/monkeyagent-x/avda`（标准版与 `-chromium` 变体）。

## 验证

在仓库根目录执行构建、后端测试、前端单元测试和工作流冒烟验证：

```sh
make build
go test ./...
npm run test:unit --prefix web
python3 scripts/smoke_workflow.py
```

## 文档目录

- [部署指南](docs/deployment.md) 说明 Docker Compose 叠加配置、反代接入、Chromium 登录容器和 Linux systemd 原生部署。
- [配置与命令行参考](docs/configuration.md) 列出环境变量、默认值、加密密钥规则和命令行工具说明。
- [工作流与集成说明](docs/integrations.md) 解释工作流、元数据来源、媒体服务器与 `.strm`、aria2、JavDB、Notion 和 SubtitleCat 的行为边界。
- [智能体与 MCP 接入指南](docs/agent-integration.md) 说明如何配置只读 `avda-mcp` 与安装内置 Skills。
- [HTTP API 参考](docs/api.md) 列出 `/api/v1` 接口路由。
- [界面设计规范](DESIGN.md) 定义视觉基线、配色、排版与交互规则。
