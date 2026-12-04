# 项目背景

TradingView 计算策略，TradingGateway 接收告警并将其可靠地转换为受控的交易执行任务。首版覆盖 Binance、Bybit、OKX 的现货及 USDT 本位永续。

正常交易默认使用 Bybit。每条交易信号只配置一家交易所作为订单目标。Binance 在用户明确选择后作为该次交易的唯一目标。多交易所测试使用各自独立的策略 ID。
