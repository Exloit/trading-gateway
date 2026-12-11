# 2026-12-11 交易所持仓

新增 Bybit 和 Binance USDT 永续后台持仓，以及独立同步客户端。Bybit 的快路径要求私有事件序列与 REST 快照核对、最新状态和隐式平仓。Binance 保留实时平仓校验。

GitHub Actions 48676711216 产物下载后通过校验、全部 Go 测试及本地页面验证。使用独立网关读取 Bybit Testnet 和 Binance Demo 的空仓快照，验证鉴权和停用账户。后续已部署同一 GitHub 产物，健康、后台鉴权、三个账户快照均通过。
