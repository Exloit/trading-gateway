# 开发计划

1. 基础网关与持久化已验收。覆盖 Webhook、任务租约、去重、暂停和重启恢复，以及现货和永续本地模拟。
2. 六个公开市场的适配探针已通过。Binance Demo 与 Bybit Testnet 共四个市场通过 BTCUSDT 现货及 USDT 永续的远端订单联调。OKX 现货 Worker 已接入，待用模拟盘凭证验收。OKX USDT 永续仍需接入 Worker 并联调。
3. 补齐远端执行剩余用例，包括逐仓、单信号反转和实际撮合部分成交。
4. 补齐通用连接检查和审计查询，完成 Docker 和 macOS 实际部署验证，按 REQUIREMENTS 第 16 节收尾。
