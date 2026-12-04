# Binance Portfolio Margin PAPI 适配

Binance 生产账户启用了 Portfolio Margin，标准 FAPI 永续账号鉴权无法使用这把密钥。为 PAPI 增加独立的实盘账户类型、任务领取条件和互斥账户配置。用 PAPI 获取双向模式、仓位、交易对杠杆和可用保证金，并使用 PAPI 下单、按原 Client Order ID 核对及撤单。双向委托显式选择仓位腿，核对同一交易对没有多空同时持仓之后才允许继续。

订单链路使用模拟 PAPI 验收。生产凭证通过只读检查。目标 BTCUSDT 合约杠杆为 20 倍，高于网关原有上限。没有修改账户杠杆或提交真实订单。详情见 [验收报告](../../TEST_REPORT.md)。
