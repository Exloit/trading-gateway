# 首次开发验证报告

日期 2026-12-04。主机 Linux AMD64，Go 1.27.4。锁定 CCXT Go v4.5.95、modernc.org/sqlite v1.64.0。CCXT 与 SQLite 模块分别声明最低 Go 1.25.0 和 1.26.0，本项目采用后者。

## 技术核查

- 在 [CCXT 官方仓库](https://github.com/ccxt/ccxt) 及 [Go 模块版本记录](https://proxy.golang.org/github.com/ccxt/ccxt/go/v4/@v/v4.5.95.mod) 核对 SDK。直接检查下载的 v4.5.95 Go 源码。
- SDK 的统一入口使用 `LoadMarkets(...any) (map[string]MarketInterface, error)`，市场模型提供 `ContractSize`、`Precision` 和 `Limits`。下单接受 `float64` 数量、可选参数，业务计算保留 Decimal 设计。
- Bybit 继承基类的持仓模式入口，交易所实现未声明该能力。适配阶段需单独验证，不能仅依赖方法签名。
- `go mod verify` 校验通过。SQLite 测试覆盖每个连接的 WAL、FULL、5 秒忙等待、外键检查和重启后迁移状态。
- Docker 命令在主机上不可用。交易所凭证未提供，未执行私有 API、测试网或实盘操作。

## 基础服务

| 验证 | 结果 |
| --- | --- |
| `go mod tidy`、`go fmt ./...` | 通过 |
| `go vet ./cmd/gateway ./internal/storage` | 通过 |
| `CGO_ENABLED=0 go test -v ./internal/storage` | 通过 |
| `CGO_ENABLED=0 go build -trimpath -o /tmp/tg-gateway ./cmd/gateway` | Linux AMD64，静态链接 |
| Linux 进程冒烟 | `GET /health` 返回 HTTP 200，临时文件数据库自动迁移，SIGTERM 后退出码为 0 |
| `go test -race ./cmd/gateway ./internal/storage` | 通过，网关入口由进程冒烟测试覆盖 |
| `go test -coverprofile=/tmp/tg-coverage.out ./cmd/gateway ./internal/storage` | 通过，storage 语句覆盖率 69.4%，进程冒烟未纳入覆盖率 |
| `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -o /tmp/tg-gateway-darwin-arm64 ./cmd/gateway` | 通过，确认生成 Mach-O ARM64，当前主机为 Linux |

## 交易所公开 REST

直接读取公开市场元数据并检查 BTC/USDT 对应市场的交易状态，永续同时检查合约类别与 USDT 结算币。

| 交易所 | 现货 | USDT 永续 |
| --- | --- | --- |
| Binance | BTCUSDT，TRADING | BTCUSDT，TRADING |
| Bybit | BTCUSDT，Trading | BTCUSDT，Trading |
| OKX | BTC-USDT，live | BTC-USDT-SWAP，live，`ctVal=0.01` |

OKX 带 instId 的 Python HTTP 请求返回 403，改用 curl 读取公开市场列表后，从响应中匹配合约并检查元数据。此处的 OKX 合约乘数是观测值，适配器须以市场响应为准。

接口地址见 [Binance 现货](https://api.binance.com/api/v3/exchangeInfo?symbol=BTCUSDT)、[Binance 合约](https://fapi.binance.com/fapi/v1/exchangeInfo)、[Bybit](https://api.bybit.com/v5/market/instruments-info?category=linear&symbol=BTCUSDT) 和 [OKX](https://www.okx.com/api/v5/public/instruments?instType=SWAP)。

## CCXT Go SDK 探针

源码签名和公开 REST 已核查。SDK 探针仍缺少一次完成的 SDK 编译和运行。本机约 3.6 GiB RAM、2 GiB swap，常规编译和低资源编译均出现持续换页，手动停止构建。最后一次尝试为 `CGO_ENABLED=0 GOGC=15 GOMAXPROCS=2 GOMEMLIMIT=2200MiB go build -p 1 -gcflags='github.com/ccxt/ccxt/go/v4=-N -l -dwarf=false -c=1' -o /tmp/tg-market-probe ./cmd/market-probe`。根模块的全包 vet、单测、竞态和覆盖率仍待包含该 SDK 命令的验证，表中列的是已执行的网关与存储范围。

## 第二次开发验证

- 并发提交同一告警只产生一条告警及一组任务，注入任务写入失败后事务回滚。持久租约可回收，旧租约无法完成已重领任务。
- 本地模拟覆盖现货市价、限价、资金预留、取消/释放、改善价成交、永续开仓/平仓/反转。永续示例验证 0.02 基础币在 0.01 合约乘数下提交 2 张。
- 带随机测试密钥的实际进程验证了 Webhook → 模拟订单 → 余额查询、重复告警、账户加密存储，以及暂停和恢复。凭证 AES-GCM 测试覆盖随机 nonce、账户关联、短密钥与篡改拒绝。
- 模拟交易所测试验证提交意图先于网络调用，结果未知时重新查询同一 Client Order ID，提交次数仍为 1。该测试没有连接真实平台。
- SQLite 备份测试验证包含已提交 WAL 数据，且拒绝覆盖现有文件。运行命令与边界见 README。
- 使用 6 GiB 临时交换文件重试 SDK 编译，进程持续换页且未生成产物，终止编译后卸载并删除临时文件。本机恢复原有交换设置。SDK 编译与适配参数测试尚未通过执行验证。

### 最终本地检查

`go mod tidy`、`go mod verify`、`go fmt ./...`、`make test-local`、`make check-local` 均完成。后两项的范围为网关及无需编译 CCXT SDK 的业务包。最新覆盖率为 api 21.3%、executor 63.4%、security 78.9%、simulation 66.4%、storage 68.7%、webhook 46.6%。自主进程冒烟未计入 Go 语句覆盖率。

重新构建 CGO_ENABLED=0 的 Linux AMD64 和 macOS ARM64 网关，分别确认 ELF 和 Mach-O 类型。Linux 运行端到端模拟冒烟测试成功。macOS 产物为交叉构建。Postman 文件经 JSON 语法校验。当前环境缺少 Docker，未构建镜像。全模块测试、适配器 SDK 测试、六场景私有接口及测试网待验证，未执行实盘操作。

## GitHub Actions 验证

- [首次云端构建](https://github.com/Exloit/trading-gateway/actions/runs/47252278750) 成功完成 Linux AMD64 的 CCXT 探针和适配器测试程序构建。适配器测试通过，构建压缩包已下载。
- [打包产物复验](https://github.com/Exloit/trading-gateway/actions/runs/47254935092) 通过压缩包 SHA-256 校验及现货市价买单、永续 ReduceOnly 参数测试。OKX 的现货和 USDT 永续公开市场已通过 SDK 探针验证。Binance 现货和永续返回 HTTP 451，Bybit 返回地区访问限制。总体探针失败，该次运行仍有四个市场未验证。
- 用户随后明确了后续流程。GitHub Actions 负责构建，下载产物后在本地检查校验和、运行测试及联网探针。

## 下载产物后的本地验收

使用 [GitHub Actions 运行 47255467891](https://github.com/Exloit/trading-gateway/actions/runs/47255467891) 生成的 Linux AMD64 产物。本地校验外层 ZIP 的 GitHub SHA-256 和内层 tar.gz 的校验文件，均通过。执行下载的 `ccxtadapter.test -test.v`，市价买单报价币金额和永续 ReduceOnly 张数参数两项通过。执行下载的 `market-probe`，Binance、Bybit、OKX 各自的 BTC/USDT 现货和 USDT 永续市场元数据均通过，进程退出码为 0。验收未执行本地编译、私有 API 或下单。

## 云端网关产物和 OKX 模拟盘 Worker

- [基线产物](https://github.com/Exloit/trading-gateway/actions/runs/47256082948) 下载后通过校验、本地测试及临时数据库进程冒烟。
- [Worker 版本](https://github.com/Exloit/trading-gateway/actions/runs/47257143424) 在 GitHub Actions 编译下载后通过内外层 SHA-256 校验，本地网关测试程序内 16 项测试通过。
- 模拟交易所接收一次订单后模拟超时和关闭。重新打开 SQLite、重建 Worker 后，以原 Client Order ID 完成一次只读核对，提交次数仍为一次。另验证未显式映射的交易对被拒绝。
- 新版 Linux 二进制在默认配置及指定禁用的模拟盘账户配置下均通过实际进程冒烟。测试覆盖模拟成交、余额、去重、凭证加密及暂停恢复。未连接任何交易所私有接口或发出订单。

## Binance 与 Bybit 测试网只读联调

在本地 Ubuntu 使用测试网凭证直接发起签名 GET 请求。Binance Spot Testnet 的服务器时间和现货账户查询均返回 HTTP 200，账户可交易。Bybit Testnet 的 API 密钥鉴权和统一账户钱包查询均返回 HTTP 200、retCode 0。验收覆盖测试网网络和凭证鉴权。未执行下单、撤单或通过网关 Worker 调用交易所。本节不包含密钥、签名、账户标识或余额明细。

## Binance 与 Bybit 现货 Worker 接入

通过独立的账户环境变量启用 Binance、Bybit 或 OKX 现货测试网 Worker，任务领取必须同时匹配账户 ID、交易所、测试环境和现货市场。共享订单意图与核对流程。

首次 CCXT 适配器余额测试失败，直接签名 REST 请求成功。Binance 现货的默认亚型曾误设为线性永续，已改为只对永续设置。Bybit 签名的接收窗口在 CCXT Go v4.5.95 发送前被当作字符串指针格式化，适配层现将字符串指针还原为值。两家通过 [GitHub Actions 构建产物](https://github.com/Exloit/trading-gateway/actions/runs/47268130972) 的本地现货市场加载和签名余额验证。Bybit 接收窗口、现货市价买单与永续 ReduceOnly 的参数测试通过。

同一云端运行的网关压缩包通过两层校验，本地所有业务包测试通过。OKX、Binance、Bybit 各自的 Worker 重启恢复子用例均通过。使用临时 SQLite 数据库启动新版 Linux 网关并配置两个测试网 Worker，模拟交易、去重、凭证加密及暂停恢复的进程冒烟通过。两个测试网的真实下单和撤单仍待验证。

## Binance 与 Bybit 测试网现货端到端验收

[GitHub Actions 47269665289](https://github.com/Exloit/trading-gateway/actions/runs/47269665289) 构建的网关和 CCXT 压缩包在本地通过内外层 SHA-256，全部下载的业务及适配器用例通过，六个公开市场探针通过。构建未在本机执行。

- Binance、Bybit 均经 Webhook 验证限价买单挂单、市价买单和卖单成交；以交易所查询独立核对成交或撤单终态。
- 两家限价挂单期间重启网关，重发同一信号均识别为重复，交易所订单 ID 保持不变。通过本地管理接口请求撤单，网关和交易所均确认取消。
- 同一条告警在一个网关实例内分发至两家测试网，同一请求重发后数据库仍只有一条告警和两个路由任务，独立确认双方各一笔成交。
- 原 Bybit 统一现货 FetchOrder 无法按原 Client Order ID 找回订单，改用 SDK 的 realtime 查询并在缺失时查询 history。实际限价撤单状态和市价成交状态均完成核对。
- 新增撤单确认超时回归测试，重复请求落库幂等，Worker 向交易所尝试一次并通过查询确认终态。
- Bybit 第一次市价卖出准备失败，未产生提交意图。将测试下单量降到可用余额和最小金额之间后成功成交。
- 实际交易只使用 Binance Spot Testnet 和 Bybit Testnet。测试订单使用隔离的本地 SQLite 和有限测试金额，限价测试单均已取消。密钥与账户数据未进入仓库。

### 现货测试网验收后的剩余范围

OKX 模拟盘需补齐凭证。三家交易所的 USDT 永续真实执行链路、远端部分成交和反转、实际资金环境联调、Docker 镜像及 macOS 运行验收尚未完成。Binance Spot Testnet 凭证仅验证了现货，期货联调需要对应环境的凭证。Bybit Testnet 的线性持仓只读查询已通过。

## Bybit Testnet USDT 永续 BTCUSDT

使用 [GitHub Actions 47276384045](https://github.com/Exloit/trading-gateway/actions/runs/47276384045) 产物。本地校验网关和 CCXT 压缩包的内外 SHA-256，业务包与适配器测试、六个公开市场探针均通过。

| 用例 | 结果 |
| --- | --- |
| 账户模式、合约规则、杠杆 | 签名查询确认 UTA、单向持仓、全仓和 USDT 线性合约。夹具将空仓 BTCUSDT 的杠杆临时从 20 倍改为 2 倍，Worker 核对交易所实际杠杆。 |
| 市价多空开平 | 多单和空单均通过 Webhook 成交，两个方向的平仓均由交易所独立确认 ReduceOnly 且最终归零。 |
| 限价提交、成交及撤单 | 开仓限价单、ReduceOnly 平仓限价单均验证实际成交。另验证挂单后撤单，交易所和网关均确认取消。 |
| 去重、暂停和重启 | 每条信号重发仍仅有一项提交意图。暂停阻止新任务提交，恢复后正常挂单。网关重启后保留原单 ID，暂停期间仍能撤销既有挂单。 |
| 风控拒绝 | 杠杆不符、超过杠杆上限、保证金模式不符、金额超限、超过最大仓位、低于最小下单量、超量平仓、错误方向平仓、空仓平仓及持另一方向仓位时直接开仓，均拒绝且无提交意图。单信号反转也安全拒绝。 |
| 收尾 | 独立签名复核 BTCUSDT 空仓、零活动挂单、原 20 倍杠杆已恢复。 |

合约测试只使用 Bybit Testnet。杠杆修改是联调夹具的测试网操作，Worker 本身核对已配置的杠杆。逐仓、双向与组合保证金未更改账户模式进行现场测试。现有远端 Worker 不支持单信号反转。

[补测构建 47277191519](https://github.com/Exloit/trading-gateway/actions/runs/47277191519) 的网关压缩包通过内外校验，下载后的全部业务测试通过。其中未成交和部分成交两种撤单超时模拟均只发出一次撤单，随后以查询确认取消并保留成交数量。部分成交未在实际测试网撮合中复现。新增永续逻辑之后也复跑本地网关模拟和 Binance、Bybit 现货签名只读回归，均通过。

## Binance USDⓈ-M 永续模拟环境预检

按 [Binance USDⓈ-M 官方文档](https://developers.binance.com/en/docs/products/derivatives-trading-usds-futures/general-info#testnet-api-information) 在本机访问 `demo-fapi.binance.com`。时间、市场规则和盘口查询均为 HTTP 200，BTCUSDT 为交易中的 USDT 永续合约。已有 Binance Spot Testnet 密钥在期货模拟账户查询中返回 HTTP 401、错误码 -2015。私有接口及订单联调待 [Futures Demo 密钥](https://demo.binance.com/en/my/settings/api-management)，未执行下单。

使用另行创建的 Binance Demo HMAC 密钥从本机进行只读签名验证。同一密钥查询 `demo-api.binance.com/api/v3/account` 和 `demo-fapi.binance.com/fapi/v3/account` 均返回 HTTP 200，现货账户返回 `canTrade=true`。期货 Demo 的单向持仓模式和 BTCUSDT 空仓查询也通过。预检时网关的 Binance 现货测试入口仍走 Spot Testnet，当次只执行签名查询。

## Binance Demo 现货及 USDT 永续验收

日期 2026-12-04。标的为 BTCUSDT。Demo 使用本地独立 SQLite 和两个不同的网关账户 ID，共用同一把 Binance Demo HMAC 密钥。联调通过网关 Webhook、管理接口和独立签名查询核对。Binance Demo 现货与永续使用虚拟资金。参见 [Binance Demo Trading 官方说明](https://www.binance.com/en/support/faq/detail/9be58f73e5e14338809e3b705b9687dd)。

- 现货市价买卖与限价买卖均取得实际 Demo 成交。挂单用管理接口撤销，重启后保留原交易所订单 ID。重复信号没有生成第二笔订单。订单终态由 Binance 独立签名查询确认。
- 现货管理接口验证 Demo 账户的网络不可更改，且其他交易所和实盘环境无法使用 `network: demo`。
- 旧 Binance Spot Testnet 签名只读回归通过，原验收账户交易所挂单为零。旧路由仍独立可用，后续同类现货验收可统一使用 Binance Demo。
- 首轮 [GitHub Actions 47280145973](https://github.com/Exloit/trading-gateway/actions/runs/47280145973) 的永续限价开平与撤单通过。市价开仓被拒于下单准备，原因是 CCXT 的永续 24 小时行情无买一卖一。修复改用同一 Demo 主机的盘口报价。
- 修复版使用 [GitHub Actions 47280849479](https://github.com/Exloit/trading-gateway/actions/runs/47280849479) 构建。本地校验内外层 SHA-256，运行七个业务测试程序、CCXT 适配器测试、六个公开市场探针、Binance 和 Bybit 旧现货签名回归及独立网关模拟冒烟。macOS ARM64 产物校验了二进制格式，联机验收在 Linux AMD64 进行。
- 从旧版二进制创建的数据库升级时，原账户自动归入 `testnet`。旧现货与两个 Demo Worker 可在同一进程启动。同一账户 ID 绑定两个 Worker 被拒绝。账户列表只返回元数据。
- 修复版永续在单向全仓模式完成市价开多、平多、开空和平空，平仓由交易所确认 ReduceOnly。限价开仓与 ReduceOnly 限价平仓分别完成成交和挂单撤销。全局暂停阻止新单提交，重启后仍核对原订单，暂停期间可撤单。
- 永续拒绝杠杆不符、超过杠杆上限、保证金模式不符、金额超限、最大仓位超限、低于数量步长、超量平仓、方向不符、空仓平仓和单信号反转。拒绝场景均无提交意图。
- 最后以独立签名查询确认 BTCUSDT 现货与永续零挂单，永续无仓位，测试前的 20 倍杠杆已恢复。实际撮合部分成交以及逐仓、双向和多资产模式未在本次验收中复现。

## Binance Spot Testnet 退役回归

[GitHub Actions 47282643820](https://github.com/Exloit/trading-gateway/actions/runs/47282643820) 构建完成。Linux 下载产物的内外层 SHA-256 校验、七个业务测试程序、适配器测试、六个公开市场探针、本地网关模拟冒烟均通过。复跑 Binance Demo 和 Bybit Testnet 现货签名查询通过。设置旧启动变量后网关正常启动，旧变量不再启动远端 Worker。测试未执行额外交易。

## 永续单信号反转

使用 [GitHub Actions 47284568821](https://github.com/Exloit/trading-gateway/actions/runs/47284568821) 构建的产物，本地 SHA-256、七个业务测试程序及适配器测试均通过。模拟用例覆盖平仓提交超时后重启恢复、部分成交后撤单、交易所报告全量成交但仓位仍有剩余，以及确认空仓后只提交一次开仓。

用本地网关向 Binance Demo 和 Bybit Testnet 的 BTCUSDT 单向全仓路由分别发送 `reverse_short` 和 `reverse_long` 的 JSON Webhook 请求。两家均完成多转空及空转多，签名查询确认每次有两笔不同订单，第一笔为 ReduceOnly。重复发送同一告警没有再下单。两家最终空仓、零挂单，杠杆恢复至测试前设置。联调从本机发出与 TradingView 格式一致的请求，TradingView 告警发送能力按官方文档核对。

## Binance 与 Bybit 实盘入口回归

[GitHub Actions 47286051215](https://github.com/Exloit/trading-gateway/actions/runs/47286051215) 的两个构建包通过内外层 SHA-256。Linux 本地运行七个业务测试程序、CCXT 适配器测试和六个公开市场探针，结果通过。验证四种实盘适配器选中生产端点，实盘任务只由匹配的交易所、市场和账户 Worker 领取。

本地进程使用临时 SQLite 和假凭证。验证默认关闭、无总开关时给出启动错误、总开关与账户选定缺一不可、账户环境不可原地改动，以及实盘和测试订单管理隔离。测试未发送生产签名请求或真实订单。

## Binance Portfolio Margin USDT 永续

[GitHub Actions 47318291846](https://github.com/Exloit/trading-gateway/actions/runs/47318291846) 的适配器压缩包在本机通过内外 SHA-256。模拟 PAPI 服务器核对下单、按 Client Order ID 查询及按交易所 ID 撤单。双向持仓平仓参数指向明确的仓位腿，单向平仓携带 ReduceOnly，同时有多空仓位时阻止自动下单。

使用本地生产凭证通过同一适配器执行真实 PAPI 只读检查，确认 BTCUSDT 双向持仓模式、保证金和杠杆字段可查询，可用保证金查询成功。直接签名查询返回零挂单，查询不存在的 Client Order ID 返回 Binance 的 -2013。目标账户 BTCUSDT 杠杆为 20 倍，超过网关现有 5 倍上限。本轮不修改账户参数，不提交真实订单。

网关压缩包亦通过内外 SHA-256，下载到本机运行七个业务测试程序通过。离线进程验证实盘开关、普通和 PM 账户类型匹配、账户类型不可覆写，以及测试与实盘订单隔离。

## 远端杠杆上限启动开关

[GitHub Actions 47319865750](https://github.com/Exloit/trading-gateway/actions/runs/47319865750) 的产物通过本地 SHA-256、七个业务测试程序和适配器测试。PM 执行用例验证关闭上限后允许与交易所实际值匹配的 20 倍，杠杆不符仍拒绝。无效开关值会在启动时报错。

用新版网关在 Bybit Testnet 验证 BTCUSDT 的 20 倍杠杆。未设置开关时，市价开多和 ReduceOnly 平仓均经交易所确认成交。设置为 `true` 时，同样的 20 倍开仓在创建提交意图前被拒绝。最终确认测试账户空仓、无挂单，杠杆为原值。实盘账户未变更。

## TradingView 告警与飞书通知

[GitHub Actions 47336156074](https://github.com/Exloit/trading-gateway/actions/runs/47336156074) 的网关和适配器产物在本地通过 SHA-256 与测试。模拟机器人验证文本、触发原因、触发价格和秘密字段剔除。飞书返回业务错误后按期重试，同一 Webhook 信号只生成一笔通知任务。真实进程在模拟飞书不可达时仍接受和去重 Webhook，订单任务和通知任务均落库。

部署服务更新至该版本并完成数据库迁移。健康检查通过，飞书地址从权限为 600 的部署环境文件加载，交易保持暂停，实盘账户保持禁用。Pine 成交告警调用点通过本地静态检查，TradingView 编译、平台来信和飞书群实际送达留待联测。

## 飞书来源图表名称

[GitHub Actions 47337483956](https://github.com/Exloit/trading-gateway/actions/runs/47337483956) 产物下载后通过 SHA-256、业务测试和适配器回归。模拟飞书确认自定义中文名优先于告警中的描述，并显示图表代码。本地进程验证新字段和通知队列可用。部署健康检查通过，服务加载了从旧检查记录恢复的 52 条映射。Pine 和映射均保存在本地。

## 已部署网关的 Bybit Testnet 与飞书端到端验证

用本机 curl 向系统服务发送 BTC/USDT 测试现货信号。市价买单和卖单均通过 Bybit Testnet 独立查询确认成交，两条告警分别取得飞书机器人成功回执。重发同一信号返回去重成功。测试结束时测试 BTC 数量回到原值的下单精度范围内，网关恢复暂停，实盘账户禁用。

## Webhook 百分比下单和全平

[GitHub Actions 47340931789](https://github.com/Exloit/trading-gateway/actions/runs/47340931789) 产物通过本地校验和业务及适配器回归。部署后通过本机 curl 对 Bybit Testnet 和 Binance Demo 永续发出百分比开仓告警，以小比例约束测试名义金额。Bybit 用 `quantity_percent: "100"` 全平，Binance 省略数量全平。每笔订单经交易所独立确认，重发去重，四条飞书通知均得到回执。两家最终空仓且无挂单，网关恢复暂停，实盘禁用。

## Bybit 实盘按保证金预算与 HTTPS 入口

[GitHub Actions 47378864057](https://github.com/Exloit/trading-gateway/actions/runs/47378864057) 产物通过本地校验、测试程序和适配器回归。模拟用例确认 Bybit 实盘永续可按 100% 保证金预算计算、全量只减仓平仓，且其他环境不能使用此例外。部署后验证公网 TLS、禁用策略返回 401、管理接口返回 404，以及既有 WebSocket 入口通过 Nginx 返回 101。实盘策略暂以 1 倍配置保持禁用，未提交实盘订单。

## Bybit 实盘永续自动识别交易对

[GitHub Actions 47382876165](https://github.com/Exloit/trading-gateway/actions/runs/47382876165) 产物通过本地校验、业务和适配器回归。隔离进程通过 Webhook 验证 SOL 的三种常见写法，拒绝非 USDT 合约代码和未开启自动识别的路由。执行层回归验证 Bybit 实盘解析结果，且其他交易所无法使用此配置。生产只读查询确认 BTCUSDT、SOLUSDT 是可交易的 USDT 永续，并核对单向持仓和 1 倍杠杆。

已部署新版并验证公网 HTTPS，指定实盘策略切换至自动识别后恢复原执行状态。本轮未发送真实交易告警。

## TradingView 普通告警入口

[GitHub Actions 47539512696](https://github.com/Exloit/trading-gateway/actions/runs/47539512696) 产物下载后通过本地校验、业务包和适配器测试。部署后用公网 HTTPS 验证普通告警先返回 202，重复请求返回 200，飞书收到一份成功回执，SQLite 无对应订单任务。普通频道 Secret 访问实盘交易入口返回 401，携带额外下单字段的普通告警返回 400。部署保留实盘策略和暂停设置。来信由 curl 发送，TradingView 实际触发留待平台联测。
