# 账户、路由和数量

策略绑定决定订单去向。正常交易为策略配置唯一账户，默认选 Bybit。测试和实盘使用不同账户 ID、策略 ID 和 Webhook Secret。已登记账户的交易所、环境、网络与 Portfolio Margin 类型不可原地切换。

| 环境 | 账户字段 | Worker 环境变量 |
| --- | --- | --- |
| Bybit Testnet | `exchange=bybit`、`environment=testnet` | `TG_BYBIT_SPOT_TESTNET_ACCOUNT` 或 `TG_BYBIT_PERPETUAL_TESTNET_ACCOUNT` |
| Binance Demo | `exchange=binance`、`environment=testnet`、`network=demo` | `TG_BINANCE_SPOT_DEMO_ACCOUNT` 或 `TG_BINANCE_PERPETUAL_DEMO_ACCOUNT` |
| Bybit 实盘 | `exchange=bybit`、`environment=live` | `TG_BYBIT_SPOT_LIVE_ACCOUNT` 或 `TG_BYBIT_PERPETUAL_LIVE_ACCOUNT` |
| Binance 实盘 | `exchange=binance`、`environment=live` | `TG_BINANCE_SPOT_LIVE_ACCOUNT` 或 `TG_BINANCE_PERPETUAL_LIVE_ACCOUNT` |
| Binance PM 永续实盘 | Binance 实盘字段加 `portfolio_margin=true` | `TG_BINANCE_PERPETUAL_PM_LIVE_ACCOUNT` |

实盘启动须显式设置 `TG_ENABLE_LIVE_TRADING=true`，为对应 Worker 指定账户 ID，并启用该实盘账户。账户凭证通过本地管理接口录入。

## 数量与平仓

- 默认模式 `signal_quantity` 读取 Webhook 的 `quantity` 或 `quantity_percent`。也可以在路由里固定基础币数量、名义金额、保证金、可用余额百分比或目标仓位。
- 现货买入百分比按可用计价币计算，现货卖出按可用基础币余额计算。永续开仓百分比按可用保证金及杠杆计算。
- 永续平仓省略两种数量字段时，由信号数量模式或余额百分比开仓路由读取交易所当前仓位并全平。传 `quantity_percent: "50"` 可按当前仓位平掉一半。反转先全平并确认空仓，然后才处理反向开仓。
- 实际杠杆在交易所设置，路由 `leverage` 填相同值。可用 `TG_ENABLE_LEVERAGE_LIMIT=true` 启用额外的 5 倍上限，默认为关闭。
- 远端策略通常须显式配置交易对映射。通常需要设置单笔最大名义金额，永续还须配置最大仓位。百分比按交易所步长向下取整。即使设置 100%，超额或余额不足也会拒单。


### Binance 组合保证金（PM）实盘永续

在管理台「策略」选择 Binance 组合保证金实盘账户与 USDT 永续市场。新策略的「启用单笔金额上限」和「启用最大仓位限制」默认均关闭，可分别打开并录入正数，单位分别为 USDT 名义金额和基础币。按实时可用保证金的 95% 及交易所当前杠杆计算开仓量，再按交易所步长向下取整；开启的上限继续校验，超限拒单，不会把订单自动缩小。余额、持仓、杠杆、交易对和交易所规则不因关闭开关而放宽。既有使用其他数量模式且已配置两个上限的路由，两个上限都保留时仍沿用原数量模式；关闭任一上限则改用 95% 保证金预算。

通过管理 API 配置 95% 预算时设置 `margin_budget_only: true`、`quantity_mode: balance_percent`、`quantity_value: "95"`。分别省略 `max_order_notional` 或 `max_position` 即关闭相应上限。开仓告警不要发送 `quantity_percent`；策略使用保存的百分比。平仓、反转和平仓数量原规则不变；单笔金额上限开启时仍检查平仓订单的名义金额。

保存后无需重启，仅影响新接收的信号（已入队任务保留原路由快照，已提交订单不变）。若已有停用草稿，请在新版后台打开并保存，以写入新的预算模式。

### Bybit 专用实盘永续账户

Bybit USDT 永续实盘路由可设置 `margin_budget_only: true`，按实时可用保证金计算投入，允许省略 `max_order_notional` 和 `max_position`。开仓必须使用余额百分比。仍须匹配交易所实际杠杆，并通过交易对、可用保证金和交易所精度检查。该模式的开仓预算最多使用 95% 的可用保证金，低于 95% 的信号按原比例执行。市价、限价、补单以及反转的开仓部分均适用。平仓可以省略数量，由网关查询实际持仓全平。


Bybit 实盘永续可以配置 `auto_bybit_symbol: true` 并省略 `symbols`。例如 `SOLUSDT`、`BYBIT:SOLUSDT.P`、`BINANCE:SOLUSDT.P` 都会解析为 `SOL/USDT:USDT`。网关再核对合约是否可交易，以及该标的的实际杠杆和保证金模式是否匹配。此配置可与保证金预算模式一同使用。


### 交易所持仓

管理员登录后，在「交易所持仓」按交易所、账户和环境查看两类独立快照。点「刷新持仓与资产」读取网关最近的结果；不会立即向交易所发起请求。模块同步失败时保留自己的上次成功快照和时间，不把失败显示为空仓或空余额。

勾选「隐藏测试账户（Demo / Testnet）」可同时隐藏两类测试账户的永续持仓和现货资产，实盘账户仍显示。默认显示全部，筛选偏好保存在当前浏览器，取消勾选即可恢复。筛选只改变页面显示，不停用账户，也不影响后台同步或交易。

- **USDT 永续持仓**：沿用已配置的持仓来源，显示合约、方向、基础币数量、开仓均价及交易所报告的价格、未实现盈亏和杠杆。Bybit 和 Binance 在启动及每小时对账，私有事件也会触发刷新；OKX 实盘每 30 秒独立只读查询。未配置永续来源的账户不会被标成空仓。
- **现货资产**：独立查询 Binance 实盘/Demo 的现货钱包、Bybit 实盘/Testnet 的交易钱包，以及 OKX 实盘/Demo 的交易账户现金余额，不包括资金账户、理财或期货保证金钱包。Bybit 统一账户、OKX 交易账户余额可能也作为保证金。已启用的支持账户无需开启订单 Worker 即可同步，密钥须具备对应读取权限；停用后不再展示余额。相同交易所、环境和凭证共用一份资产快照，不按账户跨钱包汇总。
- **余额和估值**：显示非零币种、总余额、交易所能明确提供的可用余额，以及 USDT 估值。Bybit 统一账户未提供同义的币种可用余额时显示 `—`，不以保证金或可划转金额替代。USDT 按币数、其他币按该交易所公开实盘现货的直接 USDT 报价估值（模拟环境同样参考实盘公开行情）；无可用报价或已知负债时不猜测。正估值低于 1 USDT 的余额可展开查看。估值不是账户净权益或持仓盈亏。

Bybit 普通平仓省略数量时，网关仅在对应账户、方向和合约的仓位序列已经核对、私有连接健康且快照足够新时使用缓存。其他平仓继续校验实时持仓，包括 Binance 缺少可比较的快照序列时。显式数量、百分比、反转和仅减仓规则沿用原有逻辑。
