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
      if (message.type() === "error" && !message.text().includes("status of 405")) failures.push(message.text());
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
      await go(page, "strategies");
      await button(page, "编辑").click();
      await heading(page, "编辑策略 · demo-breakout");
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
      await text(page, "当前没有配置永续合约账户");
    });
    console.log("Console preview smoke test passed (desktop and mobile).");
  } finally { await browser.close(); }
})().catch(error => {
  console.error(error);
  process.exitCode = 1;
});
