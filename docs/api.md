# HTTP API 参考

所有 API 路由挂载在 `/api/v1` 下（配置了 `AVDA_BASE_PATH` 时挂载在 `<base_path>/api/v1`）。当服务端配置了 `AVDA_ADMIN_TOKEN` 时，除静态资源外，接口请求需要携带 `Authorization: Bearer <token>` 请求头。

## 系统、设置与搜索

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/v1/health` | 返回服务存活状态 |
| `GET /api/v1/capabilities` | 返回当前后端启用能力与运行模式 |
| `GET /api/v1/workbench` | 获取工作台摘要数据 |
| `GET /api/v1/activity` | 读取作品操作事件列表 |
| `GET /api/v1/records` | 只读读取 Jellyfin 最近入库与 Notion 最近编辑 |
| `GET /api/v1/events` | 订阅服务端实时事件流（SSE） |
| `POST /api/v1/search` | 统一搜索多个选定来源 |
| `GET /api/v1/settings` | 读取运行时设置与媒体规则 |
| `PATCH /api/v1/settings` | 更新运行时设置与媒体规则 |
| `GET /api/v1/directories` | 读取导入目录与媒体库目录配置 |
| `PUT /api/v1/directories` | 更新导入目录与媒体库目录配置 |
| `GET /api/v1/integrations/config` | 读取脱敏后的外部集成配置 |
| `PUT /api/v1/integrations/config` | 保存并加密外部集成配置并热更新客户端 |
| `GET /api/v1/integrations/upstreams` | 获取受支持的元数据上游列表 |
| `POST /api/v1/integrations/check` | 只读检查各外部服务连接状态 |

## 数据库维护

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/v1/maintenance/database` | 读取数据库体积与维护状态 |
| `GET /api/v1/maintenance/database/cleanup-preview` | 预览可清理的历史记录范围 |
| `POST /api/v1/maintenance/database/cleanup` | 执行数据库历史记录清理 |
| `POST /api/v1/maintenance/database/compact` | 压缩整理 SQLite 数据库 |
| `GET /api/v1/maintenance/image-cache` | 读取持久化图片缓存状态 |
| `DELETE /api/v1/maintenance/image-cache` | 清空持久化图片缓存 |

## 单项操作、元数据与作品上下文

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/v1/metadata/adapters` | 列出已注册元数据适配器及配置状态 |
| `POST /api/v1/metadata/check` | 只读探测选定的元数据适配器 |
| `POST /api/v1/metadata/lookup` | 直接执行只读元数据查询 |
| `GET /api/v1/operations` | 列出操作账本记录 |
| `GET /api/v1/operations/{id}` | 查询单条操作详情 |
| `POST /api/v1/operations/{id}/cancel` | 中止运行中的操作 |
| `POST /api/v1/operations/{id}/retry` | 恢复失败或待确认的操作。单部重新刮削提交的恢复会创建新的预览。 |
| `POST /api/v1/operations/{id}/close-inbox` | 将操作从工作台收件箱关闭 |
| `POST /api/v1/operations/{id}/reopen-inbox` | 重新加入工作台收件箱 |
| `POST /api/v1/operations/metadata-lookup` | 创建持久化元数据查询操作 |
| `POST /api/v1/operations/folder-preview` | 生成只读文件夹整理 diff 计划 |
| `POST /api/v1/operations/library-rescrape-preview` | 对媒体库已整理作品目录生成 NFO、海报和横版图更新差异预览 |
| `POST /api/v1/operations/library-rescrape-batch-preview` | 对多个媒体库已整理作品目录（最多 500 部，并发 1-3）异步生成批量重新刮削预览，进度与明细通过 `GET /api/v1/operations/{id}` 的 `batch_items` 返回 |
| `POST /api/v1/operations/{id}/apply` | 提交已确认的文件整理、单部重新刮削或批量重新刮削计划（批量支持整批或显式选择成功项，幂等执行） |
| `POST /api/v1/operations/subtitle-download` | 下载选定中文字幕到视频同目录 |
| `POST /api/v1/operations/notion-upsert` | 创建或更新单条 Notion 记录 |
| `POST /api/v1/subtitles/search` | 按番号搜索 SubtitleCat 中文字幕候选 |
| `POST /api/v1/magnets/search` | 搜索磁力链接候选 |
| `POST /api/v1/nfo-preview` | 只读生成 NFO 文本预览 |
| `POST /api/v1/work-contexts/resolve` | 解析或创建作品上下文 |
| `GET /api/v1/work-contexts/{id}` | 读取作品上下文详情 |
| `GET /api/v1/work-contexts/{id}/operations` | 列出关联的操作记录 |
| `POST /api/v1/work-contexts/{id}/operations` | 关联操作到指定作品上下文 |
| `GET /api/v1/work-contexts/{id}/candidates` | 列出关联的工作流候选 |
| `GET /api/v1/work-contexts/{id}/references` | 列出相对根路径的关联文件引用 |
| `POST /api/v1/work-contexts/{id}/references` | 添加文件引用 |
| `DELETE /api/v1/work-contexts/{id}/references` | 移除文件引用 |
| `PATCH /api/v1/work-contexts/{id}/identity` | 更新作品上下文身份信息 |

### 单部重新刮削

`POST /api/v1/operations/library-rescrape-preview` 接收 `root: "library"`、库内相对 `target_path` 和作品 `number`。`adapters`、`metatube_upstream`、`overrides`、`work_context_id`、`include_nfo`、`include_poster` 和 `include_cover` 为可选字段。默认选择三个文件角色。预览返回 `202 {"operation": …}` 和 `Location`。通过 `GET /api/v1/operations/{id}` 查看结果中的 `version`、文件差异和 `metadata_result`，包括字段来源与候选差异。

提交前核对预览。向 `POST /api/v1/operations/{preview_id}/apply` 发送 `{"confirmed":true,"plan_version":"<version>"}`。通过提交操作的 `result.results` 检查每个 `nfo`、`poster`、`landscape` 结果的 `status`、`reason`、`kept_path` 和保存后的 `sha256`。

- `needs_review` 和 `partial_success` 表示部分文件已保存或内容无变化，部分文件失败。向 `POST /api/v1/operations/{apply_id}/retry` 发送空请求体。返回的新预览只选择回执中失败的角色。
- `failed` 和 `stale_plan` 表示目标已变化，或目录正在被其他重新刮削操作占用。向同一路径发送空请求体可按原选择重新预览当前文件。
- `failed` 和 `rescrape_apply_failed` 有失败文件回执时，同一路径可重新预览失败角色。其他提交失败会返回 `409 operation_not_retryable`。检查当前文件后发起新的单部预览。

恢复返回 `202 {"operation": …}` 和 `Location`，其中 `operation.kind` 为 `library.rescrape_preview`，`operation.retry_of` 指向原提交。查看新预览，然后提交新的版本确认。

单部预览和单部提交恢复支持可选 `Idempotency-Key` 请求头，最多 256 字节。预览请求参数或恢复提交编号相同时，重复使用同一键会返回已保存的操作。将同一键用于其他有效参数或其他操作时返回 `409 idempotency_conflict`。要生成新的预览，请改用新键或省略该请求头。

## 工作流与下载监控

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/v1/workflows` | 列出全部工作流 |
| `POST /api/v1/workflows` | 创建工作流 |
| `GET /api/v1/workflows/{id}` | 读取单个工作流配置 |
| `PUT /api/v1/workflows/{id}` | 更新工作流配置 |
| `DELETE /api/v1/workflows/{id}` | 删除工作流 |
| `POST /api/v1/workflows/{id}/scan` | 手动启动工作流扫描 |
| `POST /api/v1/workflows/aria2-complete` | 接收 aria2 下载完成钩子回调 |
| `GET /api/v1/workflows/{id}/runs` | 列出指定工作流的运行记录 |
| `GET /api/v1/workflow-runs` | 列出全部工作流的近期运行 |
| `GET /api/v1/workflows/{id}/runs/{runID}` | 读取单次运行详情 |
| `POST /api/v1/workflows/{id}/runs/{runID}/cancel` | 取消工作流运行 |
| `GET /api/v1/workflows/{id}/runs/{runID}/candidates` | 列出该次运行的全部候选 |
| `POST /api/v1/workflows/{id}/runs/{runID}/candidates/{candidateID}/confirm` | 确认候选进入下一步或执行提交 |
| `POST /api/v1/workflows/{id}/runs/{runID}/candidates/{candidateID}/repair` | 人工修订候选元数据或参数 |
| `POST /api/v1/workflows/{id}/runs/{runID}/candidates/{candidateID}/retry` | 重试候选当前步骤 |
| `POST /api/v1/workflows/{id}/runs/{runID}/candidates/{candidateID}/recover-operation` | 恢复关联操作状态 |
| `POST /api/v1/workflows/{id}/runs/{runID}/candidates/{candidateID}/javdb-removal/reconcile` | 只读核对不确定的 JavDB 清单移除状态 |
| `POST /api/v1/workflows/{id}/runs/{runID}/candidates/{candidateID}/regenerate-preview` | 重新生成候选文件整理计划 |
| `POST /api/v1/workflows/{id}/runs/{runID}/candidates/{candidateID}/subtitle-download` | 为工作流候选下载字幕 |
| `POST /api/v1/workflows/{id}/runs/{runID}/candidates/{candidateID}/close-inbox` | 关闭工作台中的候选提示 |
| `GET /api/v1/downloads` | 获取所有 aria2 实例的队列与速率快照 |
| `GET /api/v1/downloads/instances` | 列出已保存的 aria2 实例 |
| `PUT /api/v1/downloads/instances` | 更新 aria2 实例列表与加密 Token |

## 本地媒体浏览与演员目录审计

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/v1/media/directory` | 逐层浏览导入目录与媒体库目录 |
| `GET /api/v1/media/catalog` | 浏览本地媒体目录汇总 |
| `GET /api/v1/media/actor-works` | 查询指定演员在 JavDB 的作品与演员匹配结果 |
| `GET /api/v1/media/image` | 安全读取本地目录缩略图或原图 |
| `GET /api/v1/media/nfo` | 纯文本读取本地 NFO 文件 |
| `GET /api/v1/media/strm` | 只读读取本地 STRM 文件内容 |
| `POST /api/v1/media/image-preview` | 从服务端代理读取并校验外部图片预览 |
| `GET /api/v1/directory-audits` | 列出演员目录审计任务 |
| `POST /api/v1/directory-audits` | 创建演员目录审计任务 |
| `GET /api/v1/directory-audits/{id}` | 读取审计任务详情 |
| `POST /api/v1/directory-audits/{id}/cancel` | 取消审计任务 |
| `POST /api/v1/directory-audits/{id}/groups` | 新建或合并审计分组 |
| `PUT /api/v1/directory-audits/{id}/groups/{groupID}` | 修改审计分组目标名称 |
| `POST /api/v1/directory-audits/{id}/groups/{groupID}/apply` | 应用审计分组整理 |

`GET /api/v1/media/actor-works` 的 `resolution` 区分 `exact_match`、`configured_alias` 和 `provider_single_match`。旧缓存可省略该字段。`status: "stale"` 表示返回过去的作品列表，此时 `resolution` 描述本次刷新遇到的问题。无缓存时通过 `error.code` 区分 `javdb_actor_ambiguous`、`javdb_actor_not_found`、`javdb_actor_lookup_unavailable` 和 `javdb_actor_works_unavailable`。

## 外部服务、发行订阅与 JavDB

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/v1/integrations/media-server/libraries` | 列出媒体服务器资料库（兼容别名 `jellyfin/libraries`） |
| `GET /api/v1/integrations/media-server/libraries/{id}/items` | 列出资料库条目（兼容别名 `jellyfin/libraries/{id}/items`） |
| `GET /api/v1/integrations/media-server/items/{id}/image` | 代理获取媒体服务器封面（兼容别名 `jellyfin/items/{id}/image`） |
| `GET /api/v1/integrations/media-server/items/{id}/link` | 获取媒体服务器条目的网页跳转地址（兼容别名 `jellyfin/items/{id}/link`） |
| `GET /api/v1/integrations/notion/schema` | 读取当前 Notion 数据库字段结构 |
| `PATCH /api/v1/integrations/notion/config` | 更新 Notion 数据库偏好配置 |
| `POST /api/v1/integrations/notion/databases` | 在选定父页面下创建兼容的 Notion 数据库 |
| `POST /api/v1/integrations/notion/data-source` | 绑定现有 Notion data source |
| `GET /api/v1/integrations/notion/search` | 搜索可用的 Notion 页面与数据源 |
| `GET /api/v1/integrations/javdb` | 获取 JavDB 会话状态分类 |
| `DELETE /api/v1/integrations/javdb` | 清除已保存的 JavDB 会话 |
| `POST /api/v1/integrations/javdb/cookie` | 导入并校验 JavDB Cookie |
| `POST /api/v1/integrations/javdb/check` | 重新校验 JavDB 登录态 |
| `GET /api/v1/integrations/javdb/browser` | 读取专用浏览器登录会话状态 |
| `POST /api/v1/integrations/javdb/browser/start` | 启动专用浏览器登录页 |
| `GET /api/v1/integrations/javdb/browser/screenshot` | 获取专用浏览器当前截图 |
| `POST /api/v1/integrations/javdb/browser/input` | 向专用浏览器转发鼠标与键盘输入 |
| `POST /api/v1/integrations/javdb/browser/complete` | 校验并保存专用浏览器登录态 |
| `POST /api/v1/integrations/javdb/browser/cancel` | 取消专用浏览器登录会话 |
| `GET /api/v1/integrations/javdb/lists` | 读取用户的 JavDB 私人清单列表 |
| `POST /api/v1/integrations/javdb/video-lists` | 按详情 URL 只读查询作品所在清单状态 |
| `POST /api/v1/integrations/javdb/preview-url` | 解析 JavDB 预告片播放令牌 |
| `GET /api/v1/integrations/javdb/preview-stream/{token}` | 代理 JavDB 预告片播放列表 |
| `GET /api/v1/integrations/javdb/preview-stream/{token}/resource/{resource}` | 代理 JavDB 预告片分段资源 |
| `GET /api/v1/integrations/collections/providers` | 列出支持的收藏导入来源 |
| `GET /api/v1/integrations/collections/{provider}` | 读取指定来源的收藏列表 |
| `POST /api/v1/integrations/collections/{provider}/import` | 导入外部收藏项 |
| `GET /api/v1/release/subscriptions` | 列出发行订阅规则 |
| `POST /api/v1/release/subscriptions` | 创建发行订阅规则 |
| `PUT /api/v1/release/subscriptions/{id}` | 更新发行订阅规则 |
| `DELETE /api/v1/release/subscriptions/{id}` | 删除发行订阅规则 |
| `POST /api/v1/release/subscriptions/{id}/scan` | 手动扫描指定订阅 |
| `GET /api/v1/release/items` | 列出已抓取的发行条目 |
| `POST /api/v1/release/items/add` | 手动添加作品到目标位置 |
| `POST /api/v1/release/items/batch` | 批量更新发行条目状态 |
| `PATCH /api/v1/release/items/{id}` | 更新单条发行条目状态 |
| `POST /api/v1/release/items/{id}/lists/{listID}` | 将发行条目加入本地发行清单 |
| `DELETE /api/v1/release/items/{id}/lists/{listID}` | 将发行条目移出本地发行清单 |
| `POST /api/v1/release/items/{id}/javdb-add` | 将发行条目加入 JavDB 列表 |
| `POST /api/v1/release/items/{id}/javlibrary-want` | 将发行条目加入 JavLibrary 想看列表 |
| `GET /api/v1/release/lists` | 列出本地发行清单 |
| `POST /api/v1/release/lists` | 创建本地发行清单 |
| `PUT /api/v1/release/lists/{id}` | 更新本地发行清单 |
| `DELETE /api/v1/release/lists/{id}` | 删除本地发行清单 |
| `POST /api/v1/release/preview-url` | 解析发行条目预告片播放令牌 |
| `GET /api/v1/release/preview-stream/{token}` | 代理发行条目预告片播放列表 |
| `GET /api/v1/release/preview-stream/{token}/resource/{resource}` | 代理发行条目预告片分段资源 |
