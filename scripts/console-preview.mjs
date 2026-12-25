// Local UI preview only. No gateway, database, credentials, or exchange connections.
import {readFileSync} from "node:fs";
import {createServer} from "node:http";

const args = process.argv.slice(2);
const flags = new Set(args);
const supported = new Set(["--paused", "--empty", "--login", "--local"]);
if (args.some(arg => !supported.has(arg))) {
  console.error("Usage: node scripts/console-preview.mjs [--paused] [--empty] [--login | --local]");
  process.exit(1);
}

const port = 4173;
const address = `127.0.0.1:${port}`;
const staticFiles = new Map([
  ["/", ["index.html", "text/html"]], ["/console.css", ["console.css", "text/css"]],
  ["/console.js", ["console.js", "application/javascript"]]
].map(([path, [file, type]]) => {
  const source = readFileSync(new URL("../internal/api/console/" + file, import.meta.url), "utf8");
  return [path, [path === "/" ? source.replace("<body ", "<body data-preview ") : source, type]];
}));

const now = Date.now();
const received = now - 6 * 60_000;
const trade = {id: 12, strategy_id: "demo-breakout", signal_id: "sample-btc-012", received_at_ms: received,
  payload: {symbol: "BTC/USDT", action: "open_long"}};
const notice = {id: 11, strategy_id: "notify:demo-alerts", signal_id: "sample-eth-011", received_at_ms: received - 60_000,
  payload: {symbol: "ETH/USDT", title: "示例价格告警"}};
const recovery = {id: "demo-request", revision: "sample", strategy: trade.strategy_id, account: "sample-bybit",
  symbol: "ETH/USDT", action: "open_short", quantity_percent: "20", order_type: "market"};
const rejected = {request_id: recovery.id, status: 503, strategy_id: recovery.strategy, symbol: recovery.symbol,
  action: recovery.action, order_type: "market", quantity_percent: "20", trigger_price: "3450.25",
  signal_id: "sample-eth-010", received_at_ms: received - 120_000, recovery};
const receipt = {status: "sent", attempts: 1, sent_at_ms: received + 1000};
const list = items => ({items: flags.has("--empty") ? [] : items});
const local = flags.has("--local");

createServer((req, res) => {
  const send = (data, status = 200) => {
    res.writeHead(status, {"Content-Type": "application/json; charset=utf-8"});
    res.end(JSON.stringify(data));
  };
  res.setHeader("Cache-Control", "no-store");
  res.setHeader("Content-Security-Policy", "default-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'");
  if (req.headers.host !== address || (req.headers.origin && req.headers.origin !== `http://${address}`)) {
    return send({code: "forbidden"}, 403);
  }
  const {pathname, searchParams} = new URL(req.url, `http://${address}`);
  const file = staticFiles.get(pathname);
  if (req.method === "GET" && file) {
    res.writeHead(200, {"Content-Type": file[1] + "; charset=utf-8"});
    return res.end(file[0]);
  }
  if (req.headers["x-gateway-console"] !== "1") return send({code: "forbidden"}, 403);
  const cookie = req.headers.cookie?.split(/;\s*/).find(value => value.startsWith("console_preview="));
  const loggedIn = local || (cookie ? cookie === "console_preview=in" : !flags.has("--login"));
  const session = {username: "demo-operator", csrf: "preview-only"};
  if (req.method === "POST" && !local) {
    if (pathname === "/console-api/login") {
      // Ignore the request body entirely. This is not real authentication.
      req.resume();
      res.setHeader("Set-Cookie", "console_preview=in; Path=/; HttpOnly; SameSite=Strict");
      return send(session);
    }
    if (pathname === "/console-api/logout" && loggedIn && req.headers["x-csrf-token"] === session.csrf) {
      res.setHeader("Set-Cookie", "console_preview=out; Path=/; HttpOnly; SameSite=Strict");
      return res.writeHead(204).end();
    }
  }
  if (req.method !== "GET") return send({code: "本地预览为只读，不会保存配置或下单"}, 405);
  if (pathname === "/console-api/mode") return send({login_required: !local, order_recovery: !local});
  if (!loggedIn) return send({code: "login_required"}, 401);
  const matches = ({strategy_id, symbol, received_at_ms}) =>
    (!searchParams.get("strategy") || strategy_id === searchParams.get("strategy")) &&
    (!searchParams.get("symbol") || symbol === searchParams.get("symbol").toUpperCase()) &&
    received_at_ms >= Number(searchParams.get("since") || 0);
  switch (pathname) {
    case "/console-api/session": return send(session);
    case "/console-api/overview": return send({status: "ok", paused: flags.has("--paused"),
      tasks: flags.has("--empty") ? {} : {demo: {pending: 3, processing: 2}, testnet: {reconciling: 1, failed: 1}},
      channels: flags.has("--empty") ? [] : ["demo-alerts"]});
    case "/api/v1/accounts": return send(list([
      {id: "sample-bybit", name: "Bybit 示例账户", exchange: "bybit", environment: "testnet", enabled: true},
      {id: "sample-binance", name: "Binance 示例账户", exchange: "binance", environment: "demo", enabled: true},
      {id: "sample-binance-pm", name: "Binance PM 示例账户", exchange: "binance", environment: "live", portfolio_margin: true, enabled: false}
    ]));
    case "/console-api/local-accounts": return send(list([
      {id: "sample-local", name: "本地模拟账户", exchange: "local", environment: "simulation", enabled: true}
    ]));
    case "/api/v1/strategies": return send(list([{id: trade.strategy_id, enabled: true, bindings: [
      {ID: "primary", Account: "sample-bybit", Market: "usdt_perpetual", quantity_mode: "fixed_base", quantity_value: "0.01",
        symbols: {"BTC/USDT": "BTC/USDT:USDT"}, max_order_notional: "1000", max_position: "0.02", leverage: 3}
    ]}]));
    case "/console-api/exchange-positions": return send({
      accounts: list([
        {exchange: "bybit", account_id: "sample-bybit", environment: "testnet", status: "ready", updated_at_ms: received,
          positions: [{symbol: "BTC/USDT:USDT", side: "long", quantity: "0.0125", entry_price: "65420.50",
            mark_price: "65801.20", unrealized_pnl: "4.75875000", leverage: "3", margin_mode: "cross"}]},
        {exchange: "binance", account_id: "sample-binance", environment: "demo", status: "stale", updated_at_ms: received - 3_600_000, positions: []},
        {exchange: "okx", account_id: "sample-okx", environment: "live", read_only: true, status: "ready", updated_at_ms: received,
          positions: [{symbol: "ETH/USDT:USDT", side: "short", quantity: "0.12", entry_price: "3812.9", mark_price: "3781.2", margin_mode: "cross"}]}
      ]).items,
      spot_accounts: list([
        {exchange: "bybit", account_id: "sample-bybit", environment: "testnet", status: "ready", updated_at_ms: received + 30_000,
          assets: [{asset: "USDT", total: "750", estimated_value_usdt: "750"},
            {asset: "BTC", total: "0.015", estimated_value_usdt: "987.018"},
            {asset: "XRP", total: "0.2", estimated_value_usdt: "0.11"},
            {asset: "DUST", total: "0.01", estimated_value_usdt: "0.999999999999999999"},
            {asset: "ATONE", total: "2", estimated_value_usdt: "1"},
            {asset: "UNPRICED", total: "0.00001"}]},
        {exchange: "binance", account_id: "sample-binance", environment: "demo", status: "ready", updated_at_ms: received,
          shared_with_account_id: "sample-binance-spot", assets: []},
        {exchange: "binance", account_id: "sample-binance-spot", environment: "demo", status: "ready", updated_at_ms: received,
          assets: [{asset: "BNB", total: "0.25", available: "0", estimated_value_usdt: "152.75"}]},
        {exchange: "okx", account_id: "sample-okx", environment: "live", read_only: true, status: "stale", updated_at_ms: received - 60_000,
          assets: [{asset: "OKB", total: "2.75", available: "2.75", estimated_value_usdt: "117.7"}]},
        {exchange: "okx", account_id: "sample-okx-demo", environment: "testnet", status: "ready", updated_at_ms: received, assets: []}
      ]).items
    });
    case "/console-api/signals": {
      const entry = searchParams.get("kind") === "notify" ? notice : trade;
      return send(list(!searchParams.has("before") && matches({...entry, symbol: entry.payload.symbol}) ? [entry] : []));
    }
    case "/console-api/order-recovery": return send(list(!local && matches(rejected) ? [rejected] : []));
    case "/console-api/order-recovery/demo-request": return send({original_payload: JSON.stringify({symbol: rejected.symbol, action: rejected.action}, null, 2)});
    case "/console-api/signals/11": return send({...notice, notification: receipt, tasks: []});
    case "/console-api/signals/12": return send({...trade, notification: receipt, tasks: [
      {id: 1, account_id: "sample-bybit", environment: "testnet", status: "completed", order_status: "filled",
        order_id: "demo-order-01", filled_quantity: "0.01250000", average_price: "65420.50"}
    ]});
    case "/console-api/users": return send({items: [{username: "demo-operator", enabled: true}]});
    case "/console-api/audit": return send(list([{created_at: new Date(now).toISOString(),
      actor: "demo-operator", operation: "strategy_create", target: trade.strategy_id, result: "success"}]));
    default: return send({code: "not_found"}, 404);
  }
}).listen(port, "127.0.0.1", () => {
  console.log(`本地界面预览：http://${address}/ （模拟数据，不连接交易所；不要输入真实凭证）`);
});
