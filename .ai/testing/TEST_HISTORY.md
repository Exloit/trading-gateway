# 验证历史

- 2026-12-04，首次开发。实际执行命令、环境和结果详见 [TEST_REPORT.md](../../TEST_REPORT.md)。
- 2026-12-04，Webhook、本地模拟和提交意图。测试范围、覆盖率和二进制构建结果详见 [TEST_REPORT.md](../../TEST_REPORT.md)。
- GitHub Actions 运行 47255467891 的产物在本地校验通过，适配参数 2 项及公开市场 6 项通过，详见 TEST_REPORT.md。
- GitHub Actions 运行 47257143424，下载后 SHA-256 及 16 项网关用例通过。真实进程模拟冒烟通过，参见 TEST_REPORT.md。
- GitHub Actions 运行 47268130972 的适配器和网关产物在本地通过校验、业务包测试、三个测试环境 Worker 恢复用例及进程冒烟。Binance 与 Bybit 签名余额查询通过。
- GitHub Actions 47269665289 的下载产物在本地通过 SHA-256、所有业务和适配器测试及六市场探针。Binance、Bybit 现货真实测试网下单、成交、撤单、重启和同一信号分发通过。
- Bybit BTCUSDT Testnet 永续使用 GitHub Actions 47276384045 构建产物完成本地业务回归及真实测试网开平、撤单和风控。47277191519 产物通过部分成交后撤单超时模拟和全量网关测试。详见 TEST_REPORT.md。
- GitHub Actions 47280145973、47280849479 的 Linux 产物完成 Binance Demo BTCUSDT 现货和 USDT 永续本地验收。验证市价及限价成交、撤单、重启去重、环境隔离和永续风控。旧现货测试网签名回归通过。详见 TEST_REPORT.md。
- GitHub Actions 47282643820 构建的退役版本通过本地业务回归、公开市场探针、Binance Demo 与 Bybit Testnet 签名查询，以及旧开关退役检查。
- GitHub Actions 47284568821 产物通过本地回归及 Binance Demo 和 Bybit Testnet 远端市价反转验收。两家均完成多转空、空转多及收尾清仓。
- GitHub Actions 47286051215 产物通过实盘入口本地隔离回归和公开市场探针。使用本地假凭证，尚无生产私有接口验收。
- GitHub Actions 47318291846 产物通过本地网关和适配器回归、PAPI 模拟订单接口和生产只读预检。真实资金订单尚未提交。
- GitHub Actions 47319865750 产物通过本地全量回归，并在 Bybit Testnet 验证杠杆上限默认关闭时 20 倍开平、开启时拒绝。
- GitHub Actions 47336156074 产物通过飞书队列本地回归和部署健康检查。测试覆盖去重、错误重试及飞书不可达时独立受理 Webhook。
- GitHub Actions 47337483956 产物通过飞书图表中文名回归和本地部署健康检查。
- 已部署网关通过本机 curl、Bybit Testnet 现货买卖成交和飞书机器人回执的端到端验证。
- GitHub Actions 47340931789 产物通过本地回归和部署后 Bybit Testnet、Binance Demo 永续百分比开仓与全平验收。飞书回执均确认。
- GitHub Actions 47378864057 产物通过 Bybit 保证金预算模式回归、部署验证和 HTTPS 入口冒烟。实盘订单暂未触发。
- GitHub Actions 47382876165 产物通过自动识别 Bybit 永续交易对回归、隔离 Webhook 验证和部署健康检查。
- GitHub Actions 47539512696 产物通过普通告警隔离、本地回归和公网 HTTPS 到飞书的验收。无普通告警订单任务。

- 管理台第一版使用 GitHub Actions 47543598181 的 Linux AMD64 产物，核验两个压缩包的 SHA-256 后在本机运行八个测试二进制，全部通过。临时网关通过 HTTP 和 Chromium 双重验收，覆盖路由隔离、新建与修改策略、Webhook 进件、本地模拟成交和记录追踪。飞书回执通过自动化测试和 SQLite 记录验收，本轮未向真实飞书通道发送消息，未部署到生产服务。

- 管理台 HTTPS 登录版使用 GitHub Actions 47547463957 的网关产物。核验 SHA-256 并在本机运行全部七个网关测试二进制。通过本地 HTTPS 代理及移动视口 Chromium 验收首次管理员初始化、登录和刷新恢复、策略保存、Webhook 模拟成交、审计与退出。API 测试覆盖 CSRF、管理员停用与会话撤销、最后一个管理员保护。原 SSH 隧道模式冒烟通过。未改动生产入口。

- 管理台生产启用后复验公网路由隔离、未登录访问、伪造会话、CSRF、退出后重用会话和移动视口登录。网关与 Nginx 服务正常。生产管理入口使用独立 HTTPS 端口，原 Webhook 入口清除转发请求中的 Cookie。仅使用无效 Secret 验证生产 Webhook 鉴权，本轮未提交实盘订单。

- 交易账户启停及策略绑定校验使用 GitHub Actions 47549822697 的网关产物。SHA-256 核验及七个网关测试二进制通过。在隔离网络命名空间用浏览器验证账户启停、停用账户绑定草稿、拒绝启用策略、策略状态提示、密钥保持，以及 HTTPS 登录和模拟成交回归。

- 交易账户启停版已部署到现有腾讯云生产网关。核验 Actions 47549822697 产物校验和，替换后检查网关健康、后台静态资源、新账户启停接口匿名访问、管理与 Webhook 端口隔离，以及现有 Bybit 和通知 Webhook 的无效凭证响应。保留上线前二进制供回退。未切换服务器，未修改任何生产交易账户或策略，未提交实盘订单。
