"use strict";

const content = document.querySelector("#content");
const feedback = document.querySelector("#feedback");
let session = null;
let requiresLogin = false;
let orderRecovery = false;
const nav = document.querySelector("nav");
const sidebar = document.querySelector(".sidebar");
const navToggle = document.querySelector("#nav-toggle");
const topbar = document.querySelector(".topbar");
const logout = document.querySelector("#logout");
const heading = document.querySelector("#heading");
const isPreview = document.body.hasAttribute("data-preview");
const pagesInfo = {
  overview: ["概览", "查看交易提交开关、待处理任务和近期异常。", "执行监控"],
  strategies: ["策略与路由", "管理 TradingView 告警入口及对应的交易账户、市场和下单规则。", "配置管理"],
  accounts: ["交易账户", "查看账户运行环境、启用状态和关联策略。", "配置管理"],
  positions: ["交易所持仓", "按账户查看 USDT 永续持仓、现货资产及各自的同步时间。", "执行监控"],
  signals: ["信号与订单", "追踪 Webhook 收件、下单任务和交易所订单状态。", "执行监控"],
  notifications: ["通知", "查看普通告警通道及其飞书发送结果。", "消息管理"],
  administration: ["管理员与审计", "管理后台登录账号，回看配置变更记录。", "访问管理"]
};
const labels = {
  live: "实盘", demo: "模拟盘", testnet: "测试网", simulation: "本地模拟", unknown: "未识别",
  spot: "现货", usdt_perpetual: "USDT 永续", pending: "待处理", processing: "处理中",
  reconciling: "订单核对中", completed: "任务完成", expired: "已过期", failed: "失败",
  rejected: "已拒绝", submitting: "提交中", submitted: "交易所已受理",
  partially_filled: "部分成交", filled: "已成交", cancelled: "已撤单", canceled: "已撤单",
  sent: "飞书已确认", open: "挂单中"
};
const tones = {
  live: "warn", demo: "info", testnet: "info", simulation: "quiet",
  pending: "quiet", processing: "info", reconciling: "warn", completed: "good", expired: "warn",
  failed: "bad", rejected: "bad", submitting: "info", submitted: "info", partially_filled: "info",
  filled: "good", sent: "good", open: "info", ready: "good", stale: "bad", syncing: "info", disabled: "quiet"
};
const toneIcons = {good: "check", info: "clock", warn: "alert", bad: "alert", quiet: "minus"};
const environmentIcons = {live: "alert", demo: "accounts", testnet: "accounts", simulation: "accounts"};

function node(tag, text, className) {
  const element = document.createElement(tag);
  if (text !== undefined) element.textContent = text;
  if (className) element.className = className;
  return element;
}

function icon(name, extraClass = "") {
  const ns = "http://www.w3.org/2000/svg";
  const svg = document.createElementNS(ns, "svg");
  svg.setAttribute("class", extraClass ? "icon " + extraClass : "icon");
  svg.setAttribute("aria-hidden", "true");
  const use = document.createElementNS(ns, "use");
  use.setAttribute("href", "#i-" + name);
  svg.append(use);
  return svg;
}

function badge(text, tone = "quiet", glyph = toneIcons[tone]) {
  const element = node("span", text, "badge " + tone);
  element.prepend(icon(glyph));
  return element;
}

function state(value, text = label(value)) {
  const glyph = Object.hasOwn(environmentIcons, value) ? environmentIcons[value] : undefined;
  return text ? badge(text, Object.hasOwn(tones, value) ? tones[value] : "quiet", glyph) : "—";
}

function nameCell(name, detail) {
  const cell = node("span", name);
  if (detail) cell.append(node("span", detail, "cell-meta"));
  return cell;
}

function surface(title, description) {
  const section = node("section", undefined, "surface");
  const header = node("div", undefined, "surface-head");
  const text = node("div");
  text.append(node("h2", title));
  if (description) text.append(node("p", description));
  header.append(text);
  section.append(header);
  return [section, header];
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
  if (!reply.ok) {
    const error = new Error({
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
      admin_change_rejected: "无法执行该操作，系统须保留至少一个启用的管理员",
      master_key_unavailable: "网关未配置主密钥，无法执行此操作",
      strategy_secret_not_saved: "此策略尚未保存可复制的 Secret",
      strategy_secret_mismatch: "与该策略当前的 Secret 不匹配，没有修改任何配置"
    }[data.code] || data.code || ("HTTP " + reply.status));
    error.code = data.code;
    throw error;
  }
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

function emptyState(text) {
  const element = node("div", undefined, "panel empty");
  const glyph = node("span", undefined, "empty-icon quiet");
  glyph.append(icon("queue"));
  element.append(glyph, node("span", text));
  return element;
}

function table(parent, headings, records, empty = "暂无记录", name = heading.textContent) {
  if (!records.length) {
    parent.append(emptyState(empty));
    return;
  }
  const container = node("div", undefined, "table");
  container.tabIndex = 0;
  container.setAttribute("role", "region");
  container.setAttribute("aria-label", name + "表格");
  const element = node("table");
  const header = element.createTHead().insertRow();
  const columns = headings.map(column => typeof column === "string" ? [column, ""] : column);
  for (const [title, className] of columns) {
    const cell = node("th", title, className);
    cell.scope = "col";
    header.append(cell);
  }
  const body = element.createTBody();
  for (const record of records) {
    const row = body.insertRow();
    record.forEach((value, index) => {
      const cell = row.insertCell();
      cell.className = columns[index][1];
      if (value instanceof Node) cell.append(value);
      else cell.textContent = value ?? "—";
    });
  }
  container.append(element);
  parent.append(container);
}

function field(form, title, input) {
  const wrap = node("label", title, input.type === "checkbox" ? "check-field" : "");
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

const label = value => Object.hasOwn(labels, value) ? labels[value] : value;
const time = value => value ? new Date(value).toLocaleString() : "—";
const countFormat = new Intl.NumberFormat("zh-CN");

async function overview(parent) {
  const banner = node("section", undefined, "overview-banner");
  const summary = node("div");
  const actions = node("div", undefined, "banner-actions");
  const updated = node("p", undefined, "banner-updated");
  const refresh = button("刷新概览", load);
  refresh.prepend(icon("refresh"));
  actions.append(refresh, updated);
  banner.append(summary, actions);
  const metrics = node("div", undefined, "metrics");
  const grid = node("div", undefined, "overview-grid");
  const [breakdown] = surface("任务明细", "按运行环境和任务状态统计");
  const [shortcuts] = surface("快捷入口");
  const links = node("div", undefined, "quick-links");
  for (const [page, hint] of [["signals", "检查告警与订单回执"], ["positions", "查看永续持仓与现货资产"], ["strategies", "管理 Webhook 路由"]]) {
    const link = node("a", undefined, "quick-link");
    link.href = "#" + page;
    const glyph = node("span", undefined, "quick-icon");
    glyph.append(icon(page));
    const text = node("span", undefined, "quick-text");
    text.append(node("strong", pagesInfo[page][0]), node("small", hint));
    link.append(glyph, text, icon("arrow", "quick-arrow"));
    links.append(link);
  }
  shortcuts.append(links);
  grid.append(breakdown, shortcuts);
  await load();
  parent.append(banner, metrics, grid);

  async function load() {
    const result = await api("/console-api/overview");
    if (!parent.isConnected) return;
    const reachable = result.status === "ok";
    summary.replaceChildren(
      badge(reachable ? "网关响应正常" : "网关状态未知", reachable ? "good" : "quiet"),
      node("h2", result.paused ? "交易提交已暂停" : "交易提交未暂停"),
      node("p", result.paused ? "仍接收告警并同步已有订单；暂停不会自动撤单或平仓。" : "实际下单仍受账户、策略和风控规则约束。", "banner-note")
    );
    banner.classList.toggle("paused", result.paused);
    updated.textContent = "更新于 " + new Date().toLocaleTimeString("zh-CN", {hour12: false});
    const rows = Object.entries(result.tasks).flatMap(([environment, statuses]) =>
      Object.entries(statuses).map(([status, count]) => ({environment, status, count})));
    const cards = [
      ["待处理", ["pending"], "当前 · 等待执行进程领取", "quiet", "queue"],
      ["处理中", ["processing"], "当前 · 正在执行的任务", "info", "clock"],
      ["订单核对中", ["reconciling"], "当前 · 等待确认订单状态", "warn", "refresh"],
      ["任务异常", ["failed", "rejected", "expired"], "近 24 小时收件 · 失败、拒绝或过期", "bad", "alert"]
    ];
    metrics.replaceChildren(...cards.map(([title, statuses, note, tone, glyph]) => {
      const total = rows.reduce((sum, row) => sum + (statuses.includes(row.status) ? row.count : 0), 0);
      const card = node("div", undefined, "metric");
      const titleRow = node("div", undefined, "metric-label");
      const mark = node("span", undefined, "metric-icon " + (total ? tone : "quiet"));
      mark.append(icon(glyph));
      titleRow.append(mark, node("span", title));
      card.append(titleRow, node("strong", countFormat.format(total), "metric-number"), node("span", note, "metric-note"));
      return card;
    }));
    while (breakdown.lastElementChild !== breakdown.firstElementChild) breakdown.lastElementChild.remove();
    table(breakdown, ["运行环境", "任务状态", ["任务数", "align-end"]],
      rows.map(row => [state(row.environment), state(row.status), countFormat.format(row.count)]),
      "当前没有待处理任务或近期异常", "任务明细");
    message();
  }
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
    return [nameCell(account.name, account.id === account.name ? "" : account.id),
      exchangeName(account.exchange), state(account.environment),
      account.enabled ? badge("启用", "good") : badge("停用"), linked.map(route => route.id).join("、") || "—", control];
  }), "尚未配置交易账户");
}

function exchangeName(value) {
  const names = {bybit: "Bybit", binance: "Binance", okx: "OKX", local: "本地"};
  return Object.hasOwn(names, value) ? names[value] : value;
}

async function positions(parent) {
  const accountGroups = node("div", undefined, "positions-groups");
  const actions = node("div", undefined, "actions toolbar");
  const refresh = button("刷新持仓与资产", load);
  const statusLabels = {syncing: "同步中", ready: "已同步", stale: "同步失败", disabled: "已停用", unsupported: "不支持查询"};
  const directions = {long: "多仓", short: "空仓"};
  const marginModes = {cross: "全仓", isolated: "逐仓", portfolio: "组合保证金"};
  const num = title => [title, "align-end keep-value"];
  refresh.prepend(icon("refresh"));
  actions.append(refresh);
  const hideTest = field(actions, "隐藏测试账户（Demo / Testnet）", input("checkbox"));
  const filterKey = "positions-hide-test-accounts";
  try { hideTest.checked = localStorage.getItem(filterKey) === "1"; } catch {}
  const filterStatus = node("span", undefined, "meta positions-note");
  filterStatus.setAttribute("role", "status");
  filterStatus.hidden = true;
  actions.append(filterStatus, node("p", "USDT 估值参考公开现货价格，不代表账户权益或盈亏。", "meta positions-note"));
  const filteredEmpty = emptyState("隐藏测试账户后，没有可显示的账户");
  filteredEmpty.hidden = true;
  hideTest.onchange = () => {
    try { localStorage.setItem(filterKey, hideTest.checked ? "1" : "0"); } catch {}
    applyFilter();
  };
  parent.append(actions, accountGroups, filteredEmpty);
  await load();

  function applyFilter() {
    const groups = accountGroups.querySelectorAll(":scope > .surface[data-environment]");
    let hidden = 0;
    for (const group of groups) {
      const environment = group.dataset.environment;
      group.hidden = hideTest.checked && (environment === "demo" || environment === "testnet");
      if (group.hidden) hidden++;
    }
    filterStatus.hidden = !hideTest.checked || groups.length === 0;
    filterStatus.textContent = "已隐藏 " + hidden + " 个测试账户";
    filteredEmpty.hidden = hidden === 0 || hidden < groups.length;
  }

  function snapshotSection(group, title, snapshot, emptySnapshot, source) {
    const section = node("section", undefined, "positions-section");
    const header = node("div", undefined, "positions-section-head");
    const text = node("div");
    text.append(node("h3", title));
    if (snapshot) {
      const updated = snapshot.updated_at_ms ? "最近一次更新 " + time(snapshot.updated_at_ms) : emptySnapshot;
      text.append(node("p", source ? source + " · " + updated : updated, "meta"));
      header.append(text, state(snapshot.status, statusLabels[snapshot.status] ?? "状态未知"));
    } else {
      header.append(text);
    }
    section.append(header);
    group.append(section);
    return section;
  }

  function renderPerpetual(group, snapshot, name) {
    const section = snapshotSection(group, "USDT 永续持仓", snapshot, "尚无持仓快照");
    const empty = !snapshot ? "此账户未配置永续持仓查询" :
      snapshot.status === "ready" ? "当前无持仓" : "暂时无法确认当前持仓";
    table(section, ["合约", "方向", num("数量（基础币）"), num("开仓均价"), num("最近标记价"),
      num("最近未实现盈亏（USDT）"), num("杠杆"), "保证金模式"],
      (snapshot?.positions ?? []).map(position => [
        position.symbol, state(position.side, directions[position.side] ?? position.side), position.quantity,
        position.entry_price || null, position.mark_price || null, position.unrealized_pnl || null,
        position.leverage ? position.leverage + "×" : null,
        (marginModes[position.margin_mode] ?? position.margin_mode) || null
      ]), empty, name + "持仓");
  }

  function renderSpot(group, snapshot, name, key, open, inventoryUnavailable) {
    const source = {bybit: "交易钱包（统一账户余额可用作保证金）", binance: "现货钱包", okx: "交易账户余额"}[snapshot?.exchange];
    const section = snapshotSection(group, "现货资产", snapshot, "尚无现货资产快照", source);
    if (snapshot?.shared_with_account_id) {
      section.append(emptyState("与 " + snapshot.shared_with_account_id + " 共用资产，不重复显示"));
      return;
    }
    const main = [], dust = [];
    for (const asset of snapshot?.assets ?? []) {
      // Compare the decimal string directly so values near 1 don't round into the wrong bucket.
      const small = /^0*\.\d*[1-9]\d*$/.test(asset.estimated_value_usdt ?? "");
      (small ? dust : main).push([asset.asset, asset.total, asset.available ?? null, asset.estimated_value_usdt ?? null]);
    }
    const empty = snapshot ? {
      ready: "当前无现货资产", syncing: "现货资产同步中", disabled: "账户已停用，未查询现货资产",
      unsupported: "此账户不支持现货资产查询"
    }[snapshot.status] ?? "暂时无法确认当前现货资产" :
      inventoryUnavailable ? "暂时无法确认当前现货资产" : "此账户未配置现货资产查询";
    const columns = ["币种", num("总余额"), num("可用余额"), num("估值（USDT）")];
    if (main.length || !dust.length) table(section, columns, main, empty, name + "现货资产");
    if (dust.length) {
      const details = node("details", undefined, "spot-dust");
      details.dataset.accountKey = key;
      details.open = open;
      details.append(node("summary", "小额资产（" + dust.length + " 项，估值低于 1 USDT）"));
      table(details, columns, dust, undefined, name + "小额现货资产");
      section.append(details);
    }
  }

  async function load() {
    const {accounts, spot_accounts: spotAccounts, spot_unavailable: spotUnavailable} = await api("/console-api/exchange-positions");
    const merged = new Map();
    const merge = (snapshots, market) => {
      for (const snapshot of snapshots ?? []) {
        const key = JSON.stringify([snapshot.exchange, snapshot.account_id, snapshot.environment]);
        if (!merged.has(key)) merged.set(key, {account: snapshot});
        merged.get(key)[market] = snapshot;
      }
    };
    merge(accounts, "perpetual");
    merge(spotAccounts, "spot");
    const expanded = new Set(Array.from(accountGroups.querySelectorAll(".spot-dust[open]"), details => details.dataset.accountKey));
    const groups = document.createDocumentFragment();
    if (spotUnavailable) {
      const warning = node("p", "暂时无法读取现货资产账户列表。", "panel positions-warning");
      warning.setAttribute("role", "status");
      groups.append(warning);
    } else if (!merged.size) {
      groups.append(emptyState("当前没有配置交易所账户"));
    }
    for (const [key, {account, perpetual, spot}] of merged) {
      const name = [exchangeName(account.exchange), account.account_id].join(" · ");
      const [group, header] = surface(name);
      group.dataset.environment = account.environment;
      const heading = header.querySelector("h2");
      heading.append(state(account.environment));
      if (perpetual?.read_only || spot?.read_only) heading.append(badge("仅查询", "quiet"));
      renderPerpetual(group, perpetual, name);
      renderSpot(group, spot, name, key, expanded.has(key), spotUnavailable);
      groups.append(group);
    }
    accountGroups.replaceChildren(groups);
    applyFilter();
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
  form.append(node("p", "用于生成可复制的入口地址，不会修改网关配置。", "meta"));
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

async function copyStrategySecret(id, original) {
  if (!navigator.clipboard) throw new Error("剪贴板不可用，请通过 HTTPS 或本机管理台访问");
  const path = "/console-api/strategies/" + encodeURIComponent(id) + "/copy-secret";
  const text = api(path, original === undefined ? undefined : {secret: original}, "POST").then(data => data.secret);
  try {
    if (typeof ClipboardItem === "function" && navigator.clipboard.write) {
      // Start the write during the click event, even while the authenticated response is pending.
      const item = text.then(secret => new Blob([secret], {type: "text/plain"}));
      item.catch(() => {});
      await navigator.clipboard.write([new ClipboardItem({"text/plain": item})]);
    } else {
      await navigator.clipboard.writeText(await text);
    }
  } catch {
    await text; // Prefer the server's error (such as a missing copy) if the request failed.
    throw new Error("无法写入剪贴板，请允许浏览器复制后重试");
  }
  message("已复制 Secret");
}

function restoreStrategySecret(id, trigger) {
  const dialog = node("dialog", undefined, "console-dialog");
  dialog.setAttribute("aria-labelledby", "restore-strategy-secret-title");
  const title = node("h2", "补录原 Secret");
  title.id = "restore-strategy-secret-title";
  const form = node("form");
  form.append(node("p", "策略 " + id + " 尚无可复制的 Secret。输入 TradingView 正在使用的原值，验证通过后才保存，不会轮换密钥或修改路由。"));
  const original = field(form, "当前 Webhook Secret", input("password"));
  original.required = true;
  original.minLength = 32;
  original.maxLength = 1024;
  original.autocomplete = "off";
  const error = node("p");
  error.setAttribute("role", "alert");
  const controls = node("div", undefined, "actions");
  const submit = node("button", "验证并复制", "primary");
  submit.type = "submit";
  controls.append(button("取消", () => dialog.close()), submit);
  form.append(error, controls);
  form.onsubmit = async event => {
    event.preventDefault();
    error.textContent = "";
    submit.disabled = true;
    const value = original.value;
    original.value = "";
    try {
      await copyStrategySecret(id, value);
      dialog.close();
    } catch (err) {
      error.textContent = err.message;
      original.focus();
    } finally {
      submit.disabled = false;
    }
  };
  dialog.append(title, form);
  dialog.addEventListener("close", () => {
    original.value = "";
    dialog.remove();
    trigger.focus();
  }, {once: true});
  content.append(dialog);
  dialog.showModal();
}

async function strategies(parent) {
  const [routes, items] = await Promise.all([all("/api/v1/strategies"), accountsList()]);
  const origin = baseURL(parent);
  const editor = node("div");
  const actions = node("div", undefined, "actions toolbar");
  actions.append(button("新建策略", () => editStrategy(editor, items), true),
    button("复制 TradingView 告警消息", () => copy("{{strategy.order.alert_message}}")));
  parent.append(actions, editor, node("h2", "策略列表"));
  const inactiveAccounts = new Set(items.filter(account => !account.enabled).map(account => account.id));
  table(parent, ["策略 ID", "账户", "市场", "状态", "操作"], routes.map(route => {
    const controls = node("div", undefined, "actions");
    const copySecret = button("复制 Secret", async () => {
      try {
        await copyStrategySecret(route.id);
      } catch (err) {
        if (err.code !== "strategy_secret_not_saved") throw err;
        restoreStrategySecret(route.id, copySecret);
      }
    });
    controls.append(button("复制 Webhook URL", () => copy(origin() + webhookPath(route.id))),
      copySecret, button("编辑", () => editStrategy(editor, items, route)));
    const hasInactiveAccount = route.bindings.some(binding => inactiveAccounts.has(binding.Account));
    const status = node("div");
    status.append(route.enabled ? badge("启用", "good") : badge("停用"));
    if (hasInactiveAccount) status.append(node("span", "关联账户已停用", "cell-meta"));
    return [route.id, route.bindings.map(binding => binding.Account).join("、"),
      route.bindings.map(binding => label(binding.Market)).join("、"), status, controls];
  }), "尚未创建策略");
  parent.append(node("p", "新策略需要在 HTTPS 入口放行对应路径，才能接收公网 TradingView 告警。", "meta"));
}

function editStrategy(parent, accounts, route) {
  parent.replaceChildren();
  if (route && route.bindings.length !== 1) {
    parent.append(node("p", "此策略包含多个历史绑定，请通过管理 API 编辑，以保留全部绑定。", "panel"));
    return;
  }
  const previous = route?.bindings[0];
  const form = node("form", undefined, "panel editor-form");
  form.append(node("h2", route ? "编辑策略 · " + route.id : "新建策略", "form-title"));
  const id = field(form, "策略 ID", input("text", route?.id || ""));
  id.required = true;
  id.pattern = "[A-Za-z0-9_.\\-]{1,128}";
  id.readOnly = Boolean(route);
  const defaultAccount = accounts.find(account => account.enabled && account.exchange === "bybit");
  const options = accounts.map(account => [account.id, account.name + " · " + label(account.environment) + (account.enabled ? "" : " · 已停用")]);
  if (previous && !options.some(([key]) => key === previous.Account)) options.push([previous.Account, previous.Account]);
  const account = field(form, "交易账户", select([["", "选择账户"], ...options], previous?.Account || defaultAccount?.id || ""));
  account.required = true;
  const accountHint = node("p", undefined, "form-note");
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
  mappings.parentElement.classList.add("wide-field");
  mappings.value = Object.entries(previous?.symbols || {}).map(([source, target]) => source + "=" + target).join("\n");
  const budget = field(form, "仅使用保证金预算", input("checkbox"));
  budget.checked = previous?.margin_budget_only ?? true;
  const orderLimit = field(form, "启用单笔金额上限", input("checkbox"));
  orderLimit.checked = Boolean(previous?.max_order_notional);
  const maxOrder = field(form, "单笔名义金额上限（USDT）", input("text", previous?.max_order_notional || ""));
  const positionLimit = field(form, "启用最大仓位限制", input("checkbox"));
  positionLimit.checked = Boolean(previous?.max_position);
  const maxPosition = field(form, "仓位上限（基础币）", input("text", previous?.max_position || ""));
  const pmHint = node("p", undefined, "wide-field meta");
  pmHint.setAttribute("role", "status");
  form.append(pmHint);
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
  const controls = node("div", undefined, "actions form-actions");
  const trigger = document.activeElement;
  controls.append(button("复制 Secret", () => {
    if (!secret.value) throw new Error("请输入新 Secret");
    return copy(secret.value);
  }), button("取消编辑", () => {
    parent.replaceChildren();
    trigger?.focus();
  }));
  const submit = node("button", "保存策略", "primary");
  submit.type = "submit";
  controls.append(submit);
  form.append(controls);
  function refreshFields() {
    const selected = accounts.find(item => item.id === account.value);
    accountHint.textContent = selected && !selected.enabled ? "账户已停用，可保存停用的策略。" : "";
    accountHint.hidden = !accountHint.textContent;
    const remote = Boolean(selected && selected.environment !== "simulation");
    const perpetual = market.value === "usdt_perpetual";
    const livePerpetual = perpetual && selected?.environment === "live";
    const bybitLive = livePerpetual && selected.exchange === "bybit";
    const binancePM = livePerpetual && selected.exchange === "binance" && selected.portfolio_margin === true;
    // Keep the existing sizing mode when editing a legacy PM route with both limits on.
    const legacyPM = previous?.Account === account.value && previous.Market === market.value &&
      !previous.margin_budget_only && previous.max_order_notional && previous.max_position;
    const pmBudget = binancePM && (!legacyPM || !orderLimit.checked || !positionLimit.checked);
    automatic.disabled = budget.disabled = !bybitLive;
    const explicit = remote && !(bybitLive && automatic.checked);
    const limits = remote && !(bybitLive && budget.checked);
    mappings.disabled = !explicit;
    mappings.required = explicit && enabled.checked;
    orderLimit.parentElement.hidden = orderLimit.disabled = !binancePM;
    positionLimit.parentElement.hidden = positionLimit.disabled = !binancePM;
    maxOrder.disabled = !remote || (binancePM && !orderLimit.checked);
    maxOrder.required = binancePM ? orderLimit.checked : limits && enabled.checked;
    maxPosition.disabled = !remote || !perpetual || (binancePM && !positionLimit.checked);
    maxPosition.required = binancePM ? positionLimit.checked : limits && perpetual && enabled.checked;
    pmHint.hidden = !pmBudget;
    pmHint.textContent = pmBudget ? "开仓使用实时可用保证金的 95%。启用的上限仍会校验，超限拒单；保存后仅影响新接收的信号。" : "";
    leverage.disabled = !perpetual;
    margin.disabled = !perpetual || binancePM;
    margin.parentElement.hidden = binancePM;
    leverage.required = perpetual && enabled.checked;
    mode.parentElement.hidden = mode.disabled = pmBudget;
    amount.parentElement.hidden = pmBudget;
    amount.disabled = pmBudget || mode.value === "signal_quantity";
    amount.required = !amount.disabled;
    return {binancePM, pmBudget};
  }
  for (const control of [mode, account, market, enabled, automatic, budget, orderLimit, positionLimit]) control.onchange = refreshFields;
  if (route && !previous.quantity_mode) mode.value = "signal_quantity";
  refreshFields();
  form.onsubmit = async event => {
    event.preventDefault();
    const selected = accounts.find(item => item.id === account.value);
    if (enabled.checked && !selected?.enabled) {
      message("请先选择已启用的账户", true);
      return;
    }
    const {binancePM, pmBudget} = refreshFields();
    const bybitAutomatic = !automatic.disabled && automatic.checked;
    const bybitBudget = !budget.disabled && budget.checked;
    if (enabled.checked && bybitBudget && mode.value !== "balance_percent") {
      message("仅使用保证金预算时，开仓数量模式须为余额百分比", true);
      return;
    }
    if (binancePM && [maxOrder, maxPosition].some(control => {
      const value = control.value.trim();
      return !control.disabled && (!/^[0-9]{1,30}(\.[0-9]{1,18})?$/.test(value) || !/[1-9]/.test(value));
    })) {
      message("已启用的风控上限须填写大于 0 的数字", true);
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
    if (enabled.checked && selected?.environment === "live" && !confirm("保存并启用实盘策略？")) return;
    const binding = {...previous, ID: previous?.ID || "primary", Account: account.value, Market: market.value,
      quantity_mode: pmBudget ? "balance_percent" : mode.value,
      quantity_value: pmBudget ? "95" : amount.disabled ? "" : amount.value,
      auto_bybit_symbol: bybitAutomatic, margin_budget_only: bybitBudget || pmBudget, symbols,
      max_order_notional: maxOrder.disabled ? "" : maxOrder.value.trim(),
      max_position: maxPosition.disabled ? "" : maxPosition.value.trim(),
      margin_mode: binancePM ? "cross" : margin.disabled ? "" : margin.value,
      leverage: leverage.disabled ? 0 : Number(leverage.value)};
    submit.disabled = true;
    try {
      await api("/api/v1/strategies" + (route ? "/" + encodeURIComponent(route.id) : ""),
        {id: id.value, secret: secret.value, enabled: enabled.checked, bindings: [binding]}, route ? "PUT" : "POST");
      const saved = secret.value;
      await render();
      if (saved) {
        const box = node("div", undefined, "panel");
        box.append(node("p", "请妥善保存此 Secret；网关配置主密钥后，也可使用策略列表中的复制操作。"), button("复制已保存的 Secret", () => copy(saved)));
        content.prepend(box);
      }
      message("策略已保存");
    } catch (error) { message(error.message, true); }
    finally { submit.disabled = false; }
  };
  parent.append(form);
  (route ? account : id).focus();
}

function recoveryButton(candidate, parent) {
  const capped = candidate.open_budget_cap && Number(candidate.quantity_percent) > candidate.open_budget_cap;
  let sizing = candidate.quantity || (candidate.quantity_percent ? candidate.quantity_percent + "% 可用资金" : "按策略配置");
  if (capped) sizing = "开仓按 " + candidate.open_budget_cap + "% 可用保证金（原信号 " + candidate.quantity_percent + "%）";
  else if (!candidate.quantity_percent && candidate.open_budget_cap) sizing += "，开仓最多 " + candidate.open_budget_cap + "%";
  const details = [candidate.strategy, candidate.account, candidate.symbol, candidate.action, sizing].join(" · ");
  const trigger = button("补下单", () => {
    const dialog = node("dialog", undefined, "console-dialog");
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
    const submit = node("button", "确认补下单", "danger");
    submit.type = "submit";
    const cancel = button("取消", () => dialog.close());
    const controls = node("div", undefined, "actions");
    controls.append(cancel, submit);
    form.append(error, controls);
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
    dialog.append(heading, node("p", details), node("p", "数量沿用原信号及当前策略规则，由网关在提交时计算。", "meta"), form);
    parent.append(dialog);
    dialog.showModal();
  });
  trigger.classList.add("danger");
  return trigger;
}

async function signals(parent, notify) {
  if (notify) {
    const {channels} = await api("/console-api/overview");
    const origin = baseURL(parent);
    table(parent, ["通知通道", "Webhook"], channels.map(channel => [
      channel, button("复制入口 URL", () => copy(origin() + webhookPath(channel, true)))
    ]), "当前没有配置通知通道");
  }
  const form = node("form", undefined, "panel filter-bar");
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
      table(results, [["收到时间", "keep-value"], "通道", "交易对", "标题", "信号 ID", "操作"],
        accepted.map(item => [time(item.received_at_ms), item.strategy_id.slice(7), item.payload.symbol,
          item.payload.title, item.signal_id, button("查看详情", () => trace(detail, item.id))]), "没有符合条件的通知记录");
    } else {
      const normal = accepted.map(item => ({at: item.received_at_ms, cells: [
        time(item.received_at_ms), item.strategy_id, item.payload.symbol, item.payload.action, item.signal_id,
        badge("已接收", "info"), button("查看详情", () => trace(detail, item.id))
      ]}));
      const failed = rejected.map(item => {
        const actions = node("div", undefined, "actions");
        actions.append(button("查看详情", () => rejectedTrace(detail, item)));
        if (item.recovery) actions.append(recoveryButton(item.recovery, parent));
        return {at: item.received_at_ms, cells: [
          time(item.received_at_ms), item.strategy_id, item.symbol, item.action, item.signal_id, badge("入队前失败", "bad"), actions
        ]};
      });
      const rows = normal.concat(failed).sort((a, b) => b.at - a.at);
      table(results, [["收到时间", "keep-value"], "策略", "交易对", "动作", "信号 ID", "收件状态", "操作"],
        rows.map(row => row.cells), "没有符合条件的信号记录");
    }
    const pagination = node("div", undefined, "actions toolbar");
    if (page.items.length === 50) pagination.append(button("更早记录", () => load(page.items.at(-1).id)));
    if (before) pagination.append(button("回到最新", () => load()));
    if (pagination.childElementCount) results.append(pagination);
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
  if (!payload) {
    panel.append(node("p", "TradingView 原始请求日志不可用。", "meta"));
    return;
  }
  const raw = node("details");
  raw.append(node("summary", "查看 TradingView 原始请求"), node("pre", payload));
  panel.append(raw);
}

function detailPanel(id, subtitle, status) {
  const panel = node("article", undefined, "panel detail-panel");
  const header = node("header");
  const title = node("div");
  title.append(node("h2", "信号 " + id), node("p", subtitle, "meta"));
  header.append(title, status);
  panel.append(header);
  return [panel, header];
}

async function rejectedTrace(parent, item) {
  const result = await api("/console-api/order-recovery/" + encodeURIComponent(item.request_id));
  const [panel] = detailPanel(item.signal_id, "HTTP " + item.status + " · " + time(item.received_at_ms),
    badge("网关拒绝入队", "bad"));
  panel.append(node("p", "没有下单任务。", "meta"));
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
  const [panel, header] = detailPanel(result.signal_id, time(result.received_at_ms), badge("网关已接收", "info"));
  const refresh = button("刷新状态", () => trace(parent, id));
  refresh.prepend(icon("refresh"));
  header.append(refresh);
  if (!result.strategy_id.startsWith("notify:")) {
    table(panel, ["任务", "账户", "环境", "任务状态", "订单状态", "订单 ID", "成交量", "均价", "错误"],
      result.tasks.map(task => [
        task.parent_task_id ? task.id + "（续 " + task.parent_task_id + "）" : task.id,
        task.account_id, state(task.environment), state(task.status),
        task.order_status === "unknown" ? badge("订单状态未知", "warn") : state(task.order_status),
        task.order_id || task.client_order_id, task.filled_quantity, task.average_price, task.error_code || "—"
      ]), "暂无下单任务", "下单任务和订单状态");
  }
  const receipt = result.notification;
  const delivery = node("p", receipt ? "飞书通知 · 尝试 " + receipt.attempts + " 次" +
    (receipt.sent_at_ms ? " · " + time(receipt.sent_at_ms) : "") + " " : "无飞书发送记录", "meta");
  if (receipt) delivery.append(state(receipt.status));
  panel.append(delivery);
  const payload = node("details");
  payload.append(node("summary", "查看网关保存的信号内容"), node("pre", JSON.stringify(result.payload, null, 2)));
  panel.append(payload);
  showOriginalPayload(panel, result.original_payload);
  parent.replaceChildren(panel);
  panel.scrollIntoView({block: "nearest"});
}

function pageHeading(title, description, kicker) {
  heading.textContent = title;
  document.querySelector("#description").textContent = description;
  document.querySelector("#page-kicker").textContent = kicker;
  document.title = title + " · 交易网关";
}

function setNavOpen(open) {
  sidebar.toggleAttribute("data-open", open);
  navToggle.setAttribute("aria-expanded", String(open));
}

function renderLogin(reason = "") {
  document.body.dataset.view = "login";
  nav.hidden = navToggle.hidden = topbar.hidden = logout.hidden = true;
  document.querySelector(".sidebar-foot").hidden = true;
  setNavOpen(false);
  pageHeading("管理员登录", isPreview ? "请填写任意示例用户名和密码，不要输入真实凭证。" : "登录以访问网关的信号、订单与配置管理。",
    isPreview ? "本地界面预览" : "访问管理");
  message(reason);
  const form = node("form", undefined, "panel login-form");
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
  const form = node("form", undefined, "panel editor-form");
  form.append(node("h2", "管理账号", "form-title"));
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
  parent.append(form, node("h2", "管理员列表"));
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
    return [user.username, user.enabled ? badge("启用", "good") : badge("停用"), controls];
  }), "暂无管理员", "管理员列表");
  const actions = {admin_create: "新建管理员", admin_reset: "重置密码", admin_enable: "启用管理员",
    admin_disable: "停用管理员", account_enable: "启用交易账户", account_disable: "停用交易账户", strategy_create: "新建策略", strategy_update: "修改策略",
    strategy_update_and_rotate_secret: "修改策略并保存 Secret", strategy_secret_read: "读取策略 Secret",
    strategy_secret_restore: "补录并读取策略 Secret"};
  parent.append(node("h2", "最近操作记录"));
  table(parent, ["时间（UTC）", "操作者", "操作", "对象", "结果"], records.reverse().map(record => [
    record.created_at, record.actor, actions[record.operation] || record.operation, record.target,
    record.result === "success" ? badge("成功", "good") : badge("拒绝", "bad")
  ]), "暂无审计记录", "最近操作记录");
}

async function render(focusHeading = false) {
  if (requiresLogin && !session) {
    renderLogin();
    return;
  }
  document.body.dataset.view = "console";
  nav.hidden = navToggle.hidden = topbar.hidden = false;
  document.querySelector(".sidebar-foot").hidden = false;
  logout.hidden = !requiresLogin;
  document.querySelector("#access-mode").textContent = isPreview ? "模拟数据预览" : (requiresLogin ? "管理员会话" : "本地访问");
  document.querySelector("#administration-link").hidden = !requiresLogin;
  const hash = location.hash.slice(1);
  const page = Object.hasOwn(pagesInfo, hash) && (hash !== "administration" || requiresLogin) ? hash : "overview";
  pageHeading(...pagesInfo[page]);
  document.querySelector("#breadcrumb-page").textContent = pagesInfo[page][0];
  for (const link of nav.querySelectorAll("a")) {
    if (link.hash === "#" + page) link.setAttribute("aria-current", "page");
    else link.removeAttribute("aria-current");
  }
  message();
  const parent = node("div");
  const loading = node("p", "正在加载…", "panel loading");
  loading.setAttribute("role", "status");
  content.replaceChildren(loading, parent);
  if (focusHeading) heading.focus();
  const pages = {overview, accounts, positions, strategies, signals, administration, notifications: target => signals(target, true)};
  try { await pages[page](parent); }
  catch (error) { if (parent.isConnected) message(error.message, true); }
  finally { loading.remove(); }
}

navToggle.onclick = () => setNavOpen(!sidebar.hasAttribute("data-open"));
sidebar.addEventListener("keydown", event => {
  if (event.key === "Escape" && sidebar.hasAttribute("data-open")) {
    setNavOpen(false);
    navToggle.focus();
  }
});
nav.addEventListener("click", event => {
  if (event.defaultPrevented || event.button !== 0 || event.ctrlKey ||
      event.metaKey || event.shiftKey || event.altKey) return;
  const link = event.target.closest("a[href^='#']");
  if (!link) return;
  event.preventDefault();
  setNavOpen(false);
  if (link.getAttribute("aria-current") === "page") heading.focus();
  else location.hash = link.hash;
});
document.querySelector(".skip-link").onclick = event => {
  event.preventDefault();
  content.focus();
};

logout.onclick = async () => {
  logout.disabled = true;
  try {
    await api("/console-api/logout", {}, "POST");
    session = null;
    renderLogin("已退出登录");
    heading.focus();
  } catch (error) { message(error.message, true); }
  finally { logout.disabled = false; }
};

async function boot() {
  try {
    ({login_required: requiresLogin, order_recovery: orderRecovery} = await api("/console-api/mode"));
    if (requiresLogin) {
      try { session = await api("/console-api/session"); }
      catch (error) { if (error.message !== "login_required") throw error; }
    }
    window.addEventListener("hashchange", () => {
      setNavOpen(false);
      render(true);
    });
    await render();
  } catch (error) { message(error.message, true); }
}
boot();
