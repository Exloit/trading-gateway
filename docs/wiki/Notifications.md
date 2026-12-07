# TradingView 普通告警与飞书

普通告警通过 `POST /api/v1/notify/{channel_id}` 进入网关。适用于价格提醒、指标条件和股票信号。网关验证频道 Secret，将告警和飞书队列写入 SQLite，再异步通知。该入口没有交易账户绑定，也不生成订单任务。

## TradingView 设置

使用普通告警频道的 Webhook URL，例如 `https://你的域名/api/v1/notify/market-alerts`。在消息栏填写以下 JSON，并替换频道 Secret。

```json
{
  "secret": "普通告警频道的 Secret",
  "title": "价格突破",
  "symbol": "{{exchange}}:{{ticker}}",
  "message": "触发价格：{{close}}",
  "timestamp": "{{timenow}}"
}
```

`title`、`message`、`timestamp` 必填。`symbol` 和 `source_name` 可选，用于飞书展示。网关优先使用配置的中文名映射。默认对同频道、时间和内容相同的告警去重。需要区分同一时间的相同消息时，可由发送方提供唯一的 `alert_id`，重试沿用原 ID。

首次保存返回 HTTP 202，重复告警返回 200，鉴权失败返回 401。202 表示已入队，实际送达以飞书机器人回执为准。交易暂停不会阻止普通告警通知。

## 网关配置

在网关的 YAML 中配置通知频道，通过服务环境提供各自的 Secret。

```yaml
notification_channels:
  market-alerts:
    secret_env: TG_MARKET_ALERTS_SECRET
```

频道 Secret 至少 32 字节，与交易策略及管理 Token 分开。配置现有的 `TG_FEISHU_WEBHOOK_URL`，并在 HTTPS 反代放行所用频道。通过本地管理接口的告警列表观察普通告警，来源标识为 `notify:频道ID`。自动交易继续使用原 Webhook 路径。 [交易 Webhook](Webhook.md)

## 排查 Webhook 请求失败

网关为每个 Webhook 响应添加 `X-Request-ID`。遇到失败时，按请求 ID 或触发时间查看网关服务日志。

```bash
sudo journalctl -u trading-gateway --since "15 minutes ago" -o cat
```

查找 `webhook rejected`。记录包含入口类型、HTTP 状态、拒绝原因、Content-Type、请求长度，以及可以确认的频道、字段或 JSON 偏移。比如 `unknown_field` 和 `field=signal_id` 表示通知入口收到了交易消息中的字段，`invalid_timestamp` 表示时间戳无法解析。日志不记录请求正文、字段值及 Secret。
