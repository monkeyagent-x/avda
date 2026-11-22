---
name: AVDA 媒体索引与整理台
description: 以真实作品身份和来源证据组织个人媒体检索、核对与安全整理。
colors:
  primary: "#A34F68"
  primary-deep: "#7D3B50"
  brand-soft: "#FFF5F7"
  neutral-bg: "#FAFAF8"
  surface: "#FFFFFF"
  surface-muted: "#F2F0ED"
  ink: "#37352F"
  ink-muted: "#625E58"
  line: "#D4D4CF"
  success: "#4E5C4B"
  warning: "#78591B"
  error: "#943E2D"
typography:
  display:
    fontFamily: "Songti SC, STSong, Noto Serif CJK SC, serif"
    fontSize: "28px"
    fontWeight: 550
    lineHeight: 1.4
  body:
    fontFamily: "-apple-system, BlinkMacSystemFont, Segoe UI, PingFang SC, Noto Sans CJK SC, sans-serif"
    fontSize: "14px"
    fontWeight: 400
    lineHeight: 1.55
  label:
    fontFamily: "-apple-system, BlinkMacSystemFont, Segoe UI, PingFang SC, Noto Sans CJK SC, sans-serif"
    fontSize: "12px"
    fontWeight: 500
rounded:
  control: "6px"
  media: "2px"
spacing:
  tight: "8px"
  group: "16px"
  section: "24px"
components:
  button-primary:
    backgroundColor: "{colors.primary}"
    textColor: "{colors.surface}"
    rounded: "{rounded.control}"
    padding: "8px 14px"
    height: "40px"
  button-primary-hover:
    backgroundColor: "{colors.primary-deep}"
    textColor: "{colors.surface}"
  input-field:
    backgroundColor: "{colors.surface}"
    textColor: "{colors.ink}"
    rounded: "{rounded.control}"
    padding: "8px 11px"
    height: "40px"
  nav-item-selected:
    textColor: "{colors.primary-deep}"
    rounded: "0px"
---

# AVDA · 媒体索引与整理台

## Overview

**Creative North Star: “樱花纸页上的媒体索引”**

AVDA 是个人媒体库的检索、核对与整理工具。它的专属视觉内容是同一部真实作品在各处留下的证据：封面、番号、媒体库条目、导入文件、元数据出处、Notion 记录与整理计划。页面先让人认出作品，再让人判断来源是否一致、下一步是否安全。

这套风格将参考转成 AVDA 自己的界面语法：Japanese Fresh 提供米白纸面、克制细线、留白与轻微不对称；Shoujo Manga 提供清晰的樱花粉层级、网点和分格节奏。画面要一眼看出温柔的日式漫画编辑感，但仍像一个正在使用的个人媒体工具：作品和来源信息优先，状态清楚，操作可以快速扫读。

**Key Characteristics:** 米白和樱花粉纸面；深玫瑰莓承担高对比动作；真实媒体对象优先；开放式不对称分格；章节式标题与轻线索引；网点作为局部视觉签名。

### Reference translation

- [Japanese Fresh](https://www.stylekit.top/en/styles/japanese-fresh) supplies rice-white paper, deliberate breathing room, hairline borders and slight asymmetry. Dense forms and result sets retain practical spacing so the operator can scan real paths and statuses.
- [Shoujo Manga](https://www.stylekit.top/en/styles/shoujo-manga) supplies a visible sakura/berry color story, screentone, panel framing and chapter-like section accents. Let frame corners, gutters and short marginal marks establish manga page rhythm around real media identity and ordered evidence. Tiny botanical or star-like marks may appear at outer margins; keep them static, sparse and away from controls or text.
- Reference details are translated into AVDA's own composition. Keep the open source ledger and readable work areas; never copy a showcase template.
- When the references conflict with AVDA’s actual workflow or with each other, the rules in this document win: no green branding, no generic dashboard layout, and no invented media data.

## Colors

主色只承担主要操作、当前选择、焦点与作品身份索引。大面积背景始终使用暖中性色。成功、警告、失败使用语义色和完整文字，状态色不替代文字。

### Primary

- **深玫瑰莓** (`#A34F68`): 主操作、键盘焦点、精确番号的细索引线。
- **莓色深阶** (`#7D3B50`): 主操作悬停与高对比文本链接。
- **樱花珍珠** (`#FFF5F7`) 与 **樱花粉** (`#FFB7C5`): 用于局部纸面、章节索引、当前导航和作品面板。避免大面积高饱和粉；正文保持墨色，主操作仍使用深玫瑰莓。

### Neutral

- **米白画布** (`#FAFAF8`): 全应用背景；来源栏和内容区共享这张纸面。
- **白色表面** (`#FFFFFF`): 输入框或确需辨认的独立表面。
- **雾灰暖面** (`#F2F0ED`): 输入禁用、轻微悬停或少数辅助层。
- **墨色** (`#37352F`) 与 **暖灰墨** (`#625E58`): 正文、标题、说明和次级字段。
- **暖灰细线** (`#D4D4CF`): 来源分隔、表单边界和区块层次。

### Semantic

- **成功** (`#4E5C4B`)、**待确认** (`#78591B`)、**失败** (`#943E2D`) 只用于小型状态文字和微小标记。颜色不能成为唯一信息。
- 绿色不是品牌色：不得用于 Logo、导航、主按钮、来源选择、图表或大面积底色。成功状态才允许使用小型绿色语义标记。

## Typography

**Display Font:** `Songti SC, STSong, Noto Serif CJK SC, serif`（仅页面标题、作品标题和区块标题）

- **Body** (`-apple-system, BlinkMacSystemFont, Segoe UI, PingFang SC, Noto Sans CJK SC, sans-serif`, 14–16px, 1.55): 正文、说明、结果字段和长标题。
- **Label**（同一无衬线系统，12–13px）: 来源、时间、路径和状态。不得用英文全大写眉题、装饰性微标签或等宽字体冒充“技术感”。
- 页面标题 26–32px；媒体身份标题 20–28px；区块标题 16–20px。正文保持可读行长，字段值和路径允许更密集。
- 番号、时间、文件大小使用等宽数字或 `font-variant-numeric: tabular-nums`。作品标题优先展示真实完整文本；窄屏允许自然换行。

## Layout

- 应用采用开放纸面：导航与主内容共享画布，以文字层级和细线分隔。关键作品身份可成为有封面、有序号、有证据的主画格；媒体来源内容可用少量错落的大画格呈现，避免把整页做成等宽 SaaS 卡片矩阵。
- 数据按真实任务排序：工作台先出现需要处理的真实操作；搜索先出现作品身份与跨来源证据，再按“导入/媒体库 → Jellyfin → Notion → JavDB 候选”展示明细；设置按配置主题纵向分组。
- 工作台是单部作品操作的入口；查询、整理预览和字幕操作共用当前作品编号，并各自保留结果。工作台保留少量最近活动并链接到完整“工作 → 最近活动”页，活动页以标签汇集作品处理、流程任务、Jellyfin 和 Notion。工作台中的单项操作详情在当前页弹框打开，保留进度、结果、操作时间线和上下文动作；operation_id 深链接直接打开该弹框。最近活动列表只在最新事件行提供与当前状态匹配的操作：运行中可中止，失败或待确认记录可关闭/重新加入待办；工作流候选仍到候选页面处理。流程任务承担工作流运行与候选确认；流程编排保留独立页面。左侧“设置”“Notion 集成”“流程编排”保持同级，Notion 未配置时隐藏其入口；旧固定任务记录不进入新工作流或活动视图。
- 列表和表格只在列间确有比较价值时使用。其余信息按对象标题、来源字段和细分隔线组织。
- 1440×900 桌面首屏应看到页面标题、核心动作或搜索、一个真实业务对象及来源状态。800px 及以下切换为顶部菜单，不保留桌面侧栏空列；768×1024 平板保留来源、路径和状态。390×844 手机改为单列，顺序为作品身份、来源证据、操作；触控目标至少 44px，不出现整页横向滚动。
- 移动导航使用顶部菜单入口与全屏导航层；菜单打开时有明确关闭按钮和焦点顺序。

## Elevation & Depth

默认平面，不用阴影制造层层浮卡。信息深度由暖灰细线、留白和文字层级表达。弹出菜单和对话框只用于确需浮在内容之上的交互；键盘焦点由高对比轮廓线表达，不使用柔光。

**The One Surface Rule.** 同一来源组是一段连续内容，不再叠加白底、圆角、描边和阴影。

## Shapes

- 按钮与输入框使用 4–6px 克制圆角；封面约 2px。列表行、来源区段和设置组保持方正，不围成卡片墙。
- 一个组件只选一类边界：细线或色阶。静止状态不同时使用粗描边和阴影。
- Shoujo Manga 网点可沿页面边缘、标题留白和真实媒体身份出现；正文、按钮、输入框和状态文字保持无纹理。
- 作品焦点、搜索身份、封面候选和按时间排列的活动使用清晰分镜边界、错位裁切角、网点和有呼吸感的画格间距。真实封面应承担第一视觉焦点；来源摘要排成证据索引，候选封面可形成轻量画廊，活动沿可读时间轴展开。每屏优先强化一个主画格和少量次画格；保留开放纸面，不做重复等尺寸卡片，不让装饰或动效遮挡交互。

## Components

### Buttons

- 主操作使用深玫瑰莓填色和白字，每屏仅一处最高优先级主操作。次级操作用白/纸色与细灰线。行内“带入整理预览”使用文字动作样式，不伪装为另一枚主按钮。
- 默认、悬停、聚焦、按下、禁用和加载态都要明确。主按钮圆角 6px，最小高度 40px；手机触控操作至少 44px。

### Inputs / Fields

- 标签位于输入上方；控件使用微暖的樱花白表面、玫瑰灰细线和轻微不对称圆角。默认克制，悬停和聚焦时边界转为莓色；键盘焦点保留清晰的 2px 莓色轮廓。
- 复选框与单选框是小型纸面标记：未选时浅玫瑰描边，选中后深莓底色配白色符号。输入区域内部不铺网点或装饰纹理，保持正文与路径清晰。
- 相对路径字段必须写清楚所依附的服务器根目录。搜索带入整理预览时，根用途标签和根内相对路径分开保存。

### Navigation

- 文字与小型单色图标使用一致笔画。当前项以墨色文字和一条短莓色细线表示；不使用彩色侧栏、选中胶囊、大色块或高亮竖条。

### Media Identity and Source Index

- 搜索精确匹配时，用真实封面、完整标题与番号形成作品身份区；无封面时以真实标题和番号排版，不造封面。
- 封面和海报一律完整显示，不裁切真实图片；按容器宽高留白，缩略图与原图预览保留一致的主体位置。
- 来源证据用连续区段排列，每段明确来源、查询状态、数量/读取时间和结果。相同番号优先；近似番号按普通候选处理。
- 本地结果明确区分“导入目录”和“媒体库”。只有导入目录结果提供“带入整理预览”；它填入根内相对路径与精确作品番号，并把同一番号的元数据标题作为可编辑建议带入，不提交副作用。没有精确元数据匹配时标题保持为空并明确要求用户补齐。
- JavDB 多候选先展示最相关的五条，并明确提示仍有其余候选可展开；Notion 保留原始状态（例如 `Not started`），不映射成 AVDA 自有状态。

### Media Gallery, Directory and NFO

- 元数据详情把真实封面、海报和截图组成可点开的图片画廊；图片保留来源说明，重复地址合并，失效地址提供重试或明确失败状态，不用占位封面冒充内容。
- 图片从服务器端安全读取，预览只接受受支持的图片格式和大小；不把外部图片地址直接变成任意 HTML 或未验证的浏览器资源。
- Jellyfin 的影片/剧集内容库与本机文件目录是两个独立概念，分别从“Jellyfin 媒体库”和“媒体目录”进入。Jellyfin 媒体库按 Jellyfin 集合展示影片/剧集封面；媒体目录只浏览已配置的本机“媒体库文件目录”和“导入目录”，展示相对路径并逐层打开子目录，不返回绝对服务器路径、不跟随符号链接、不暴露 AVDA 内部暂存文件。子目录列表只负责导航；目录整理入口放在已打开的导入目录内容区，媒体库文件目录不显示不可用的整理操作。
- 目录图片以真实缩略图浏览，选择后可查看原图；视频、字幕和普通附件只列出名称与大小。NFO 以纯文本正文预览，内容不得解释为 HTML。
- 任务元数据中的“预览生成的 NFO”调用归档使用的同一序列化器，清楚说明它只读、不落盘。媒体目录里的已有 NFO 则展示文件原文；两者都保留等宽正文与键盘可关闭的预览层。
- 独立文件夹 dry-run 仍只列文件计划与阻断项；不在 dry-run 中加入按文件加载封面、截图或 NFO 的行为。

## Motion & Feedback

- 这套界面的唯一强调动作为真实图片从索引缩略图进入原图预览，再回到原位；支持 View Transitions 的浏览器使用共享元素过渡，不支持或开启减少动态效果时直接切换。
- 图片共享元素承担缩略图到原图的位移与尺寸变化；预览弹层只轻微淡入，不叠加缩放或平移。
- 路由只过渡主内容区，使用约 160ms 的交叉淡化维持阅读连续性；导航当前项的短莓色索引线同步展开。
- 对话框以短淡入和轻微位移进入，关闭更快；Escape、关闭按钮和点遮罩都保持原生对话框的焦点语义。
- 按钮按下只产生 1px 位移作为触觉反馈。读取中状态使用文字与一个仅在请求期间旋转的细线标记；错误、成功和待确认仍以完整文字表达。
- `prefers-reduced-motion` 下取消路由和图片的空间过渡、对话框位移及旋转；保留状态文本与静态标记。禁止滚动揭示、弹跳、持续循环、装饰性 stagger 和整页进场动画。

### Operation and Preview

- 预览先列来源、目标、目录规则、文件大小、关联文件和阻断项。目标冲突紧邻对应路径说明；阻断时禁用提交。
- Dry-run 必须说明未创建、复制、移动或覆盖文件。真正提交需再次显示精确目标和确认摘要。

## Do's and Don'ts

### Do:

- **Do** 以真实作品身份和可核验来源证据构成页面焦点。
- **Do** 用完整文字表达“待确认”“目标已存在”“Notion 已查询”等事实；让颜色只做辅助。
- **Do** 在任一来源失败时保留其他来源结果，并显示错误原因或下一步。
- **Do** 先验证桌面、平板、手机布局和实际可点击路径，再看空态细节。

### Don't:

- **Don't** 使用四格 KPI、英雄数字、欢迎横幅、空图表、三列来源卡片、相同尺寸卡片墙、整页悬浮卡片或连续彩色胶囊。它们会把 AVDA 变成通用 SaaS 仪表盘。
- **Don't** 使用绿系品牌、导航、按钮、来源选中态或大面积状态底色。Japanese Fresh 的浅绿不成为 AVDA 品牌色。
- **Don't** 使用假封面、假队列、演示计数冒充真实数据、emoji/Unicode 字符代替图标、英文全大写眉题、装饰数字或闪烁/弹跳动画。
- **Don't** 让搜索结果或 Notion 状态触发写操作；只读检索与外部写入必须分开。
- **Don't** 把服务器凭据、服务令牌、Notion 私有 URL 或服务器绝对路径写进设计稿、截图和报告。

