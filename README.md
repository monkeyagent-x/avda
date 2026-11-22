# AVDA

智能体工具接入（MCP + Skills）：提供只读 MCP companion、首批 Skills 和预览式安装器，详见 [智能体与 MCP 集成指南](docs/local/agent-integration.md)。

个人媒体下载后整理与同步 Web 应用。当前支持原子操作记录、R18.dev 直连与 MetaTube 元数据查询、来源差异与人工锁定修订、源目录到媒体库目录的只读整理 diff、人工确认或工作流自动移动、受限远端图片下载、aria2 多实例进度、SubtitleCat 中文字幕搜索与同目录下载，以及 Jellyfin/Notion 最近记录的读取与展示；另支持用户配置工作流、定时扫描、持久运行记录和逐候选逐步骤确认。旧固定任务页、运行器和 API 已退役。每个写入行为由明确的操作或工作流步骤触发；整理会按预览中选择的跳过/覆盖策略合并目标目录，保留未列出的目标内容，并只清理成功移动的来源文件。JavDB 支持 Cookie 登录态验证、只读清单查询，以及工作流中的精确清单移除步骤。

前端采用 React/TypeScript、Tailwind CSS、Base UI、Sonner 和 Framer Motion；后端为 Go + SQLite。复用交互组件位于 `web/src/ui.tsx`，手动操作使用 toast 反馈，持久操作错误仍保留在页面。动效遵循减少动态效果偏好。

## 本地运行

需要 Go 1.26+、Node.js 22.12+（或受支持的更新版本）、npm。

```sh
make build
./bin/avda
```

打开 `http://127.0.0.1:8787/`。默认 SQLite 位于 `data/avda.db`，关闭页面不影响操作或工作流运行记录。开发时可分别运行 `make dev` 与 `cd web && npm run dev`，前端端口 5173 代理后端 8787。不先构建前端直接启动 Go 时，首页会提示构建，API 仍可使用。

工作台提供单项作品处理入口和少量最近活动摘要；作品操作页管理元数据查询、整理预览和字幕下载。流程任务页选择工作流、启动扫描并处理候选；流程编排独立维护处理步骤与扫描规则。左侧“设置”“Notion 集成”“流程编排”是同级入口；Notion 尚未配置时隐藏该入口。完整最近活动在“工作 → 最近活动”中按作品处理、流程任务、Jellyfin 和 Notion 分类查看。

“流程编排”页可把元数据查询、文件整理预览/提交、Jellyfin 精确路径通知与入库核对、Notion 写入、JavDB 指定清单移除按顺序组合；每一步可设为自动执行或等待人工确认，并可手动扫描、按间隔扫描或接收 aria2 完成事件。任务列表按工作流筛选，打开某个运行只显示该次运行的候选与操作。文件计划可选择同目录字幕、NFO 和封面，并在源目录与目标目录 diff 中逐项列出归属和目标路径；已有目标文件可逐次选择跳过或覆盖，跳过项继续留在来源目录。计划会列出预计下载的横图、海报和剧照/背板图片；默认命名为 `<ID>-landscape`、`<ID>-poster` 和 `<ID>-backdrop`，图片扩展名根据实际格式确定。NFO 默认按标准化番号命名，例如 `MIDA-686.nfo`。元数据步骤可设为必须取得资料、无结果时按番号继续或跳过查询；来源冲突、限流和超时仍需人工核对。重复 aria2 回调按实例、GID 和工作流去重；AVDA 会再次核对下载完成状态、文件大小和稳定窗口后才创建候选。运行、候选、当前步骤和操作记录都保存在 SQLite；不确定的 JavDB 移除结果必须先核对指定清单状态，只有仍勾选且用户明确授权时才会重试。

aria2 已完成任务也可从“下载进度”页手动送入启用的整理工作流。自动事件可由 aria2 调用 `scripts/aria2-completion-hook.sh`：在 aria2 服务环境中设置 `AVDA_WORKFLOW_COMPLETION_URL`、`AVDA_ARIA2_INSTANCE_ID`，如配置了 `AVDA_ADMIN_TOKEN` 也为脚本提供同一令牌，然后以 `aria2c --on-download-complete=/path/to/aria2-completion-hook.sh` 配置完成钩子。脚本只发送实例编号和 GID；AVDA 再通过已保存的实例向 aria2 查询，不信任回调传入的文件路径。工作流页会显示完整回调地址和 JSON 字段。AVDA 与 aria2 必须对下载文件使用相同的本机路径或容器挂载路径；远程回调应通过 HTTPS 或受信任的内网通道访问。

设置页的“检查服务连接”会只读探测 R18.dev/MetaTube，并分别读取 Jellyfin 与 Notion 的一条近期记录来确认读取权限；API 只向浏览器返回连接状态、检查时间和脱敏错误，不返回用于检查的媒体记录。该检查不验证写权限或文件路径映射。首次启动可由环境变量提供连接默认值；页面保存的服务凭据会加密写入 SQLite 并立即生效。

“单项处理”页可按番号搜索 SubtitleCat 上已有的简体、繁体或未标注地区的中文 SRT，选择候选后保存为视频同目录的 `.zh-CN.srt`、`.zh-TW.srt` 或 `.zh.srt`。下载操作保存在操作历史，失败可手动重试；同名同内容视为已完成，同名不同内容则拒绝覆盖。执行下载时需选定导入或媒体库中的视频路径；每次下载都是明确的写入操作。搜索会按完整番号筛选候选，下载时再次核对候选番号，仅接受来源页现有的中文 SRT，不调用机器翻译。SubtitleCat 没有供本功能依赖的稳定公开 API，当前集成解析其网页；页面结构变化时可能需要更新解析器。来源字幕质量不一，可能包含机翻，下载前可从候选链接查看来源页。新下载的外挂字幕也可被文件整理预览按现有保守规则关联到对应视频。接口为 `POST /api/v1/subtitles/search` 与 `POST /api/v1/operations/subtitle-download`。

## 配置与元数据预览

- `AVDA_ADDR`：默认 `127.0.0.1:8787`；绑定其他接口必须设置管理令牌。
- `AVDA_DB_PATH`：默认 `data/avda.db`，同一数据库只允许一个实例运行。
- `AVDA_ADMIN_TOKEN`：设置后 API 要求 Bearer 令牌，页面提供连接输入；令牌只保存在当前标签页会话，不放入 URL。默认 loopback-only 部署可不设令牌，写操作由同源校验保护；监听非 loopback 地址时启动必须配置令牌。
- `AVDA_TRUSTED_PROXY_CIDRS`：可选的可信反向代理网段。只有来自这些网段、并带有 `X-Forwarded-Proto: https` 的请求才会被视为经 HTTPS 访问，用于安全地经 Nginx Proxy Manager 导入 JavDB Cookie 或保存 aria2 Token。
- `AVDA_ALLOW_HTTP_BROWSER_CONTROL` 与 `AVDA_HTTP_BROWSER_CONTROL_CIDRS`：显式允许指定来源通过明文 HTTP 操控专用 JavDB 浏览器。CIDR 只匹配实际 TCP 客户端地址；Cookie 导入和 aria2 Token 保存仍要求 HTTPS 或 localhost。读取 JavDB 私人清单不要求 HTTPS。HTTP 会暴露管理令牌、浏览器画面和输入内容，只应在可信局域网使用。
- `AVDA_JAVDB_BROWSER_MODE`：专用登录浏览器，`system` 使用本机 Chromium，`docker` 附着到已运行的调试端口。留空时，设置了 `AVDA_JAVDB_BROWSER_URL` 就用 Docker，否则用本机 Chromium。`AVDA_JAVDB_BROWSER_URL` 默认 `http://127.0.0.1:9222`。这个选择只影响登录用的浏览器；导入 Cookie 后的 JavDB 请求走普通 HTTP，不经过 Chrome，并且不发送 `cf_clearance`。
- `AVDA_JAVDB_KEY_FILE`：可选的 Base64 密钥文件路径，内容必须是 32 字节随机密钥。未设置时，AVDA 在数据库旁以 `0600` 权限自动生成独立密钥；Cookie 密文保存在 SQLite，密钥与数据库都需要备份。密钥丢失后无法恢复已存 Cookie。
- `AVDA_ARIA2_KEY_FILE`：可选的 Base64 密钥文件路径，用于 AES-256-GCM 加密 aria2 RPC Token。未设置时会在数据库旁自动生成独立密钥；密钥缺失或不匹配时，Token 不会降级为明文或回传给浏览器。
- 文件整理、字幕下载和外部服务写入由用户显式选择的操作或工作流步骤触发；服务启动环境不再设置全局写入许可开关。文件权限、导入目录和媒体库目录仍可在设置页调整，并即时用于后续操作。
- `AVDA_FILE_MODE`、`AVDA_DIRECTORY_MODE`：首次初始化文件和目录权限时使用，默认 `0644` / `0755`。设置页可即时修改权限，并可指定可选文件 UID/GID；留空保持 AVDA 服务用户。
- `AVDA_IMPORT_ROOT`、`AVDA_LIBRARY_ROOT`：首次初始化时使用的现有绝对目录。设置页可编辑并即时保存导入目录和媒体库目录；工作流扫描和作品操作会使用这些目录。不填源路径时允许仅查询元数据。
- `AVDA_METATUBE_URL/TOKEN`：MetaTube 服务的初始连接配置；设置页可保存和切换服务连接，保存后立即对新查询生效。MetaTube 的单一上游或“搜索全部上游”在各工作流的元数据步骤中单独选择。R18.dev 由 AVDA 直接查询，无需另配服务地址。
- `AVDA_JELLYFIN_URL`、`AVDA_JELLYFIN_API_KEY`、`AVDA_JELLYFIN_USER_ID`：Jellyfin 最近入库读取和可选同步配置。URL 与 API key 均设置后才会连接；User ID 可省略，不影响路径通知或精确路径核对。
- `AVDA_NOTION_TOKEN`：Notion 集成 Token。首次选择数据库时可只配置 Token；在 AVDA 中显式创建数据库或选择现有 data source 后，ID 会写入本地 SQLite 设置。也可直接配置 `AVDA_NOTION_DATA_SOURCE_ID`。Notion 集成必须被分享给对应页面/数据库，并拥有读取权限；单条记录录入/更新和创建数据库还需要相应写入权限。`AVDA_NOTION_API_VERSION` 可选；留空使用应用内置默认版本。

Go 程序启动时读取环境变量作为首次初始化配置，不自动加载 `.env`。左侧“设置”和“Notion 集成”是独立同级入口；Notion 集成页按「记录管理」和「数据库与结构」分区，支持按番号或标题查询、单条录入/更新、检查 schema、选择现有 data source 或创建兼容数据库。Notion 未配置时，左侧不显示该入口；仍可从设置中的集成区完成首次配置。Jellyfin、MetaTube、JavLibrary 和媒体规则在设置中管理。服务凭据加密保存到本地 SQLite，并热切换运行中的客户端；文件权限、目录、输出模板、词语替换和类型筛选保存后立即生效，不需要重启服务。每条写入由用户选择的操作或工作流步骤驱动；媒体规则保存在操作输入快照和工作流定义/运行记录中。首次启动未指定密钥文件时，AVDA 会在数据库旁自动创建权限为 `0600` 的独立密钥，请将密钥文件与数据库一起备份。R18.dev 作为直连刮削器，不经过 Javinizer Go。设置页“检查服务连接”通过 `POST /api/v1/metadata/check` 和 `POST /api/v1/integrations/check` 发起只读检查；后者只返回状态、检查时间和脱敏错误，不把检查用的记录内容返回给浏览器。Jellyfin 最近记录使用只读 `/Items/Latest`；Notion 最近记录按最后编辑时间倒序读取。Jellyfin 仅收到已确认视频完整路径的扫描通知，并用完全相同的路径在限定次数/时间内核对是否入库。Notion 写入只修改请求中明确提供的 AVDA 字段，不清空其他用户维护内容。服务端只读近期记录接口为 `GET /api/v1/records`；“工作 → 最近活动”整合作品操作事件、工作流运行、Jellyfin 最近入库和 Notion 最近编辑。

统一搜索通过独立页面或 `POST /api/v1/search` 使用，输入 `{ "query": "番号或标题", "sources": ["javdb", "jellyfin", "notion"] }`。来源可单独勾选；查询并行发起并逐来源返回结果、状态、耗时、最后读取时间和错误，不写入操作账本。JavDB 沿用已登录 Cookie 或专用浏览器会话，只返回清理后的候选、详情链接和受信任域名封面；Jellyfin 只返回媒体名、类型、年份和文件名，不返回媒体库绝对路径；Notion 结果可直接打开对应页面。本地目录是可选来源，只搜索设置页配置的导入目录和媒体库目录，结果只返回根内相对路径；每次最多扫描 50,000 个目录项并返回 25 条视频结果。默认搜索不勾选本地目录。

### STRM 与 Emby

- AVDA 可以扫描、搜索、索引和整理只有 `.strm` 的作品目录。需要同时处理同目录字幕和配套文件时，在「设置 → 媒体与规则」启用配套文件关联。整理保留 STRM 的原始字节。同一目录里同名的 `.strm` 和实体视频会阻止整理，处理前需确认保留哪一个主媒体文件。
- 把 P115StrmHelper 生成的新增 STRM 放到 AVDA 导入目录，例如 `/mnt/data/avda-import/adult`，再整理到 Emby 读取的 `/mnt/data/media-index/adult`。两个根目录必须独立。Emby 媒体库使用本地 NFO 和图片，关闭在线刮削器。已在正式库里的 STRM 可直接搜索和浏览。
- 在「设置 → 服务与账号 → 媒体服务器」可添加多台 Jellyfin 或 Emby，并分别填写显示名称、地址、API Key 和路径映射。升级时会保留旧连接及其凭据。停用实例会立即将其移出媒体库浏览、搜索、连接检查和入库刷新，重新启用可继续使用已保存的配置。
- 跨容器挂载时，填写同一目录在 AVDA 和媒体服务器中的绝对路径，例如 `/mnt/data/media-index/adult` 和 `/media/adult`。已配置映射的实例只接收其 AVDA 路径前缀内文件的刷新。两端路径相同时可留空，使用原始路径刷新。
- 在文件整理提交之后添加「刷新媒体服务器」步骤。AVDA 向每台适用的已启用实例通知文件路径并分别核对入库。Emby 尚未索引该文件时，AVDA 会刷新已知的作品目录或所属媒体库，并等待索引结果。
- 云端局部补录由 MoviePilot 的 P115StrmHelper 执行。使用已配置的插件鉴权向 `POST /api/v1/plugin/P115StrmHelper/api_strm_sync_create_by_path` 提交单个作品目录。`local_path` 是 MoviePilot 容器内的路径，应与 AVDA 导入目录指向同一个挂载。115 归档、索引生成与播放跳转都由外部服务处理。[P115StrmHelper 请求结构](https://github.com/DDSRem-Dev/MoviePilot-Plugins/blob/main/plugins.v2/p115strmhelper/schemas/strm_api.py)

```json
{
  "data": [{"pan_media_path": "/PORN/演员名/ABP-123", "local_path": "/mnt/data/avda-import/adult/ABP-123"}],
  "scrape_metadata": false,
  "media_server_refresh": false,
  "auto_download_mediainfo": false
}
```

“下载进度”页可配置最多 16 个 aria2 JSON-RPC 实例，分别显示连接状态、活动/等待/已停止任务、文件名、进度、速度和基于当前速度估算的剩余时间。AVDA 以只读批量 RPC 获取 `getGlobalStat`、`tellActive`、`tellWaiting`、`tellStopped`；页面每 10 秒刷新，也可手动刷新。实例 URL 不接受用户信息、query 或非标准路径，HTTP 重定向会被拒绝；RPC Token 不回传，只在服务端用 AES-256-GCM 加密保存。保存 Token 必须使用 HTTPS，或在运行 AVDA 的服务器本机通过 localhost 访问。无 Token 的实例不要求密钥文件；Token 加密密钥会在首次启动时自动创建；也可用 `AVDA_ARIA2_KEY_FILE` 指定自管密钥。Docker 部署可叠加 `deploy/compose.aria2.yaml`，将宿主机密钥路径写入 `AVDA_ARIA2_KEY_HOST`。例如：

```sh
umask 077
openssl rand -base64 32 > /path/to/avda-aria2.key
```

随后在 AVDA 下载页填写实例可达的 JSON-RPC URL（例如 `http://192.168.1.10:6800/jsonrpc`）及启用 aria2 RPC 配置时设定的 Token。aria2 原生 HTTP RPC 会明文传输 Token；跨公网访问应经 HTTPS 反向代理或 VPN，不要将带 Token 的 RPC 暴露到公网。页面只读监控 aria2 队列，不会添加、暂停或删除下载任务；已完成的下载可提交到开启了 aria2 完成触发的工作流。AVDA 会重新向 aria2 核对完成状态和文件路径，并等待文件大小稳定后再处理。

JavDB 登录支持 Cookie 导入，以及使用独立 Chromium profile 的 exclusive-browser 模式。Cookie 导入可粘贴原始 Cookie 或浏览器复制的 cURL 请求；AVDA 只执行安全解析，不会执行粘贴的命令。导入会对 JavDB profile 页面进行一次只读检查，只有判断为已登录才替换当前会话。导入的 Cookie 使用 AES-256-GCM 加密后保存在 SQLite，重启后会解密到内存并重新检查登录态；首次启动未指定 `AVDA_JAVDB_KEY_FILE` 时，AVDA 会在数据库旁自动创建独立密钥。密钥缺失或不匹配时不会尝试明文降级；密钥文件与数据库都需要备份。

Exclusive-browser 模式使用 AVDA 专属的持久 Chromium profile，浏览器 Cookie 和会话状态保存在 `AVDA_JAVDB_PROFILE_DIR` 指定的目录中。它不是 Cookie vault：profile 文件不会由 `AVDA_JAVDB_KEY_FILE` 做 AES-256-GCM 加密。原生运行时应将目录仅授予 AVDA 运行账户（建议权限 `0700`）；Docker 覆盖配置会以 UID/GID `1000:1000` 创建权限为 `0700` 的 profile 目录并挂载独立命名卷。profile 和其备份都应按登录凭证保护，使用权限受限或加密的存储；不要复用桌面浏览器 profile，也不要与其他进程共享该目录。清除/删除 profile 卷会丢失此模式的登录状态。

清单只读查询 API 为 `POST /api/v1/integrations/javdb/video-lists`：提交精确 JavDB 详情 URL（`https://javdb.com/v/{id}`），只读返回该作品各清单的 ID、名称和勾选状态。用户清单列表为 `GET /api/v1/integrations/javdb/lists`。这两项读取可以在 HTTP 下进行。

工作流步骤可选执行 JavDB 清单移除，使用 `javdb_removal: { "video_url", "list_id", "identity_confirmed": true }`。AVDA 只从详情链接 `/v/{opaque_id}` 提取 JavDB 内部作品 ID；不会用番号、元数据来源 ID 或标题推断。清单移除先按该 ID 读取精确清单状态；仅当目标清单当前勾选时才读取 CSRF 并发送一次移除 POST，随后用同一作品 ID 和清单 ID 读回核实。读回确认已移除时记录 `removed`；发送前已不在清单时记录 `already_absent`。发送结果不确定，或服务在移除步骤运行期间重启时，工作流候选会标记为需核对；工作流恢复会先只读核对指定清单，只有仍勾选时才允许用户明确确认重试。无法得到可靠读回时不发送移除请求。JavDB 移除与 exclusive-browser 会话适配已通过 fake transport/API 自动化测试；尚未进行真实 JavDB 登录、CAPTCHA 交互、真实清单查询或清单变更。其他 API 为 `GET/DELETE /api/v1/integrations/javdb`、`POST /api/v1/integrations/javdb/cookie` 和 `POST /api/v1/integrations/javdb/check`。登录状态接口只返回状态分类，不返回 Cookie 或 profile 页面内容；清单查询只返回清单 ID、名称及勾选状态。

## 操作、工作流与最近活动

`GET /api/v1/metadata/adapters` 返回元数据来源状态。单项元数据查询通过 `POST /api/v1/operations/metadata-lookup` 创建操作记录，例如：

```json
{"number":"IPX-535","adapters":["metatube","r18dev"]}
```

文件整理先调用 `POST /api/v1/operations/folder-preview` 生成只读源目录到目标目录 diff，再通过 `POST /api/v1/operations/{id}/apply` 提交明确确认的计划版本；预览会显示源、目标绝对目录和逐项目标路径；已有目标目录按文件合并，跳过项保留来源，覆盖项使用本次选择的策略。成功写入任务回执后，AVDA 只清理实际移动的来源文件。字幕查询和下载分别使用 `POST /api/v1/subtitles/search` 与 `POST /api/v1/operations/subtitle-download`。操作状态与结果保存在操作账本，可通过 `GET /api/v1/operations` 和 `GET /api/v1/operations/{id}` 读取。

工作流由 `POST /api/v1/workflows` 创建，使用 `PUT /api/v1/workflows/{id}` 修改、`DELETE /api/v1/workflows/{id}` 停用。通过 `POST /api/v1/workflows/{id}/scan` 启动扫描；运行与候选可从 `/api/v1/workflows/{id}/runs` 和 `/api/v1/workflows/{id}/runs/{runID}/candidates` 查询。候选的确认、修订、重试与恢复操作都绑定具体工作流运行。JavDB 清单移除的不确定结果使用 `POST /api/v1/workflows/{workflowID}/runs/{runID}/candidates/{candidateID}/javdb-removal/reconcile` 只读核对；只有仍勾选时才允许用户明确确认重试。

“工作 → 最近活动”按作品处理、流程任务、Jellyfin 和 Notion 标签查看近期变化。`GET /api/v1/activity` 提供作品操作事件，`GET /api/v1/records` 只读获取 Jellyfin 最近入库和 Notion 最近编辑，工作流运行来自对应的 runs 接口。工作台只显示少量活动摘要并可跳转查看完整汇总。

旧固定任务页、后台运行器以及 `/api/v1/tasks` 和 `/api/v1/overview` 路由已删除，不提供旧记录迁移或 API 兼容。服务启动时直接删除旧 `tasks`、`task_steps`、`task_events` 表；作品操作、工作流运行与候选记录使用当前数据模型。

## 验证

本轮重构改动完成后将统一进行构建、测试与工作流验收；旧固定任务 smoke 和测试已移除，不再作为当前产品入口的验证标准。



```sh
make build
go test ./...
npm run test:unit --prefix web
python3 scripts/smoke_workflow.py
```

## 原生 Systemd 部署

原生运行模式可与 Docker 版并存：使用独立的 `/opt/avda-native` 程序、SQLite 数据库和 Chromium profile，监听 `:8789`，不经过 Nginx Proxy Manager，也不需要运行时 Node/npm。

快速部署可在本机运行 `scripts/deploy-avda-native.sh`（支持通过 `AVDA_DEPLOY_TARGET` 指定目标主机，或在本地配置 `docs/local/deploy.env`）。脚本会构建前端、更新 Go 内嵌资源、构建 Linux amd64 二进制，上传到目标主机，创建 SQLite 在线快照并备份旧程序，然后重启 systemd 服务并进行页面检查。新程序启动或页面检查失败时会自动恢复旧程序；SQLite 快照保存在服务器数据目录。可用 `AVDA_DEPLOY_TARGET` 和 `AVDA_HEALTH_URL` 覆盖默认 SSH 目标和检查地址。服务配置模板见 `deploy/avda-native.service`，默认以 UID/GID `1000:1000` 运行。直接 HTTP 仅允许指定可信 CIDR（如 `AVDA_HTTP_BROWSER_CONTROL_CIDRS=192.168.1.0/24`）使用专用浏览器控制；Cookie 导入另外需要显式设置 `AVDA_ALLOW_HTTP_COOKIE_IMPORT=true`。具体局域网验收实例配置详见 [部署架构与环境运维指南](docs/local/deployment-and-environment.md)。

## Docker

`deploy/compose.yaml` 提供隔离部署骨架，只挂载任务数据卷。复制 `.env.example` 为 `.env` 并设置管理令牌后运行：

```sh
docker compose --env-file .env -f deploy/compose.yaml up --build -d
```

如需在容器中读取隔离样本，另设 `.env` 中的 `AVDA_IMPORT_DIR`、`AVDA_LIBRARY_DIR` 为现有宿主目录，并添加只读挂载覆盖文件：

```sh
docker compose --env-file .env -f deploy/compose.yaml -f deploy/compose.preview.yaml up --build -d
```

AVDA 自身只提供 HTTP，不配置或挂载 TLS 证书。如需通过反向代理（例如 Nginx Proxy Manager）访问，可配置自定义子路径（如 `/avda/`），经专用 Docker 网络转发到 AVDA，根路径继续由其他服务处理。反代服务器若为其他域名提供 HTTPS，由反代单独终止 TLS。

```sh
docker network create --driver bridge --subnet 172.29.10.0/29 avda-proxy
docker network connect avda-proxy nginx
docker compose --env-file .env -f deploy/compose.yaml -f deploy/compose.chromium.yaml -f deploy/compose.javdb.yaml -f deploy/compose.proxy.yaml up --build -d
```

在反向代理（如 NPM）中添加 Custom Location：`/avda/`，Scheme `http`，Forward Hostname `avda`，Forward Port `8787`。代理覆盖层用 `/avda/` 构建前端资源，并设置 `AVDA_BASE_PATH=/avda`；宿主机管理端口仍只绑定 `127.0.0.1:8787`。`avda-proxy` 网段只连接反代与 AVDA，若更换网段需同步修改可信 CIDR；反代重建容器后需重新连接该外部网络。

当前局域网入口使用 HTTP。代理覆盖层仅对来自专用受信任反代网络的 JavDB 专用浏览器启动、画面、输入和登录检查开放 HTTP 控制（需要管理令牌）；管理令牌、画面和输入会在局域网明文传输，只应在受信任网络使用。Cookie 导入和 aria2 Token 保存要求 HTTPS 或 localhost；JavDB 私人清单读取允许 HTTP。可通过 SSH 隧道在客户端机器安全访问：`ssh -N -L 8788:127.0.0.1:8787 <user>@<host>`，再打开 `http://127.0.0.1:8788/avda/`。具体局域网反代与主机拓扑详见 [部署架构与环境运维指南](docs/local/deployment-and-environment.md)。

要启用持久化的 JavDB Cookie，另外设置 `.env` 中 `AVDA_JAVDB_KEY_HOST`，指向包含 Base64 32 字节随机密钥的宿主机文件，再叠加 `deploy/compose.javdb.yaml`。例如先用 `umask 077` 和 `openssl rand -base64 32` 生成文件。密钥文件不放入 AVDA 数据库卷；丢失后密文不可恢复。

要在 Docker 中加密保存 aria2 RPC Token，设置 `.env` 中 `AVDA_ARIA2_KEY_HOST` 并叠加 `deploy/compose.aria2.yaml`。密钥文件同样应与 SQLite 分开备份；丢失后已保存的 Token 无法解密。配置 JavDB 与 aria2 两种密钥时，可以同时叠加 `compose.javdb.yaml` 和 `compose.aria2.yaml`。

要为 exclusive-browser 模式构建带 Chromium 的镜像并持久保存专属 profile，先在运行 Docker daemon 的服务器上安装项目提供的 seccomp profile，再叠加 `deploy/compose.chromium.yaml`：

```sh
install -o root -g root -m 0644 deploy/seccomp.chromium.json /etc/docker/avda-chromium-seccomp.json
```

```sh
docker compose --env-file .env -f deploy/compose.yaml -f deploy/compose.chromium.yaml up --build -d
```

JavDB Cookie 加密密钥使用宿主机文件挂载给非 root 容器。由于 Compose 的 file 类型 secret 以 bind mount 实现，`uid`/`gid`/`mode` 配置不会改写源文件权限；基础 Compose 会把 `.env` 中 `AVDA_SECRET_GID`（默认 `43500`）加入 AVDA 的补充组。建议将密钥文件设为 `root:${AVDA_SECRET_GID}` 所有、权限 `0440`。需要时可在 `.env` 中设置本机未占用的专用组 ID。

该 seccomp profile 基于 Moby 默认 allowlist，只增加 Chromium sandbox 所需的 namespace `clone`、`unshare` 和 `chroot` 调用规则；其余默认限制保留。升级 Docker Engine 后应先对比并更新 profile。覆盖层通过 `AVDA_WITH_CHROMIUM=true` 显式安装 Alpine Chromium，将 `AVDA_JAVDB_PROFILE_DIR` 设为 `/data/javdb-chromium-profile`，并挂载独立的 `javdb_chromium_profile` 命名卷。容器仍以非 root 的 `1000:1000` 用户运行，profile 目录模式为 `0700`；基础镜像不安装 Chromium。覆盖层把 XDG 配置和缓存目录放到 `/tmp`（临时文件系统），并保留基础 Compose 的只读根文件系统、`cap_drop: ALL` 和 `no-new-privileges` 设置，不添加 `--no-sandbox`。JavDB profile 卷包含登录 Cookie，应限制 Docker 主机和备份访问；它不受 Cookie vault 的 AES 密钥保护。执行 Compose up 后会启动 AVDA；服务启动本身不会访问 JavDB，只有用户在设置页主动启动专用浏览器时才会打开登录页面。

当前基础 Compose 提供 AVDA 服务与应用数据卷；按需叠加只读媒体预览、JavDB、aria2、Chromium 或代理配置。媒体整理能力由具体操作和工作流步骤触发，不再使用全局归档许可开关。默认仅发布到宿主回环地址。

## 文档

- [设计规范](DESIGN.md)：视觉基线、调色盘、排版与交互准则。
- [核心架构与领域模型](docs/local/architecture.md)：系统边界、数据模型（`work_contexts`/`workflow_runs`/`operations`）与六大原子能力。
- [部署架构与环境运维指南](docs/local/deployment-and-environment.md)：服务器拓扑、存储挂载、Docker / systemd 原生部署与安全凭据管理。
- [智能体与 MCP 集成指南](docs/local/agent-integration.md)：`avda-mcp` 协议工具、`avda-skills` 安装管理与智能体配置。
- [本地文档索引](docs/local/README.md)：`docs/local` 完整文档目录。
