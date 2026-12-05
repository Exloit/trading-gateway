"use strict";

const content = document.querySelector("#content");
const feedback = document.querySelector("#feedback");
const titles = {overview: "概览", strategies: "策略与路由", accounts: "交易账户", signals: "信号与订单", notifications: "通知"};
const labels = {
  live: "实盘", demo: "模拟盘", testnet: "测试网", simulation: "本地模拟", unknown: "未识别",
  spot: "现货", usdt_perpetual: "USDT 永续", pending: "待处理", processing: "处理中",
  reconciling: "订单核对中", completed: "任务完成", expired: "已过期", failed: "失败",
  rejected: "已拒绝", submitting: "提交中", submitted: "交易所已受理",
  partially_filled: "部分成交", filled: "已成交", cancelled: "已撤单", canceled: "已撤单",
  sent: "飞书已确认", open: "挂单中"
};

function node(tag, text, className) {
  const element = document.createElement(tag);
  if (text !== undefined) element.textContent = text;
  if (className) element.className = className;
  return element;
}

function message(text = "", error = false) {
  feedback.textContent = text;
  feedback.classList.toggle("error", error);
}

async function api(path, body, method = "GET") {
  const headers = {"X-Gateway-Console": "1"};
  if (body !== undefined) headers["Content-Type"] = "application/json";
  const reply = await fetch(path, {method, headers, body: JSON.stringify(body)});
  const data = await reply.json();
  if (!reply.ok) throw new Error(data.code || ("HTTP " + reply.status));
  return data;
}

async function all(path) {
  const items = [];
  let after = 0;
  for (;;) {
    const page = (await api(path + "?limit=100&after=" + after)).items;
    items.push(...page);
    if (page.length < 100) return items;
    after = page.at(-1).cursor;
  }
}

function button(title, action, primary = false) {
  const element = node("button", title, primary ? "primary" : "");
  element.type = "button";
  element.onclick = async () => {
    element.disabled = true;
    try { await action(); } catch (error) { message(error.message, true); }
    finally { element.disabled = false; }
  };
  return element;
}

function table(parent, headings, records, empty = "暂无记录") {
  if (!records.length) {
    parent.append(node("p", empty, "panel"));
    return;
  }
  const container = node("div", undefined, "table");
  const element = node("table");
  const header = element.createTHead().insertRow();
  for (const column of headings) {
    const cell = node("th", column);
    cell.scope = "col";
    header.append(cell);
  }
  const body = element.createTBody();
  for (const record of records) {
    const row = body.insertRow();
    for (const value of record) {
      const cell = row.insertCell();
      if (value instanceof Node) cell.append(value);
      else cell.textContent = value ?? "—";
    }
  }
  container.append(element);
  parent.append(container);
}

function field(form, title, input) {
  const wrap = node("label", title);
  wrap.append(input);
  form.append(wrap);
  return input;
}

function input(type = "text", value = "") {
  const element = node("input");
  element.type = type;
  element.value = value;
  return element;
}

function select(items, value) {
  const element = node("select");
  for (const [key, text] of items) element.add(new Option(text, key));
  if (value !== undefined) element.value = value;
  return element;
}

const label = value => labels[value] ?? value;
const time = value => value ? new Date(value).toLocaleString() : "—";

async function overview(parent) {
  const result = await api("/console-api/overview");
  parent.append(node("p", result.paused ? "网关正常 · 交易提交已暂停" : "网关正常 · 交易提交未暂停", "panel"));
  parent.append(node("h2", "待处理任务与最近 24 小时失败"));
  table(parent, ["环境", "状态", "任务数"], Object.entries(result.tasks).flatMap(([environment, statuses]) =>
    Object.entries(statuses).map(([status, count]) => [label(environment), label(status), count])), "当前没有待处理任务或近期失败");
}

async function accounts(parent) {
  const [items, routes] = await Promise.all([all("/api/v1/accounts"), all("/api/v1/strategies")]);
  table(parent, ["账户", "交易所", "环境", "状态", "关联策略"], items.map(account => [
    account.name + " (" + account.id + ")", account.exchange, label(account.environment),
    account.enabled ? "启用" : "停用", routes.filter(route =>
      route.bindings.some(binding => binding.Account === account.id)).map(route => route.id).join("、") || "—"
  ]));
}

function webhookPath(id, notify = false) {
  return "/api/v1/" + (notify ? "notify/" : "webhook/") + encodeURIComponent(id);
}

function baseURL(parent) {
  const form = node("div", undefined, "panel");
  const value = input("url", sessionStorage.getItem("webhook-origin") || "");
  value.placeholder = "https://你的网关域名";
  value.onchange = () => sessionStorage.setItem("webhook-origin", value.value);
  field(form, "公网 Webhook 域名", value);
  parent.append(form);
  return () => {
    let url;
    try { url = new URL(value.value); } catch { throw new Error("请输入完整的 HTTPS 网关域名"); }
    if (url.protocol !== "https:" || url.username || url.password || url.pathname !== "/" || url.search || url.hash) {
      throw new Error("请输入完整的 HTTPS 网关域名");
    }
    return url.origin;
  };
}

async function copy(text) {
  await navigator.clipboard.writeText(text);
  message("已复制");
}

async function strategies(parent) {
  const [routes, items] = await Promise.all([all("/api/v1/strategies"), all("/api/v1/accounts")]);
  const origin = baseURL(parent);
  const editor = node("div");
  const actions = node("div", undefined, "actions");
  actions.append(button("新建策略", () => editStrategy(editor, items), true),
    button("复制 TradingView 告警消息", () => copy("{{strategy.order.alert_message}}")));
  parent.append(actions, editor, node("h2", "策略列表"));
  table(parent, ["策略 ID", "账户", "市场", "状态", "操作"], routes.map(route => {
    const controls = node("div", undefined, "actions");
    controls.append(button("复制 Webhook URL", () => copy(origin() + webhookPath(route.id))),
      button("编辑", () => editStrategy(editor, items, route)));
    return [route.id, route.bindings.map(binding => binding.Account).join("、"),
      route.bindings.map(binding => label(binding.Market)).join("、"), route.enabled ? "启用" : "停用", controls];
  }));
  parent.append(node("p", "新策略需要在 HTTPS 入口放行对应路径，才能接收公网 TradingView 告警。"));
}

function editStrategy(parent, accounts, route) {
  parent.replaceChildren();
  if (route && route.bindings.length !== 1) {
    parent.append(node("p", "此策略包含多个历史绑定，请通过管理 API 编辑，以保留全部绑定。", "panel"));
    return;
  }
  const previous = route?.bindings[0];
  const form = node("form", undefined, "panel");
  const id = field(form, "策略 ID", input("text", route?.id || ""));
  id.required = true;
  id.pattern = "[A-Za-z0-9_.\\-]{1,128}";
  id.readOnly = Boolean(route);
  const defaultAccount = accounts.find(account => account.enabled && account.exchange === "bybit");
  const options = accounts.map(account => [account.id, account.name + " · " + label(account.environment)]);
  if (previous && !options.some(([key]) => key === previous.Account)) options.push([previous.Account, previous.Account]);
  const account = field(form, "交易账户", select([["", "选择账户"], ...options], previous?.Account || defaultAccount?.id || ""));
  account.required = true;
  const market = field(form, "市场", select([["usdt_perpetual", "USDT 永续"], ["spot", "现货"]], previous?.Market));
  const mode = field(form, "数量模式", select([
    ["signal_quantity", "使用告警数量"], ["balance_percent", "余额百分比"], ["fixed_quantity", "固定数量"],
    ["fixed_notional", "固定名义金额"], ["fixed_margin", "固定保证金"], ["target_position", "目标仓位"]
  ], previous?.quantity_mode || "balance_percent"));
  const amount = field(form, "数量值", input("text", previous?.quantity_value || (route ? "" : "100")));
  const enabled = field(form, "启用", input("checkbox"));
  enabled.checked = route?.enabled ?? false;
  const secret = field(form, route ? "新 Secret（可留空）" : "Webhook Secret", input("password"));
  secret.minLength = 32;
  secret.maxLength = 1024;
  secret.required = !route;
  secret.autocomplete = "new-password";
  if (!route) secret.value = Array.from(crypto.getRandomValues(new Uint8Array(24)), byte => byte.toString(16).padStart(2, "0")).join("");
  form.append(button("复制 Secret", () => {
    if (!secret.value) throw new Error("请输入新 Secret");
    return copy(secret.value);
  }));
  const submit = node("button", "保存策略", "primary");
  submit.type = "submit";
  form.append(submit);
  mode.onchange = () => {
    amount.disabled = mode.value === "signal_quantity";
    amount.required = !amount.disabled;
  };
  if (route && !previous.quantity_mode) mode.value = "signal_quantity";
  mode.onchange();
  form.onsubmit = async event => {
    event.preventDefault();
    const selected = accounts.find(item => item.id === account.value);
    if (enabled.checked && !selected?.enabled) {
      message("请先选择已启用的账户", true);
      return;
    }
    if (enabled.checked && selected?.environment === "live" && !confirm("保存并启用实盘策略？")) return;
    const binding = {...previous, ID: previous?.ID || "primary", Account: account.value, Market: market.value,
      quantity_mode: mode.value, quantity_value: amount.disabled ? "" : amount.value};
    if (!previous && selected?.exchange === "bybit" && market.value === "usdt_perpetual") binding.auto_bybit_symbol = true;
    if (selected?.exchange !== "bybit") delete binding.auto_bybit_symbol;
    if (market.value === "spot") {
      delete binding.auto_bybit_symbol;
      delete binding.margin_budget_only;
      delete binding.margin_mode;
      delete binding.leverage;
    }
    submit.disabled = true;
    try {
      await api("/api/v1/strategies" + (route ? "/" + encodeURIComponent(route.id) : ""),
        {id: id.value, secret: secret.value, enabled: enabled.checked, bindings: [binding]}, route ? "PUT" : "POST");
      const saved = secret.value;
      await render();
      if (saved) {
        const box = node("div", undefined, "panel");
        box.append(node("p", "请现在保存此 Secret，离开页面后无法再次查看。"), button("复制已保存的 Secret", () => copy(saved)));
        content.prepend(box);
      }
      message("策略已保存");
    } catch (error) { message(error.message, true); }
    finally { submit.disabled = false; }
  };
  parent.append(form);
}

async function signals(parent, notify) {
  if (notify) {
    const {channels} = await api("/console-api/overview");
    const origin = baseURL(parent);
    table(parent, ["通知通道", "Webhook"], channels.map(channel => [
      channel, button("复制入口 URL", () => copy(origin() + webhookPath(channel, true)))
    ]), "当前没有配置通知通道");
  }
  const form = node("form", undefined, "panel");
  const strategy = field(form, notify ? "通道 ID" : "策略 ID", input());
  const symbol = field(form, "交易对", input());
  const since = field(form, "开始时间", input("datetime-local"));
  const filter = node("button", "查询", "primary");
  form.append(filter);
  const results = node("div");
  const detail = node("div");
  parent.append(form, results, detail);
  let query = new URLSearchParams();
  async function load(before = "") {
    const params = new URLSearchParams(query);
    if (before) params.set("before", before);
    const {items} = await api("/console-api/signals?" + params);
    results.replaceChildren();
    detail.replaceChildren();
    table(results, ["收到时间", notify ? "通道" : "策略", "交易对", notify ? "标题" : "动作", "信号 ID", "操作"],
      items.map(item => [time(item.received_at_ms), notify ? item.strategy_id.slice(7) : item.strategy_id,
        item.payload.symbol, notify ? item.payload.title : item.payload.action, item.signal_id,
        button("查看详情", () => trace(detail, item.id))]));
    if (items.length === 50) results.append(button("更早记录", () => load(items.at(-1).id)));
    if (before) results.append(button("回到最新", () => load()));
  }
  function apply() {
    query = new URLSearchParams({kind: notify ? "notify" : "trade"});
    if (strategy.value.trim()) query.set("strategy", (notify ? "notify:" : "") + strategy.value.trim());
    if (symbol.value.trim()) query.set("symbol", symbol.value.trim());
    if (since.value) query.set("since", new Date(since.value).getTime());
    return load();
  }
  form.onsubmit = async event => {
    event.preventDefault();
    filter.disabled = true;
    try { await apply(); } catch (error) { message(error.message, true); }
    finally { filter.disabled = false; }
  };
  await apply();
}

async function trace(parent, id) {
  const result = await api("/console-api/signals/" + id);
  const panel = node("article", undefined, "panel");
  panel.append(node("h2", "信号 " + result.signal_id),
    node("p", "网关已接收 · " + time(result.received_at_ms)),
    button("刷新状态", () => trace(parent, id)));
  if (!result.strategy_id.startsWith("notify:")) {
    table(panel, ["任务", "账户", "环境", "任务状态", "订单状态", "订单 ID", "成交量", "均价", "错误"],
      result.tasks.map(task => [
        task.parent_task_id ? task.id + "（续 " + task.parent_task_id + "）" : task.id,
        task.account_id, label(task.environment), label(task.status), label(task.order_status),
        task.order_id || task.client_order_id, task.filled_quantity, task.average_price, task.error_code || "—"
      ]), "暂无下单任务");
  }
  const receipt = result.notification;
  panel.append(node("p", receipt ? "飞书 · " + label(receipt.status) + " · 尝试 " + receipt.attempts + " 次" +
    (receipt.sent_at_ms ? " · " + time(receipt.sent_at_ms) : "") : "无飞书发送记录"));
  const payload = node("details");
  payload.append(node("summary", "查看信号内容"), node("pre", JSON.stringify(result.payload, null, 2)));
  panel.append(payload);
  parent.replaceChildren(panel);
  panel.scrollIntoView({block: "nearest"});
}

async function render() {
  const hash = location.hash.slice(1);
  const page = Object.hasOwn(titles, hash) ? hash : "overview";
  document.querySelector("#heading").textContent = titles[page];
  for (const link of document.querySelectorAll("nav a")) {
    if (link.hash === "#" + page) link.setAttribute("aria-current", "page");
    else link.removeAttribute("aria-current");
  }
  message();
  const parent = node("div");
  content.replaceChildren(parent);
  const pages = {overview, accounts, strategies, signals, notifications: target => signals(target, true)};
  try { await pages[page](parent); }
  catch (error) { if (parent.isConnected) message(error.message, true); }
}

window.addEventListener("hashchange", render);
render();
