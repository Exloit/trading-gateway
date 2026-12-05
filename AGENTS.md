# TradingGateway 开发指南

TradingGateway 是个人用 TradingView 告警执行网关，采用 Go、SQLite 和官方 CCXT Go SDK。保持模块化单体，管理台与网关同进程，保留独立本地监听。无独立策略引擎或独立风控引擎。

开始开发前阅读 .ai 中的 PROJECT_CONTEXT、REQUIREMENTS、ARCHITECTURE、CURRENT_STATE、SECURITY_RULES，以及相关 ADR 和会话记录。检查 Git 状态及现有实现。

安全约束以 .ai/SECURITY_RULES.md 为准。变更用户已确定的架构决策需取得用户确认并另写 ADR。依照需求第 12 节运行格式化。所有构建均由 GitHub Actions 执行，包括用 `go test -c` 编译测试程序。下载构建产物后，在本地核对校验和并运行测试程序、冒烟测试和联网探针。本地不得重新编译产物。完成后更新 CURRENT_STATE、CHANGELOG、ROADMAP、KNOWN_ISSUES 及 TEST_HISTORY，新增会话记录。

涉及交易执行或告警通知的验收，优先在已部署网关跑端到端测试。通过 Webhook 进入网关，在交易所测试网或模拟盘独立确认订单结果；涉及飞书时核对机器人接收回执。

功能、配置、API、部署或操作步骤变更时，同步更新 `docs/wiki/` 中对应用户文档。GitHub Wiki 可写时，将受影响页面同步到 Wiki 默认分支并验证链接。同步时将页面间的相对 Markdown 链接转换为 Wiki 的绝对地址。只改内部实现时按影响判断。

本仓库为公开仓库。提交前检查暂存区及待推送的历史。真实交易所凭证、Webhook Secret、Admin Token、主密钥、SSH 私钥、本地配置、数据库和含凭证的日志不得纳入 Git、Actions 日志或构建产物。
