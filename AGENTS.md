# TradingGateway 开发指南

TradingGateway 是个人用 TradingView 告警执行网关，采用 Go、SQLite 和官方 CCXT Go SDK。保持模块化单体，无前端、独立策略引擎或独立风控引擎。

开始开发前阅读 .ai 中的 PROJECT_CONTEXT、REQUIREMENTS、ARCHITECTURE、CURRENT_STATE、SECURITY_RULES，以及相关 ADR 和会话记录。检查 Git 状态及现有实现。

安全约束以 .ai/SECURITY_RULES.md 为准。变更用户已确定的架构决策需取得用户确认并另写 ADR。依照需求第 12 节运行格式化，并把编译、测试、静态检查和验证全部交由 GitHub Actions 执行。本地只编辑源码、提交、下载产物和读取 CI 结果。完成后更新 CURRENT_STATE、CHANGELOG、ROADMAP、KNOWN_ISSUES 及 TEST_HISTORY，新增会话记录。

本仓库为公开仓库。提交前检查暂存区及待推送的历史。真实交易所凭证、Webhook Secret、Admin Token、主密钥、SSH 私钥、本地配置、数据库和含凭证的日志不得纳入 Git、Actions 日志或构建产物。
