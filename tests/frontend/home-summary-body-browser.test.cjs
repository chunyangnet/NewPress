const test = require('node:test');
const assert = require('node:assert/strict');
const http = require('node:http');
const fs = require('node:fs');
const path = require('node:path');
const { setTimeout: pause } = require('node:timers/promises');
const playwright = require('playwright');
const { compile } = require('./helpers/typescript.cjs');

const engine = process.env.NEWPRESS_SUMMARY_BROWSER || 'chromium';
const directory = process.env.NEWPRESS_SUMMARY_EVIDENCE;
const variants = {
  source: compile('frontend/themes/chunnel/home-entry.ts'),
  generated: fs.readFileSync('themes/chunnel/assets/js/chunnel-home.js', 'utf8'),
};
const account = fs.readFileSync('themes/chunnel/assets/js/chunnel-home-account.js', 'utf8');
const fields = ['member-state', 'member-plan', 'member-description', 'membership-until', 'level', 'xp', 'level-next', 'checkin-amount', 'checkin-unit', 'checkin-label', 'checkin-meta', 'checkin-note'];
const evidence = [];

// Real HTTP streams, without browser interception: response cancellation must
// reach the server while the other summary is still able to complete normally.
test(`homepage failed summary response ownership (${engine})`, async t => {
  const browser = await playwright[engine].launch();
  t.after(async () => {
    await browser.close();
    if (directory) {
      fs.mkdirSync(directory, { recursive: true });
      fs.writeFileSync(path.join(directory, `${engine}-summary-body.json`), JSON.stringify(evidence, null, 2) + '\n');
    }
  });
  for (const [variant, code] of Object.entries(variants)) for (const failure of ['unread', 'progression', 'both']) {
    await t.test(`${variant}: ${failure} body is cancelled independently and the next refresh recovers`, async s => {
      let recovery = false;
      const pending = new Map(), failed = [], successful = [], requests = [], errors = [], unexpected = [];
      const row = { engine, variant, failure, failed, successful, requests, errors, unexpected, passed: false };
      evidence.push(row);
      const json = (response, value) => {
        response.writeHead(200, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' });
        response.end(JSON.stringify(value));
      };
      const server = http.createServer((request, response) => {
        const url = new URL(request.url, 'http://fixture.test');
        requests.push({ path: url.pathname, method: request.method, recovery });
        if (request.method !== 'GET') { unexpected.push(request.method); response.writeHead(405).end(); return; }
        if (url.pathname === '/') {
          response.setHeader('Content-Type', 'text/html; charset=utf-8');
          response.end(`<!doctype html><html lang="zh-CN"><meta charset="utf-8"><link rel="icon" href="data:,"><body>
            <div data-home-guest>访客</div><div data-home-member hidden><span data-home-name></span></div>
            <section data-home-progression data-home-member-card>${fields.map(field => `<span data-home-${field}></span>`).join('')}</section>
            <span data-message-unread-count hidden></span><span data-unread-count hidden></span>
            <script data-home-entry data-home-defer-session="false" src="/js/chunnel-home.js"></script></body></html>`);
          return;
        }
        const asset = { '/js/chunnel-home.js': code, '/js/chunnel-home-account.js': account }[url.pathname];
        if (asset) { response.setHeader('Content-Type', 'application/javascript'); response.end(asset); return; }
        if (url.pathname === '/api/v1/social/session') return json(response, { authenticated: true, id: 7, name: recovery ? '恢复后的账号' : '测试账号' });
        const kind = url.pathname === '/api/v1/social/notice-center/unread' ? 'unread' : url.pathname === '/api/v1/social/progression/home' ? 'progression' : undefined;
        if (!kind) { unexpected.push(url.pathname); response.writeHead(404).end(); return; }
        if (!recovery && (failure === kind || failure === 'both')) {
          const item = { kind, status: 503, closed: false, chunks: 1 };
          failed.push(item);
          response.writeHead(503, { 'Content-Type': 'text/plain', 'Cache-Control': 'no-store' });
          response.write('temporary failure\n');
          const interval = setInterval(() => { item.chunks++; response.write('still streaming\n'); }, 100);
          response.once('close', () => { clearInterval(interval); item.closed = true; });
          return;
        }
        const value = kind === 'unread' ? { user_id: '7', messages: 13, notices: 8 } : {
          user_id: '7', text: Object.fromEntries(fields.map(field => [field, field === 'xp' ? '80 经验' : '测试会员'])), percent: 40, check_in_disabled: false,
        };
        const item = { kind, recovery, closed: false, finished: false };
        successful.push(item);
        response.once('close', () => { item.closed = true; });
        const finish = () => { item.finished = true; json(response, value); };
        if (recovery) finish(); else pending.set(kind, finish);
      });
      await new Promise(resolve => server.listen(0, '127.0.0.1', resolve));
      s.after(async () => { server.closeAllConnections(); await new Promise(resolve => server.close(resolve)); });
      const context = await browser.newContext();
      s.after(() => context.close());
      const page = await context.newPage();
      page.setDefaultTimeout(3000);
      page.on('pageerror', error => errors.push(error.message));
      try {
        await page.goto(`http://127.0.0.1:${server.address().port}/`);
        await page.waitForFunction(() => document.querySelector('[data-home-name]').textContent === '测试账号');
        const until = Date.now() + 1200;
        while (Date.now() < until && (failed.length !== (failure === 'both' ? 2 : 1) || failed.some(item => !item.closed))) await pause(20);
        assert.equal(failed.length, failure === 'both' ? 2 : 1);
        row.failedClosedBeforeCleanup = failed.every(item => item.closed);
        assert.ok(row.failedClosedBeforeCleanup, 'failed HTTP bodies must close before the eight-second request deadline or another interaction');
        assert.ok(successful.every(item => !item.closed && !item.finished), 'cancelling a failed body must leave its healthy sibling pending');
        row.siblingStillPending = successful.length;
        for (const finish of pending.values()) finish();
        if (failure === 'unread') await page.waitForFunction(() => document.querySelector('[data-home-xp]').textContent === '80 经验');
        if (failure === 'progression') await page.waitForFunction(() => document.querySelector('[data-unread-count]').textContent === '8');
        if (failure !== 'unread') await page.waitForFunction(() => document.querySelector('[data-home-member-state]').textContent === '会员状态暂不可用');
        recovery = true;
        await page.evaluate(() => window.dispatchEvent(new Event('online')));
        await page.waitForFunction(() => document.querySelector('[data-home-name]').textContent === '恢复后的账号' && document.querySelector('[data-unread-count]').textContent === '8' && document.querySelector('[data-home-xp]').textContent === '80 经验');
        assert.deepEqual(errors, []);
        assert.deepEqual(unexpected, []);
        row.passed = true;
      } catch (error) { row.failure = error.stack; throw error; }
    });
  }
});
