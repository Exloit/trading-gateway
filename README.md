# TradingGateway

TradingGateway 接收 TradingView 告警，用 SQLite 持久化写入告警与每个路由的执行任务。当前网关可以本地模拟 USDT 现货市价单、限价单和撤单，也支持配置后的 USDT 永续市价开仓、平仓与反转，提供查询、暂停、恢复和加密保存交易所账户凭证的本地管理接口。

完整的功能、配置和验收步骤见 [GitHub Wiki](https://github.com/Exloit/trading-gateway/wiki)。手册源文件保存在 [docs/wiki](docs/wiki/Home.md)。

## 运行本地模拟

从 GitHub Actions 下载 `gateway-binaries` 并解包。该产物包含 Linux AMD64 与 macOS ARM64 网关，以及 Linux AMD64 业务包测试程序。以下示例假设把 Linux 网关放在 `dist/trading-gateway-linux-amd64`。

```sh
cp -n config.example.yaml config.yaml
export TG_BTC_WEBHOOK_SECRET="$(openssl rand -hex 32)"
export TG_ADMIN_TOKEN="$(openssl rand -hex 32)"
./dist/trading-gateway-linux-amd64
```

默认监听 `127.0.0.1:8080`，首次启动初始化 `data/trading.db`。可用 `TG_CONFIG`、`TG_LISTEN` 和 `TG_DATABASE` 分别覆盖配置路径、监听地址和数据库路径。示例的模拟账户首次初始化时获得 1000 USDT。后续重启保留持久化余额，配置中的初始余额只在第一次创建账户时使用。更新模拟报价后重启可驱动存量限价单成交。

```sh
curl -fsS http://127.0.0.1:8080/health
curl -fsS -X POST http://127.0.0.1:8080/api/v1/webhook/btc-spot \
  -H 'Content-Type: application/json' \
  --data "{\"secret\":\"$TG_BTC_WEBHOOK_SECRET\",\"signal_id\":\"local-$(date +%s)\",\"symbol\":\"BTC/USDT\",\"action\":\"buy\",\"order_type\":\"market\",\"quantity\":\"0.01\",\"timestamp\":\"$(date -u +%Y-%m-%dT%H:%M:%SZ)\"}"
curl -fsS -H "Authorization: Bearer $TG_ADMIN_TOKEN" http://127.0.0.1:8080/api/v1/orders
```

## TradingView 协议

使用 `POST /api/v1/webhook/{strategy_id}`。告警模板示例：

```json
{
  "secret": "在 TradingView 中填写该策略的独立密钥",
  "signal_id": "btc-spot-example-001",
  "timestamp": "{{timenow}}",
  "symbol": "BTC/USDT",
  "action": "buy",
  "order_type": "market",
  "quantity": "0.01"
}
```

上面的固定 ID 仅用于单次测试。每次不同的交易决策必须在同一策略下使用不同的 `signal_id`。同一决策的重试必须重用原 ID。如果同一 ID 在同一秒内可能对应多笔决策，策略需要再加一个稳定、可区分决策的标识；TradingView 策略订单 ID 可重复使用。成功写入返回 HTTP 202，已接收的重复请求返回 200。限价单提供正数字符串 `price`。撤单使用 `action=cancel`，以 `order_id` 指定同一模拟账户的 Client Order ID，不带数量或订单类型。永续模拟使用 `market=usdt_perpetual` 的路由、`contracts` 合约乘数与张数步长、`max_leverage` 和带结算币的交易对，如 `BTC/USDT:USDT`。本地永续成交数量单位为张，持仓数量单位为基础币。

模拟路由可配置 `symbols` 映射白名单、`quantity_mode`、`quantity_value`、`max_order_notional` 和 `max_position`。默认读取 TradingView 数量。报价和成交金额使用 Decimal。模拟报价是配置值，不反映实时市场；模拟手续费为零。

## 本地管理与 HTTPS

`TG_ADMIN_TOKEN` 启用回环地址管理接口。账户增改接口另需设置 `TG_MASTER_KEY`，格式为 32 字节随机值的 Base64，可用 `openssl rand -base64 32` 生成。务必在重启后继续提供同一主密钥。YAML 策略首次启动时写入 SQLite，之后通过管理接口更新绑定或轮换密钥，重启会保留这些变更。请在后续启动时继续提供示例策略环境变量。状态查询和请求格式见 [OpenAPI](docs/openapi.yaml) 与 [Postman Collection](docs/postman_collection.json)。

HTTPS 反向代理只转发 Webhook 路径，将其余路径留在本地管理监听地址。例如现有 Nginx TLS server 配置可加入：

```nginx
location ~ ^/api/v1/webhook/[A-Za-z0-9_.-]+$ {
    client_max_body_size 8k;
    proxy_pass http://127.0.0.1:8080;
}
location / { return 404; }
```

在 GitHub Actions 上构建 Docker 镜像时使用 `docker build -t trading-gateway .`。容器内公开 Webhook 时设置 `TG_LISTEN=0.0.0.0:8080`，建议从宿主机回环地址映射端口，并持久化 `/data`，绑定目录确保 UID 65532 可写。通过只读挂载提供配置，通过环境注入 Secret。

## 备份与恢复

运行 `./trading-gateway -backup /path/new-backup.db` 生成包含已提交 WAL 数据的一致快照，目标文件必须不存在。恢复时可用 `TG_DATABASE=/path/new-backup.db ./trading-gateway -backup /path/restored.db` 复制到新路径。核对快照后在计划重启时切换 `TG_DATABASE` 到恢复文件。账户凭证解密仍依赖原主密钥。

## 验证范围

构建在 GitHub Actions 上完成。下载运行页的 `ccxt-linux-amd64` 产物并解开外层 ZIP，在本地运行以下命令校验压缩包、执行适配器测试并探查公开市场。

```sh
sha256sum --check ccxt-linux-amd64.tar.gz.sha256
tar -xzf ccxt-linux-amd64.tar.gz
./ccxt-linux-amd64/ccxtadapter.test -test.v
./ccxt-linux-amd64/market-probe
```

三家交易所的配置及加密存储与本地模拟已经分开。已验收的测试场景和剩余范围见 [测试报告](TEST_REPORT.md) 与 [.ai 路线图](.ai/ROADMAP.md)。

## 交易所测试网现货 Worker

默认不开启远端 Worker。设置 `TG_OKX_SPOT_TESTNET_ACCOUNT` 可选定一个通过管理接口登记的账户，该账户必须启用且为 `exchange=okx`、`environment=testnet`，并使用 OKX Demo Trading 凭证。启动时也需提供独立的管理 Token 和已有的数据库主密钥。Bybit Testnet 使用 `TG_BYBIT_SPOT_TESTNET_ACCOUNT`。Binance 使用下文的 Demo 入口。为路由显式设置 `market: spot`、`symbols` 和正数的 `max_order_notional`。首轮支持现货买卖的市价单和限价单。

任务在下单前写入提交意图。出现超时或重启时，只核对原 Client Order ID。仍有未确认的订单时，该账户暂停领取新任务，其他账户和本地模拟可继续。全局暂停期间仍核对已有订单。

用本地管理 Token 调用 `GET /api/v1/testnet-orders` 查看远端测试订单意图及核对状态。对未终结的订单，调用 `POST /api/v1/testnet-orders/{task_id}/cancel`。HTTP 202 表示撤单请求已落库。Worker 确认原单仍然挂单后尝试撤单，再查询原单终态。若撤单结果未确认，继续查看订单状态；请求已标记尝试时，Worker 会继续核对原单。

### OKX Demo 现货与 USDT 永续

使用 OKX 模拟盘创建的 API Key、API Secret 和 Passphrase，通过本地管理接口登记为一个 `exchange: okx`、`environment: testnet`、`network: testnet` 的账户。仅授予读取与交易权限，不授予提现权限。将 `TG_OKX_SPOT_TESTNET_ACCOUNT` 与 `TG_OKX_PERPETUAL_TESTNET_ACCOUNT` 指向同一个账户 ID；网关按市场分别领取任务，并在该账户范围内串行执行。两个环境变量也可单独配置。OKX 请求使用全球站和 `x-simulated-trading: 1`，没有 OKX 实盘入口。

永续仅接入合约模式（Futures，`acctLv=2`）、单向持仓（`net_mode`）、全仓 USDT 永续。请在 OKX 模拟盘设置持仓模式和杠杆，网关不会替你修改它们。永续路由配置 `market: usdt_perpetual`、显式交易对映射（例如 `BTC/USDT:USDT`）、`margin_mode: cross`、实际 `leverage`、`max_order_notional` 及 `max_position`。信号数量使用基础币，按交易所合约乘数和步长转换为张数；平仓使用 ReduceOnly。下单前实时读取仓位，没有接入管理台持仓快照。现货买卖、重启后撤单及永续市价开多、只减仓平多已在隔离网关通过 OKX 模拟盘验收。执行入口默认关闭。见 [验收范围](docs/wiki/Testing.md#okx-demo-验收)。

### OKX 实盘持仓（仅查询）

可独立配置 OKX 全球站 USDT 永续持仓和交易账户现金余额展示，不注册交易账户，也不启用实盘下单。网关从 `TG_OKX_POSITIONS_CREDENTIALS_FILE` 指定的服务专用文件加载凭证，每 30 秒查询持仓、每 60 秒查询余额。建议使用仅有读取权限、绑定部署 IP 的 Key。详见 [部署说明](docs/wiki/Operations.md#okx-实盘持仓仅查询)。

「交易所持仓」也为已启用的 Binance、Bybit 和 OKX 支持账户读取现货资产，无需配置订单 Worker。各账户的余额、可用金额及估值与永续持仓分开显示；估值为公开现货行情参考值。详见 [查看持仓与资产](docs/wiki/Accounts-and-Sizing.md#交易所持仓)。

### Bybit Testnet USDT 永续

用 `TG_BYBIT_PERPETUAL_TESTNET_ACCOUNT` 选择启用的 Bybit 测试网账户。当前支持统一账户的单向持仓。配置 `market: usdt_perpetual`、显式 `symbols` 映射、`max_order_notional`、正数 `max_position`、与交易所一致的正整数 `leverage`，以及可选的 `margin_mode`（默认 `cross`）。网关核对交易所已有的杠杆和保证金模式，遇到不匹配时拒绝执行。下单数量为基础币单位，发送前按市场的合约乘数及步长转换。平仓订单使用 ReduceOnly。Worker 使用交易所已有的保证金模式和杠杆。

### Binance Demo 现货与 USDT 永续

在 Binance Demo 创建 API Key，通过本地管理接口登记两个不同 ID 的 Binance 账户。两个账户可以使用同一把 Demo Key，均设置 `environment: testnet` 和 `network: demo`。用 `TG_BINANCE_SPOT_DEMO_ACCOUNT` 选择现货账户，用 `TG_BINANCE_PERPETUAL_DEMO_ACCOUNT` 选择 USDT 永续账户。现货使用 `demo-api.binance.com`，永续使用 `demo-fapi.binance.com`。

现货设置 `market: spot`，永续设置 `market: usdt_perpetual`。永续采用单向持仓，风控配置与上节一致。从旧 Binance Spot Testnet 迁移时，先用原版本核对旧账户的未终结订单，再用新的 Demo 账户 ID 配置策略。

### TradingView 永续反转信号

Binance Demo 与 Bybit Testnet 的 USDT 永续接受 `reverse_short`（由多转空）和 `reverse_long`（由空转多）的市价告警。例子发送至 `/api/v1/webhook/{strategy_id}`：

```json
{
  "secret": "策略专用 Webhook Secret",
  "signal_id": "btc-4h-reverse-short-1764878400000",
  "symbol": "BTC/USDT:USDT",
  "action": "reverse_short",
  "order_type": "market",
  "quantity": "0.001",
  "timestamp": "{{timenow}}"
}
```

告警消息框里可使用 TradingView 的 `{{timenow}}` 时间占位符。Pine 自行调用 `alert()` 时，在代码里生成 UTC 时间和每次决策唯一的 `signal_id`，再发送整段 JSON。使用策略成交告警时，可以通过 `alert_message` 传出完整 JSON，并将告警消息设为 `{{strategy.order.alert_message}}`。同一事件选择一种告警触发方式。交易所 API 密钥只配置在网关。参见 [TradingView 告警文档](https://www.tradingview.com/pine-script-docs/concepts/alerts/)。

反转先按远端仓位提交全量 ReduceOnly 平仓，随后通过交易所查询确认全部成交。第二个任务重新检查仓位为零、余额和风控，并为反向开仓分配另一个 Client Order ID。按信号数量路由时，`quantity` 表示新仓的基础币数量。平仓取消、未确认成交、有剩余仓位、信号过期或风控失败，都会阻止开仓。暂停期间可以核对已提交的平仓订单，开仓任务须等到恢复且信号仍有效。空仓时直接使用 `open_long` 或 `open_short`。

## Binance 与 Bybit 实盘入口

实盘 Worker 只有在 `TG_ENABLE_LIVE_TRADING=true` 且配置对应账户 ID 时才启动：

| 市场 | 账户环境变量 |
| --- | --- |
| Binance 现货 | `TG_BINANCE_SPOT_LIVE_ACCOUNT` |
| Binance USDT 永续 | `TG_BINANCE_PERPETUAL_LIVE_ACCOUNT` |
| Bybit 现货 | `TG_BYBIT_SPOT_LIVE_ACCOUNT` |
| Bybit USDT 永续 | `TG_BYBIT_PERPETUAL_LIVE_ACCOUNT` |

通过本地管理接口创建独立的账户 ID，设置匹配的 `exchange` 和 `environment: live`，省略 `network`，并显式设置 `enabled: true`。API 要求账户 ID 已被相应的实盘 Worker 选定。账户的交易所、环境和网络在创建后不可更改。配置独立管理 Token、数据库主密钥及策略 Webhook Secret；在部署机器上通过管理接口录入交易所密钥。永续路由采用单向持仓，并核对账户已有的保证金模式和杠杆。

实盘用 `GET /api/v1/live-orders` 查询订单状态，用 `POST /api/v1/live-orders/{id}/cancel` 记录撤单请求。暂停使用现有 `POST /api/v1/system/pause`，暂停期间仍核对原订单。实盘端点使用 Binance 全球站和 Bybit 全球站的 API。参考 [Binance 现货接口说明](https://developers.binance.com/docs/binance-spot-api-docs/rest-api/general-api-information) 与 [Bybit V5 接口说明](https://bybit-exchange.github.io/docs/v5/guide)。

现有验收覆盖本地开关、账户隔离、订单接口与公开端点配置。实盘账户鉴权与真实资金订单尚待验证。

### Binance Portfolio Margin 的 USDT 永续

使用 `TG_BINANCE_PERPETUAL_PM_LIVE_ACCOUNT` 配置专用账户 ID，并在本地管理接口创建 `exchange: binance`、`environment: live`、`portfolio_margin: true` 的账户。实盘总开关和其他实盘账户要求同上。选择普通 FAPI 或 PM PAPI 时使用各自独立的账户 ID。账户类型一旦登记不可更改。

PM 账户使用 PAPI 查询持仓、可用保证金和订单，并提交订单或撤单。双向持仓账户的委托带有明确的 `LONG` 或 `SHORT`。同一标的同时持有多腿和空腿时，网关拒绝自动执行。单向模式的平仓使用 ReduceOnly。两种模式的反转都等待原仓成交且复核空仓。PM 仅使用全仓，路由杠杆须与交易所设置一致。开仓时对账户级可用保证金和 USDT 资金同时校验。

在管理台「策略」中，Binance PM 的**单笔名义金额上限**和**最大仓位限制**可独立启停。新策略默认关闭两个上限，开仓按实时可用保证金的 95% 计算。打开任一上限后超限拒单，不会自动缩量。保存立即用于新告警，已入队订单保留原路由。见[账户、路由和数量](docs/wiki/Accounts-and-Sizing.md#binance-组合保证金pm实盘永续)。

[Binance Portfolio Margin API](https://developers.binance.com/zh-CN/docs/catalog/advanced-trading-derivatives-trading-portfolio-margin/api/rest-api/account)


### 远端永续杠杆上限开关

`TG_ENABLE_LEVERAGE_LIMIT=true` 为远端 USDT 永续启用网关的 5 倍杠杆上限。未设置或设为 `false` 时，上限关闭。网关仍要求路由里的正整数 `leverage` 与交易所当前杠杆一致，订单继续受金额、仓位和余额限制。开关在网关启动时读取。本地模拟仍由模拟账户的 `max_leverage` 控制。


## 飞书告警通知

在部署机器的私有环境配置设置 `TG_FEISHU_WEBHOOK_URL`，使用飞书自定义机器人 HTTPS 地址。网关保存告警和执行任务时同时写入通知队列。后台按信号发送一条文本消息，交易暂停期间也会通知已接收的告警。通知表示网关接收了信号，订单结果通过交易所状态查询确认。

通知中的可选 `reason` 和 `trigger_price` 用于显示策略触发来源与价格。发送失败最多尝试 5 次，默认间隔约 1 分钟。服务在机器人已收到消息但未确认时重试，可能产生重复通知。以 `signal_id` 区分事件。参见 [飞书机器人说明](https://open.feishu.cn/document/client-docs/bot-v3/add-custom-bot)。

可在同一私有环境文件配置 `TG_FEISHU_SYMBOL_NAMES` 为 JSON 对象，将 `source_ticker`（普通告警用 `symbol`）映射为飞书展示名称。完整代码优先，未命中时尝试沪深港实时／`_DLY` 前缀和港股数字代码的前导零别名，例如 `HKEX_DLY:700` 可匹配 `HKEX:00700`。仍未命中时使用告警的 `source_name`。名称和别名仅用于展示，不改变告警中的原始代码或交易路由。


### 按百分比下单与全平

Webhooks 可以用字符串 `quantity_percent`（大于 0，最大 100）替换 `quantity`。策略采用默认信号数量模式时，开仓百分比按可用资金计算，现货卖出百分比按可用基础币余额计算。永续平仓百分比按当前仓位计算。平仓省略两个数量字段即可全平，采用余额百分比配置的路由也一样。反转的百分比用于平仓后的反向开仓，原仓仍先全平。

金额、持仓和可用余额限制继续检查。超限订单拒绝提交。所有百分比都会按交易所规则向下取整。

Bybit 实盘 USDT 永续路由可单独配置 `margin_budget_only: true`，省略固定的 `max_order_notional` 和 `max_position`。开仓必须使用余额百分比，仍核对交易所杠杆、可用余额、方向和交易所的数量规则。100% 为下单预算，交易所仍可能因费用或价格变化拒单。

Bybit 实盘永续可配置 `auto_bybit_symbol: true` 并省略 `symbols`，从信号解析目标 USDT 永续合约。支持如 `SOLUSDT`、`BYBIT:SOLUSDT.P` 与 `SOL/USDT:USDT`。交易所合约状态和实际杠杆仍会核对。

普通 TradingView 告警可发送至 `POST /api/v1/notify/{channel_id}`。在 YAML 的 `notification_channels` 为频道指定独立 Secret 环境变量，并开启飞书通知。告警保存后异步发送，不创建订单任务。 [普通告警手册](docs/wiki/Notifications.md)
