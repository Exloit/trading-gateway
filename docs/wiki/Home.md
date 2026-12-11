# TradingGateway 使用手册

TradingGateway 接收 TradingView 告警，持久化到 SQLite，并按策略绑定转发到指定交易账户。正常交易每条信号只路由到一家交易所，项目默认选 Bybit。Webhook URL 中填写明确的策略 ID。

| 功能 | 可用状态 |
| --- | --- |
| 本地模拟 | 支持现货市价和限价、撤单，以及 USDT 永续市价开平仓和反转 |
| Bybit | 现货和 USDT 永续通过测试网订单验收。实盘入口可配置 |
| Binance | 现货和 USDT 永续通过 Demo 订单验收。实盘提供标准合约和单独的 Portfolio Margin 入口 |
| OKX | 模拟盘已验收现货市价买卖和重启后撤单，以及单向全仓 USDT 永续市价开多及只减仓平多。实盘 USDT 永续持仓和交易账户现金余额可只读查看。不支持实盘下单 |
| 飞书通知 | 异步通知网关接收的信号。通过机器人回执确认送达 |
| 订单保护 | 重复信号去重、提交超时后的原单核对、暂停与重启恢复、金额和持仓限制 |

实盘默认关闭。已验收场景与待验收范围见测试报告。 [测试报告](https://github.com/Exloit/trading-gateway/blob/main/TEST_REPORT.md)

## 页面

- [快速开始](Quick-Start.md)
- [TradingView 与 Webhook](Webhook.md)
- [普通告警与飞书](Notifications.md)
- [账户、路由和数量](Accounts-and-Sizing.md)
- [部署、管理和排错](Operations.md)
- [测试与验收](Testing.md)
