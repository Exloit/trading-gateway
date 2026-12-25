# 2026-12-25 Binance PM 风控开关

用户要求 Binance 组合保证金永续策略的单笔名义金额上限、最大仓位分别在后台动态配置，新建默认关闭，按实时可用保证金的 95% 开仓。

- `internal/api/console/console.js`：为 Binance PM USDT 永续策略增加两个独立开关。各上限关闭时不保存对应值，已配置的上限编辑时保留；原来含两个上限的旧策略在保留两项时沿用原数量模式。新的预算路由保存 `margin_budget_only`、`balance_percent`、`95`，其余市场的表单规则不变。
- `internal/testnet/worker.go`：复用已有实盘保证金预算模式，作用范围仅扩展到 Binance PM；可独立省略两项上限，启用时照常校验。不换算成截断数量，不改变平仓数量或反转流程。管理 API 保持原有持久化路由，修改不追溯已入队任务。
- `internal/testnet/worker_test.go`、`internal/api/strategy_risk_test.go`：新增数量换算、单独开关、拒单、非 PM 隔离、全平以及更新后新旧任务路由快照回归。`scripts/console-preview*` 新增模拟 PM 策略表单检查；`README.md`、OpenAPI 与 `docs/wiki/Accounts-and-Sizing.md` 说明切换方式。

验证：`gofmt`、三份 JavaScript 的 `node --check`、`git diff --check` 通过。Chromium 最初缺少共享库和字体；在临时目录提供运行库和字体（未安装系统包）后运行 `node scripts/console-preview-smoke.cjs`，桌面和手机预览通过。没有修改生产二进制或账户状态，未下单。按仓库规范未在本机编译 Go；待 GitHub Actions 构建后运行新增测试、隔离订单链路及发布验收。
