# TradingGateway 项目开发需求与交付规范

## 1. 项目背景

开发一个轻量级、面向个人使用的加密货币自动化交易执行服务。

系统接收 TradingView 通过 Webhook 发送的交易告警，将告警持久化，并根据预先配置的交易账户及路由规则，将交易指令发送至不同的加密货币交易所，最终记录订单执行结果。

系统定位为交易执行网关（Trading Execution Gateway），而不是量化策略研究平台。

TradingView 负责策略计算和交易决策，TradingGateway 负责可靠、安全、准确地执行交易指令。

## 2. 核心设计原则

- 轻量化，避免过度设计。
- 面向个人使用，不考虑多用户及租户隔离。
- 仅开发面向运维的管理台。
- 不引入独立策略引擎。
- 不引入独立风控引擎。
- 不重复实现 TradingView 已经具备的策略计算功能。
- 优先使用成熟的开源组件。
- 尽可能减少第三方依赖及外部基础设施。
- 交易执行的正确性和资金安全优先于性能。
- 支持后续通过 AI Coding 持续开发和维护。
- 不允许为了通过测试而绕过真实业务逻辑。

## 3. 技术选型

| 组件 | 技术选型 |
|---|---|
| 开发语言 | Go |
| HTTP 服务 | Go 标准库 net/http |
| 交易所 SDK | CCXT 官方 Go SDK |
| 数据库 | SQLite |
| 数据库驱动 | modernc.org/sqlite |
| 数据库访问 | database/sql + 原生 SQL |
| 金额精度 | shopspring/decimal |
| 日志 | log/slog |
| 配置文件 | YAML |
| 任务队列 | SQLite 持久化任务队列 |
| 并发处理 | Goroutine |
| 订单状态同步 | REST API 轮询 |
| 管理方式 | REST API |
| 部署方式 | 单二进制文件，支持 Docker |
| 前端 | 网关内嵌本地管理台 |
| ORM | 无 |
| Redis | 无 |
| Kafka | 无 |
| 外部消息队列 | 无 |

### 3.1 CCXT SDK

优先使用官方 Go SDK：

`github.com/ccxt/ccxt/go/v4`

开发前必须核查官方仓库、最新稳定版本、Go 版本要求及实际 API 定义。

官方仓库：

https://github.com/ccxt/ccxt

Go SDK 文档：

https://pkg.go.dev/github.com/ccxt/ccxt/go/v4

禁止凭空假设 SDK 的方法签名或功能支持情况。

正式开发前应完成 CCXT Go SDK 的 PoC，验证 Binance、Bybit、OKX 的现货及 U 本位永续合约支持情况。

如果 CCXT Go SDK 存在功能缺失，应优先通过交易所适配层解决。确实无法解决时，记录问题并提出替代方案，不得擅自切换至 Python 或整体重写交易所 SDK。

锁定经过验证的依赖版本。

## 4. 支持的交易所

第一版必须支持以下三个交易所：

| 交易所 | 现货 | USDT 本位永续合约 |
|---|---|---|
| Binance | 支持 | 支持 |
| Bybit | 支持 | 支持 |
| OKX | 支持 | 支持 |

预留其他 CCXT 支持的交易所扩展能力。

新增交易所时，原则上不需要修改 Webhook 接收、任务队列、订单执行等核心业务逻辑。

## 5. 系统架构

```text
                  TradingView
                       |
                       v
               Webhook Receiver
               鉴权 / 参数校验
                       |
                       v
                    SQLite
              告警记录 / 任务队列
                       |
                       v
                 Order Executor
                       |
                       +-- 订单路由
                       +-- 订单安全校验
                       +-- 数量及精度转换
                       +-- 订单幂等控制
                       |
                       v
                Exchange Adapter
                       |
                       v
                    CCXT Go
                       |
        +--------------+--------------+
        |              |              |
        v              v              v
     Binance         Bybit           OKX
        |              |              |
        +--------------+--------------+
                       |
                       v
                订单状态确认
                       |
                       v
                    SQLite
```

采用模块化单体架构。

不使用微服务架构，不将各个模块拆分为独立进程。

## 6. 功能需求

### 6.1 Webhook 接收模块

提供 TradingView Webhook 接口：

`POST /api/v1/webhook/{strategy_id}`

功能要求：

- 接收 JSON 格式告警。
- 校验 Webhook Secret。
- 校验请求参数。
- 限制请求体大小。
- 校验信号时间。
- 拒绝过期信号。
- 防止重复告警执行。
- 保存告警内容及接收时间。
- 保存告警解析结果。
- 生成持久化订单执行任务。
- 快速返回 HTTP 响应。
- 不在 Webhook 请求处理线程中等待交易所完成下单。

告警记录和执行任务必须在同一个 SQLite 事务中完成。

只有持久化成功后，才能向 TradingView 返回接收成功。

Webhook 示例：

```json
{
  "secret": "YOUR_WEBHOOK_SECRET",
  "signal_id": "btc-vegas-4h-001",
  "symbol": "BTC/USDT",
  "action": "open_long",
  "order_type": "market",
  "quantity": "0.01",
  "timestamp": "{{timenow}}"
}
```

上述协议为初始设计，开发时应完善字段定义、必填条件、TradingView 模板示例及错误响应。

必须明确 signal_id 的唯一性要求，不能假设 TradingView 的策略订单 ID 天然全局唯一。

持久化告警时必须移除 Secret 等敏感字段。

### 6.2 交易指令

现货交易支持：

- 买入。
- 卖出。
- 市价单。
- 限价单。
- 撤销订单。

U 本位永续合约支持：

- 开多。
- 开空。
- 平多。
- 平空。
- 多空反转。
- 市价单。
- 限价单。
- 撤销订单。
- 杠杆设置。
- 持仓查询。

第一版优先支持单向持仓模式。

双向持仓模式可以预留接口，但如果未完成验证，必须明确拒绝该模式下的交易请求。

多空反转必须先确认原有仓位已按预期关闭，再执行反向开仓，不得盲目连续提交两个订单。

### 6.3 交易账户管理

支持配置多个交易所账户。

账户信息包括：

- 账户 ID。
- 账户名称。
- 交易所类型。
- API Key。
- API Secret。
- API Passphrase（OKX）。
- 运行环境。
- 是否启用。
- 创建时间。
- 更新时间。

运行环境应明确区分：

- 本地模拟交易。
- 交易所测试网或模拟盘。
- 真实交易环境。

默认禁止真实交易。

API Key、API Secret、Passphrase 必须加密存储。

不得通过查询接口返回完整密钥。

### 6.4 订单路由

TradingView 的策略标识与实际交易账户解耦。

支持一个策略绑定多个交易账户。

例如：

| 策略 | 交易所 | 交易类型 |
|---|---|---|
| BTC-Vegas-4H | Binance | U 本位永续 |
| BTC-Vegas-4H | Bybit | U 本位永续 |
| BTC-Vegas-4H | OKX | 现货 |

同一条告警可以生成多个执行任务。

各账户独立执行、独立记录订单状态。

某个账户执行失败，不应阻止其他账户执行。

对于不适用于目标市场的交易指令，例如现货账户收到开空指令，必须明确拒绝并记录原因，不得擅自转换交易方向。

路由配置应支持：

- 交易账户。
- 市场类型。
- 交易对映射。
- 下单数量模式。
- 最大订单金额。
- 最大持仓限制。
- 杠杆配置。
- 启用状态。

这里的策略配置仅用于标识 TradingView 策略及绑定关系，不包含策略计算逻辑。

### 6.5 下单数量计算

支持以下数量模式：

1. 固定基础币数量。
2. 固定 USDT 名义价值。
3. 固定合约保证金。
4. 可用余额百分比。
5. TradingView 指定数量。
6. 目标仓位模式。

每种数量模式必须有明确的单位和计算规则。

不得混淆：

- 保证金金额。
- 名义价值。
- 基础币数量。
- 计价币金额。
- 合约张数。

涉及金额、价格、数量及仓位计算时，业务层使用 Decimal，不直接使用 float64 进行资金计算。

如果 CCXT 接口要求 float64，应在 SDK 边界完成转换，并验证转换后的精度及交易规则。

### 6.6 交易所适配层

对 CCXT 进行轻量封装，提供统一业务接口。

接口至少覆盖：

- LoadMarkets。
- GetInstrument。
- GetTicker。
- GetBalance。
- GetPosition。
- PlaceOrder。
- GetOrder。
- CancelOrder。
- SetLeverage。
- 查询持仓模式。

具体方法命名和参数结构以实际 SDK 能力及业务需要为准。

核心订单执行逻辑不得直接依赖交易所专有参数。

交易所差异由 Adapter 负责处理。

重点处理：

| 差异 | 要求 |
|---|---|
| Symbol | 统一交易对格式及映射 |
| ContractSize | 正确转换合约张数 |
| Precision | 校验价格和数量精度 |
| Minimum Amount | 校验最小下单数量 |
| Minimum Notional | 校验最小名义价值 |
| Market Buy | 区分基础币数量和计价币金额 |
| ReduceOnly | 防止平仓变成反向开仓 |
| Position Mode | 校验单向或双向持仓模式 |
| Margin Mode | 校验全仓或逐仓模式 |
| Client Order ID | 适配交易所长度及格式限制 |
| Rate Limit | 复用 SDK 实例并控制请求频率 |
| Error Code | 统一错误分类 |

尤其需要注意 OKX 的合约张数转换。

不能直接将 Binance 或 Bybit 的基础币数量作为 OKX 的合约张数。

必须根据交易所实际市场信息计算，并进行精度和最小数量校验。

不得假设 CCXT 已经消除了所有交易所差异。

### 6.7 订单执行模块

订单执行流程：

1. 从 SQLite 领取待执行任务。
2. 检查任务有效期。
3. 检查交易账户及路由状态。
4. 检查全局交易暂停状态。
5. 获取市场信息。
6. 获取必要的余额或持仓信息。
7. 计算实际订单数量。
8. 校验交易参数和安全限制。
9. 生成确定性的 Client Order ID。
10. 持久化订单提交意图。
11. 调用交易所下单接口。
12. 记录交易所返回结果。
13. 查询并同步订单最终状态。

同一账户、同一市场及同一交易对的订单应串行执行，避免并发操作导致仓位错误。

不同账户的任务允许并发执行。

不引入独立策略引擎和风控引擎。

必要的执行安全校验直接放在 Executor 模块中。

### 6.8 订单状态同步

通过 REST API 定期同步订单状态。

至少支持以下状态：

- Pending。
- Processing。
- Submitting。
- Submitted。
- PartiallyFilled。
- Filled。
- Cancelled。
- Rejected。
- Failed。
- Unknown。

明确任务状态与订单状态的区别。

记录：

- 本地订单 ID。
- 交易所订单 ID。
- Client Order ID。
- 订单类型。
- 交易方向。
- 委托价格。
- 委托数量。
- 已成交数量。
- 成交均价。
- 手续费。
- 订单状态。
- 错误信息。
- 创建及更新时间。

交易所返回下单成功不代表订单已经成交。

对于部分成交、撤单及未知状态必须正确处理。

## 7. 安全与可靠性要求

### 7.1 Webhook 安全

- 使用高强度 Webhook Secret，按交易／通知用途及实盘／测试环境隔离；同一用途和环境内可复用，不要求每条策略使用独立密钥。策略或频道按 URL ID 路由，公网通知也须鉴权。详见 [ADR 0006](decisions/0006-webhook-secret-scopes.md)。
- 使用常量时间比较验证 Secret。
- 校验信号时间窗口。
- 限制请求体大小。
- 拒绝非法 JSON 和不支持的交易指令。
- 实现基础请求频率限制。
- 不记录 Secret。
- 公网 Webhook 必须通过 HTTPS 暴露。
- 来源 IP 白名单可以作为辅助机制，不得替代身份认证。

### 7.2 API 密钥安全

- 使用 AES-256-GCM 加密存储交易所凭证。
- 主密钥通过环境变量或独立安全文件提供。
- 主密钥不得存放在 SQLite 数据库中。
- 每次加密使用安全随机生成的 Nonce。
- 不允许日志输出 API Key、Secret、Passphrase。
- 不允许将真实凭证提交至 Git。
- 文档中建议交易所 API Key 禁用提现权限。
- 建议启用交易所 API IP 白名单。
- 主密钥缺失或解密失败时，必须禁止真实交易。

### 7.3 幂等控制

必须实现数据库级唯一约束。

同一条 TradingView 信号，在同一个目标账户及路由下，不得重复执行。

建议使用以下维度构建业务幂等键：

- Strategy ID。
- Signal ID。
- Account ID。
- Market Type。
- Route ID。

Client Order ID 应根据稳定的业务标识生成，并满足各交易所的格式要求。

重复 Webhook 请求不得产生新的订单执行任务。

### 7.4 网络超时处理

这是必须重点实现和测试的安全机制。

交易所下单请求超时，不代表交易所没有收到订单。

禁止在未确认原订单状态的情况下直接重新下单。

正确流程：

1. 记录订单提交结果不确定。
2. 使用 Client Order ID 查询交易所。
3. 确认订单是否存在。
4. 如果存在，继续同步订单状态。
5. 如果无法可靠确认，保持 Unknown 状态并停止自动重复提交。
6. 必要时等待人工处理。

不得承诺跨交易所 API 和本地数据库实现绝对的 Exactly Once。

应通过幂等键、持久化提交意图及订单状态核对，最大程度避免重复下单。

### 7.5 服务异常恢复

服务重启后必须：

- 恢复未执行的任务。
- 识别异常中断的任务。
- 检查已提交但未确认的订单。
- 与交易所核对订单状态。
- 避免重复提交已经存在的订单。

任务领取机制需要具备原子性，并处理 Worker 异常退出后的任务恢复。

不得简单地将所有 Processing 或 Submitting 状态的任务重新下单。

### 7.6 执行安全校验

必须具备：

- 最大订单金额限制。
- 最大持仓限制。
- 最大杠杆限制。
- 交易对允许列表。
- 信号有效期限制。
- 余额校验。
- 持仓校验。
- 合约平仓 ReduceOnly 校验。
- 交易数量及精度校验。
- 市场类型校验。
- 全局交易暂停开关。

不需要实现复杂的策略风控模型。

### 7.7 紧急停止

提供持久化的全局交易暂停开关。

暂停后：

- 继续接收并记录告警。
- 不提交新的交易订单。
- 继续同步已有订单状态。
- 不自动撤销已有订单。
- 不自动平仓。

恢复交易时不得盲目执行暂停期间积累的过期信号。

暂停期间任务的处理规则必须明确记录。

已经发往交易所的请求可能无法撤回，应在接口和文档中明确这一限制。

## 8. SQLite 数据库设计

建议包含以下数据表：

| 表名 | 用途 |
|---|---|
| exchange_accounts | 交易所账户及加密凭证 |
| strategies | TradingView 策略标识 |
| strategy_bindings | 策略与交易账户绑定 |
| webhook_alerts | 告警记录 |
| execution_tasks | 持久化执行任务 |
| orders | 订单记录 |
| order_fills | 成交记录 |
| positions | 持仓快照 |
| audit_logs | 操作审计日志 |
| settings | 系统配置 |
| schema_migrations | 数据库迁移记录 |

根据实际实现合理调整表结构，避免不必要的冗余设计。

数据库配置：

```sql
PRAGMA journal_mode = WAL;
PRAGMA synchronous = FULL;
PRAGMA busy_timeout = 5000;
PRAGMA foreign_keys = ON;
```

注意 SQLite 部分 PRAGMA 是连接级配置，必须确保连接池中的连接正确应用相关设置。

要求：

- 自动初始化数据库。
- 支持版本化数据库迁移。
- 使用参数化 SQL。
- 使用事务保证数据一致性。
- 建立必要索引。
- 使用唯一约束保证幂等。
- 金额及数量采用精确表示方式。
- 时间统一使用 UTC。
- 支持数据库备份和恢复。
- 不依赖外部数据库服务。

## 9. REST API

### Webhook 接口

| Method | Path | 功能 |
|---|---|---|
| POST | /api/v1/webhook/{strategy_id} | 接收告警 |

### 管理接口

| Method | Path | 功能 |
|---|---|---|
| GET | /health | 健康检查 |
| GET | /api/v1/alerts | 查询告警 |
| GET | /api/v1/alerts/{id} | 告警详情 |
| GET | /api/v1/tasks | 查询执行任务 |
| GET | /api/v1/accounts | 查询交易账户 |
| POST | /api/v1/accounts | 添加账户 |
| PUT | /api/v1/accounts/{id} | 修改账户 |
| POST | /api/v1/accounts/{id}/test | 测试连接 |
| GET | /api/v1/strategies | 查询策略配置 |
| POST | /api/v1/strategies | 创建策略配置 |
| PUT | /api/v1/strategies/{id} | 修改策略配置 |
| GET | /api/v1/orders | 查询订单 |
| GET | /api/v1/orders/{id} | 查询订单详情 |
| POST | /api/v1/orders/{id}/cancel | 撤销订单 |
| GET | /api/v1/positions | 查询持仓 |
| GET | /api/v1/balances | 查询余额 |
| POST | /api/v1/system/pause | 暂停交易 |
| POST | /api/v1/system/resume | 恢复交易 |

根据实际需求补充账户绑定管理接口。

管理接口使用独立 Admin Token 鉴权。

Webhook Secret 和 Admin Token 不得混用。

默认管理接口仅允许本地访问，或者通过独立监听地址与公网 Webhook 隔离。

查询接口应支持分页及必要的过滤条件。

统一 JSON 响应格式及错误码。

提供 OpenAPI 文档和 Postman Collection。

## 10. 项目目录结构

```text
trading-gateway/
├── AGENTS.md
├── .ai/
│   ├── README.md
│   ├── PROJECT_CONTEXT.md
│   ├── REQUIREMENTS.md
│   ├── ARCHITECTURE.md
│   ├── DESIGN_PRINCIPLES.md
│   ├── SECURITY_RULES.md
│   ├── CURRENT_STATE.md
│   ├── ROADMAP.md
│   ├── CHANGELOG.md
│   ├── KNOWN_ISSUES.md
│   ├── decisions/
│   ├── sessions/
│   └── testing/
│       └── TEST_HISTORY.md
├── cmd/
│   └── gateway/
│       └── main.go
├── internal/
│   ├── webhook/
│   ├── executor/
│   ├── exchange/
│   ├── storage/
│   ├── model/
│   ├── config/
│   ├── security/
│   └── api/
├── migrations/
├── tests/
├── docs/
│   ├── openapi.yaml
│   └── postman_collection.json
├── config.example.yaml
├── go.mod
├── go.sum
├── Makefile
├── Dockerfile
├── .gitignore
├── README.md
├── SECURITY.md
└── TEST_REPORT.md
```

目录结构允许根据实际实现适当调整，但必须遵循轻量化原则。

不创建无实际用途的模块或抽象层。

## 11. Vibe Coding 与 AI 开发记忆机制

这是项目的强制交付要求。

考虑后续可能使用 Codex、Claude Code 或其他 AI 编程工具持续开发，需要建立项目级持久化开发记忆。

Git 负责记录代码发生了什么变化。

.ai 目录负责记录为什么发生这些变化，以及开发过程中形成的设计思想、决策、经验和问题。

### 11.1 AGENTS.md

项目根目录必须包含 AGENTS.md，作为 AI 开发工具的统一入口。

必须明确：

- 项目定位。
- 开发规范。
- 安全约束。
- 测试要求。
- 必须阅读的历史文档。
- 开发记录更新规则。
- 禁止擅自变更的设计决策。
- 完成任务的验收条件。

### 11.2 AI 开发记忆目录

| 文件 | 职责 |
|---|---|
| PROJECT_CONTEXT.md | 项目背景及目标 |
| REQUIREMENTS.md | 已确认的用户需求 |
| ARCHITECTURE.md | 系统架构、模块关系及数据流 |
| DESIGN_PRINCIPLES.md | 设计思想及技术原则 |
| SECURITY_RULES.md | 不允许破坏的安全约束 |
| CURRENT_STATE.md | 当前开发进度 |
| ROADMAP.md | 后续开发计划 |
| CHANGELOG.md | 所有开发改动摘要 |
| KNOWN_ISSUES.md | 已知问题及技术债务 |
| decisions/ | 架构决策记录 |
| sessions/ | 每次 AI 开发会话记录 |
| testing/ | 编译、测试及回归验证历史 |

所有文件必须包含实际内容，不允许仅创建空白模板。

### 11.3 架构决策记录（ADR）

每项重要设计决策应新增 ADR。

初始 ADR 至少包含：

- 使用 Go。
- 使用 SQLite。
- 使用 CCXT Go SDK。
- 仅开发面向运维的管理台。
- 不引入策略引擎。
- 不引入独立风控引擎。
- 使用模块化单体架构。
- 使用 SQLite 持久化任务队列。
- 订单幂等与异常恢复机制。

每份 ADR 至少包含：

- 决策编号。
- 日期。
- 状态。
- 背景。
- 决策内容。
- 决策原因。
- 被拒绝的替代方案。
- 影响及局限性。
- 决策来源。

必须区分用户明确确认的决策和 AI 自行作出的实现决策。

如果需要推翻历史决策，应新增 ADR 并说明原因，不应直接删除历史记录。

### 11.4 开发会话记录

每次 AI 开发任务应在 sessions 目录新增 Markdown 文件。

建议命名：

`YYYY-MM-DD-NNN-task-name.md`

记录内容：

- 开发日期。
- 本次任务。
- 用户需求。
- 修改前状态。
- 设计思想。
- 实现方案。
- 修改文件列表。
- 新增及删除功能。
- 重要技术决策。
- 失败尝试及原因。
- 实际执行的测试命令。
- 测试结果。
- 未解决问题。
- 后续开发建议。

历史会话记录原则上只追加，不覆盖。

记录可验证的设计理由和工程决策，不要求保存 AI 私有推理过程。

### 11.5 强制 AI 开发流程

每次开始开发前：

1. 阅读 AGENTS.md。
2. 阅读 PROJECT_CONTEXT.md。
3. 阅读 REQUIREMENTS.md。
4. 阅读 ARCHITECTURE.md。
5. 阅读 CURRENT_STATE.md。
6. 阅读 SECURITY_RULES.md。
7. 检查相关 ADR 和历史会话记录。
8. 检查当前 Git 工作区及现有代码。
9. 理解本次开发任务。

开发完成后：

1. 格式化代码。
2. 执行静态检查。
3. 执行编译。
4. 执行单元测试。
5. 执行必要的集成及回归测试。
6. 更新 CHANGELOG.md。
7. 更新 CURRENT_STATE.md。
8. 更新 KNOWN_ISSUES.md。
9. 更新 ROADMAP.md。
10. 新增开发会话记录。
11. 更新 TEST_HISTORY.md。
12. 如涉及重要设计变更，新增 ADR。

.ai 目录必须纳入 Git 版本管理。

禁止在开发记录中保存真实 API Key、Secret、Passphrase、密码、主密钥或其他敏感信息。

## 12. 测试要求

必须提供自动化测试，不允许只生成业务代码。

### 12.1 单元测试

至少覆盖：

- Webhook JSON 解析。
- Secret 鉴权。
- 非法参数拒绝。
- 时间窗口校验。
- 重复告警校验。
- 订单路由。
- 数量计算。
- Decimal 精度处理。
- 合约张数转换。
- 最小下单数量校验。
- 最大订单金额限制。
- 最大持仓限制。
- Client Order ID 生成。
- API 密钥加密和解密。
- 敏感信息脱敏。
- 订单状态转换。
- 交易暂停机制。

### 12.2 集成测试

至少覆盖：

- SQLite 自动初始化。
- 数据库迁移。
- 告警和任务事务一致性。
- 并发重复告警。
- 多账户任务分发。
- Worker 原子任务领取。
- Worker 异常退出。
- 服务重启恢复。
- 网络超时后的订单核对。
- 部分成交。
- 订单撤销。
- 未知订单状态。
- 紧急停止及恢复。
- 暂停期间的过期信号处理。
- Webhook 到模拟订单执行的完整闭环。

使用临时 SQLite 数据库进行集成测试。

### 12.3 交易所适配测试

必须覆盖六种交易场景：

| 交易所 | 现货 | U 本位永续 |
|---|---|---|
| Binance | 必须测试 | 必须测试 |
| Bybit | 必须测试 | 必须测试 |
| OKX | 必须测试 | 必须测试 |

验证内容：

- 市场信息加载。
- Symbol 映射。
- 价格及数量精度。
- 余额查询。
- 持仓查询。
- 市价单参数。
- 限价单参数。
- 开仓。
- 平仓。
- ReduceOnly。
- Client Order ID。
- 订单查询。
- 撤单。
- 交易所错误处理。
- OKX 合约张数转换。

使用 Mock、HTTP 测试服务器及交易所测试环境进行验证。

明确区分：

- 本地模拟测试。
- SDK 接口测试。
- 交易所公开接口测试。
- 交易所测试网或模拟盘联调。
- 真实交易环境验证。

没有测试网凭证时，应完成所有不依赖凭证的测试，并明确记录未完成的联调项目。

不得将 Mock 测试通过描述为真实交易所联调通过。

未经用户明确授权，不允许使用真实账户执行实盘订单。

### 12.4 必须执行的检查命令

```bash
go mod tidy
go fmt ./...
go vet ./...
go test ./...
go test -race ./...
go test -coverprofile=coverage.out ./...
go build -trimpath -o trading-gateway ./cmd/gateway
```

同时验证：

- Linux AMD64 构建。
- macOS ARM64 构建。
- CGO_ENABLED=0 构建。
- Docker 镜像构建（环境允许时）。

建议使用 govulncheck 进行 Go 依赖漏洞检查。

如果环境限制导致某项检查无法执行，必须记录具体原因，不得伪造测试结果。

## 13. 部署要求

目标是单二进制部署。

```text
trading-gateway/
├── trading-gateway
├── config.yaml
└── data/
    └── trading.db
```

运行方式：

```bash
./trading-gateway
```

要求：

- 首次启动自动初始化数据库。
- 支持环境变量配置。
- 支持优雅关闭。
- 支持结构化日志。
- 默认使用本地模拟交易模式。
- 默认监听本地地址。
- 真实交易需要显式启用。
- 支持 Docker 部署。
- Docker 容器使用非 root 用户运行。
- SQLite 数据目录支持持久化挂载。

README 中提供 HTTPS 反向代理部署示例。

不需要 Kubernetes 或复杂部署平台。

## 14. 开发阶段

### Phase 0：现有代码检查与技术验证

- 检查是否存在历史项目源码。
- 阅读已有 AGENTS.md 和 .ai 开发记录。
- 验证 Go 构建环境。
- 验证 CCXT Go SDK。
- 验证纯 Go SQLite 驱动。
- 确定并锁定依赖版本。
- 验证六种交易市场的 SDK 能力。

### Phase 1：基础服务

- Go 项目初始化。
- 配置管理。
- SQLite 数据库。
- 数据库迁移。
- Webhook 接收。
- 告警持久化。
- 持久化任务队列。

### Phase 2：交易所适配

- CCXT 统一封装。
- Binance 现货及 U 本位合约。
- Bybit 现货及 U 本位合约。
- OKX 现货及 U 本位合约。
- 市场信息及交易规则转换。

### Phase 3：订单执行

- 账户管理。
- 订单路由。
- 数量计算。
- 订单执行。
- 幂等控制。
- 订单状态同步。
- 异常恢复。

### Phase 4：安全与管理

- API 密钥加密。
- 执行安全校验。
- 紧急停止。
- 管理 REST API。
- 审计日志。
- OpenAPI 文档。
- Postman Collection。

### Phase 5：测试与交付

- 单元测试。
- 集成测试。
- 并发测试。
- 回归测试。
- SDK 及测试网验证。
- 编译构建。
- 完善 README。
- 完善 AI 开发记忆。
- 生成测试报告。

## 15. 最终交付物

必须交付：

1. 完整 Go 项目源码。
2. go.mod 和 go.sum。
3. SQLite 数据库迁移文件。
4. 配置文件示例。
5. 自动化测试代码。
6. Makefile。
7. Dockerfile。
8. README.md。
9. SECURITY.md。
10. OpenAPI 文档。
11. Postman Collection。
12. TEST_REPORT.md。
13. AGENTS.md。
14. 完整的 .ai 开发记忆目录。
15. 环境允许时提供 Linux AMD64 和 macOS ARM64 可执行文件。

## 16. 项目验收标准

项目必须满足：

- 能够正常编译。
- 能够正常启动。
- 自动初始化 SQLite 数据库。
- 正确接收 TradingView Webhook。
- 正确记录告警。
- 正确生成持久化任务。
- 正确进行多账户路由。
- 支持三个交易所的现货及 U 本位合约适配。
- 重复告警不会导致重复下单。
- 网络超时不会导致盲目重复下单。
- 服务重启后能够恢复任务。
- 正确处理合约平仓及数量转换。
- API 凭证受到保护。
- 默认不会执行真实交易。
- 自动化测试通过。
- 编译测试结果有真实记录。
- AI 开发历史及设计决策记录完整。

未完成真实交易所联调的功能必须明确标记为未验证，不得描述为已具备实盘生产能力。

## 17. 对 Codex 的执行指令

请根据以上需求直接进行实际代码开发，而不是仅输出架构设计或开发建议。

如果工作目录中已经存在 TradingGateway v0.1 项目，请优先检查现有实现及 .ai 历史记录，在现有项目基础上继续开发。

历史 v0.1 据此前交付说明为模拟交易原型，可能使用 CGO SQLite 和 JSON 配置，尚未完成 CCXT 接入。请以实际源码检查结果为准，并逐步迁移至本需求确定的最终技术方案。

如果不存在历史项目，则从零开始创建。

执行过程中：

- 自主完成必要的技术验证。
- 按开发阶段逐步实现功能。
- 不要只创建空接口、占位函数或伪实现。
- 不要为了减少工作量而擅自删除已确认需求。
- 管理台随网关构建和部署，避免引入复杂基础设施。
- 对重要技术决策新增 ADR。
- 每个阶段完成后执行编译及测试。
- 遇到编译或测试错误时，分析原因并修复。
- 不得通过删除测试或弱化断言来掩盖问题。
- 如果缺少外部凭证，继续完成其他可执行工作。
- 仅在存在无法自行解决的关键阻塞时向用户提问。
- 持续更新 .ai 开发记忆。
- 不允许伪造测试结果。
- 不允许未经授权执行真实交易。

最终输出完整源码、实际编译结果、测试报告、已完成功能、未完成功能、已知问题及运行说明。

项目完成的标准不是生成了代码，而是形成一个经过实际编译、测试和验证的可运行交易执行服务。
