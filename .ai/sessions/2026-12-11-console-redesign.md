# 2026-12-11 · 管理台视觉改版

用户希望基于现有源码改进交易网关管理台的视觉。原前端由 Go 嵌入原生 HTML、CSS 和 JavaScript，以顶部导航、同权重的表格和正文展示为主。新工作台按监控和管理分组，首先展示交易暂停状态和当前任务数字，之后显示按环境和状态的明细。原接口只提供快照和近 24 小时收件的异常任务，不应画趋势图或将收件状态当作成交状态。

- `internal/api/console/`：深色侧栏和浅色工作区、移动端折叠菜单、可横向滚动的表格、状态标记、按账户的持仓卡片、折叠的 Webhook 详情、明确区分补单确认与普通操作。保留原请求、操作确认、权限、CSRF、单二进制部署方式和交易执行逻辑，不加前端生产依赖。
- `scripts/console-preview.mjs` 和 `scripts/console-preview-smoke.cjs`：纯本地模拟数据预览和可重跑的 Playwright 冒烟测试。配置写入及补单请求在预览中拒绝，登录仅切换虚拟会话。
- `docs/wiki/Operations.md` 和 `docs/wiki/Testing.md`：说明新布局、统计口径和预览方法。未发布或同步远程 Wiki。

验证：运行 `node --check` 检查三份 JS/Node 源码，`git diff --check` 检查空白；使用本机 Playwright 和缓存 Chromium 运行 `node scripts/console-preview-smoke.cjs`，通过桌面与 320px 视口。另验证 390px 及中间视口、宽表格不撑开页面、CSP 下加载无异常，并目视检查概览、信号、持仓和登录截图。主要标签及正文文字对比超过 4.5:1。未触发 GitHub Actions，未重新编译 Go，未访问生产网关或交易所。待用户确认设计后再按既有构建流程进行网关集成验收和部署。
