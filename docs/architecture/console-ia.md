# 开发者控制台信息架构与页面规格

#11「开发者控制台信息架构与页面规格」的产出。上游依赖：#3 API Key 生命周期、#7 `/v1` 契约、#8 控制台身份/会话/邀请、#9 控制面 API 与 RBAC；前端基线与组件映射依据 `docs/research/heroui-template-structure.md` 与其后的模板重构（可复用资产见 §6）。

## 1. 基线与技术栈

- `web/` 从 `heroui-template` 当前重构后的 `feat/template-core` HEAD 复制（App Shell、Primitives 收拢到 `components/ui`、Charts、Route Config、默认 Server Component 约定、测试脚手架）。
- 技术栈：Next.js 16.5 App Router、React 19.3、HeroUI v3（`@heroui/react` 3.2.9 + `@heroui/styles` 3.2.9）、Tailwind CSS v4、Recharts 3、pnpm 10、TypeScript、Vitest、Playwright（desktop 1440×900 + mobile 390×844）。
- **界面语言：仅中文**（模板/代码/路由路径用英文，可见文案全部中文；v1 不引入 i18n 框架）。
- **主题**：浅色 + 暗色，由 `next-themes` 管理（同时写 `<html>` 的 `class` 与 `data-theme`，默认跟随系统偏好 `system`，用户可在页头「切换主题」手动切换并持久化到 `localStorage`）；token 见 `globals.css` 的 light / `.dark` 两组，图表色值走 CSS 变量（`--chart-*`）。
- 复制后删除模板的 Sample Page 组合（`src/components/dashboard/*`、`src/lib/dashboard*.ts`、`src/lib/employees.ts`）与 `/example` 示例页；保留其 shell / ui / charts / route config / layout 常量 / 测试底座。

## 2. 路由与页面清单

扁平路由（不按项目嵌套 URL；项目是查询上下文 `?project=<project_id>`）。

### 2.1 认证路由组 `(auth)`（无 AppShell）

| 路由 | 页面 |
|---|---|
| `/login` | 登录 |
| `/invite/[token]` | 邀请接受 |
| `/reset/[token]` | 密码重置（经 `/ops` 生成的一次性链接，#19） |

### 2.2 应用路由组 `(app)`（套 AppShell）

| 路由 | 页面 | Route Config `id` | 容器宽度 |
|---|---|---|---|
| `/` | 概览 | `overview` | wide |
| `/keys` | API Key 管理 | `keys` | wide |
| `/usage` | 用量查询 | `usage` | wide |
| `/logs` | 调用记录 | `logs` | wide |
| `/projects` | 项目 | `projects` | wide |
| `/members` | 成员与组织 | `members` | wide |
| `/personal` | 个人额度 | `personal` | wide |
| `/models` | 模型价格 | `models` | wide |
| `/docs` | 接入文档与错误码 | `docs` | narrow |

- Route Config（`src/lib/routes.tsx`，单一事实来源）：`main` 组 = 概览、API Key、用量、调用记录、项目、成员、个人额度、模型价格；`footer` 组 = 接入文档 + 「退出登录」action 项（`onSelect` 调用登出）。侧栏、图标、激活态、页头 `h1`、文档标题均由其派生。
- 文档标题模板：`%s · 模型开放平台`（根 `layout.tsx` 的 metadata title template）；每页导出 `metadata`（用 `getRouteById(id)?.title`）。
- 未匹配路由落到 `not-found.tsx`。

## 3. 导航与外壳

- **侧栏**（沿用模板 `Sidebar`）：
  - 顶部 **User Block**：首字母头像 + 姓名 + 角色徽章（`AppShell` 的 `user` prop：`{initials, name, role}`），下方显示当前 **Organization** 名；点击展开 Dropdown 菜单：切换组织、成员与设置（跳 `/members`）、退出登录。
  - 主导航按 Route Config `main` 组渲染；footer 组渲染接入文档与退出登录。
- **顶栏 `AppHeader`**：左侧 h1（路由标题）；右侧在 `/keys`、`/usage`、`/logs` 显示 **Project 选择器**（HeroUI `Select`），变更写入 URL query `?project=` 并刷新页面数据。无 Project 时显示禁用态「暂无项目」。
  - 未指定 `?project=` 时默认取当前 Org 下按创建时间最早的 active 项目。
- 移动端（<768px）：侧栏进 312px `Sheet` 抽屉（模板既有行为）。
- `/members` 与 User Block 菜单都能切换 Org；切换后回到 `/` 并刷新（见 #9 `POST /session/org`）。

## 4. 数据获取方式

- **Next.js BFF 同源反代**：`next.config.ts` 的 `rewrites` 把 `/console/api/:path*` 反代到 `console-api`（`CONSOLE_API_URL` 环境变量），浏览器只访问同源，cookie 同源透传（`__Host-` cookie 要求 host-only）。
- **Server Component 取数**：路由页服务端 `fetch`（转发 `cookie` 头、生成 `x-request-id`）；`(app)/layout.tsx` 先调 `GET /session`，401 → `redirect('/login')`；`(auth)` 页同理（已登录访问 `/login` → 跳 `/`）。
- **Client Component 做交互动作**：写操作/切换/弹窗内提交调用同源 `/console/api/*`（默认带 cookie），写请求附带 `X-CSRF-Token`（从 `/session` 响应取，放到只读的 `SessionProvider` context；也放非 HttpOnly cookie 供客户端读取）。
- **不引入客户端数据缓存库**（无 TanStack Query/SWR）；列表/筛选/分页/时间范围由 **URL query 驱动**（`?project=`、`?range=`、`?cursor=`、`?request_id=` 等），Server Component 重新取数；写操作成功后 `router.refresh()` 刷新当前路由。
- 错误：`error.message` 直接展示，附可复制的 `request_id`；401 → 跳登录；403 → 无权限提示。

## 5. 页面规格

### 5.1 概览 `/`
- 数据：`GET /usage/summary`、`GET /call-records?status=error&limit=5`。
- 内容块：4 个 KPI 卡（近 24h/7d 请求数、token 总量、错误率、平均延迟）+ 用量曲线卡（请求数/token 切换，点击跳 `/usage`）+ 最近 5 条异常调用（行点击跳 `/logs?request_id=...`）。
- 主交互：时间范围切换（24h / 7d / 30d，受控 RangeSelector 或 Tabs，写入 `?range=`）。
- 状态：加载骨架（KPI 与图表占位）、空（新 Org 无调用时显示引导「创建 API Key →」）、错误内联卡 + 重试。

### 5.2 API Key `/keys`
- 数据：`GET /projects/:id/keys`、`GET /keys/:id/events`（详情/事件可选展开）。
- 内容块：当前项目提示 + 工具条（搜索 + 状态筛选 active/disabled/revoked）+ 表格（名称、掩码 `sk-…xxxx`、状态 Chip、创建人、创建时间、最后使用时间、操作）+ 分页（游标 / Load more）。
- 主交互：
  - **创建 Key** 弹窗（名称 + 可选过期时间，日期选择）→ 成功后 **一次性明文 Modal**（`sk-...` 展示 + 复制按钮 + 强制「我已保存」确认后才关闭）。
  - **轮换**确认弹窗 → 返回新 Key 一次性明文（同样强制确认）。
  - 重命名（行内/弹窗）、禁用/启用、**吊销** AlertDialog 确认（不可恢复提示）。
  - 操作按 RBAC（#9）：写操作 Owner/Admin/Developer；Viewer 只读（按钮隐藏/禁用）。
- 状态：空 → EmptyState「创建第一把 API Key」+ 主按钮；无项目 → 引导去 `/projects` 创建；归档项目 → 只读横幅；错误内联 + 重试。

### 5.3 用量 `/usage`
- 数据：`GET /usage`（granularity=hour|day，维度 project/key/model，时间范围）、`POST /usage/exports`、`GET /usage/exports/:id`。
- 内容块：筛选条（时间范围 `Tabs` 24h/7d/30d/90d/自定义 ≤366 天 + 粒度 小时/天 + Key/模型筛选）+ KPI 行（请求数、输入/输出/缓存 tokens、错误率）+ 趋势图（MultiLineChart）+ 按模型排行（HorizontalBarChart）+ 明细表 + 「导出 CSV」按钮（点击后提交异步导出并轮询，完成后浏览器直接下载 CSV，不展示 job id / 下载链接）。
- 状态：空序列图表空态、加载骨架、导出失败 Toast。

### 5.4 调用记录 `/logs`
- 数据：`GET /call-records`（过滤 project/key/model/status 类/error_code/request_id/from/to，默认最近 24h）、`GET /call-records/:request_id`。
- 内容块：筛选条（项目、Key、模型、状态码类 2xx/4xx/5xx、error_code、request_id 搜索框、时间范围）+ 游标分页表格（时间、request id（复制）、模型、状态、错误码、耗时、TTFT、tokens、是否计量）。
- 行点击 → **详情抽屉**（桌面右侧 Sheet，移动端全屏 Sheet），URL 写入 `?request_id=` 深链；内容：request id（复制）、状态码与错误码/消息、耗时/TTFT、token 快照、是否计量与 `usage_note`、上游错误摘要、`request_id` 对应 UsageEvent 的定位说明。
- 状态：空（无调用）、加载骨架、错误内联；未知 request_id → 抽屉内提示未找到。

### 5.5 项目 `/projects`
- 数据：`GET /projects`、`POST /projects`、`PATCH /projects/:id`、archive/unarchive、`DELETE /projects/:id`。
- 内容块：搜索胶囊（按项目名称 `q` 子串搜索，服务端过滤）+ 项目表格（名称、状态徽章、创建时间、操作）+ 「新建项目」按钮 + 游标分页（`?q=&cursor=`）。
- 主交互：新建（名称）、改名、**归档/恢复**确认、**删除**（要求输入当前密码，#8 二次确认）；归档项目显示「已归档 · 只读」徽标。
- 权限：写操作 Owner/Admin；Developer/Viewer 只读。

### 5.6 成员与组织 `/members`
- 数据：`GET /members`、`GET /invitations`、`GET /quota-requests`、`PATCH/DELETE /members/:id`、`PATCH /members/:id/personal-quota`、`POST /quota-requests/:id/approve|reject`、`POST /members/leave`、invitations CRUD、`GET/PATCH /org`、`POST /session/org`。
- 内容块：分节——**组织**（名称编辑、当前组织切换）+ **成员**（搜索胶囊按邮箱 `?mq=` + 头像、姓名、邮箱、角色 Select、状态、加入时间、「个人额度」列（仅 Owner/Admin：当前额度 pt + 来源标记 默认/已设置、本月已用 pt；有待审批提额申请时在额度下方提示「申请升至 X pt」）、「最后登录」（仅 Owner/Admin）、操作 + 游标分页 `?mcursor=`）+ **邀请**（搜索胶囊按邮箱 `?iq=` + 邮箱、角色、状态、过期时间、重发/撤销 + 游标分页 `?icursor=`）+ **提额申请**（仅 Owner/Admin 渲染：普通块标题「提额申请（N）」+ 状态筛选胶囊 `?rq_status=`（待审批（默认）/ 已批准 / 已拒绝 / 已取消 / 全部；非默认状态时显示「清除筛选」回到待审批）+ 表格：申请人邮箱、期望额度 pt、理由、提交时间、操作「批准 / 拒绝」图标按钮 + 游标分页 `?rcursor=`）；成员搜索/邀请搜索/提额申请筛选与分页状态互不影响。
- 提额申请交互：行操作图标按钮「批准」（确认 AlertDialog「将该成员的个人额度设为 X pt，即时生效」→ `POST /quota-requests/:id/approve`）与「拒绝」（Modal 可填备注 {{note}}（≤500 字符）→ `POST /quota-requests/:id/reject`）；申请人自己的待审批申请两个按钮禁用并提示「不能审批自己的申请」；成功 Toast + 刷新；409（已被处理）等错误内联显示 `error.message` 与 `request_id`。
- 主交互：邀请弹窗（邮箱 + 角色）→ 成功后显示**邀请链接+一次性令牌**（复制按钮，说明需自行发给对方，不发邮件）；成员角色变更（Select，Owner 角色仅 Owner 可改）；**设置额度**（行操作图标按钮「设置额度」→ 弹窗「设置个人额度」：月额度（pt）支持两位小数（如 `200.00`，转微 pt；≥ 0、最多 6 位小数；说明「设为 0 表示禁止调用；修改即时生效，降低额度不会中断进行中的请求」；显示当前生效额度与来源；提交 `PATCH /members/:id/personal-quota` → 成功 Toast + 刷新）；移除成员确认（输当前密码）；退出组织确认；Org 改名。
- 权限：成员/邀请/组织/个人额度管理与提额申请审批 Owner/Admin（Developer/Viewer 不显示「个人额度」列、「最后登录」列、「设置额度」按钮与「提额申请」区块）；Owner 角色授予/撤销仅 Owner。

### 5.7 接入文档与错误码 `/docs`
- 纯静态 Server Component（模型与价格摘要可读 `GET /models`）。
- 内容块：基础信息（Base URL、Bearer 认证、`x-request-id`、`X-Client-Request-Id`）+ 快速开始（curl / Python / Node 三个 Tab + 代码块 + 复制）+ 流式 SSE 示例 + 模型与价格表 + 错误码表（按分类，来自 `/v1` 契约 #7）+ 限流/`Retry-After`/`x-should-retry` 说明。
- 主交互：代码块复制、错误码锚点/搜索。

### 5.7a 模型价格 `/models`
- 数据：`GET /models/summary`、`GET /models`（`q`、`sort=name|price`、`budget=all|non_budget|budget`、`cursor`、`limit=20`）；RBAC 读取（所有 active 角色可见）。
- 内容块：顶部 KPI 四卡（可用模型 N 个、不扣预算模型 N 个 + 副标题「费用由公司承担，不计入你的预算」、最高输入价 USD /M + 模型名、最低输入价 USD /M + 模型名）+ 区块标题「全部模型」与说明（原价 = 列表价 USD；折后价 = 预算账本实际扣除 pt）+ 筛选行（搜索胶囊 `?q=` 服务端搜索 300ms 防抖 `router.replace` 并丢弃 `cursor`；预算筛选胶囊 全部 / 不扣预算 / 扣预算 → `?budget=`；排序切换 按价格 / 按名称 → `?sort=price|name`；有筛选时显示「清除筛选」）+ 模型卡片网格（`grid-cols-1 sm:grid-cols-2 lg:grid-cols-3`）+ 游标分页（每页 20 条）。
- 模型卡片：`model_name`（等宽）、provider、徽章（不扣预算 / 原价 / 折后价；`deprecated` 附「已弃用」）、价格分项行「输入 / 输出 / 缓存读」并列展示原价（`$1.00 /M`）与折后 pt 价（`1.00 /M pt`；v1 不展示缓存写），上下文窗口、最大输出、模态 chips；不展示 `router_model_id` 与「协议」徽章；无当前生效价格时显示「暂无生效价格」。
- 状态：路由骨架加载（`loading.tsx`）、空态（无匹配筛选 →「没有符合条件的模型」+ 清除筛选；目录为空 →「暂无可调用模型」）、错误内联卡（`ConsoleErrorCard` + `RetryButton`）、403 `ForbiddenCard`；仅中文、浅色 / 暗色主题、390×844 无横向溢出。

### 5.8 登录 `/login` 与邀请接受 `/invite/[token]`
- `/login`：卡片（品牌 + 标题 + 邮箱 + 密码 + 登录按钮）；错误统一显示「邮箱或密码错误」；429 显示 `Retry-After` 倒计时；已登录访问 → 跳 `/`；无「忘记密码」入口（#8）。
- `/invite/[token]`：校验令牌后展示（Org 名、邀请人、角色、过期/撤销状态）：无账号 → 设置密码 + 确认密码 → 提交建号并登录 → 跳 `/`；已有账号未登录 → 提示先登录（登录后回到本页自动接受）；无效/过期 → 状态页 + 提示联系邀请人。
- 认证端点不需要 CSRF（未登录）。

### 5.9 个人额度 `/personal`
- 所有 active 角色（含 Viewer）可见，仅展示/操作本人数据。
- 当前实现：**个人额度卡**（`GET /personal/quota`）——顶部「个人额度」标题 + 状态 Chip（启用中 / 已用尽）、`已用 pt / 额度 pt` 大字、`已使用 X%`（超支时 `已超支 X pt`）、进度条（耗尽时 danger 色）、`当前周期 <period_start> → <period_end>`（Asia/Shanghai 本地时区）与 `YYYY-MM-DD HH:mm 重置`、来源提示（平台默认 / 管理员设置）；**本月 KPI 行**（4 卡：本月请求、本月 Tokens、本月花费 pt、覆盖模型数，取自 `GET /personal/quota` 的 `month`，副标题「自 <period_start 日期> 起累计」）；**用量与花费** 区（`GET /personal/usage`）——范围 Tabs（今天 / 近 7 天 / 近 14 天 / 近 30 天 / 自定义，最多可查过去 30 天；默认今天按小时，多天范围默认按天；粒度胶囊 小时/天）、自定义时显示 `DateRangeField` +「应用」+「最多可查过去 30 天」提示；两张图表卡（「今日花费（按小时）」/「今日 Tokens（按小时）」，非今天时为「花费/Tokens（按天|按小时）」，`lg:2` 网格、移动端纵向堆叠），各自带独立的「总量 / 按模型」切换（总量为单序列柱图，按模型为多序列折线 + `ChartLegend` 模型图例）、汇总行（本区间花费为 X pt / 区间合计 X tokens，按模型模式追加「按模型分组明细」）与格式化悬停提示（tooltip 底部固定显示「区间合计：X pt / X tokens」，总量与按模型两种模式一致）；粒度胶囊与 `?model=` 筛选属于筛选条件，任一激活时筛选行尾显示「清除筛选」（回到当前范围默认粒度并清除模型筛选）；空态为 `EmptyState`；**按模型细分表**（模型 + 色点、请求数、TOKENS、缓存命中、花费 pt、占比进度条 + 百分比；按 pt 降序）；点击模型行（或模型名）写入 `?model=<model_id>` 深链并保持用户当前选择的时间范围不变（页面默认该深链按天粒度展示），展示该模型的每日趋势子视图（花费/Tokens 两张柱图 + 「清除模型选择」返回聚合视图并回到该范围默认粒度）；空态与骨架加载、内联错误卡（`ConsoleErrorCard` + 重试）；**提额申请**（`GET/POST /personal/quota-requests`、`POST /personal/quota-requests/:id/cancel`）：个人额度卡头部（或额度卡下方）「申请提额」按钮 → 弹窗「申请提额」（期望额度（pt，支持小数，转微 pt，> 0）+ 理由（必填，≤500 字符带计数））→ `POST /personal/quota-requests` → 成功 Toast + 刷新；存在 `pending` 申请时显示待审批状态（状态 Chip「待审批」+ 期望额度与提交时间）与「取消申请」按钮（AlertDialog 确认 → `POST /personal/quota-requests/:id/cancel` → 成功 Toast + 刷新），不再显示「申请提额」按钮；下方「我的申请」历史列表（状态 Chip：待审批 / 已批准 / 已拒绝 / 已取消；期望额度、提交时间、拒绝/审批备注与决定时间），按 `created_at DESC`，超过一页时提供游标翻页（`?rcursor=`，翻页保留当前 range/from/to/granularity/model 查询参数）；**额度规则卡**——额度类型（日历月硬控）、重置时间（每 UTC 自然月 1 日 00:00 对应本地时间，如 08:00）、超支行为（请求返回 429 `quota_exceeded`）、计费口径（积分 pt，按模型倍率）、不扣预算模型说明（不占用个人额度）；**「我的 API Key」卡片**（`GET/POST /personal/api-key`、`POST /personal/api-key/rotate`）——无 Key 时「生成我的 API Key」→ 一次性明文 Modal（复制 + 强制「我已保存」才能关闭）；有 Key 时显示掩码 `sk-••••••••<last4>`（复制掩码）、状态 Chip、创建时间、最后使用时间（或「尚未使用」）、绑定 Project 名称，以及「重置 Key」→ AlertDialog 确认 → 新明文 Modal；组织无 active Project 时提示「请先创建项目后再生成个人 API Key」并链接到 `/projects`，不提供生成入口。
- URL query：`?range=today|7d|14d|30d|custom`（`custom` 携带 UTC `from`/`to`）、`?granularity=hour|day`（省略时为范围默认）、`?model=<model_id>`（单模型趋势）；默认值省略，Server Component 按 query 取数。

（以上页面与 #9 端点一一对应；具体字段以 `docs/api/console-api.md` 为准。）

## 6. 与 heroui-template 的复用 / 改造 / 新增映射

### 复用（直接复制，改 import/文案）
- `components/shell/`：`AppShell`（已有 `user` prop）、`AppHeader`、`Sidebar`、`PageContainer`（wide/narrow）
- `components/ui/`：`Kpi`/`KpiGroup`、`TrendChip`、`TitledCard`（TitledCard / TitledTermCard）、`SortableTable`、`RowActionButtons`、`InitialsAvatar`
- `components/charts/`：`VerticalBarChart`、`MultiLineChart`、`Sparkline`、`DonutChart`、`HorizontalBarChart`、`ChartLegend`、`ChartTooltipContent`、`theme.ts`
- `lib/`：`routes.tsx` 模式（Route Config + helpers）、`layout.ts` 宽度/间距常量、`avatarTone.ts`、`sort.ts`、`trend.ts`
- `icons.tsx`、`globals.css` tokens、`not-found.tsx`、`layout.tsx` metadata 模板
- 测试脚手架：`vitest.config.ts`、`playwright.config.ts` 双 viewport、`e2e/helpers.ts`

### 改造
- `Sidebar` User Block：加 Org 名与 Dropdown 菜单（切换组织/成员设置/退出登录）
- `AppHeader`：右侧加 Project 选择器（仅 `/keys` `/usage` `/logs`）
- `SortableTable`：加服务端游标分页/排序回调、行点击、加载/空/错误态、列宽控制
- `AppShell`：`user` 传真实用户（姓名首字母、姓名、角色）
- `routes.tsx`：换成本平台 10 条路由

### 新增（基于 `@heroui/react` 3.2.9 已装原语，封装到 `web/src/components/ui/`）
- `Modal`、`AlertDialog`、`Toast`、`Tooltip`、`Pagination`（HeroUI `Pagination` 封装：上一页 / 页码 / 下一页 / 省略号，client `onPageChange` 与 server `pageHrefs` 两种用法）、`ThemeToggle`（页头浅色 / 暗色切换）、`EmptyState`、`Skeleton`、`Spinner`、`CopyButton`、`CodeBlock`（代码块，可用轻量高亮或不依赖）、`FormField`（抽取模板表单模式改为受控）、`RowActionButtons`（操作列图标按钮 + Tooltip）、`SearchCapsule`（防抖/Enter 搜索胶囊）、`FilterCapsule`（筛选胶囊，HeroUI `Dropdown` 单选菜单）、`TimeRangeCapsule`（时间范围胶囊：快捷预设 + 自定义范围）、`DateRangeField`（HeroUI `DateRangePicker` 封装）、`DateTimeField`（HeroUI `DatePicker` 封装，用于 Key 过期时间）、`ClearFiltersButton`（清除筛选）
- 数据层：`lib/session.ts`（服务端取 session/redirect）、`lib/api.ts`（同源 fetch 封装 + 错误 envelope 解析 + request_id）、`SessionProvider`（client context 提供 CSRF token）
- 认证页：`/login`、`/invite/[token]` 与 `(auth)` layout

### 删除
- `src/components/dashboard/*`、`src/lib/dashboard*.ts`、`src/lib/employees.ts`、`/example` 示例页

## 7. 状态与反馈约定

- 加载：列表/图表用骨架（Skeleton）占位。
- 空：EmptyState + 主行动按钮（如「创建第一把 API Key」）。
- 错误：内联错误卡（message + 可复制 request_id）+ 重试。
- 401 → 重定向 `/login`；403 → 无权限说明页/卡；404（未知 request_id）→ 空态说明。
- 写操作：成功 Toast；失败 Toast/内联显示 `error.message` 与可复制的 `request_id`；提交中按钮 Spinner + 禁用。
- 敏感操作确认（#8）：改密码、删除项目、移除成员、降级/移除 Owner 要求输入当前密码。

### 列表交互约定（控制台与运维后台共用）

- **操作列**：所有列表的操作列使用图标按钮（32px 圆形，`Button isIconOnly` + `Tooltip`）；危险动作（吊销、删除、撤销邀请、移除成员）用 `danger-soft` 并排在最右，其余用 `tertiary`；`aria-label` 为中文动作名（与 Tooltip 一致）；「操作」表头保留。无权限时的「当前账号 / 只读」提示与成员角色 Select 保持文字形态；无操作列的列表不新增操作列。
- **列表容器**：列表表格不使用 `TitledCard` 卡片外框（无白色底框与卡片标题），由 HeroUI `Table` 直接呈现在筛选行 / 页面标题下方；同一页有多个列表时用普通块标题（`h2`，如「成员（N）」「邀请（N）」「用量明细（N 条）」）区分；空态放在浅色 `bg-surface` 容器内；页面主操作（创建 API Key、新建项目、邀请成员）在筛选行或列表标题行靠右。
- **页面宽度**：所有列表页（`/keys`、`/usage`、`/logs`、`/projects`、`/members`、`/models`）统一用 `PageContainer width="wide"`（1200px 外层 / 1160px 内容），保证跨页切换时列表宽度一致；仅 `/docs` 静态文档保留 `narrow`。
- **服务端搜索**：列表搜索走服务端 `q` 参数（`/members`、`/invitations`、`/projects`、`/models`：大小写不敏感子串），搜索胶囊防抖 300ms 后 `router.replace` 写入 URL 并丢弃 `cursor`，由 Server Component 重新请求；`/keys` 因单项目 Key 有限仍为客户端过滤当前页。
- **筛选行**：列表筛选行不包卡片，直接位于表格上方，由「搜索胶囊」（HeroUI `SearchField`，左侧放大镜、右侧清除 ×）与「筛选胶囊」（HeroUI `Dropdown` 单选菜单，图标 + 名称；已筛选时显示「名称：当前值」并以强调色文字高亮，菜单首项为「全部…」）组成；存在筛选时行尾显示「清除筛选」按钮。非时间筛选统一用漏斗图标，时间范围用日历图标；`aria-label` 沿用各筛选原有名称。
- **搜索触发**：文本搜索防抖 300ms 后写入 URL（`router.replace`），Enter 与清空立即生效，中文输入法组合输入期间不触发；需要完整值的精确查找（如 `/ops/users` 邮箱、`request_id`）按 Enter 提交。筛选胶囊与时间范围选择用 `router.push`（可后退回上一筛选状态）。
- **游标分页**：所有列表使用共享 `Pagination`（包装 HeroUI `Pagination`：上一页 / 页码 / 下一页 / 省略号）；接口只返回 `next_cursor`（见 `docs/api/console-api.md` §4），页码由已访问的游标轨迹推导：`cursor` 参数携带逗号分隔的轨迹（`c1,c2,…,c(N−1)` 表示第 N 页，第 1 页省略），因此任意已知页可直达、可分享、刷新不丢；控制台列表（`/keys`、`/logs`、`/projects`、`/members` 的成员与邀请与提额申请、`/models`、`/personal` 的「我的申请」）每页 20 条（`lib/consoleModel.ts` 的 `CONSOLE_LIST_LIMIT`，与运维后台一致；后端默认 50 / 最大 100 不变）；翻页保留当前搜索/筛选参数，修改搜索/筛选时丢弃 `cursor`；单页列表不渲染分页条。
- **时间范围**：`/logs` 用 `range=24h|7d|30d|custom` 表达预设（`custom` 携带 UTC `from`/`to`），`/usage` 用 `range=24h|7d|30d|90d|custom`（`custom` 携带 UTC `from`/`to`），`/personal` 用 `range=today|7d|14d|30d|custom`（`today` = 浏览器本地时区当日 00:00 至今，`custom` 携带 UTC `from`/`to`，最多可查过去 30 天；粒度用 `granularity=hour|day`，单模型趋势用 `model=`）；自定义范围用 HeroUI `DateRangePicker`（分钟粒度、24 小时制、隐藏时区）+「应用」；`/usage` 与 `/personal` 保留时间范围 `Tabs` 作为主切换。
- **组件优先**：以上组件优先使用已安装的 `@heroui/react` 3.2.9（`SearchField`、`Dropdown`、`Popover`/`DateRangePicker`、`Tabs`、`Button`、`Tooltip`），图标沿用 `web/src/components/icons.tsx` 自有描边图标集。

## 8. 响应式、本地化与主题

- 响应式：≥768px 桌面侧栏；<768px 顶部菜单 + 312px `Sheet` 抽屉；KPI 网格 `sm:2/lg:4`；图表两列 `lg:2`；表格横向滚动（`Table.ScrollContainer`）；调用详情在移动端全屏 Sheet。E2E 覆盖 1440×900 与 390×844。
- 本地化：界面**仅中文**；不引入 i18n 框架；代码、路由路径、API 字段英文。
- 主题：浅色 + 暗色。`next-themes`（`attribute={["class", "data-theme"]}`，默认 `system`，`localStorage` 键 `theme`）挂在 `AppProviders`；`ThemeToggle` 在 `AppHeader`（控制台）与 `OpsTopBar`（运维）右侧；`globals.css` 同时定义浅色与 `.dark` 两套 token 与 `--chart-*` 变量，图表与 tooltip 跟随主题；`global-error.tsx` 用内联样式表跟随 `prefers-color-scheme`。

## 9. 测试

- Vitest（纯逻辑）：Route Config（路由表/标题/激活态）、格式化函数（token/时间/耗时/金额）、筛选查询串构造、错误 envelope 解析。
- Playwright（双 viewport）：登录/邀请流程、`(app)` shell 会话守卫（未登录跳 `/login`）、每页空态/主交互（创建 Key 一次性明文、吊销确认、调用记录深链、项目创建/归档）、导航激活态与文档标题。
- 替换模板的 replica 断言与 sample data 测试。

## 10. 原型待定问题清单（不开 prototype ticket）

可在实现阶段用截图/Storybook 快速确认，无需单开原型票：
1. 调用记录详情：桌面右侧 Sheet vs Modal 的取舍（规格默认右侧 Sheet、移动端全屏）。
2. 概览页小屏下 KPI 堆叠与图表高度。
3. 创建 Key 成功后的明文展示交互细节（强制「我已保存」确认的文案与禁用逻辑）。

## 11. 悬挂点

- #12：前端错误上报/追踪字段的接入（request_id 展示已有，前端日志接入待 #12）。
- ~~部署票（未建）：`CONSOLE_API_URL` 各环境取值、`web/` 的部署方式。~~ → 已由 #18 定稿：`docs/operations/deployment.md`（`web` 经 `console.<domain>` 公网 Gateway，`console-api` 仅集群内、`CONSOLE_API_URL` 为集群内 Service 地址；`ops.<domain>` 走内网 Gateway）。
- 已由 #19 定稿：运维 `/ops` 页面（`web/` 的 `(ops)` 路由组 + 独立部署单元 `ops-api`，见 `docs/architecture/ops-console.md`）；控制台新增 `(auth)` 路由 `/reset/[token]`。
- 后续：i18n（中/英）。
