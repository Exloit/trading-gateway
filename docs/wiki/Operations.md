# 部署、管理和排错

Linux 可用 systemd 运行 GitHub Actions 产物，使用服务用户和持久化 SQLite。首次启动会创建数据库。可用 `TG_CONFIG`、`TG_LISTEN`、`TG_DATABASE` 指定配置、监听地址和数据路径。默认监听回环地址。公网 HTTPS 代理只暴露配置过的交易 Webhook 和普通告警频道。更多配置示例见仓库 README。 [部署说明](https://github.com/Exloit/trading-gateway#本地管理与-https)

本地管理接口需要 `Authorization: Bearer <Admin Token>`。用 `TG_ADMIN_TOKEN` 注入 Token，账户保存还需要由 32 字节随机值生成的 Base64 `TG_MASTER_KEY`。备份或重启时继续使用原来的主密钥。策略配置在首次启动时写入 SQLite，后续通过管理接口更新。 [OpenAPI](https://github.com/Exloit/trading-gateway/blob/main/docs/openapi.yaml)

| 操作 | 接口 |
| --- | --- |
| 健康检查 | `GET /health` |
| 告警和任务 | `GET /api/v1/alerts`、`GET /api/v1/tasks` |
| 测试环境与实盘订单 | `GET /api/v1/testnet-orders`、`GET /api/v1/live-orders` |
| 请求撤单 | 对应订单路径下的 `POST /{task_id}/cancel` |
| 停止领取新任务或恢复 | `POST /api/v1/system/pause`、`POST /api/v1/system/resume` |

## OKX 模拟盘

在 OKX Demo Trading 创建仅有读写交易权限的 API Key，通过本地管理接口登记 `exchange: okx`、`environment: testnet`、`network: testnet` 的账户。OKX 要求同时提供 API Key、API Secret 和创建密钥时设置的 Passphrase。不要把它们写入 TradingView、项目文件或日志。

设置 `TG_OKX_SPOT_TESTNET_ACCOUNT` 和 `TG_OKX_PERPETUAL_TESTNET_ACCOUNT` 指向同一个账户 ID，按市场分别绑定策略。永续目前只接入合约模式（Futures）、单向全仓；在 OKX 模拟盘上先设置杠杆，再为永续路由填写匹配的杠杆、下单金额上限、持仓上限及交易对映射。网关不代改杠杆和持仓模式，OKX 模拟盘仓位不进入管理台持仓页。两个 Worker 默认关闭。若共用一个账户 ID，任一市场的未终结订单都可能阻塞另一市场的新任务；停用 Worker 前先确认其订单已终结。可通过测试环境订单接口查询网关订单，再到 OKX 模拟盘独立确认。

## OKX 实盘持仓（仅查询）

在 OKX 全球站为此用途单独创建仅读取、绑定部署 IP 的 Key。凭证文件按 API Key、API Secret、Passphrase 三行保存，限制文件权限，不写入普通环境变量、策略、代码或日志。`TG_OKX_POSITIONS_CREDENTIALS_FILE` 只保存服务可读的凭证文件路径，不设置时不启用。

systemd 部署建议用 `systemd-creds encrypt --with-key=host --name=okx-positions 输入文件 加密凭证文件` 加密存放。服务 drop-in 的 `[Service]` 配置中设置 `LoadCredentialEncrypted=okx-positions:/绝对路径/加密凭证文件` 和 `Environment=TG_OKX_POSITIONS_CREDENTIALS_FILE=/run/credentials/trading-gateway.service/okx-positions`（服务名不同时替换相应路径）。重载 systemd 并重启网关后，在「交易所持仓」核对带「仅查询」标签的 OKX 快照。该配置不使用交易账户或实盘交易开关，只读查询 USDT 永续合约和交易账户现金余额；移除配置并重启即停用。持仓每 30 秒、现货资产每 60 秒查询一次，互不影响。

## 飞书与排错

通过部署环境配置 `TG_FEISHU_WEBHOOK_URL`。新告警落库后会排队异步通知。浏览交易所订单或网关状态确认成交。可选的 `TG_FEISHU_SYMBOL_NAMES` 用于将图表代码映射为飞书展示名。

- 告警已接收但未下单时，检查任务状态、暂停状态、账户和交易对映射。永续另外核对持仓模式、杠杆、保证金与路由上限。
- 交易所响应不确定时，网关会按原 Client Order ID 对账。查询现有订单和任务，等状态确认后再决定是否发送新信号。
- 飞书网络或业务错误会触发限次重试。可在网关日志检查通知失败记录，并核对机器人的安全配置。
- 备份可运行 `trading-gateway -backup /path/new-backup.db`。备份目标必须不存在。

## 本地管理台

在网关进程的私有环境配置中加入 `TG_CONSOLE_ENABLED=1`，保留已配置的 `TG_ADMIN_TOKEN`，再重启网关。管理台只监听服务器的 `127.0.0.1:8081`。首版依赖 SSH 和服务器本机账户隔离。适用于可信的单用户服务器，请勿将管理台端口接入 Nginx 公网代理。

在自己的电脑或 WSL 执行以下命令，并保持 SSH 会话打开。

```bash
ssh -N -L 127.0.0.1:8081:127.0.0.1:8081 ubuntu@服务器
```

访问 `http://127.0.0.1:8081/`。概览首屏显示交易提交是否暂停，并分开统计当前待处理、处理中、订单核对中，以及最近 24 小时收件且失败、拒绝或过期的任务。任务明细按运行环境和状态展开。点击「刷新概览」重新读取快照；这不会改变交易开关。手机端可通过顶栏菜单切换页面，宽表格在表格内横向滚动。

策略页可填写策略 ID、选择单个账户和市场、配置数量并复制 TradingView 告警消息及 Webhook URL。新策略初始停用，编辑时留空 Secret 会保留原值。旧的多绑定策略继续通过管理 API 编辑。

在策略列表「操作」中点击「复制 Secret」即可将该策略的 Webhook Secret 放入剪贴板，不在列表显示。网关需配置 `TG_MASTER_KEY`；HTTPS 后台会记录读取或补录审计。如果旧策略以前只保存了摘要，首次点击会要求输入当前 Secret。匹配后加密保存并复制，不轮换密钥、不改变策略状态或路由；不要在聊天或日志中粘贴。若原值已丢失，只能通过编辑策略更换并同步更新 TradingView。

启用新路由前确认交易账户的市场和执行 Worker 已配置。若公网入口按路径放行，还需将该路由加入入口配置。管理台中的「网关已接收」表示信号已入库，订单是否成交以订单状态为准。普通告警在通知页查看，交易告警的飞书结果在信号详情查看。这里的飞书确认指机器人接口已受理。信号详情中的网关保存内容和可用的 TradingView 原始请求默认折叠，可按需展开。

## HTTPS 管理台登录

在网关的私有环境配置里设置 `TG_CONSOLE_ENABLED=1`、`TG_CONSOLE_ORIGIN=https://admin.example.com`，并保留现有 `TG_ADMIN_TOKEN`。域名需指向这台服务器，并在 Nginx 配置有效证书。

使用服务相同的配置、数据库路径和服务用户，在 Bash 或 WSL 初始化首个管理员。密码从标准输入读取，终端不回显。

```bash
read -rsp '管理员密码: ' console_password
printf '\n'
printf '%s\n' "$console_password" | /path/to/trading-gateway -console-init-admin owner
unset console_password
```

在**管理域名的 HTTPS 虚拟主机**使用以下转发配置。请将示例主机换成实际域名。该位置只管理后台，上游固定为本机管理台端口。

```nginx
location / {
    proxy_pass http://127.0.0.1:8081;
    proxy_set_header Host admin.example.com;
    proxy_set_header X-Forwarded-Proto https;
    proxy_set_header X-Real-IP $remote_addr;
    proxy_set_header X-Forwarded-For "";
}
```

重启网关并加载 Nginx 配置后，在管理域名登录。所有后台用户都是管理员，可在「管理员与审计」新建、启停用户或重置密码。系统始终保留一个启用的管理员。停用用户和重置密码会撤销该用户的现有会话。未设置 `TG_CONSOLE_ORIGIN` 时保留 SSH 隧道模式，该模式仅用于可信本机和 SSH 访问。

## 交易账户启停

在「交易账户」页启用或停用交易所账户。操作只更新账户状态，无需重新提供 API Key 或 Secret。实盘账户须已配置交易执行进程才能启用。有正在执行或核对的任务时，网关会拒绝变更。后台登录模式下，账户启停会记入「管理员与审计」。

账户和策略的状态各自管理。可以把已停用的账户绑定到停用策略。启用策略时，网关会拒绝绑定已停用账户。停用交易账户会保留当前策略和关联关系，策略列表会标出关联账户已停用。重新启用账户时，仍在有效期内的待执行任务可能继续处理。

## 补下单

HTTPS 管理台启用原始 Webhook 日志时，可在「信号与订单」表格看到可辨认的入队失败记录。每条失败记录可在行内查看请求 ID、HTTP 状态和原信号参数。TradingView 的原信号触发价与原订单限价分别显示。每个策略、每个交易对的最新失败信号符合条件时，同一行也会显示补单按钮。支持旧版时间窗拒绝和入口暂时存储故障。网关仅在原请求完整、当前策略及唯一账户仍启用、且没有重复入库或同一标的的更新信号时提供按钮。管理员在弹窗中选择市价或限价。限价单需输入价格，反转信号仅支持市价。确认后，网关以原信号 ID 重新入队，并记录审计。数量沿用原信号和策略规则。按余额百分比下单时，网关以执行时的可用资金和参考价格换算数量。市价参考买卖盘，限价参考输入的价格。

已入队的失败订单、交易所提交结果未知、部分成交与撤单信号不使用此入口。请在订单详情核对其实际状态。
