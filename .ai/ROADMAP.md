# 开发计划

1. 基础网关与持久化已验收。覆盖 Webhook、任务租约、去重、暂停和重启恢复，以及现货和永续本地模拟。
2. 六个公开市场的适配探针已通过。Binance Demo 与 Bybit Testnet 共四个市场通过 BTCUSDT 现货及 USDT 永续的远端订单联调。OKX 暂缓。恢复后验收已有的现货 Worker，并接入和联调 USDT 永续。
3. Binance 和 Bybit 实盘入口已接入，待生产账户鉴权和订单验收。补齐远端执行剩余用例，包括逐仓、实际撮合部分成交和网关设置杠杆。
4. 补齐通用连接检查和审计查询，完成 Docker 和 macOS 实际部署验证，按 REQUIREMENTS 第 16 节收尾。
