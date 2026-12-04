# Binance 与 Bybit 现货验收

使用临时 SQLite 和测试网凭证走真实现货流程。初测 Bybit 状态为 unknown，核对 SDK 后改用只读 realtime 与 history 查询，严格匹配交易对和原订单标识。测试网撤单请求写入 SQLite，Worker 发起一次撤单并从交易所查询确认。改动覆盖管理端点、迁移 007、Worker 与适配器。

由 GitHub Actions 编译，下载产物后运行本地测试及测试网脚本。限价、撤单、市价买卖、恢复和跨账户分发结果见 TEST_REPORT。OKX 和永续执行仍待联调，测试凭证仅在本机使用。
