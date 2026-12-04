# 快速开始

1. 从 GitHub Actions 下载 `gateway-binaries`，解开 ZIP 后用 `sha256sum -c gateway-binaries.tar.gz.sha256` 校验，再解开 tar.gz。选择与你的平台匹配的二进制。 [构建产物](https://github.com/Exloit/trading-gateway/actions)
2. 复制 `config.example.yaml` 为本地 `config.yaml`。样例策略 `btc-spot` 连接到本地现货模拟账户。
3. 在同一终端生成本地秘密并启动。安装目录按实际位置填写。

```sh
export TG_BTC_WEBHOOK_SECRET="$(openssl rand -hex 32)"
export TG_ADMIN_TOKEN="$(openssl rand -hex 32)"
./trading-gateway-linux-amd64
```

默认地址为 `127.0.0.1:8080`。使用另一终端测试时，需要注入相同的策略 Secret。可先在当前 shell 后台启动进程，再用下面的命令发送一条模拟现货买入信号。

```sh
curl -fsS http://127.0.0.1:8080/health
printf '{"secret":"%s","signal_id":"local-%s","action":"buy","symbol":"BTC/USDT","order_type":"market","quantity":"0.001","timestamp":"%s"}' \
  "$TG_BTC_WEBHOOK_SECRET" "$(openssl rand -hex 12)" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" |
  curl -fsS -H 'Content-Type: application/json' --data-binary @- \
    http://127.0.0.1:8080/api/v1/webhook/btc-spot
```

收到 HTTP `202` 后，使用管理接口 `GET /api/v1/orders` 查看本地模拟成交。接入交易所测试环境后，使用 `GET /api/v1/testnet-orders` 并在交易所另行确认订单结果。 [管理接口](Operations.md)
