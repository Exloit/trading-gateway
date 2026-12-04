# 远端永续单信号反转

TradingView 通过自定义 JSON 告警发送 `reverse_long` 或 `reverse_short`。网关用原任务提交 ReduceOnly 市价平仓，以独立查询确认全量成交，再持久化新的开仓任务。开仓前核对空仓、余额和风控，两个任务使用不同 Client Order ID。第二个任务继续遵守暂停和原信号有效期。

GitHub Actions 构建产物下载到本地后完成回归。Binance Demo 和 Bybit Testnet 的市价双向反转已在 BTCUSDT 单向全仓账户验收。结果见 [测试报告](../../TEST_REPORT.md)。
