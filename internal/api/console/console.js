"use strict";

const content = document.querySelector("#content");
const feedback = document.querySelector("#feedback");
let session = null;
let requiresLogin = false;
let orderRecovery = false;
const nav = document.querySelector("nav");
const logout = document.querySelector("#logout");
const titles = {overview: "概览", strategies: "策略与路由", accounts: "交易账户", positions: "交易所持仓",
  signals: "信号与订单", notifications: "通知", administration: "管理员与审计"};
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
  if (session && method !== "GET") headers["X-CSRF-Token"] = session.csrf;
  if (body !== undefined) headers["Content-Type"] = "application/json";
  const reply = await fetch(path, {method, headers, body: JSON.stringify(body)});
  if (reply.status === 204) return null;
  const data = await reply.json();
  if (reply.status === 401 && data.code === "login_required" && path !== "/console-api/session") {
    session = null;
    renderLogin("会话已失效，请重新登录");
  }
  if (!reply.ok) throw new Error({
    invalid_credentials: "用户名或密码有误",
    login_rate_limited: "尝试次数过多，请稍后重试",
    login_busy: "登录繁忙，请稍后重试",
    strategy_account_disabled: "绑定的交易账户已停用，请先启用账户，或将策略保存为停用",
    account_has_active_tasks: "账户还有正在执行或核对的订单任务，请稍后重试",
    account_worker_not_configured: "这个实盘账户尚未配置交易执行进程",
    account_not_found: "交易账户不存在",
    invalid_recovery_order: "请选择有效的订单类型。限价单需要填写正数价格，反转信号仅支持市价。",
    recovery_changed: "信号或策略状态已变化，请刷新页面后查看",
    recovery_rejected: "补单未入队，请刷新并查看最新状态",
    invalid_password: "密码须为 12–72 字节",
    admin_change_rejected: "无法执行该操作，系统须保留至少一个启用的管理员"
  }[data.code] || data.code || ("HTTP " + reply.status));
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

async function accountsList() {
  const [remote, local] = await Promise.all([all("/api/v1/accounts"), all("/console-api/local-accounts")]);
  return [...remote, ...local];
}

async function accounts(parent) {
  const [items, routes] = await Promise.all([accountsList(), all("/api/v1/strategies")]);
  table(parent, ["账户", "交易所", "环境", "状态", "关联策略", "操作"], items.map(account => {
    const linked = routes.filter(route => route.bindings.some(binding => binding.Account === account.id));
    const control = account.environment === "simulation" ? "—" :
      button(account.enabled ? "停用账户" : "启用账户", async () => {
        const question = account.enabled
          ? "停用这个交易账户？关联策略会保留，账户停用期间不会领取新的交易任务。"
          : "启用这个交易账户？已启用的关联策略可继续交易，尚在有效期内的任务也可能被执行。";
        if (!confirm(question)) return;
        await api("/api/v1/accounts/" + encodeURIComponent(account.id) + "/status",
          {enabled: !account.enabled}, "PATCH");
        await render();
        message(account.enabled ? "交易账户已停用" : "交易账户已启用");
      });
    return [account.name + " (" + account.id + ")", account.exchange, label(account.environment),
      account.enabled ? "启用" : "停用", linked.map(route => route.id).join("、") || "—", control];
  }));
}

async function positions(parent) {
  const accountGroups = node("div");
  const actions = node("div", undefined, "actions");
  actions.append(button("刷新持仓列表", load));
  parent.append(actions, accountGroups);
  await load();

  async function load() {
    const {accounts} = await api("/console-api/exchange-positions");
    const groups = document.createDocumentFragment();
    if (!accounts?.length) {
      groups.append(node("p", "当前没有配置永续合约账户", "panel"));
    }
    const statusLabels = {syncing: "同步中", ready: "已同步", stale: "同步失败", disabled: "已停用"};
    const exchanges = {bybit: "Bybit", binance: "Binance"};
    const directions = {long: "多仓", short: "空仓"};
    const marginModes = {cross: "全仓", isolated: "逐仓", portfolio: "组合保证金"};
    for (const account of accounts ?? []) {
      const group = node("section");
      const exchange = exchanges[account.exchange] ?? account.exchange;
      const status = statusLabels[account.status] ?? "状态未知";
      group.append(node("h2", [exchange, account.account_id, label(account.environment)].join(" · ")));
      group.append(node("p", account.updated_at_ms
        ? status + " · 最近一次更新 " + time(account.updated_at_ms)
        : status + " · 尚无持仓快照"));
      const empty = account.status === "ready" ? "当前无持仓" : "暂时无法确认当前持仓";
      table(group, ["合约", "方向", "数量（基础币）", "开仓均价", "最近标记价", "最近未实现盈亏（USDT）", "杠杆", "保证金模式"],
        (account.positions ?? []).map(position => [
          position.symbol, directions[position.side] ?? position.side, position.quantity,
          position.entry_price || null, position.mark_price || null, position.unrealized_pnl || null,
          position.leverage ? position.leverage + "×" : null,
          (marginModes[position.margin_mode] ?? position.margin_mode) || null
        ]), empty);
      groups.append(group);
    }
    accountGroups.replaceChildren(groups);
  }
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
  const [routes, items] = await Promise.all([all("/api/v1/strategies"), accountsList()]);
  const origin = baseURL(parent);
  const editor = node("div");
  const actions = node("div", undefined, "actions");
  actions.append(button("新建策略", () => editStrategy(editor, items), true),
    button("复制 TradingView 告警消息", () => copy("{{strategy.order.alert_message}}")));
  parent.append(actions, editor, node("h2", "策略列表"));
  const inactiveAccounts = new Set(items.filter(account => !account.enabled).map(account => account.id));
  table(parent, ["策略 ID", "账户", "市场", "状态", "操作"], routes.map(route => {
    const controls = node("div", undefined, "actions");
    controls.append(button("复制 Webhook URL", () => copy(origin() + webhookPath(route.id))),
      button("编辑", () => editStrategy(editor, items, route)));
    const hasInactiveAccount = route.bindings.some(binding => inactiveAccounts.has(binding.Account));
    let status = route.enabled ? "启用" : "停用";
    if (hasInactiveAccount) status += " · 关联账户已停用";
    return [route.id, route.bindings.map(binding => binding.Account).join("、"),
      route.bindings.map(binding => label(binding.Market)).join("、"), status, controls];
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
  const options = accounts.map(account => [account.id, account.name + " · " + label(account.environment) + (account.enabled ? "" : " · 已停用")]);
  if (previous && !options.some(([key]) => key === previous.Account)) options.push([previous.Account, previous.Account]);
  const account = field(form, "交易账户", select([["", "选择账户"], ...options], previous?.Account || defaultAccount?.id || ""));
  account.required = true;
  const accountHint = node("p");
  accountHint.setAttribute("role", "status");
  form.append(accountHint);
  const market = field(form, "市场", select([["usdt_perpetual", "USDT 永续"], ["spot", "现货"]], previous?.Market));
  const mode = field(form, "数量模式", select([
    ["signal_quantity", "使用告警数量"], ["balance_percent", "余额百分比"], ["fixed_base", "固定数量"],
    ["fixed_notional", "固定名义金额"], ["fixed_margin", "固定保证金"], ["target_position", "目标仓位"]
  ], previous?.quantity_mode || "balance_percent"));
  const amount = field(form, "数量值", input("text", previous?.quantity_value || (route ? "" : "100")));
  const automatic = field(form, "自动识别 Bybit 交易对", input("checkbox"));
  automatic.checked = previous?.auto_bybit_symbol ?? true;
  const mappings = field(form, "交易对映射（每行一个，信号=交易所）", node("textarea"));
  mappings.value = Object.entries(previous?.symbols || {}).map(([source, target]) => source + "=" + target).join("\n");
  const budget = field(form, "仅使用保证金预算", input("checkbox"));
  budget.checked = previous?.margin_budget_only ?? true;
  const maxOrder = field(form, "单笔名义金额上限（USDT）", input("text", previous?.max_order_notional || ""));
  const maxPosition = field(form, "仓位上限（基础币）", input("text", previous?.max_position || ""));
  const leverage = field(form, "交易所当前杠杆", input("number", previous?.leverage || "1"));
  leverage.min = "1";
  leverage.max = "125";
  const margin = field(form, "保证金模式", select([["cross", "全仓"], ["isolated", "逐仓"]], previous?.margin_mode || "cross"));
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
  function refreshFields() {
    const selected = accounts.find(item => item.id === account.value);
    accountHint.textContent = selected && !selected.enabled ? "账户已停用，可保存停用的策略。" : "";
    accountHint.hidden = !accountHint.textContent;
    const remote = Boolean(selected && selected.environment !== "simulation");
    const perpetual = market.value === "usdt_perpetual";
    const bybitLive = remote && perpetual && selected.exchange === "bybit" && selected.environment === "live";
    automatic.disabled = budget.disabled = !bybitLive;
    const explicit = remote && !(bybitLive && automatic.checked);
    const limits = remote && !(bybitLive && budget.checked);
    mappings.disabled = !explicit;
    mappings.required = explicit && enabled.checked;
    maxOrder.disabled = !remote;
    maxOrder.required = limits && enabled.checked;
    maxPosition.disabled = !remote || !perpetual;
    maxPosition.required = limits && perpetual && enabled.checked;
    leverage.disabled = margin.disabled = !perpetual;
    leverage.required = perpetual && enabled.checked;
    amount.disabled = mode.value === "signal_quantity";
    amount.required = !amount.disabled;
  }
  for (const control of [mode, account, market, enabled, automatic, budget]) control.onchange = refreshFields;
  if (route && !previous.quantity_mode) mode.value = "signal_quantity";
  refreshFields();
  form.onsubmit = async event => {
    event.preventDefault();
    const selected = accounts.find(item => item.id === account.value);
    if (enabled.checked && !selected?.enabled) {
      message("请先选择已启用的账户", true);
      return;
    }
    if (enabled.checked && selected?.environment === "live" && !confirm("保存并启用实盘策略？")) return;
    const bybitAutomatic = !automatic.disabled && automatic.checked;
    const marginBudgetOnly = !budget.disabled && budget.checked;
    if (enabled.checked && marginBudgetOnly && mode.value !== "balance_percent") {
      message("仅使用保证金预算时，开仓数量模式须为余额百分比", true);
      return;
    }
    const symbols = Object.create(null);
    if (!mappings.disabled) {
      for (const line of mappings.value.split("\n").map(value => value.trim()).filter(Boolean)) {
        const pair = line.split("=").map(value => value.trim());
        if (pair.length !== 2 || !pair[0] || !pair[1] || Object.hasOwn(symbols, pair[0])) {
          message("交易对映射格式有误或存在重复项", true);
          return;
        }
        symbols[pair[0]] = pair[1];
      }
    }
    const binding = {...previous, ID: previous?.ID || "primary", Account: account.value, Market: market.value,
      quantity_mode: mode.value, quantity_value: amount.disabled ? "" : amount.value,
      auto_bybit_symbol: bybitAutomatic, margin_budget_only: marginBudgetOnly, symbols,
      max_order_notional: maxOrder.disabled ? "" : maxOrder.value.trim(),
      max_position: maxPosition.disabled ? "" : maxPosition.value.trim(),
      margin_mode: margin.disabled ? "" : margin.value,
      leverage: leverage.disabled ? 0 : Number(leverage.value)};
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

function recoveryButton(candidate, parent) {
  const capped = candidate.open_budget_cap && Number(candidate.quantity_percent) > candidate.open_budget_cap;
  let sizing = candidate.quantity || (candidate.quantity_percent ? candidate.quantity_percent + "% 可用资金" : "按策略配置");
  if (capped) sizing = "开仓按 " + candidate.open_budget_cap + "% 可用保证金（原信号 " + candidate.quantity_percent + "%）";
  else if (!candidate.quantity_percent && candidate.open_budget_cap) sizing += "，开仓最多 " + candidate.open_budget_cap + "%";
  const details = [candidate.strategy, candidate.account, candidate.symbol, candidate.action, sizing].join(" · ");
  return button("补下单", () => {
    const dialog = node("dialog", undefined, "recovery-dialog");
    dialog.setAttribute("aria-labelledby", "recovery-title");
    const heading = node("h2", "确认补下单");
    heading.id = "recovery-title";
    const form = node("form");
    const reversal = ["reverse_long", "reverse_short"].includes(candidate.action);
    const types = [["market", "市价"]];
    if (!reversal) types.push(["limit", "限价"]);
    const orderType = field(form, "订单类型", select(types, candidate.order_type === "limit" && !reversal ? "limit" : "market"));
    const price = field(form, "限价（USDT）", input("text", candidate.price || ""));
    price.inputMode = "decimal";
    price.pattern = "[0-9]{1,30}([.][0-9]{1,18})?";
    function refreshPrice() {
      const isLimit = orderType.value === "limit";
      price.parentElement.hidden = !isLimit;
      price.disabled = !isLimit;
      price.required = isLimit;
    }
    orderType.onchange = refreshPrice;
    refreshPrice();
    const error = node("p");
    error.setAttribute("role", "alert");
    const submit = node("button", "确认补下单", "primary");
    submit.type = "submit";
    const cancel = button("取消", () => dialog.close());
    form.append(error, cancel, submit);
    form.onsubmit = async event => {
      event.preventDefault();
      if (submit.disabled) return;
      error.textContent = "";
      submit.disabled = cancel.disabled = true;
      try {
        await api("/console-api/order-recovery", {id: candidate.id, revision: candidate.revision,
          order_type: orderType.value, price: price.disabled ? "" : price.value.trim()}, "POST");
        dialog.close();
        await render();
        message("补单已入队，成交状态请在信号与订单查看");
      } catch (failure) {
        error.textContent = failure.message;
      } finally {
        submit.disabled = cancel.disabled = false;
      }
    };
    dialog.addEventListener("cancel", event => { if (submit.disabled) event.preventDefault(); });
    dialog.addEventListener("close", () => dialog.remove(), {once: true});
    dialog.append(heading, node("p", details), node("p", "数量沿用原信号及当前策略规则，由网关在提交时计算。"), form);
    parent.append(dialog);
    dialog.showModal();
  }, true);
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
  let accepted = [];
  let rejected = [];
  async function load(before = "") {
    const params = new URLSearchParams(query);
    if (before) params.set("before", before);
    const [page, failures] = await Promise.all([
      api("/console-api/signals?" + params),
      !notify && orderRecovery && !before ? api("/console-api/order-recovery?" + query) : null
    ]);
    accepted = before && !notify ? accepted.concat(page.items) : page.items;
    if (!before) rejected = failures?.items ?? [];
    results.replaceChildren();
    detail.replaceChildren();
    if (notify) {
      table(results, ["收到时间", "通道", "交易对", "标题", "信号 ID", "操作"],
        accepted.map(item => [time(item.received_at_ms), item.strategy_id.slice(7), item.payload.symbol,
          item.payload.title, item.signal_id, button("查看详情", () => trace(detail, item.id))]));
    } else {
      const normal = accepted.map(item => ({at: item.received_at_ms, cells: [
        time(item.received_at_ms), item.strategy_id, item.payload.symbol, item.payload.action, item.signal_id,
        "已接收", button("查看详情", () => trace(detail, item.id))
      ]}));
      const failed = rejected.map(item => {
        const actions = node("div", undefined, "actions");
        actions.append(button("查看详情", () => rejectedTrace(detail, item)));
        if (item.recovery) actions.append(recoveryButton(item.recovery, parent));
        return {at: item.received_at_ms, cells: [
          time(item.received_at_ms), item.strategy_id, item.symbol, item.action, item.signal_id, "入队前失败", actions
        ]};
      });
      const rows = normal.concat(failed).sort((a,b) => b.at-a.at);
      table(results, ["收到时间", "策略", "交易对", "动作", "信号 ID", "收件状态", "操作"], rows.map(row => row.cells));
    }
    if (page.items.length === 50) results.append(button("更早记录", () => load(page.items.at(-1).id)));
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

function showOriginalPayload(panel, payload) {
  panel.append(node("h3", "TradingView 原始请求"));
  panel.append(payload ? node("pre", payload) :
    node("p", "原始请求日志不可用。"));
}

async function rejectedTrace(parent, item) {
  const result = await api("/console-api/order-recovery/" + encodeURIComponent(item.request_id));
  const panel = node("article", undefined, "panel");
  panel.append(node("h2", "信号 " + item.signal_id),
    node("p", "网关拒绝入队 · HTTP " + item.status + " · " + time(item.received_at_ms)),
    node("p", "没有下单任务。"));
  const quantity = item.quantity || (item.quantity_percent ? item.quantity_percent + "%" : null);
  table(panel, ["字段", "值"], [
    ["请求 ID", item.request_id], ["策略", item.strategy_id], ["交易对", item.symbol],
    ["动作", item.action], ["原订单类型", item.order_type], ["原信号数量", quantity],
    ["原信号触发价", item.trigger_price], ["原限价", item.price], ["信号时间", item.timestamp ? time(item.timestamp) : null]
  ]);
  showOriginalPayload(panel, result.original_payload);
  parent.replaceChildren(panel);
  panel.scrollIntoView({block: "nearest"});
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
  payload.append(node("summary", "查看网关保存的信号内容"), node("pre", JSON.stringify(result.payload, null, 2)));
  panel.append(payload);
  showOriginalPayload(panel, result.original_payload);
  parent.replaceChildren(panel);
  panel.scrollIntoView({block: "nearest"});
}

function renderLogin(reason = "") {
  nav.hidden = true;
  logout.hidden = true;
  document.querySelector("#heading").textContent = "管理员登录";
  message(reason);
  const form = node("form", undefined, "panel");
  const username = field(form, "用户名", input());
  username.autocomplete = "username";
  username.required = true;
  const password = field(form, "密码", input("password"));
  password.autocomplete = "current-password";
  password.required = true;
  const submit = node("button", "登录", "primary");
  form.append(submit);
  form.onsubmit = async event => {
    event.preventDefault();
    submit.disabled = true;
    try {
      session = await api("/console-api/login", {username: username.value, password: password.value}, "POST");
      await render();
    } catch (error) {
      message(error.message, true);
    } finally {
      password.value = "";
      submit.disabled = false;
    }
  };
  content.replaceChildren(form);
}

async function administration(parent) {
  const [users, records] = await Promise.all([api("/console-api/users"), all("/console-api/audit")]);
  const form = node("form", undefined, "panel");
  const username = field(form, "用户名", input());
  username.required = true;
  username.pattern = "[a-z0-9][a-z0-9_.\\-]{0,63}";
  const operation = field(form, "操作", select([["create", "新建管理员"], ["reset", "重置密码"]]));
  const password = field(form, "新密码", input("password"));
  password.autocomplete = "new-password";
  password.required = true;
  password.minLength = 12;
  const submit = node("button", "保存", "primary");
  form.append(submit);

  async function save(body) {
    await api("/console-api/users", body, "POST");
    if (body.username === session?.username && (body.operation === "reset" || body.operation === "disable")) {
      session = null;
      renderLogin("请重新登录");
      return;
    }
    await render();
    message("已保存");
  }

  form.onsubmit = async event => {
    event.preventDefault();
    submit.disabled = true;
    try { await save({username: username.value, password: password.value, operation: operation.value}); }
    catch (error) { message(error.message, true); }
    finally {
      password.value = "";
      submit.disabled = false;
    }
  };
  parent.append(form);
  table(parent, ["管理员", "状态", "操作"], users.items.map(user => {
    const controls = node("div", undefined, "actions");
    controls.append(button("重置密码", () => {
      username.value = user.username;
      operation.value = "reset";
      password.focus();
    }), button(user.enabled ? "停用" : "启用", () => {
      if (user.enabled && !confirm("停用管理员 " + user.username + "？")) return;
      return save({username: user.username, operation: user.enabled ? "disable" : "enable"});
    }));
    return [user.username, user.enabled ? "启用" : "停用", controls];
  }));
  const actions = {admin_create: "新建管理员", admin_reset: "重置密码", admin_enable: "启用管理员",
    admin_disable: "停用管理员", account_enable: "启用交易账户", account_disable: "停用交易账户", strategy_create: "新建策略", strategy_update: "修改策略",
    strategy_update_and_rotate_secret: "修改策略及轮换 Secret"};
  parent.append(node("h2", "最近操作记录"));
  table(parent, ["时间（UTC）", "操作者", "操作", "对象", "结果"], records.reverse().map(record => [
    record.created_at, record.actor, actions[record.operation] || record.operation, record.target,
    record.result === "success" ? "成功" : "拒绝"
  ]));
}

async function render() {
  if (requiresLogin && !session) {
    renderLogin();
    return;
  }
  nav.hidden = false;
  logout.hidden = !requiresLogin;
  document.querySelector("#administration-link").hidden = !requiresLogin;
  const hash = location.hash.slice(1);
  const page = Object.hasOwn(titles, hash) && (hash !== "administration" || requiresLogin) ? hash : "overview";
  document.querySelector("#heading").textContent = titles[page];
  for (const link of document.querySelectorAll("nav a")) {
    if (link.hash === "#" + page) link.setAttribute("aria-current", "page");
    else link.removeAttribute("aria-current");
  }
  message();
  const parent = node("div");
  content.replaceChildren(parent);
  const pages = {overview, accounts, positions, strategies, signals, administration, notifications: target => signals(target, true)};
  try { await pages[page](parent); }
  catch (error) { if (parent.isConnected) message(error.message, true); }
}

nav.addEventListener("click", event => {
  if (event.defaultPrevented || event.button !== 0 || event.ctrlKey ||
      event.metaKey || event.shiftKey || event.altKey) return;
  const link = event.target.closest("a[href^='#']");
  if (!link) return;
  event.preventDefault();
  location.hash = link.hash;
});

logout.onclick = async () => {
  try {
    await api("/console-api/logout", {}, "POST");
    session = null;
    renderLogin("已退出登录");
  } catch (error) { message(error.message, true); }
};

async function boot() {
  try {
    ({login_required: requiresLogin, order_recovery: orderRecovery} = await api("/console-api/mode"));
    if (requiresLogin) {
      try { session = await api("/console-api/session"); }
      catch (error) { if (error.message !== "login_required") throw error; }
    }
    window.addEventListener("hashchange", render);
    await render();
  } catch (error) { message(error.message, true); }
}
boot();
