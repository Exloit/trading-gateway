# 开发计划

1. 基础网关与持久化已验收。覆盖 Webhook、任务租约、去重、暂停和重启恢复，以及现货和永续本地模拟。
2. 六个公开市场的适配探针已通过。Binance Demo 与 Bybit Testnet 共四个市场通过 BTCUSDT 现货及 USDT 永续的远端订单联调。OKX 测试分支已通过模拟盘现货挂撤、重启和市价买卖，以及单向全仓 USDT 永续市价开多与只减仓平多；永续限价撤单、空头开平和反转未做远端验收。
3. Binance 和 Bybit 实盘入口已接入，待生产账户鉴权和订单验收。补齐远端执行剩余用例，包括逐仓、实际撮合部分成交和网关设置杠杆。
4. 补齐通用连接检查和审计查询，完成 Docker 和 macOS 实际部署验证，按 REQUIREMENTS 第 16 节收尾。

- 管理台第二版提供管理员 Web 登录和操作审计。

- 永续持仓后台页面与 Bybit、Binance 小时级对账已上线，待观察 Bybit 缓存命中。OKX 实盘另走 30 秒只读快照；不纳入交易或缓存平仓。
- 管理台视觉改版已上线。在隔离网关验证内嵌资源、回环访问及模拟成交，生产环境验证 HTTPS 页面与匿名拦截。
- Binance、Bybit 和 OKX 只读现货资产展示已完成构建和隔离/生产验收并上线。Binance 实盘和 OKX Demo 钱包可在后续有对应启用账户时补做独立只读比对。
- 飞书名称别名兼容已实现，待 Actions 回归及发布验收。上线前保留生产配置的精确别名，无需为本次源码提交清理。
- Binance PM 策略风控开关待 GitHub Actions 构建，使用模拟交易所验证 Webhook 到订单准备，再单独确认生产部署与账户启用。
- Webhook 密钥按用途和交易环境共享的设计已确认（[ADR 0006](decisions/0006-webhook-secret-scopes.md)）。通知频道同类复用和现有生产密钥的迁移仍待单独安排。
- 策略列表复制 Secret 已开发（[ADR 0007](decisions/0007-console-copy-strategy-secret.md)），待 Actions 构建、升级迁移和 HTTPS 管理台验收。
- 持仓页的测试账户显示筛选已通过本地桌面和手机验证，待 Actions 构建及生产验收。
