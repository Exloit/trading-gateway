# 2026-12-26 ｜ 修复现货钱包签名器内存留存

定位：CCXT Go v4.5.95 每次构造 Exchange 就启动两个 owner goroutine。原钱包轮询为每次签名新建 Exchange，即使不加载市场也会留存。发布版读写隔离测试用同一钱包夹具执行 5、50、150 次查询，强制 GC 后保留约 3.6、36.2、107.6 MiB；25 次查询的执行跟踪确认有 50 个 owner 一直等待。该实验没有使用生产凭证或交易网络。

修复：Binance 实盘/PM、Binance Demo、Bybit 实盘、Bybit Testnet 四类签名端点各使用一个延迟初始化的只读签名器。签名时在互斥区绑定当前请求凭证，退出（包括 panic）即解除绑定，HTTP 请求在锁外发送。保留 SDK 签名、HTTPS 主机/路径检查、禁止代理及重定向、现有超时和 Bybit Classic 验证。不与交易执行或持仓同步共享 Exchange。没有修改 OKX、生产配置或账户状态。

验证：新增 155 次夹具轮询检查 GC 后的堆与协程数，验证并发钱包凭证隔离与签名 panic 后的清理。`gofmt` 和 `git diff --check` 已通过。按仓库规范，修复版的 Go 测试待 GitHub Actions 构建产物后执行；未部署。
