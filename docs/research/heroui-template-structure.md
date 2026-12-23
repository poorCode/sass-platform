# 调研：heroui-template 的路由、shell、组件与数据层结构

> Resolves issue #15. 调研对象：本机模板仓库 `/Users/deer/Documents/Projects/Deer/heroui-template`
> （只读；以下所有路径均相对于该模板根目录，写作 `src/...`、`package.json` 等）。
> 调研时模板工作区位于分支 `feat/template-core`，HEAD `198f0c9`，且带有未提交的
> "template core" 改造草稿（`docs/adr/0002-admin-template-core.md`、`.scratch/template-core/spec.md`
> 以及被修改/删除的旧文档）。模板当前检出的源码仍是 6 路由的 dashboard 版本；
> 改造计划只作为"迁移方向"单独标注，不当作既成事实。

## 0. 结论速览

- 技术栈确认为 Next.js 16.5 App Router + React 19.3 + `@heroui/react`/`@heroui/styles` 3.2.9 +
  Tailwind CSS 4.3（`@tailwindcss/turbopack`）+ Recharts 3 + pnpm 10；TypeScript strict，
  `@/*` 指向 `src/*`（`package.json`、`next.config.ts`、`tsconfig.json`）。
- 路由极简：App Router + 一个路由组 `(app)`，其 `layout.tsx` 把子页面包进 `AppShell`；
  共 6 条静态路由 `/`、`/orders`、`/tracker`、`/analytics`、`/settings`、`/help`；
  没有动态路由、route handler、server action、middleware、loading/error/not-found 文件
  （`src/app/` 目录清单；`find src -name route.ts -o -name middleware.ts -o -name loading.tsx` 无结果）。
- 全部页面文件与交互组件都是 `"use client"`；没有任何数据请求代码（全仓 grep `fetch`/`call`/
  `use server` 无命中），数据全部是 `src/lib/*.ts` 中的确定性 sample data（"no API layer exists yet"，
  `GLOSSARY.md` Sample Data 词条；`README.md` Stack 段）。
- 复用核心在四处：**AppShell 壳层**（`src/components/shell/`）、**KPI 体系**（`src/components/kpi/`）、
  **Recharts Chart 组件**（`src/components/charts/`）、**泛型 SortableTable**（`src/components/table/`），
  外加 `src/lib/layout.ts` 的页面宽度/间距常量和 `src/components/icons.tsx` 的 38 个自有 SVG 图标。
- 模板**只有浅色主题**（无暗色、无主题切换）：`src/app/globals.css` 明写 "Light only — there is no dark
  theme and no theme toggle"，`src/app/layout.tsx` 固定 `<html data-theme="light">`，且 E2E 断言
  OS `prefers-color-scheme: dark` 下界面仍保持浅色（`e2e/shell.spec.ts` "stays light when the OS
  prefers dark mode"）。HeroUI styles 本身带 `data-theme=dark` token 分支
  （`node_modules/@heroui/styles/dist/heroui.min.css`），启用暗色需要新增 token 覆盖与切换器。
- 模板**没有**使用 Dialog / Modal / AlertDialog / Toast / Pagination / Skeleton / Spinner / Tooltip
  组件；已用到的 HeroUI 浮层只有 `Sheet`（移动端导航）、`Dropdown.Popover`、`Select.Popover`。
  这些组件在 `@heroui/react` 3.2.9 中均有导出（`node_modules/@heroui/react/dist/components/`），
  控制台需要新增对应的封装与使用。
- 模板正在进行 "template core" 化改造（未提交草稿）：保留 App Shell、Primitives、Chart
  组件、token 与测试底座，删除 replica 专用页面与 No-op 控件，集中到 `components/ui`，
  并把导航收敛为单一 Route Config（`.scratch/template-core/spec.md`、`docs/adr/0002-admin-template-core.md`）。
  在 `web/` 落地时应决定以该改造后的结构为基线，还是先照搬当前结构再改。

---

## 1. 路由结构与 `(app)` shell

### 1.1 路由文件

| 路由 | 页面文件 | 内容 |
| --- | --- | --- |
| `/` | `src/app/(app)/page.tsx` | Dashboard：toolbar、4 个 KPI、Sales Performance + Traffic Source 两张图、All Employees 表 |
| `/orders` | `src/app/(app)/orders/page.tsx` | 副标题 + 控件行（搜索、Status/Date range 下拉）+ 5 行 SortableTable |
| `/tracker` | `src/app/(app)/tracker/page.tsx` | 副标题 + KpiGroup 统计条 + 三列看板（拖拽、右键菜单、reducer） |
| `/analytics` | `src/app/(app)/analytics/page.tsx` | 头部 Range 选择 + 4 KPI 带 sparkline + 大折线图 + 环形图/横向条形图 + Top pages 表 |
| `/settings` | `src/app/(app)/settings/page.tsx` | 5 个分区的 GET 表单（TextField/TextArea/Select/Checkbox/Separator） |
| `/help` | `src/app/(app)/help/page.tsx` | 3 张支持卡片 + FAQ Accordion + mailto 页脚 |

- 根布局 `src/app/layout.tsx`：`lang="en"`、`data-theme="light"`、全局 metadata
  `title: "HeroUI Pro - Dashboard Template"`，`body` 用 `bg-background font-sans text-foreground antialiased`；
  使用 Next 16 生成的 `LayoutProps<"/">` 类型（同文件；`README.md` 说明 fresh checkout 需先
  `pnpm exec next typegen`）。
- 路组布局 `src/app/(app)/layout.tsx` 仅一行：`<AppShell>{children}</AppShell>`，让 6 条路由共享壳层，
  切换路由时壳层保持挂载（`e2e/sidebar.spec.ts` "shell stays mounted"）。
- 无每页 `metadata` 导出；`e2e/routes.ts` 只断言全站同一个 `DOCUMENT_TITLE`。
- 页面内没有 `<h1>`，每页标题 `h1` 由 `AppHeader` 根据 pathname 渲染（`e2e/layout.spec.ts`
  "routes render content in main without an h1"）。

### 1.2 导航/标题的唯一事实来源（目前是三个分散常量）

`src/lib/navigation.ts`：

- `NavItem = { label: string; href: string; badge?: string }`。
- `MAIN_NAV_ITEMS`：Dashboard `/`、Orders `/orders`、Tracker `/tracker`（badge `"New"`）、Analytics `/analytics`、Settings `/settings`。
- `FOOTER_NAV_ITEMS`：Help & Information `/help`、Log out `/logout`（无对应路由，点击进 404）。
- `ROUTE_TITLES: Record<string, string>` 与 `DEFAULT_PAGE_TITLE = "Good morning, Kate"`；
  `getPageTitle(pathname)` 查表回退；`isNavItemActive(href, pathname)` 规则：根路径精确匹配，
  其余路径等于或前缀 `href/`，`/logout` 永远不激活。
- 图标并不在 Route Config 里，而是 `src/components/shell/Sidebar.tsx` 内的 `NAV_ICONS: Record<string,
  ComponentType<IconProps>>` 以 **label** 为 key 映射到 `src/components/icons.tsx` 的图标（未命中回退 `HomeIcon`）。
- 进行中的 template-core 改造（未提交）计划用单一 **Route Config** 条目 `{ id, label, href, title, icon,
  badge?, group }` 取代这三份分散配置，并支持 footer 按钮型 action 项（`.scratch/template-core/spec.md`
  User Stories 2–4；`docs/adr/0002-admin-template-core.md`）。**该改造尚未落到 `src/`。**

### 1.3 AppShell 结构

`src/components/shell/AppShell.tsx`（client component）：

- 桌面侧栏：`<aside aria-label="Sidebar">` 固定左侧 `w-60`（240px）、`bg-background`、右侧 1px
  伪元素分隔线（`after:bg-separator`）；`md:flex` 起显示，`md` 以下隐藏。`sidebarCollapsed` 时
  `-translate-x-full` + `inert` 离屏折叠，主列 `md:ml-0` 否则 `md:ml-60`，过渡 200ms。
- 移动导航：HeroUI `Sheet`（`placement="left"`、`Sheet.Backdrop variant="blur"`、内容宽 312px），
  内部 `Sheet.Dialog aria-label="Navigation"` 渲染同一个 `<Sidebar onNavigate={close}>`；
  额外监听 `Escape` 立即关闭（注释解释 React Aria autofocus 延迟）。
- 主列：`<AppHeader ... />` + `<main className="flex-1">{children}</main>`。
- 状态：`sidebarCollapsed`、`mobileNavOpen` 都由 AppShell 本地 state 管理，无持久化、无 context。

`src/components/shell/Sidebar.tsx`：

- 顶部 User Block 固定高 68px：HeroUI `Avatar`（`variant="soft" color="accent"`，`Avatar.Fallback` 写死
  `KA`）+ 名称 `Kate Moore` + 角色 `Admin`；纯展示不可点击。模板未把用户身份做成 props
  （template-core 草稿计划改为 `AppShell` 的 `user` prop，见 spec User Story 6）。
- 主 `<nav aria-label="Dashboard navigation">` 内 `ul`，每项 `NavRow` 为 Next `<Link>`：
  `aria-current="page"` + `data-current="true"` 标激活；高度 36px（`h-9`）、`rounded-2xl`、`px-2.5`、
  hover/active `bg-default`；可选 `Chip color="success" variant="soft" size="sm"` badge。
- 底部 `<nav aria-label="Account">` 固定 footer 组（在 `shrink-0 px-3 pb-4 pt-2` 容器内）。
- 没有折叠/展开分组、没有二级菜单；嵌套路由由 `isNavItemActive` 前缀规则高亮。

`src/components/shell/AppHeader.tsx`：

- 64px 粘性顶栏（`sticky top-0 z-30 h-16 bg-background`），左侧：桌面 `Toggle sidebar` 图标按钮
  （`Button isIconOnly size="sm" variant="ghost"`，带 `aria-expanded`）/ 移动 `Open navigation` 按钮
  （`md:hidden`）+ 当前路由 `h1`（`text-xl font-semibold`，来自 `getPageTitle(pathname)`）。
- 右侧是三个 **No-op 控件**：`Search`、`Notifications`（`variant="tertiary"` 图标按钮）与 `Invite`
  （`variant="primary"` 带 `UserPlusIcon`），点击无任何反应（`e2e/shell.spec.ts` 断言无 dialog/menu/tooltip）。
- 没有用户菜单、主题切换、面包屑或全局搜索实现。

`src/components/shell/PageContainer.tsx` + `src/lib/layout.ts`：

- `PageContainer` 渲染 `<div role="region" aria-label="Page content">`，props：`width?: "wide" | "settings" | "help"`、
  `className?`、`children?`。
- 常量（`src/lib/layout.ts`）：`wide: max-w-7xl`、`settings: max-w-5xl`、`help: max-w-6xl`；
  `PAGE_CONTAINER_PADDING_CLASS = "px-5 pt-4 pb-10"`（20px 侧、16px 顶、40px 底）；
  `BLOCK_GAP_CLASS = "gap-4"`（块间 16px）；`GRID_GAP_CLASS = "gap-3"`（KPI/图表网格 12px）。
- 1440×900 展开侧栏下 wide 内容区 1160px（wrapper 1200），折叠后随主列扩到 1280px
  （`src/lib/layout.ts` 注释；`e2e/layout.spec.ts` 实测）。

### 1.4 响应式断点

- Tailwind 断点为主：`md`（768px）切换侧栏/移动 Sheet 与 header 按钮（`e2e/helpers.ts` 的
  `isDesktop` 即 `width >= 768`）；`sm` 两列、`lg` 四列 KPI 网格与两列图表网格
  （如 `src/app/(app)/page.tsx` 的 `grid-cols-1 sm:grid-cols-2 lg:grid-cols-4` 与 `lg:grid-cols-2`）。
- 表格通过 `Table.ScrollContainer` 在容器内横向滚动（`SortableTable` 注释；`OrdersTable` 给
  `min-w-[810px]`，Employees `min-w-[880px]`）；Tracker 看板横向 `snap-x` 滚动，列宽
  `minmax(280px,1fr)`（`src/components/tracker/TrackerBoard.tsx`）。
- E2E 双 project：desktop 1440×900 与 mobile 390×844（`playwright.config.ts`）；移动端断言无横向
  溢出、抽屉点击外部/Escape/导航后关闭（`e2e/responsive.spec.ts`）。

---

## 2. 可复用组件与 props / 数据形状

### 2.1 KPI 体系（`src/components/kpi/`）

- `Trend` 类型（`src/lib/trend.ts`）：`{ color: "success" | "danger" | "neutral"; value: string }`，
  value 是已格式化文案（如 `"3.3%"`、`"−2.1%"`）。
- `TrendChip`（`src/components/kpi/TrendChip.tsx`）：props `color?`（默认 neutral）、`variant?: "soft" | "tertiary"`
  （默认 soft）、`className?`、`children: ReactNode`（百分比文案）。基于 HeroUI `Chip`：success 带绿上箭头、
  danger 带红下箭头、neutral 灰无箭头；`data-trend={color}`；neutral 映射到 `Chip color="default"`。
- `Kpi`（`src/components/kpi/Kpi.tsx`）：props
  `{ title: string; value: string; trend?: Trend & { variant?: "soft" | "tertiary" }; icon?: ReactNode;
  bare?: boolean; className?: string; children?: ReactNode }`。
  默认渲染为 HeroUI `Card role="group" aria-labelledby={titleId}`，内部 `<dl>`：`<dt>` 14px muted 标题
  （可带 icon）、`<dd>` 24px semibold 数值 + 可选 TrendChip；`children` 放在 Card 底部（Analytics 用它塞
  Sparkline，并用 `-mx-4 -mb-4` 出血到卡片边缘）。`bare` 时只输出 `<dt>/<dd>` 片段，供共享一张卡片的场景用。
- `KpiGroup`：一张 `Card` 被 `role="separator" aria-orientation="vertical"` 的 1px 竖线分成等宽单元；
  props `{ children; className?; "aria-label"?: string }`；子项用 `bare` Kpi（Tracker 统计条，
  `src/components/tracker/TrackerRibbon.tsx`）。所有宽度下保持单行。
- 入口 `src/components/kpi/index.ts` 统一导出。

### 2.2 图表体系（`src/components/charts/`，全部 `"use client"`，Recharts 3 封装）

所有图统一约定（`src/components/charts/index.ts` 注释、`src/components/charts/theme.ts`）：水平网格线
`#ccc` 40% 透明度、刻度文字 10px `#666`、无轴/刻度线；每张图外层 `div role="img" aria-label={ariaLabel}`
并带 `data-slot`；颜色由调用方传 CSS 变量（`var(--chart-2/3/4)`）。

| 组件 | 文件 | 主要 props |
| --- | --- | --- |
| `VerticalBarChart` | `BarChart.tsx` | `{ data: readonly Record<string,string\|number>[]; categoryKey: string; valueKey: string; name: string; color: string; yTicks: readonly number[]; radius?=8; barSize?=16; height?=184; ariaLabel? }` |
| `MultiLineChart` | `LineChart.tsx` | `{ data; categoryKey; series: readonly { key; name; color }[]; yTicks; yDomain?: [number,number]; yTickFormatter?: (n)=>string; type?: "linear"\|"monotone"; dot?; xTicks?: readonly string[]; yAxisWidth?=25; height?=184; ariaLabel? }` |
| `Sparkline` | `Sparkline.tsx` | `{ data: readonly number[]; color: string; height?=64; domain?: [number,number]（默认 [0,120]）; ariaLabel? }`；无坐标轴，2px 折线 + 渐变面积，左右 40px mask 淡出；`isAnimationActive={false}` |
| `DonutChart` | `DonutChart.tsx` | `{ data: readonly { name; value; display; color }[]; innerRadius; outerRadius; startAngle?; endAngle?; cornerRadius?; height; centerLabel?: ReactNode; ariaLabel? }`；圆心可叠放 `centerLabel`（`data-slot="donut-center" aria-hidden`），禁用动画 |
| `HorizontalBarChart` | `HorizontalBarChart.tsx` | `{ data; categoryKey; valueKey; name; color; xTicks; xDomain?; xTickFormatter?; wrapCategory?: (label)=>readonly string[]; yAxisWidth?=104; barSize?=16; height; ariaLabel? }`；自定义 `WrappedCategoryTick` 支持长类目折行 |
| `ChartTooltipContent` | `ChartTooltip.tsx` | `{ label?: ReactNode; rows: { name: string; value: number\|string; color: string }[] }`，白色圆角浮层、每行色点 + 系列名 + 右对齐粗体值 |

- `theme.ts` 还导出 `CHART_GRID_STROKE`、`CHART_GRID_STROKE_OPACITY`、`CHART_TICK_FILL`、
  `CHART_TICK_FONT_SIZE`、`CHART_TICK_PROPS`、`CHART_COLOR`、`CHART_MARGIN`
  （`{ top: 12, right: 8, bottom: 0, left: 5 }`）、`CHART_Y_AXIS_WIDTH=25`、`CHART_X_TICK_MARGIN=8`、
  `CHART_Y_TICK_MARGIN=2`、`CHART_HEIGHT=184`。tooltip 光标颜色目前硬编码在各组件（`#94949c` 虚线竖线 /
  `#f3f3f4` 柱状底色）；template-core 草稿计划集中到 theme（spec User Story 21）。
- 图表数据形状约定为 `readonly Record<string, string | number>[]` + `categoryKey` + series `key`。

### 2.3 表格体系（`src/components/table/`）

- `SortableTable<T>`（`src/components/table/SortableTable.tsx`，client）：泛型、基于 open-source HeroUI
  `Table`（`Table.ScrollContainer` / `Table.Content` / `Table.Header` / `Table.Column` / `Table.Row` /
  `Table.Cell` / `Table.SortableColumnHeader`）。Props：
  - `ariaLabel: string`；
  - `columns: readonly SortableTableColumn<T>[]`，列定义 `{ id; header; sortable?; isRowHeader?; render: (row) => ReactNode }`；
  - `rows: readonly T[]`；`getRowKey: (row) => string | number`；
  - `defaultSort?: { column: string; direction: "ascending" | "descending" }`；
  - `compare?: (columnId, direction) => ((a,b)=>number) | undefined` —— 排序**由调用方注入纯比较器**（可在
    Vitest 单测，见 `src/lib/employees.ts` / `src/lib/orders.ts`）；
  - `renderRowActions?: (row) => ReactNode`（渲染工具条末尾 `actions` 列）、`rowActionsHeader?="Actions"`；
  - `tableClassName?`（列宽/最小宽度/单元格 padding 等修饰类）。
  - 排序状态是内部 `useState`；空行集只渲染表头，**没有空态文案**；没有分页、没有行选择、没有加载态。
- `RowActionButtons`（`src/components/table/RowActionButtons.tsx`）：props `{ actions: readonly { label; icon;
  tone?: "default" | "danger" }[] }`，32px 圆形图标按钮（View/Edit 用 tertiary，Delete 用 `danger-soft`），
  `data-slot="row-actions"`；不传回调时是 inert No-op（当前模板就是这样用）。
- 静态表格可参考 `src/components/analytics/TopPagesSection.tsx`（直接用 `Table` 且固定列宽）。
- 入口 `src/components/table/index.ts` 导出 `SortableTable`、`RowActionButtons` 及类型。

### 2.4 浮层 / 弹窗 / 反馈（现状）

- 实际使用的 HeroUI 浮层：
  - `Sheet`：仅 `AppShell` 移动端导航；
  - `Dropdown` + `Dropdown.Popover`/`Menu`/`Item`：`OrdersControls`（Status、Date range 过滤器，均 No-op）、
    `DashboardToolbar`（Change period 菜单，No-op）、`TrackerCard`（`trigger="contextMenu"` 右键菜单，
    Move to/Delete 真正可用）；
  - `Select` + `Select.Popover`/`ListBox`：`SalesPerformanceCard` 的周期下拉（真正切换图表）、`Settings`
    的 Province/Currency 下拉（表单提交）。
- **未使用**：`Dialog`、`Modal`、`AlertDialog`、`Drawer`、`Toast`、`Pagination`、`Skeleton`、`Spinner`、
  `Tooltip`、`EmptyState`、`Switch`、`RadioGroup`。模板中没有任何弹窗/确认框/通知组件封装。
- `@heroui/react` 3.2.9 安装包提供这些组件（`node_modules/@heroui/react/dist/components/` 下有
  `modal`、`alert-dialog`、`drawer`、`sheet`、`popover`、`toast`、`pagination`、`skeleton`、`spinner`、
  `tooltip`、`empty-state`、`switch`、`radio-group`、`separator`、`tabs`、`accordion`、`progress-bar`、
  `scroll-shadow`、`search-field`、`date-picker` 等；`components/index.d.ts` 有对应导出），Web 控制台可以直接
  用这些基础件新增 `Modal`/`AlertDialog`/`Toast`/`Pagination`/`Skeleton`/`EmptyState` 封装，不需要引入新依赖。
- 已有的轻量浮层基础：`Tooltip` 只用于图表（Recharts `Tooltip` + `ChartTooltipContent`）；`Accordion`
  在 `/help` FAQ 使用；`Separator` 在 Settings；`ProgressBar` 在 TrackerCard；`ScrollShadow` 在 TrackerBoard。

### 2.5 表单与输入模式（尚无通用 Form 组件，只有页面内模式）

- `SearchField`（HeroUI）+ `SearchField.Group`/`SearchIcon`/`Input`/`ClearButton` 的两种样式：
  - Dashboard 员工搜索 `src/components/dashboard/EmployeesSection.tsx`：白底胶囊 `rounded-xl bg-white`，
    真实过滤（`filterEmployees`）；
  - Orders 搜索 `src/components/orders/OrdersControls.tsx`：灰底 `bg-[#ebebeb]`，本地清除但不生效（No-op）。
- `Settings` 页（`src/app/(app)/settings/page.tsx`）内有三个**页面局部**小封装，可抽取复用：
  `FormRow`（左标签+说明、右控件的两栏网格 `md:grid-cols-[minmax(0,1fr)_minmax(0,1.5fr)]`）、
  `Field`（`TextField` + `sr-only Label` + `Input`，props `{ label; name; placeholder; type? }`）、
  `FieldSelect`（`Select` + `ListBox`，props `{ label; name; placeholder; options: { id; label }[] }`）；
  页面本身是原生 `<form method="get">`（无提交处理、无校验、无错误提示）。
- `Checkbox`（圆角 `rounded-full` 变体）、`TextArea`（`maxLength`）、`Button type="reset"/"submit"` 用法见同文件。
- 无表单校验、无 React Hook Form / zod、无 server action。

### 2.6 其他可参考的小件

- `src/components/icons.tsx`：38 个自有 24×24 viewBox、16px 默认尺寸、`currentColor` 描边 SVG 图标
  （`ArrowDown/Right/Up`、`Bell`、`Book`、`Calendar`、`ChartBar`、`ChatBubble`、`CheckCircle`、`ChevronDown/Up`、
  `CirclePlay`、`CircleQuestion`、`Close`、`Columns`、`Copy`、`DottedCircle`、`ExternalLink`、`Eye`、`Filter`、
  `Funnel`、`Gear`、`Home`、`LifeBuoy`、`ListCheck`、`LogOut`、`Menu`、`MoreVertical`、`PanelLeft`、`Pencil`、
  `Plus`、`Receipt`、`Refresh`、`Search`、`Sort`、`Timer`、`Trash`、`UserPlus`；另导出 `IconProps`）。
  无 icon 库依赖。
- `src/components/avatarTones.ts` + `src/lib/avatarTone.ts`：6 种渐变头像色调
  `"blue-light" | "sky" | "emerald" | "rose" | "indigo" | "green-dark"` 到 CSS `linear-gradient` 的映射；
  调用方以 `Avatar` + `Avatar.Fallback style={{ backgroundImage: AVATAR_TONE_GRADIENT[tone] }}` 渲染
  首字母头像（Sidebar、EmployeesSection、OrdersTable、TrackerCard 重复该模式）。
- 共享类型模块：`src/lib/avatarTone.ts`（`AvatarTone`）、`src/lib/trend.ts`（`Trend`/`TrendColor`）、
  `src/lib/sort.ts`（`SortDirection`）。
- `src/components/analytics/RangeSelector.tsx`：自实现 `role="radiogroup"` 分段时间选择（7D/30D/90D/12M，
  键盘方向键 + 左右循环、选中白底胶囊），当前仅外观（选中态不驱动数据）。可作为用量页时间范围的起点，但需改成受控。
- `src/components/analytics/TopPagesSection.tsx`：静态 HeroUI `Table` 展示 Path/Views/Avg. time/Bounce/Trend，
  带 `TrendChip`，可作"固定列宽只读表"参考。
- `src/components/dashboard/EmployeesSection.tsx`：节标题 + 计数 `Chip` + 工具按钮 + 可用的 SearchField +
  SortableTable + Copy ID 按钮（`navigator.clipboard.writeText` 静默复制）——直接对应"成员列表/API Key 列表"
  的布局模式。
- `src/components/tracker/`：`TrackerBoard.tsx`（drag/drop HTML5 + 列内插入位置计算）、`TrackerCard.tsx`
  （右键菜单、ProgressBar、叠放头像）、`TrackerRibbon.tsx`（`KpiGroup` 用法）。看板本身对控制台 v1 无直接用途，
  但拖拽/右键菜单不是 v1 页面所需。
- `src/app/(app)/help/page.tsx`：三列 `Card` 网格（`Card.Header` 内含圆角图标块 `bg-accent-soft text-accent`、
  `Card.Title`、`Card.Description`，`Card.Footer` 链接）、`Accordion` FAQ、`footer` 提示——是"接入文档"
  页布局的现成参考。

---

## 3. 数据来源、样式 / token 体系、响应式与暗色模式

### 3.1 数据层

- **没有任何服务端数据层**：无 API route、无 `fetch`、无 `use server`、无 middleware、无数据库客户端
  （`src/` 全仓搜索；`GLOSSARY.md` "Sample Data: … no API layer exists yet"）。
- Mock/示例数据集中在 `src/lib/*.ts`，均为确定性常量 + 纯函数，并配 Vitest 单测：
  - `src/lib/dashboard.ts`：`DASHBOARD_TABS`（Overview/Sales/Expenses）、`DASHBOARD_PERIODS`、
    `DASHBOARD_KPIS: { title; value; trend: Trend }[]`（4 项）。
  - `src/lib/dashboard-charts.ts`：`DASHBOARD_SALES_PERIODS`、`DASHBOARD_SALES_STATS`、
    `DASHBOARD_SALES_DATA`（12 点 `{ label, sales }`）、`DASHBOARD_SALES_Y_TICKS`、
    `getSalesSeriesForPeriod(periodId)`；`DASHBOARD_TRAFFIC_LEGEND`（`{ id, label, colorVar: "--chart-2"|"--chart-4" }`）、
    `DASHBOARD_TRAFFIC_STAT`、`DASHBOARD_TRAFFIC_DATA`（12 月 `{ month, organic, paid }`）、`formatTrafficTick`。
  - `src/lib/employees.ts`：`Employee = { id, name, email, role, workerType, avatar: { initials, tone } }`、
    `EMPLOYEES`（6 行）、`EMPLOYEE_COUNT_CHIP`、`filterEmployees(employees, query)`（name/email 大小写不敏感子串）、
    `employeeComparator` / `sortEmployees`（member/role/workerType）。
  - `src/lib/orders.ts`：`Order = { id, customer, email, status: "Paid"|"Pending"|"Refunded"|"Failed", total, date,
    avatar }`、`ORDERS`（5 行）、`ORDER_STATUS_OPTIONS`、`ORDER_DATE_RANGE_OPTIONS`、
    `ORDER_STATUS_CHIP_COLOR`、`formatOrderTotal`、`formatOrderDate`、`orderComparator` / `sortOrders`（orderId/status/total/date）。
  - `src/lib/tracker.ts`：`TrackerCardContent`、`TRACKER_COLUMNS`、初始 2/2/1 看板、`moveCard`、`deleteCard`、
    `trackerReducer`、`columnCounts`、`ribbonCells`、`moveTargets`。
  - `src/lib/analytics.ts`：`ANALYTICS_KPIS`（含 `sparkline: readonly number[]` 与 `sparklineColor` 的 CSS 变量）、
    `ANALYTICS_SESSIONS` / `ANALYTICS_SESSIONS_DATA`（30 天 `{ date, sessions, users }`）、
    `ANALYTICS_DEVICES`（`{ id, name, value, display, colorVar }`）、`deviceShares`、
    `ANALYTICS_CHANNELS`（10 渠道 `{ channel, sessions }`）、`ANALYTICS_TOP_PAGES`
    （`{ path, views, avgTime, bounce, trend }`）、`formatSessionsTick`、`formatChannelTick`、`formatViews`、
    `buildDailyLabels`、`splitChannelLabel`。
  - `src/lib/help.ts`：`SUPPORT_CARDS`、`FAQ_ITEMS`、`SUPPORT_EMAIL`、`SUPPORT_MAILTO`。
- 模式：**数据形状定义与格式化/过滤/排序纯函数放 `src/lib/`，组件只做渲染**（`README.md` Testing seams）。
  客户端状态有两种范例：组件本地 `useState`/`useMemo`（搜索、排序、Sales 周期），以及 `useReducer` + 纯 reducer
  （Tracker 页 `src/app/(app)/tracker/page.tsx`）。
- 对控制台的含义：接入真实 API 时这一层整层替换为 server/client fetch 数据访问层；类型与格式化函数可保留，
  但 mock 常量全部是 replica 专用内容，将随模板 template-core 化被删除（`.scratch/template-core/spec.md`）。

### 3.2 样式与 token

- `src/app/globals.css`：`@import "tailwindcss"; @import "@heroui/styles";` 后定义：
  - `@theme { --font-sans: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue",
    "Noto Sans", Arial, sans-serif; }`（系统字体，无 webfont）；
  - `@layer base` 的 `:root, .light, [data-theme="light"]` 覆盖 token：`--background #f5f5f5`、
    `--foreground #18181b`、`--surface #ffffff`、`--overlay`、`--muted #71717a`、`--default #ebebec`、
    `--accent #0485f7`、`--success #17c964`、`--danger #ff383c`、`--warning #f5a524`、
    `--separator #e4e4e7`、`--border #dddee0`；
  - 图表色阶 `--chart-1: oklch(0.48 0.17 254)`、`--chart-2 #005fce`、`--chart-3 #0485f7`（accent）、
    `--chart-4 #42acff`、`--chart-5 oklch(0.82 0.1 240)`；
  - `@layer components { .card { border-radius: 1rem; } }`（模板卡片圆角 16px，HeroUI 默认 24px）；
  - `html, body` 用 `var(--background)` / `var(--foreground)`。
- 组件里大量使用 HeroUI 语义类（`bg-background`、`bg-surface`、`bg-default`、`text-muted`、`text-foreground`、
  `border-separator`、`bg-accent-soft`、`text-accent`、`ring-focus`）以及 Tailwind 4 原子类；
  少数地方有硬编码颜色（如 Orders 搜索 `#ebebeb`、RangeSelector `bg-[#ebebeb]`、图表恒定 `#666`/`#ccc`），
  暗色化时需清理。
- 没有 CSS Modules、Sass 或独立样式文件；所有样式就在 `.tsx` 的 className 与 `globals.css`。
- 图标是自有 SVG，字体系统栈，不加载任何远程图片（`README.md` clean-room constraint）。

### 3.3 暗色模式现状

- **完全不支持**：无 `dark:` 变体使用、无主题切换 UI、`src/app/layout.tsx` 固定 `data-theme="light"`，
  `globals.css` 注释要求仅 light；`e2e/sidebar.spec.ts` 断言 "no theme toggle exists anywhere (light only)"，
  `e2e/shell.spec.ts` 断言系统 preference 为 dark 时仍为浅色。
- 底层可行路径：`@heroui/styles` 已为 `[data-theme="dark"]` 提供完整 dark token
  （`node_modules/@heroui/styles/dist/heroui.min.css` 中 `data-theme=dark` 定义 `--background`、`--surface`、
  `--overlay`、`--muted`、`--default`、`--separator`、`--border` 等 oklch 值）；模板在 `globals.css` 用
  `[data-theme="light"]` 覆盖了这些 token。接入暗色需：为 `[data-theme="dark"]` 补充同等覆盖（含 `--chart-*`），
  增加主题切换器与持久化（如 `cookie`/`localStorage`，首屏避免闪烁），清理硬编码色值，并补 Playwright 断言。
  这属于**新增工作**，不是模板现有能力。

---

## 4. 测试与构建配置

### 4.1 脚本与依赖（`package.json`）

- `scripts`：`dev` (next dev)、`build` (next build)、`start`、`lint` (eslint)、`typecheck` (`tsc --noEmit`)、
  `test` (`vitest run`)、`test:watch`、`test:e2e` (`playwright test`)、`screenshots` (`node scripts/screenshots.mjs`)。
- `dependencies`：`@heroui/react` 3.2.9、`@heroui/styles` 3.2.9、`next` 16.5.3、`react`/`react-dom` 19.3.1、
  `recharts` ^3.11.3。
- `devDependencies`：`@playwright/test` ^1.66.0、`@tailwindcss/turbopack` 4.3.3、`tailwindcss` 4.3.3、
  `typescript` ^5、`vitest` ^5.1.2、`@vitest/coverage-v8` ^5.1.2、`eslint` ^10、`eslint-config-next` 16.5.3、
  `@types/node` ^20、`@types/react`/`@types/react-dom` ^19。
- `packageManager: "pnpm@10.33.3"`；`pnpm-workspace.yaml` 仅 `ignoredBuiltDependencies: [sharp, unrs-resolver]`；
  Node 24（`README.md` Requirements）。仓库无 CI workflow 文件（无 `.github/`）。

### 4.2 Next / TS / ESLint

- `next.config.ts`：`cacheComponents: true`、`partialPrefetching: true`、`agentRules: false`、
  `experimental.agentUpgrade: false`；`turbopack.rules["*.css"]` 使用 `@tailwindcss/turbopack` loader。
- `tsconfig.json`：`strict: true`、`noEmit`、`moduleResolution: "bundler"`、`jsx: "react-jsx"`、
  `paths: { "@/*": ["./src/*"] }`、`include` 里含 `.next/types/**/*.ts` 与 `.next/dev/types/**/*.ts`
  （所以需要 `next typegen`/`next build` 后 `typecheck` 才完整，见 `README.md`）。
- `eslint.config.mjs`：`eslint-config-next/core-web-vitals` + `typescript`，忽略 `.next/**`、`out/**`、
  `build/**`、`next-env.d.ts`，以及测试产物 `test-results/**`、`playwright-report/**`、`blob-report/**`、
  `coverage/**`、`e2e-artifacts/**`。

### 4.3 Vitest（纯逻辑单测）

- `vitest.config.ts`：`environment: "node"`，alias `@` → `./src`，`include: ["src/**/*.test.ts", "src/**/*.test.tsx"]`。
- 7 个文件、约 81 条 `it`/`test` 声明（含 1 个 `it.each` 6 组参数；`README.md` 写 7 files / 86 tests）：
  `src/lib/analytics.test.ts`（19）、`tracker.test.ts`（15）、`employees.test.ts`（14）、`orders.test.ts`（14）、
  `dashboard-charts.test.ts`（9）、`navigation.test.ts`（6 + `it.each`）、`dashboard.test.ts`（3）。
- 无 React 组件测试（无 jsdom、无 @testing-library）；不测 `src/components/**`。

### 4.4 Playwright E2E

- `playwright.config.ts`：`testDir: "./e2e"`，`fullyParallel`，CI 上 `retries: 2`、`forbidOnly`，reporter `list`，
  `outputDir: "test-results"`；`use.baseURL = http://127.0.0.1:${PLAYWRIGHT_PORT ?? 3100}`、`trace: "on-first-retry"`；
  两个 project：`desktop`（chromium 1440×900）与 `mobile`（chromium 390×844、`isMobile`、`hasTouch`）；
  `webServer` 执行 `pnpm build && pnpm exec next start -p ${PORT} -H 127.0.0.1`（timeout 180s，
  `reuseExistingServer: !CI`）。
- 14 个 spec、约 126 条 `test` 声明（含按 viewport 跳过的桌面/移动专用用例）：
  `shell`、`sidebar`、`responsive`、`layout`、`dashboard-toolbar`、`dashboard-kpi`、`dashboard-charts`、
  `dashboard-employees`、`orders`、`tracker`、`analytics`、`settings`、`help`、`parity`。
  公共 helper：`e2e/helpers.ts`（`isDesktop` 按 viewport ≥768；`tint` 用 canvas 把 oklab/alpha 背景合成为 sRGB）、
  `e2e/routes.ts`（`ROUTES` 与 `DOCUMENT_TITLE` 常量）。
- 断言风格是行为/可见性/无障碍角色与名称/计算样式/几何尺寸（如 sidebar 240px、header 64px、wrapper 宽度、
  行高 57px、搜索胶囊背景色），不测内部实现；`parity.spec.ts` 是对照 reference 截图的跨路由视觉度量。
- `scripts/screenshots.mjs`：Playwright 脚本，构建并在 3101 端口起服务，抓 6 路由桌面/移动截图到
  `e2e-artifacts/`（gitignored）；`reducedMotion: "reduce"` 让 Recharts 跳过入场动画。template-core 草稿计划删除此脚本。

### 4.5 模板改造中间态（影响复用基线）

- 当前工作树未提交的 `.scratch/template-core/spec.md` 描述了"admin template core"目标态：
  删除 replica 的 `/orders`、`/tracker`、`/analytics`、`/settings`、`/help` 页面及其组件/lib/测试；
  保留 `/` 作 Sample Page、新增 `/example`；把 `Kpi`、`KpiGroup`、`TrendChip`、`TitledCard`、
  `SortableTable`、`RowActionButtons`、`InitialsAvatar` 收拢到 `components/ui`；`TitledCard` 统一
  `useId` + `Card role="group" aria-labelledby` 模式；`ChartLegend` 提取为图表组件；删除全部 No-op 控件；
  Sidebar 添加 `user` prop；单一 Route Config 取代分散导航常量；`PageContainer` 宽度收敛为 `wide | narrow`。
  `docs/adr/0002-admin-template-core.md` 已落库为决策记录（但 `src/` 尚未实施）。
- 因此，在 `web/` 落地时建议：**以 template-core 的 Primitive 分层（shell / ui / charts）为复用基线**，
  不要复制 replica 的页面级组件与 mock 数据；若需对照旧 6 页实现，可从 tag `archive/dashboard-replica` 取。

---

## 5. 控制台 6 类页面的复用 / 替换 / 新增映射

约定：**直接复用** = 源码可基本原样复制（改 import 路径/文案）；**改造复用** = 接口或行为需改；
**新增** = 模板没有、需基于 `@heroui/react` 自建。

### 5.1 概览（Overview）

- 直接复用：`AppShell`/`AppHeader`/`Sidebar`/`PageContainer`（`src/components/shell/`）、`Kpi`（`src/components/kpi/`）、
  `MultiLineChart`/`VerticalBarChart`/`DonutChart`/`HorizontalBarChart`/`Sparkline`/`ChartTooltipContent` + `theme.ts`
  （`src/components/charts/`）、`SortableTable`+`RowActionButtons`（最近调用列表）、`RangeSelector`
  （外观，需改造）、`Tabs` 用法参考 `DashboardToolbar`（`src/components/dashboard/DashboardToolbar.tsx`）。
- 改造复用：`RangeSelector` 改为受控并驱动数据刷新；`Kpi` 可复用（数据来自概览接口的 KPI 摘要模型）；
  图表数据契约从 `src/lib/dashboard-charts.ts` 改为 API 响应模型；`TrendChip` 的趋势颜色映射可保留，
  但百分比文案来自后端。
- 替换（丢弃 replica 内容）：`DashboardToolbar` 的 Refresh/Monthly/Download No-op 控件（改成真实刷新/导出）、
  `SalesPerformanceCard`、`TrafficSourceCard`、`EmployeesSection`、`DashboardToolbar` 内的 mock 周期与 tab，
  以及 `src/lib/dashboard.ts`、`src/lib/dashboard-charts.ts` 的 sample data。Done 时也要清理 `kpi`/`charts`
  对 replica 数据的假设。
- 新增：请求状态（加载骨架、错误、空数据）与刷新/时间范围联动；若需要"最近异常/告警"列表可新增 Card 组合；
  概览访问 `/usage`、`/logs` 的跳转链接。无需新增依赖。

### 5.2 API Keys

- 直接复用：`PageContainer`、`SortableTable<T>`（列：名称/前缀掩码/状态/创建时间/最后使用时间/操作）、
  `RowActionButtons`（重命名、吊销等操作，模板目前不传 `onPress`，需接回调）、HeroUI `Chip` 状态标签
  （可仿 `ORDER_STATUS_CHIP_COLOR` 做 Key 状态色）、`SearchField`（参考 `EmployeesSection` 真实过滤）、
  `Dropdown`/`Select`（状态/项目筛选）、`Chip` 的"一次性明文 Key 展示"可参考 `Card` + `CopyIcon` 按钮模式。
- 改造复用：`SortableTable` 需支持行操作回调（`RowActionButtons` 的 `RowActionButton` 目前没有 `onPress`
  字段——需扩展为 `{ label, icon, tone?, onPress? }`）；排序比较器改按 Key 字段；可仿 `TopPagesSection` 的
  固定列宽；`Settings` 的 `FormRow`/`Field`/`FieldSelect` 抽取成共享表单组件用于"新建 Key / 重命名"表单。
- 新增：**创建 Key 弹窗**（HeroUI `Modal` + `TextField`/`Select` 配额/项目，提交后一次性展示明文 Key 与
  复制按钮）、**吊销确认弹窗**（`AlertDialog` 或 `Modal`）、**Toast** 反馈（复制成功/创建成功/错误）、
  列表分页或游标加载（HeroUI `Pagination`/"Load more"）、空态（`EmptyState` 或自绘）、行级加载/禁用态、
  "复制后刷新" 的一键复制 Key 前缀、权限控制（Owner/Admin/Developer/Viewer 的按钮可见性，依赖 #9 权限矩阵）。
  模板中没有任何 Dialog/Toast/Pagination 用法，需新写封装与 Playwright 覆盖。

### 5.3 用量（Usage）

- 直接复用：`Kpi`+`Sparkline`（总量/输入/输出/成本等指标卡）、`MultiLineChart`（按时间序列，如 token/请求趋势）、
  `VerticalBarChart`（按日/模型柱状）、`HorizontalBarChart`（按模型/项目排行）、`DonutChart`（模型/渠道占比）、
  `ChartTooltipContent`/`theme.ts`、`RangeSelector`（改受控）、`Tabs`（按维度切换）、`Dropdown`/`Select`
  （模型/项目筛选）、`SortableTable`（明细表）、`PageContainer`。
- 改造复用：`RangeSelector` 支持自定义日期区间时的联动（模板只有预设 7D/30D/90D/12M，且为无状态外观）；
  图表组件接受服务端数据/空序列时要处理 `yTicks` 推导（目前 `yTicks` 必填且由调用方手写，实时数据需计算 nice ticks
  或允许空数据）；数字/时间/费用格式化函数需新建（模板只有 `formatViews`/`formatTrafficTick` 等简单示例）。
- 替换：`src/lib/analytics.ts` 的 sample data 以及 `AnalyticsHeader`/`AnalyticsKpis`/`SessionsOverTimeCard`/
  `TrafficByDeviceCard`/`TopChannelsCard`/`TopPagesSection` 的 replica 文案与硬编码数字；`DashboardToolbar`
  的 replica 周期选项。
- 新增：日期范围与分组粒度选择（可按需引入 HeroUI `DatePicker`/`DateRangePicker`，模板未用）、导出 CSV/JSON
  操作、图表空态/加载错误态、口径说明 tooltip（HeroUI `Tooltip` 可用）、按 request/model 的 drill-down 链接。

### 5.4 调用记录（Call logs）

- 直接复用：`SortableTable<T>` + `RowActionButtons`（模板已验证其适合"列定义 + 比较器"的数据表）、
  `SearchField` 模式（按 request id 搜索）、`Dropdown` 过滤器模式（状态/模型/项目/时间范围）、
  `Chip` 状态颜色（success/warning/danger/default 对应 2xx/429/5xx）、`TrendChip` 可选展示耗时变化、
  `CopyIcon` 复制 request id 模式（`EmployeesSection`）、`PageContainer`（`wide`）。
- 改造复用：`SortableTable` 需要新增：**分页/无限滚动**（模板缺）、**服务端排序或游标**（内部排序仅适合小数据）、
  **行点击/查看详情**（行动作目前仅图标按钮）、**加载/空/错误态**、可固定列宽；筛选应真正驱动查询
  （模板 Orders 控件是 No-op）；表格行数变多时需虚拟滚动或分页（模板无）。
- 新增：**请求详情抽屉或弹窗**（按 request id 展示请求/响应元数据、失败错误码与消息、耗时、token 用量；
  可用 HeroUI `Drawer`/`Modal`/`Sheet`，模板中只有移动端导航 `Sheet` 可参考）；分页组件（HeroUI `Pagination`）；
  详情深链接（URL query `?request_id=`，模板无 query 处理示例）；复制/展开长文本（代码块样式需新增）；
  时间列本地时区格式化；空态与加载骨架；超时/流式失败的特殊标记（按 #11 页面规格细化）。

### 5.5 项目与成员（Project & members）

- 直接复用：`Settings` 页的 `FormRow` + `Field` + `FieldSelect` + `Separator` + `Checkbox` 表单模式
  （`src/app/(app)/settings/page.tsx`，需抽成共享组件）、`TextArea`/`TextField`/`Select`/`Button` 用法、
  `PageContainer width="settings"`（或 `wide`）、`SortableTable<Member>` + `RowActionButtons`（成员列表）、
  首字母 `Avatar` + `AVATAR_TONE_GRADIENT` 模式（成员头像）、`Chip` 角色标签、`SearchField`、
  `Card`（角色/权限说明卡）、`Tabs`（项目设置 / 成员 / 配额分页签，参考 `DashboardToolbar` 的 Tabs 结构）。
- 改造复用：`Settings` 的页面局部表单组件抽到 `components/ui/` 并扩展为受控（当前原生 GET form 无校验、无错误反馈）；
  模板没有 `Switch`/`RadioGroup` 用法（可用 HeroUI 对应组件做角色单选/启用开关）；成员表排序比较器按 Name/Role/Joined。
- 新增：**邀请成员弹窗/流程**（`Modal` + 邮箱/角色表单 + 成功 Toast；HeroUI `TextField`/`Select`）、
  更改角色与移除成员的确认弹窗（`AlertDialog`/`Modal`）、角色权限矩阵展示、项目切换/创建项目表单、
  配额展示（`ProgressBar` 在 `TrackerCard` 有用法可借鉴）、邀请接受页（若按 #11 需要，独立路由，模板无认证页）、
  表单校验与提交状态、空态与错误态。

### 5.6 接入文档 / 错误码（Integration docs）

- 直接复用：`PageContainer`（`help` 或 `wide`）、`Help` 页的 `Card` 三列网格（图标块 + 标题 + 描述 + 链接，
  `src/app/(app)/help/page.tsx`）、`Accordion`（FAQ / 错误码分组）、`Tabs`（curl / Python / Node 等示例切换）、
  `Table` 静态表（错误码表：HTTP 状态/错误码/含义/处理建议，参考 `TopPagesSection` 的 `Table` 结构）、
  `Link`/`Button`（复制按钮，`CopyIcon`）、`Chip`（错误码分类）。
- 改造复用：`Help` 页的卡片内容与 mailto 页脚换成平台文档入口；`Accordion` 面板内容改为错误码条目；
  `Table` 需改成多列可读文本（当前模板表格只演示了数值/路径）。
- 新增：**代码块组件**（等宽字体、横向滚动、复制按钮、语言标签——模板无任何 `<pre>`/代码高亮依赖，
  需自建或引入轻量高亮库）、OpenAI-compatible endpoint 与 `/v1/chat/completions` 请求/响应示例、
  SSE 流式示例、认证头（Bearer Key）与限流/429 语义说明、错误码搜索或锚点导航、版本切换（`/v1`→`/v2`）、
  "复制 API Key 格式示例"安全提示。文档页可用纯静态 Server Component 渲染（template-core 草稿计划把
  Sample Page 改为 Server Component，可一并采用）。

### 5.7 跨页公共缺口（所有页都可能需要）

- **认证/会话/未授权跳转**：模板无 auth、无 middleware、无登录页、无 401 处理、无路由守卫——属于全新新增。
- **数据获取层**：模板无任何 fetch/缓存/错误边界/loading.tsx；控制台需新增 Next.js 数据获取策略
  （RSC 或客户端带 token 请求、401 跳转登录、统一错误边界、骨架屏/空态），并决定 API base URL 与代理配置
  （`next.config.ts` 目前没有任何 rewrites/proxy）。
- **主题**：只有浅色；暗色 token 覆盖与切换器、`localStorage`/cookie 持久化、E2E 断言均为新增。
- **通知/确认类交互**：Modal / AlertDialog / Toast / Tooltip / Pagination / EmptyState 模板均无封装，
  但 `@heroui/react` 3.2.9 已内置对应原语，可按需新建 `src/components/ui/` 封装。
- **每页 metadata 与文档标题**：模板只有根 layout 的全局 title，无 per-route metadata；template-core 草稿计划
  增加 `<route title> · Admin Template` 的标题模板（`.scratch/template-core/spec.md` User Story 16）。
- **国际化/本地化**：模板纯英文文案硬编码，无 i18n 机制；若控制台需中/英需另立方案（地图 #1 列为 Not yet specified）。
- **Playwright/Vitest 脚手架**：`playwright.config.ts`、`vitest.config.ts`、`e2e/helpers.ts` 的双 viewport 配置可
  直接沿用作为 `web/` 测试底座，但需替换 `e2e/routes.ts`、所有 replica spec 的断言与 `scripts/screenshots.mjs`。

---

## 6. 主要来源索引（按文件）

- 配置：`package.json`、`next.config.ts`、`tsconfig.json`、`eslint.config.mjs`、`vitest.config.ts`、
  `playwright.config.ts`、`pnpm-workspace.yaml`、`.gitignore`。
- 应用外壳与路由：`src/app/layout.tsx`、`src/app/globals.css`、`src/app/(app)/layout.tsx`、
  `src/app/(app)/{page,orders/page,tracker/page,analytics/page,settings/page,help/page}.tsx`、
  `src/lib/navigation.ts`、`src/lib/layout.ts`、`src/components/shell/{AppShell,AppHeader,Sidebar,PageContainer}.tsx`。
- 组件：`src/components/kpi/{Kpi,TrendChip,index}.tsx|ts`、
  `src/components/charts/{BarChart,LineChart,Sparkline,DonutChart,HorizontalBarChart,ChartTooltip,theme,index}.ts*`、
  `src/components/table/{SortableTable,RowActionButtons,index}.tsx|ts`、
  `src/components/{dashboard,orders,tracker,analytics}/*`、`src/components/icons.tsx`、
  `src/components/avatarTones.ts`。
- 数据与逻辑：`src/lib/{dashboard,dashboard-charts,employees,orders,tracker,analytics,help,trend,sort,avatarTone,navigation}.ts`
  及同目录 `*.test.ts`（共 7 个）。
- 测试与脚注：`e2e/*.spec.ts`、`e2e/{routes,helpers}.ts`、`scripts/screenshots.mjs`、`README.md`、`GLOSSARY.md`。
- 模板改造草稿（未提交，仅作方向参考）：`.scratch/template-core/spec.md`、`docs/adr/0002-admin-template-core.md`。
- HeroUI 组件清单与深色 token：`node_modules/@heroui/react/dist/components/`（`index.d.ts` 导出 `modal`、
  `alert-dialog`、`drawer`、`sheet`、`popover`、`toast`、`pagination`、`skeleton`、`spinner`、`tooltip`、
  `empty-state`、`switch`、`radio-group`、`date-picker` 等）、`node_modules/@heroui/styles/dist/heroui.min.css`
  （`data-theme=dark` token 分支）。

## 7. 待确认/与其他 ticket 衔接

- 控制台页面内容与交互细节以 #11（开发者控制台信息架构与页面规格）为准；本文件只定位模板复用/替换/新增点。
- API Key 会话、RBAC 可见性与邀请流程以 #8/#9/#3 为准；用量/调用记录的请求参数、错误码口径以 #5/#7/#12 为准。
- 在 `web/` 施工前需拍板：以模板当前 HEAD 为基线，还是先合并 `.scratch/template-core/spec.md` 的
  template-core 改造（影响 `components/ui` 路径、Route Config、`PageContainer` 宽度枚举与 Sample Page 删除）。