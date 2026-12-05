# 变更历史

## 2026-12-04

- 初始化 Go 模块和项目级开发记忆。
- 引入纯 Go SQLite，确保每个池连接应用 WAL、FULL、busy timeout 和外键设置。
- 增加事务化迁移、健康检查、优雅关闭及 SQLite 回归测试。
- 增加 CCXT v4.5.95 的只读行情元数据探针，锁定 modernc.org/sqlite v1.64.0。

## Webhook 与本地交易闭环

- 增加 YAML 配置、鉴权、请求限制、时间窗、脱敏和并发告警幂等。
- 在同一事务写入告警与各路由任务，持久化路由快照和不兼容指令的拒绝原因。
- 增加任务领取、租约回收、持久化暂停、审计和管理接口。
- 增加本地现货模拟、Decimal 数量计算、凭证加密和部署文档。
- 增加持久提交意图、未知状态只读核对、CCXT 适配代码和 SDK 参数测试。

- 将 OKX 模拟盘现货 Worker 接到网关入口，持久化意图后提交，重启后只读核对，并按账户串行执行。新增 GitHub 产物本地验证记录。

- 接入 Binance 和 Bybit 现货测试网 Worker。修复 Binance 现货亚型和 Bybit CCXT Go 签名请求头序列化，使用真实测试网凭证验证只读查询。

- 增加测试网订单查询和持久化撤单。修复 Bybit 统一现货通过 Client Order ID 核对的路径，并完成两家测试网的真实现货订单验收。

- 接入显式启用的 Bybit USDT 永续测试网 Worker。核对单向模式、保证金模式和杠杆，串行处理合约订单，并复用持久提交意图、核对与撤单流程。

- 接入 Binance Demo 现货和 USDT 永续。账户的 `network` 将 Demo 与旧 Spot Testnet 隔离。永续市价风控通过 Demo 盘口获取买一与卖一。

- 退役 Binance Spot Testnet 专用 Worker，现货签名验收改用 Binance Demo。历史账户和订单记录可查。

- Binance Demo 与 Bybit Testnet 永续支持市价单信号反转。平仓与开仓分别持久化，只有确认全量平仓并重新核对空仓后才提交开仓。

- 增加 Binance、Bybit 现货及 USDT 永续实盘入口，默认关闭。实盘账户和订单查询/撤单与测试环境分开。

- 增加 Binance Portfolio Margin USDT 永续 PAPI 入口，与标准合约入口隔离。双向账户使用显式仓位腿。

- 远端永续 5 倍杠杆上限改为 `TG_ENABLE_LEVERAGE_LIMIT`，默认关闭。杠杆实际值核验继续执行。

- 增加飞书异步通知队列，同一 Webhook 告警只排队一次，后台独立发送和限次重试。

- 飞书支持通过本地股票代码表显示来源图表中文名。未匹配时显示 TradingView 的品种描述。

- Webhook 支持 `quantity_percent`。开仓按可用余额计算，永续平仓按实际仓位计算。余额百分比开仓路由可省略平仓数量以全平。

- Bybit 实盘永续可显式按实时保证金百分比执行，并省略固定金额和仓位上限。其他路由继续使用原有规则。

- Bybit 实盘永续可自动识别 TradingView 交易对，省略逐一配置交易对映射。

- 增加 TradingView 普通告警频道，独立鉴权并复用飞书异步队列，无订单任务。

- 新增经 SSH 隧道访问的第一版管理台。

- 新增管理员账号、Web 会话和操作审计。
