# 当前状态

基础网关现已实现 YAML 和环境配置、Webhook、告警/任务事务落库、多路分发、任务租约与恢复、持久暂停、本地现货及永续市价模拟、凭证加密和若干管理接口。已覆盖现货模拟市价、限价、冻结余额、成交价改善和撤单，以及永续市价开仓、平仓、先平后反转。策略及其绑定可通过管理接口持久化维护，SQLite 支持一致快照。

Decimal 数量计算覆盖六种模式，合约数量转换和 ReduceOnly 限制已测试。Binance、Bybit 和 OKX 的测试环境现货 Worker 已接入网关，可通过显式配置启用。模拟交易所测试覆盖超时后重启及用原 Client Order ID 核对订单。构建在 GitHub Actions 完成，下载产物后通过本地测试。Binance 与 Bybit 已通过本地签名余额查询。其他市场和实际交易环境的剩余范围见下文。

Bybit USDT 永续 Testnet Worker 已接入。BTCUSDT 单向持仓、全仓场景通过真实测试网市价和限价开平、只减仓、撤单、重启、暂停和风控。Worker 要求确认交易所已有的杠杆和保证金模式。单信号反转及其他账户模式待扩展或实测。

Binance Demo 现货与 USDT 永续可以共用同一把 Demo HMAC 密钥，网关分别用独立账户 ID。现货 BTCUSDT 的市价及限价买卖与撤单通过。永续 BTCUSDT 在单向全仓模式通过市价多空开平、ReduceOnly、限价挂撤、重启和暂停。Binance 的远端测试入口统一使用 Demo。旧账户与订单记录仍保留在数据库中供查阅。

Binance Demo 和 Bybit Testnet 的 USDT 永续现已支持市价单信号反转。BTCUSDT 单向全仓已验收多转空和空转多，平仓与开仓的两笔订单独立保存。

Binance 和 Bybit 现货与 USDT 永续已有显式实盘入口。实盘账户只由同环境、同交易所和同市场的指定 Worker 领取。默认关闭。生产私有接口和真实资金订单尚待验收。

Binance Portfolio Margin 的 USDT 永续 PAPI 已接入，并以生产密钥通过持仓、杠杆与保证金只读检查。模拟服务器完成订单接口回归。目标账户杠杆高于网关现有限制，生产订单尚未验收。
