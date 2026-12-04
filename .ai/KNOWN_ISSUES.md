# 已知问题

- 当前运行入口默认执行本地模拟的 USDT 现货与永续市价指令。可显式启用 Binance、Bybit 和 OKX 现货测试环境 Worker。Binance 与 Bybit 已通过签名余额、现货订单、重启核对和撤单联调。OKX 模拟盘订单仍待联调。永续限价、交易所杠杆与持仓联动、部分成交持续核对和真实交易账户 Worker 尚待接入和验证。
- CCXT Go SDK 已在 GitHub Actions 构建成功。下载后在本地通过适配参数测试和六种公开市场探针。永续和 OKX 私有接口仍待联调。
- Bybit 无原生 FetchPositionMode，需要用持仓模式证据严格核对。无证据时适配器拒绝确认单向模式。
- 通用交易所连接测试、永续撤单和完整审计查询尚未实现。
- 当前具备 Binance Spot Testnet 和 Bybit Testnet 凭证。缺少 OKX 模拟盘及 Binance 期货测试环境凭证，Docker 命令未安装。
