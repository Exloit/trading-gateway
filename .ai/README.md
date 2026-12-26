# 开发记忆

从根目录 AGENTS.md 开始。REQUIREMENTS 保存用户原始规范，CURRENT_STATE 记录已实现功能，ROADMAP 记录后续阶段。decisions 和 sessions 追加记录决策来源及验证过程。testing 记录实际结果。

- [ADR 0006：Webhook 共享密钥与 URL 路由](decisions/0006-webhook-secret-scopes.md)：密钥按用途及实盘／测试环境隔离，策略或频道按 URL ID 路由。
- [ADR 0007：管理台复制策略 Secret](decisions/0007-console-copy-strategy-secret.md)：仅管理台显式解密复制，旧策略只补录已验证的原值。
