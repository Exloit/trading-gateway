# 已知问题

- 当前运行入口默认执行本地模拟的 USDT 现货与永续市价指令。可显式启用 Binance、Bybit 和 OKX 现货测试环境 Worker。Binance 与 Bybit 已通过签名余额、现货订单、重启核对和撤单联调。OKX 模拟盘订单仍待联调。Bybit USDT 永续已验证全仓单向持仓的限价、市价、开平、撤单和杠杆核对。真实交易账户、单信号反转及其他交易所的永续端到端待开发和验证。
- CCXT Go SDK 已在 GitHub Actions 构建成功。下载后在本地通过适配参数测试和六种公开市场探针。OKX 模拟盘及 Binance 永续私有接口待联调。
- Bybit 永续使用签名持仓查询的 positionIdx 确认单向模式，使用账户查询确认保证金模式。双向持仓拒绝已在适配参数测试验证，未切换实测账户模式。
- 通用交易所连接测试和完整审计查询尚未实现。Bybit 测试网永续撤单已验证。
- 当前具备 Binance Spot Testnet 和 Bybit Testnet 凭证。缺少 OKX 模拟盘及 Binance 期货测试环境凭证，Docker 命令未安装。
