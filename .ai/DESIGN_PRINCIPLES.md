# 设计原则

保持单二进制服务与原生 SQL。以 Decimal 计算资金与数量，在 SDK 调用边界转换并校验市场精度。交易所参数集中于适配器。每次提交使用确定性 Client Order ID，并在 SQLite 记录订单意图。
