# TradingView 与 Webhook

普通价格、指标和股票告警可使用独立的通知入口。它们继续使用飞书通知。 [普通告警配置](Notifications.md)

在 TradingView 为策略创建新告警，选 **仅订单成交**，消息填 `{{strategy.order.alert_message}}`。Pine 里的 `alert_message` 应发送完整 JSON。修改脚本或输入后，重新创建告警以使用新配置。Webhook URL 为 `https://你的域名/api/v1/webhook/策略ID`。TradingView 的 Webhook 功能要求账户启用双重验证。 [TradingView 告警说明](https://www.tradingview.com/pine-script-docs/concepts/alerts/) · [Webhook 配置](https://www.tradingview.com/support/solutions/43000529348-how-to-configure-webhook-alerts/)

下例是永续开多，时间和信号 ID 由发送方替换后再发出。

```json
{
  "secret": "策略专用 Webhook Secret",
  "signal_id": "btc-1764878400000-open-long",
  "symbol": "BTC/USDT:USDT",
  "action": "open_long",
  "order_type": "market",
  "quantity_percent": "10",
  "timestamp": "2025-12-04T20:00:00Z"
}
```

| 字段 | 含义 |
| --- | --- |
| `signal_id` | 同一策略内每次决策唯一，重发时沿用原值。允许字母、数字、点、下划线和连字符，最多 128 字符 |
| `timestamp` | 发送时间，使用 RFC 3339，作为记录保留。下单任务从网关收件时间开始计算有效期。TradingView 消息框中可用 `{{timenow}}`，Pine 自行拼 JSON 时应生成时间字符串 |
| `symbol` | 用于订单路由。现货示例为 `BTC/USDT`，永续示例为 `BTC/USDT:USDT`。Bybit 实盘自动识别路由也可接收 `BYBIT:SOLUSDT.P` |
| `action` | 现货 `buy`、`sell`，永续 `open_long`、`open_short`、`close_long`、`close_short`、`reverse_long`、`reverse_short` |
| `order_type` | `market` 或 `limit`。限价单还须传正数字符串 `price`。远端反转限市价 |
| `quantity` / `quantity_percent` | 两者择一。数量单位是基础币，百分比是大于 0 且不超过 100 的字符串 |
| `reason`、`trigger_price`、`source_ticker`、`source_name` | 可选的飞书展示信息。`trigger_price` 是策略触发价。订单限价填写 `price` |

HTTP `202` 表示告警和任务已落库，`200` 表示重复信号，`401` 表示鉴权失败，`422` 表示信号格式有误。成交状态以网关订单查询及交易所记录为准。
