// Optional browser smoke test: requires Playwright and Chromium, not used by the gateway build.
const assert = require("node:assert/strict");
const {spawn} = require("node:child_process");
const {once} = require("node:events");
const {resolve} = require("node:path");
const {chromium} = require("playwright");

const url = "http://127.0.0.1:4173/";
const fixture = resolve(__dirname, "console-preview.mjs");
const visible = locator => locator.waitFor({state: "visible", timeout: 5000});
const heading = (page, name) => visible(page.getByRole("heading", {name, exact: true}));
const button = (page, name) => page.getByRole("button", {name, exact: true});
const text = (page, value) => visible(page.getByText(value, {exact: true}).first());
const go = (page, hash) => page.locator(`nav a[href="#${hash}"]`).click();

async function withPreview(browser, flags, viewport, check) {
  const preview = spawn(process.execPath, [fixture, ...flags], {stdio: ["ignore", "pipe", "inherit"]});
  const stopped = once(preview, "exit");
  let page;
  try {
    const [ready] = await Promise.race([once(preview.stdout, "data", {signal: AbortSignal.timeout(5000)}), stopped]);
    assert.match(String(ready), /127\.0\.0\.1:4173/, "Preview did not start on port 4173");
    page = await browser.newPage({viewport, locale: "zh-CN"});
    const failures = [];
    page.on("pageerror", error => failures.push(error.message));
    page.on("console", message => {
      const expectedMissingSecret = message.location().url.endsWith("/copy-secret") && message.text().includes("status of 409");
      if (message.type() === "error" && !message.text().includes("status of 405") && !expectedMissingSecret) failures.push(message.text());
    });
    await page.route("**/*", async route => {
      if (route.request().url().startsWith(url)) return route.continue();
      failures.push("Unexpected network request: " + route.request().url());
      return route.abort();
    });
    await check(page);
    assert.deepEqual(failures, []);
  } finally {
    if (page) await page.close();
    if (preview.exitCode === null) preview.kill("SIGTERM");
    await stopped;
  }
}

(async () => {
  const browser = await chromium.launch();
  try {
    await withPreview(browser, [], {width: 1440, height: 900}, async page => {
      await page.goto(url);
      await heading(page, "交易提交未暂停");
      assert.deepEqual(await page.locator(".metric-number").allTextContents(), ["3", "2", "1", "1"]);
      await page.locator('.quick-link[href="#signals"]').click();
      await page.getByRole("row", {name: /sample-btc-012/}).getByRole("button", {name: "查看详情"}).click();
      await text(page, "任务完成");
      await text(page, "已成交");
      await button(page, "补下单").click();
      const dialog = page.getByRole("dialog");
      await dialog.getByLabel("订单类型").selectOption("limit");
      await dialog.getByLabel("限价（USDT）").fill("100.1");
      await dialog.getByRole("button", {name: "确认补下单"}).click();
      await text(page, "本地预览为只读，不会保存配置或下单");
      await dialog.getByRole("button", {name: "取消", exact: true}).click();
      await page.getByLabel("交易对").fill("no-match");
      await button(page, "查询").click();
      await text(page, "没有符合条件的信号记录");
      await go(page, "positions");
      await text(page, "4.75875000");
      await text(page, "暂时无法确认当前持仓");
      const okx = page.getByRole("region", {name: "OKX · sample-okx持仓表格"});
      await visible(okx.getByRole("cell", {name: "ETH/USDT:USDT", exact: true}));
      await visible(okx.getByRole("cell", {name: "0.12", exact: true}));
      await visible(page.getByRole("heading", {name: /OKX · sample-okx.*仅查询/}));
      const bybit = page.locator(".positions-groups > .surface").filter({has: page.getByRole("heading", {name: /Bybit · sample-bybit/})});
      assert.equal(await bybit.count(), 1);
      await visible(bybit.getByRole("heading", {name: "USDT 永续持仓", exact: true}));
      await visible(bybit.getByRole("heading", {name: "现货资产", exact: true}));
      await visible(bybit.getByText(/统一账户余额可用作保证金/));
      const spot = bybit.getByRole("region", {name: "Bybit · sample-bybit现货资产表格"});
      const rowCells = label => spot.getByRole("row").filter({has: page.getByRole("cell", {name: label, exact: true})}).getByRole("cell");
      assert.deepEqual(await rowCells("USDT").allTextContents(), ["USDT", "750", "—", "750"]);
      assert.deepEqual(await rowCells("ATONE").allTextContents(), ["ATONE", "2", "—", "1"]);
      assert.deepEqual(await rowCells("UNPRICED").allTextContents(), ["UNPRICED", "0.00001", "—", "—"]);
      const dust = bybit.locator("details.spot-dust");
      const dustSummary = dust.locator("summary");
      assert.match(await dustSummary.textContent(), /2 项，估值低于 1 USDT/);
      assert.equal(await dust.evaluate(element => element.open), false);
      await dustSummary.click();
      const dustTable = bybit.getByRole("region", {name: "Bybit · sample-bybit小额现货资产表格"});
      await visible(dustTable.getByRole("cell", {name: "DUST", exact: true}));
      const refresh = button(page, "刷新持仓与资产");
      await refresh.click();
      await visible(refresh.and(page.locator(":enabled")));
      await visible(dustTable.getByRole("cell", {name: "XRP", exact: true}));
      await text(page, "与 sample-binance-spot 共用资产，不重复显示");
      const binance = page.getByRole("region", {name: "Binance · sample-binance-spot现货资产表格"});
      await visible(binance.getByRole("cell", {name: "BNB", exact: true}));
      assert.deepEqual(await binance.getByRole("row").last().getByRole("cell").allTextContents(), ["BNB", "0.25", "0", "152.75"]);
      await text(page, "此账户未配置永续持仓查询");
      await text(page, "当前无现货资产");
      const okxSpot = page.getByRole("region", {name: "OKX · sample-okx现货资产表格"});
      await visible(okxSpot.getByRole("cell", {name: "OKB", exact: true}));
      await visible(okxSpot.locator("..").getByText("同步失败", {exact: true}));
      await page.route(url + "console-api/exchange-positions", async route => {
        const response = await route.fetch();
        const {accounts} = await response.json();
        await route.fulfill({response, json: {accounts, spot_unavailable: true}});
      });
      await button(page, "刷新持仓与资产").click();
      await text(page, "暂时无法读取现货资产账户列表。");
      await text(page, "暂时无法确认当前现货资产");
      await visible(okx.getByRole("cell", {name: "ETH/USDT:USDT", exact: true}));
      await page.context().grantPermissions(["clipboard-read", "clipboard-write"], {origin: new URL(url).origin});
      const fixtureSecret = "strategy-secret-browser-fixture-not-real";
      let hasCopy = false;
      let secretRequests = 0;
      await page.route(url + "console-api/strategies/demo-breakout/copy-secret", async route => {
        secretRequests++;
        assert.equal(route.request().method(), "POST");
        assert.equal(route.request().headers()["x-csrf-token"], "preview-only");
        const body = route.request().postDataJSON();
        if (body) {
          assert.deepEqual(body, {secret: fixtureSecret});
          hasCopy = true;
        }
        if (!hasCopy) return route.fulfill({status: 409, json: {code: "strategy_secret_not_saved"}});
        return route.fulfill({json: {secret: fixtureSecret}});
      });
      await go(page, "strategies");
      await visible(button(page, "复制 Secret"));
      assert.equal(secretRequests, 0);
      await button(page, "复制 Secret").click();
      const restore = page.getByRole("dialog", {name: "补录原 Secret"});
      await visible(restore);
      const original = restore.getByLabel("当前 Webhook Secret");
      assert.equal(await original.getAttribute("type"), "password");
      await original.fill(fixtureSecret);
      await button(page, "验证并复制").click();
      await text(page, "已复制 Secret");
      assert.equal(await page.evaluate(() => navigator.clipboard.readText()), fixtureSecret);
      assert.equal(await page.getByText(fixtureSecret, {exact: true}).count(), 0);
      await page.evaluate(() => navigator.clipboard.writeText(""));
      await button(page, "复制 Secret").click();
      await page.waitForFunction(async expected => await navigator.clipboard.readText() === expected, fixtureSecret);
      assert.equal(secretRequests, 3);
      await page.evaluate(() => navigator.clipboard.writeText(""));
      await button(page, "编辑").click();
      await heading(page, "编辑策略 · demo-breakout");
      await button(page, "取消编辑").click();
      await button(page, "新建策略").click();
      await page.getByLabel("策略 ID", {exact: true}).fill("sample-pm-risk");
      const account = page.locator(".editor-form label").filter({hasText: /^交易账户/}).locator("select");
      await account.selectOption("sample-binance-pm");
      const orderLimit = page.getByLabel("启用单笔金额上限");
      const positionLimit = page.getByLabel("启用最大仓位限制");
      const orderCap = page.getByLabel("单笔名义金额上限（USDT）");
      const positionCap = page.getByLabel("仓位上限（基础币）");
      assert.equal(await orderLimit.isChecked(), false);
      assert.equal(await positionLimit.isChecked(), false);
      assert.equal(await orderCap.isDisabled(), true);
      assert.equal(await positionCap.isDisabled(), true);
      await visible(page.getByText(/^开仓使用实时可用保证金的 95%/));
      await orderLimit.check();
      assert.equal(await orderCap.isEnabled(), true);
      assert.equal(await positionCap.isDisabled(), true);
      await orderCap.fill("200");
      await positionLimit.check();
      await positionCap.fill("15");
      await orderLimit.uncheck();
      const pendingSave = page.waitForRequest(request => request.url() === url + "api/v1/strategies" && request.method() === "POST");
      await button(page, "保存策略").click();
      const {enabled, bindings: [saved]} = (await pendingSave).postDataJSON();
      assert.equal(enabled, false);
      assert.equal(saved.margin_budget_only, true);
      assert.equal(saved.quantity_mode, "balance_percent");
      assert.equal(saved.quantity_value, "95");
      assert.equal(saved.max_order_notional, "");
      assert.equal(saved.max_position, "15");
      await text(page, "本地预览为只读，不会保存配置或下单");
      await account.selectOption("sample-binance");
      assert.equal(await orderLimit.isVisible(), false);
      assert.equal(await orderCap.isEnabled(), true);
      await button(page, "取消编辑").click();
      await go(page, "accounts");
      await visible(page.getByRole("cell", {name: /Bybit 示例账户/}));
      await go(page, "notifications");
      await text(page, "示例价格告警");
      await go(page, "administration");
      await heading(page, "最近操作记录");
      await button(page, "退出登录").click();
      await heading(page, "管理员登录");
      await page.getByLabel("用户名").fill("demo-operator");
      await page.getByLabel("密码").fill("fake-preview-password");
      await button(page, "登录").click();
      await heading(page, "最近操作记录");
    });
    await withPreview(browser, ["--paused", "--empty", "--local"], {width: 320, height: 720}, async page => {
      await page.goto(url);
      await heading(page, "交易提交已暂停");
      await text(page, "当前没有待处理任务或近期异常");
      assert.deepEqual(await page.locator(".metric-number").allTextContents(), ["0", "0", "0", "0"]);
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320);
      const menu = button(page, "展开或收起导航");
      await menu.click();
      assert.equal(await menu.getAttribute("aria-expanded"), "true");
      assert(!await page.locator("#administration-link").isVisible());
      await go(page, "positions");
      assert.equal(await menu.getAttribute("aria-expanded"), "false");
      await text(page, "当前没有配置交易所账户");
    });
    await withPreview(browser, [], {width: 320, height: 720}, async page => {
      await page.goto(url + "#positions");
      const spot = page.getByRole("region", {name: "Bybit · sample-bybit现货资产表格"});
      await visible(spot.getByRole("cell", {name: "BTC", exact: true}));
      const summary = page.locator("details.spot-dust summary");
      await summary.focus();
      await page.keyboard.press("Enter");
      const dust = page.getByRole("region", {name: "Bybit · sample-bybit小额现货资产表格"});
      await visible(dust.getByRole("cell", {name: "DUST", exact: true}));
      assert.equal(await page.evaluate(() => document.documentElement.scrollWidth), 320);
    });
    console.log("Console preview smoke test passed (desktop and mobile).");
  } finally { await browser.close(); }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
