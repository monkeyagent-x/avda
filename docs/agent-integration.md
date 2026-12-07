# 智能体与 MCP 接入指南

AVDA 提供只读 MCP 服务器 `avda-mcp` 和 Skills 管理工具 `avda-skills`，用于让外部智能体安全检索作品信息、检查工作流运行状态以及排查操作错误。

当前版本的 MCP 工具全部为只读接口，不会触发文件移动、工作流扫描、Notion 修改或 JavDB 清单变更。

## 配置 avda-mcp

`avda-mcp` 通过标准输入输出（stdio）运行 MCP 协议，并将所有读取请求代理到运行中的 `avda` HTTP 服务。

### 环境变量

- `AVDA_URL` 指定 AVDA 服务地址，默认为 `http://127.0.0.1:8787`。
- `AVDA_ADMIN_TOKEN` 指定管理令牌。当 AVDA 实例配置了 `AVDA_ADMIN_TOKEN` 时必须提供。

### 客户端配置示例

在支持 stdio MCP 的客户端（如 Codex 或 Claude Code）中注册 `avda-mcp` 二进制路径：

```json
{
	"mcpServers": {
		"avda": {
			"command": "/path/to/avda-mcp",
			"env": {
				"AVDA_URL": "http://127.0.0.1:8787",
				"AVDA_ADMIN_TOKEN": ""
			}
		}
	}
}
```

### 可用只读工具

| 工具名 | 说明 |
| --- | --- |
| `avda_search` | 按番号或关键词查询选定来源（`javdb`、`metatube`、`r18dev`、`jellyfin`、`media_server`、`local`、`notion`），结果按来源隔离 |
| `avda_list_workflows` | 列出已配置的工作流与步骤摘要，隐藏私有配置和敏感路径 |
| `avda_list_workflow_runs` | 列出近期工作流运行记录，可按 `workflow_id` 过滤 |
| `avda_get_workflow_run` | 查看单次工作流运行的候选列表、当前步骤、待确认状态与报错 |
| `avda_get_operation` | 读取单项操作的状态、进度与脱敏错误，不返回完整输入和结果快照 |
| `avda_get_work_context` | 读取作品上下文及相对根路径的媒体文件引用 |

## 使用 avda-skills 管理内置 Skills

`avda-skills` 将仓库内嵌的三个 Skill 安装到 Codex 或 Claude Code 的 Skills 目录。`install` 和 `uninstall` 命令默认只做预览，添加 `--apply` 后才会写入磁盘。

### 内置 Skills

- `avda-check-duplicates` 核对作品是否已存在于媒体库、Notion 或本地目录。
- `avda-handle-download-completion` 检查 aria2 下载完成后匹配的工作流与候选确认状态。
- `avda-troubleshoot-operation` 根据持久化的操作记录与工作流运行状态解释失败原因与安全恢复步骤。

### 安装与管理命令

1. 预览将要安装的目录（默认同时针对 `codex` 和 `claude-code` 的 `user` 作用域）：

```sh
./bin/avda-skills install
```

2. 确认路径无误后执行实际安装：

```sh
./bin/avda-skills install --apply
```

3. 只为特定智能体安装到指定项目目录：

```sh
./bin/avda-skills install --agent codex --scope project --project-dir /path/to/repo --apply
```

4. 查看当前安装状态：

```sh
./bin/avda-skills list
```

5. 卸载由 AVDA 管理的 Skill（同样需加 `--apply` 才会删除）：

```sh
./bin/avda-skills uninstall --name avda-check-duplicates --apply
```

如果目标目录已有人工修改或非 AVDA 管理的同名文件夹，安装和卸载会主动停止。添加 `--force` 可以把原目录备份到 `.avda-backups/` 后再替换或移除。对于 Claude Code 的 `user` 作用域，可通过 `CLAUDE_CONFIG_DIR` 覆盖默认的 `~/.claude` 目录。
