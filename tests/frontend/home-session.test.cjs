const test = require('node:test');
const assert = require('node:assert/strict');

const {loadModule} = require('./helpers/typescript.cjs');
const flush = () => new Promise(resolve => setImmediate(resolve));

function fixture({ progression = false, checkin = false, messaging = true, enhanced = false, holdView = false } = {}) {
  const nodes = new Map(), requests = [], timers = new Map(), paints = [], loads = [], resets = [];
  let nextTimer = 0, channel, releaseView, ready = enhanced;
  class Element extends EventTarget {
    constructor() { super(); this.hidden = false; this.textContent = ''; this.attributes = new Map(); }
    getAttribute(key) { return this.attributes.get(key) ?? null; }
    setAttribute(key, value) { this.attributes.set(key, value); }
  }
  const document = new Element(), window = new Element();
  document.readyState = 'complete';
  const node = (selector) => {
    if (!nodes.has(selector)) {
      const element = new Element();
      element.hidden = ['[data-account-menu]', '[data-account-admin]', '[data-account-publish]', '[data-home-member]'].includes(selector);
      nodes.set(selector, element);
    }
    return nodes.get(selector);
  };
  const many = (selector) => ['[data-favorite]', '[data-follow]'].includes(selector) ? [] : selector.split(',').map(part => node(part.trim()));
  document.querySelector = $; document.querySelectorAll = $$;
  const globals = {
    $, $$, document, window, AbortController, URL, location: { origin: 'https://example.test' },
    localStorage: { getItem: () => null },
    BroadcastChannel: class { constructor() { channel = this; } close() { this.closed = true; } },
    setTimeout: (callback, delay) => { timers.set(++nextTimer, { callback, delay }); return nextTimer; },
    clearTimeout: id => timers.delete(id),
    fetch: (url, options) => new Promise((resolve, reject) => {
      requests.push({ url, signal: options.signal, reject, resolve: value => resolve({ ok: true, json: async () => value }) });
    }),
  };
  const {initHomeSession} = loadModule('frontend/themes/chunnel/home-session.ts', globals);
  const {initHomeSessionLoader} = loadModule('frontend/themes/chunnel/home-session-loader.ts', globals);
  initHomeSessionLoader(name => {
    loads.push(name);
    const install = () => {
    window.ChunnelHomeSession = initHomeSession;
    window.ChunnelHomeMember = { reset() { resets.push(true); }, paint(data, owner) { paints.push({ data, owner }); return true; } };
    };
    if (holdView) return new Promise(resolve => { releaseView = () => { install(); resolve(); }; });
    install(); return Promise.resolve();
  }, () => ready, false);
  // The member card is only present when its module is enabled; this fixture
  // models the shell, so skipping progression keeps the unread-index contract.
  function $(selector) {
    if (selector === '[data-messaging-enabled="false"]') return messaging ? null : node(selector);
    return selector.startsWith('[data-home-progression]') && !progression && !checkin ? null : node(selector);
  }
  function $$(selector) { return many(selector); }
  return { document, window, node, requests, timers, channel, paints, loads, resets, releaseView:()=>releaseView(), featuresReady:()=>{ready=true;} };
}

test('deferred initialization after interaction preserves membership refresh without background polling', async () => {
  const f = fixture({ progression: true, enhanced: true });
  assert.equal(f.channel.closed, true);
  f.node('[data-home-checkin-label]').textContent = '本轮已领取';
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
  f.requests[1].resolve({ user_id: '7', messages: 0, notices: 0 });
  f.requests[2].resolve({ account: { user_id: '7' } }); await flush();
  assert.equal(f.paints.length, 1); assert.equal(f.timers.size, 0);
  assert.equal(f.node('[data-home-checkin-label]').textContent, '本轮已领取');
  f.document.dispatchEvent(new Event('chunnel:checkin'));
  assert.equal(f.requests.length, 4);
  f.window.dispatchEvent(new Event('pagehide'));
  assert.equal(f.requests[3].signal.aborted, true);
});

test('read-only homepage session restores identity and unread counts without an enhancement script', async () => {
  const f = fixture();
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'Reader', can_admin: false });
  await flush();
  assert.equal(f.node('[data-account-menu]').hidden, false);
  assert.equal(f.node('[data-account-name]').textContent, 'Reader');
  assert.equal(f.node('[data-account-admin]').hidden, true);
  f.requests[1].resolve({ user_id: '7', messages: 2, notices: 101 });
  await flush();
  assert.equal(f.node('[data-message-unread-count]').textContent, '2');
  assert.equal(f.node('[data-unread-count]').textContent, '99+');
  assert.ok([...f.timers.values()].some(timer => timer.delay === 30000));
});

test('anonymous reading does not start background session polling', async () => {
  const f = fixture(); f.requests[0].resolve({ authenticated: false }); await flush();
  assert.equal(f.node('[data-account-menu]').hidden, true);
  assert.equal(f.requests.length, 1); assert.equal(f.timers.size, 0);
});

test('a probed identity initializes account controls without repeating the session request', async () => {
  const f = fixture();
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
  assert.equal(f.node('[data-account-name]').textContent, 'Reader');
  assert.deepEqual(f.requests.map(request => request.url), ['/api/v1/social/session', '/api/v1/social/notice-center/unread']);
  f.requests[1].resolve({ user_id: '7', messages: 2, notices: 1 }); await flush();
  f.channel.onmessage({ data: { type: 'session' } });
  assert.equal(f.requests[2].url, '/api/v1/social/session', 'later refreshes must read again');
  f.requests[2].resolve({ authenticated: false }); await flush();
  assert.equal(f.node('[data-account-menu]').hidden, true);
});

test('a hidden homepage rejects queued refreshes until BFCache pageshow resumes it', async () => {
  const f = fixture({progression:true}), original = f.requests[0];
  f.window.dispatchEvent(new Event('pagehide'));
  f.window.dispatchEvent(new Event('online'));
  f.channel.onmessage({data:{type:'session'}});
  f.document.dispatchEvent(new Event('chunnel:checkin'));
  assert.equal(f.requests.length, 1, 'retired documents cannot start more reads');
  assert.equal(original.signal.aborted, true);
  original.resolve({authenticated:true,id:7,name:'Old page'}); await flush();
  assert.equal(f.requests.length, 1, 'a late session body cannot fan out private reads');
  assert.equal(f.timers.size, 0);
  f.window.dispatchEvent(Object.assign(new Event('pageshow'), { persisted: true }));
  assert.equal(f.requests.length, 2);
  f.requests[1].resolve({authenticated:false}); await flush();
  assert.equal(f.node('[data-account-menu]').hidden, true);
});

test('disabled messaging skips private APIs while keeping notifications and membership in sync', async () => {
  const f = fixture({ messaging: false, progression: true });
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
  assert.deepEqual(f.requests.map(request => request.url), [
    '/api/v1/social/session', '/api/v1/social/notice-center/unread', '/api/v1/social/progression/home',
  ]);
  f.requests[1].resolve({ user_id: '7', messages: 0, notices: 3 });
  f.requests[2].resolve({ account: { user_id: '7' } }); await flush();
  assert.equal(f.node('[data-message-unread-count]').hidden, true);
  assert.equal(f.node('[data-unread-count]').textContent, '3');
  assert.equal(f.node('[data-menu-unread]').hidden, false);
  assert.deepEqual(f.paints.map(paint => paint.owner), [7]);
});

test('a standalone progression check-in card synchronizes without a membership card', async () => {
  const f = fixture({ checkin: true });
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
  assert.equal(f.requests[2].url, '/api/v1/social/progression/home');
  f.requests[1].resolve({ user_id: '7', messages: 0, notices: 0 });
  f.requests[2].resolve({ user_id: '7', check_in_disabled: true }); await flush();
  assert.deepEqual(f.paints.map(paint => paint.owner), [7]);
});

test('management and writing links require authenticated capabilities and disappear after logout', async () => {
  const f = fixture();
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'Editor', can_admin: true, can_publish: true });
  await flush();
  assert.equal(f.node('[data-account-admin]').hidden, false);
  assert.equal(f.node('[data-account-publish]').hidden, false);
  f.requests[1].resolve({ user_id: '7', messages: 0, notices: 0 }); await flush();
  f.channel.onmessage({ data: { type: 'session' } });
  f.requests[2].resolve({ authenticated: false, can_admin: true, can_publish: true }); await flush();
  assert.equal(f.node('[data-account-menu]').hidden, true);
  assert.equal(f.node('[data-account-admin]').hidden, true);
  assert.equal(f.node('[data-account-publish]').hidden, true);
  assert.equal(f.node('[data-home-checkin-label]').textContent, '登录后签到');
  assert.equal(f.resets.length, 2);
});

test('a different identity clears prior membership before its summary read completes', async () => {
  const f = fixture({ progression: true });
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'First reader' }); await flush();
  f.requests[1].resolve({ user_id: '7', messages: 2, notices: 3 }); f.requests[2].resolve({ user_id: '7' }); await flush();
  const before = f.resets.length;
  f.channel.onmessage(); f.requests[3].resolve({ authenticated: true, id: 8, name: 'Next reader' }); await flush();
  assert.equal(f.resets.length, before + 1);
  assert.equal(f.node('[data-home-member-state]').textContent, '正在同步会员状态');
  assert.equal(f.node('[data-message-unread-count]').hidden, true);
  assert.equal(f.node('[data-unread-count]').hidden, true);
  assert.equal(f.node('[data-unread-dot]').hidden, true);
  assert.equal(f.node('[data-menu-unread]').hidden, true);
  f.requests[4].resolve({ user_id: '8', messages: 0, notices: 0 }); f.requests[5].resolve(null); await flush();
  assert.equal(f.node('[data-home-member-state]').textContent, '会员状态暂不可用');
  assert.equal(f.node('[data-home-member-state]').hidden, false);
});

test('a role downgrade hides privileged links while retaining the reader account menu', async () => {
  const f = fixture();
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'Editor', can_admin: true, can_publish: true });
  await flush();
  f.requests[1].resolve({ user_id: '7', messages: 0, notices: 0 }); await flush();
  f.channel.onmessage({ data: { type: 'session' } });
  f.requests[2].resolve({ authenticated: true, id: 7, name: 'Reader', can_admin: false, can_publish: false }); await flush();
  assert.equal(f.node('[data-account-menu]').hidden, false);
  assert.equal(f.node('[data-account-admin]').hidden, true);
  assert.equal(f.node('[data-account-publish]').hidden, true);
});

test('the collapsed mobile menu exposes unread messages even without notifications', async () => {
  const f = fixture(); f.requests[0].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
  f.requests[1].resolve({ user_id: '7', messages: 2, notices: 0 }); await flush();
  assert.equal(f.node('[data-menu-unread]').hidden, false);
  assert.equal(f.node('[data-unread-dot]').hidden, true);
});

test('cross-tab identity refresh cannot be overwritten by an earlier session body', async () => {
  const f = fixture(), older = f.requests[0];
  f.channel.onmessage({ data: { type: 'session' } });
  assert.equal(older.signal.aborted, true);
  f.requests[1].resolve({ authenticated: true, id: 8, name: 'New reader' }); await flush();
  older.resolve({ authenticated: false }); await flush();
  assert.equal(f.node('[data-account-name]').textContent, 'New reader');
  assert.equal(f.node('[data-account-menu]').hidden, false);
});

test('full module handoff aborts pending reads, stops polling and closes the lightweight channel', async () => {
  const f = fixture(); f.node('[data-account-name]').textContent = 'Full module identity';
  f.window.ChunnelHome.stop();
  assert.equal(f.requests[0].signal.aborted, true);
  assert.equal(f.channel.closed, true);
  f.requests[0].resolve({ authenticated: true, id: 9, name: 'Stale bootstrap' }); await flush();
  assert.equal(f.node('[data-account-name]').textContent, 'Full module identity');
  assert.equal(f.requests.length, 1); assert.equal(f.timers.size, 0);
});

test('timeout covers the session response body and suppresses late identity changes', async () => {
  const f = fixture(); f.node('[data-account-menu]').hidden = true;
  [...f.timers.values()].find(timer => timer.delay === 8000).callback();
  assert.equal(f.requests[0].signal.aborted, true);
  f.requests[0].resolve({ authenticated: true, id: 10, name: 'Late reader' }); await flush();
  assert.equal(f.node('[data-account-menu]').hidden, true);
});

test('member and unread reads get a fresh bounded deadline after identity completes', async () => {
  const f = fixture({ progression: true });
  const identityDeadline = [...f.timers.keys()][0];
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
  assert.equal(f.requests.length, 3);
  assert.equal(f.timers.has(identityDeadline), false);
  const reads = [...f.timers.values()].filter(timer => timer.delay === 8000);
  assert.equal(reads.length, 1);
  reads[0].callback();
  assert.ok(f.requests.slice(1).every(request => request.signal.aborted));
  f.requests[1].resolve({ user_id: '7', messages: 50, notices: 60 });
  f.requests[2].resolve({ account: { user_id: '7' } }); await flush();
  assert.equal(f.paints.length, 0, 'late membership cannot overwrite the visible account');
  assert.equal(f.node('[data-unread-count]').hidden, true);
  assert.ok([...f.timers.values()].some(timer => timer.delay === 30000));
});

for (const value of [null, [], 'bad response', {}, { authenticated: 'true', id: 9 },
  ...[0, -1, 1.5, '9', Number.MAX_SAFE_INTEGER + 1].map(id => ({ authenticated: true, id }))]) {
  test(`malformed session ${JSON.stringify(value)} preserves the last valid identity and schedules a retry`, async () => {
    const f = fixture();
    f.requests[0].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
    f.requests[1].resolve({ user_id: '7', messages: 2, notices: 3 }); await flush();
    f.channel.onmessage({ data: { type: 'session' } });
    f.requests[2].resolve(value); await flush();
    assert.equal(f.node('[data-account-name]').textContent, 'Reader');
    assert.equal(f.node('[data-home-name]').textContent, 'Reader');
    assert.equal(f.node('[data-account-menu]').hidden, false);
    assert.equal(f.node('[data-message-unread-count]').textContent, '2');
    assert.equal(f.requests.length, 3);
    assert.ok([...f.timers.values()].some(timer => timer.delay === 30000));
  });
}

test('anonymous responses clear all identity text even when unrelated identity fields remain', async () => {
  const f = fixture();
  f.requests[0].resolve({ authenticated: false, id: 7, name: 'Old user', can_admin: true }); await flush();
  for (const selector of ['[data-home-name]', '[data-account-name]', '[data-home-member-avatar]', '[data-account-avatar]']) {
    assert.equal(f.node(selector).textContent, '');
  }
  assert.equal(f.node('[data-account-admin]').hidden, true);
  assert.equal(f.loads.length, 0); assert.equal(f.timers.size, 0);
});

test('an identity switch suppresses the previous member response before its delayed body resolves', async () => {
  const f = fixture({ progression: true });
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'Old reader' }); await flush();
  f.requests[1].resolve({ user_id: '7', messages: 2, notices: 3 });
  const oldMember = f.requests[2];
  f.channel.onmessage({ data: { type: 'session' } });
  f.requests[3].resolve({ authenticated: true, id: 8, name: 'New reader' }); await flush();
  f.requests[4].resolve({ user_id: '8', messages: 1, notices: 0 });
  f.requests[5].resolve({ account: { user_id: '8' } }); await flush();
  oldMember.resolve({ account: { user_id: '7' } }); await flush();
  assert.equal(oldMember.signal.aborted, true);
  assert.deepEqual(f.paints.map(paint => paint.owner), [8]);
  assert.equal(f.node('[data-home-name]').textContent, 'New reader');
});

test('a repeated session read preserves the already synchronized check-in label', async () => {
  const f = fixture({ progression: true });
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
  f.requests[1].resolve({ user_id: '7', messages: 0, notices: 0 });
  f.requests[2].resolve({ account: { user_id: '7' } }); await flush();
  f.node('[data-home-checkin-label]').textContent = '本轮已领取';
  f.channel.onmessage({ data: { type: 'session' } });
  f.requests[3].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
  assert.equal(f.node('[data-home-checkin-label]').textContent, '本轮已领取');
  assert.deepEqual(f.loads, ['chunnel-home-account.js']);
});

test('full module handoff still permits a check-in event to refresh member display without restarting polling', async () => {
  const f = fixture({ progression: true });
  f.window.ChunnelHome.stop();
  f.document.dispatchEvent(new Event('chunnel:checkin'));
  f.requests[1].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
  f.requests[2].resolve({ user_id: '7', messages: 0, notices: 0 });
  f.requests[3].resolve({ account: { user_id: '7' } }); await flush();
  f.requests[0].resolve({ authenticated: false }); await flush();
  assert.deepEqual(f.paints.map(paint => paint.owner), [7]);
  assert.equal(f.timers.size, 0);
  assert.equal(f.channel.closed, true);
});

test('membership refresh after handoff cannot replace a confirmed reward label when the read fails',async()=>{
  const f=fixture({progression:true});f.featuresReady();f.window.ChunnelHome.stop();
  f.node('[data-home-checkin-label]').textContent='本轮已领取';
  f.document.dispatchEvent(new Event('chunnel:checkin'));
  f.requests[1].resolve({authenticated:true,id:7,name:'Reader'});await flush();
  f.requests[2].resolve({ user_id: '7', messages: 0, notices: 0 });f.requests[3].resolve(null);await flush();
  f.requests[0].resolve({authenticated:false});await flush();
  assert.equal(f.node('[data-home-checkin-label]').textContent,'本轮已领取');assert.equal(f.paints.length,0);assert.equal(f.timers.size,0);
});

test('leaving the page after handoff aborts reward-driven reads and ignores their late bodies', async () => {
  const f = fixture({ progression: true });
  f.featuresReady(); f.window.ChunnelHome.stop();
  f.document.dispatchEvent(new Event('chunnel:checkin'));
  f.requests[1].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
  const pending = f.requests.slice(2);
  assert.equal(pending.length, 2);
  f.window.dispatchEvent(new Event('pagehide'));
  assert.ok(pending.every(request => request.signal.aborted));
  pending[0].resolve({ user_id: '7', messages: 6, notices: 8 });
  pending[1].resolve({ account: { user_id: '7' } }); await flush();
  f.requests[0].resolve({ authenticated: false }); await flush();
  assert.equal(f.paints.length, 0);
  assert.equal(f.node('[data-unread-count]').textContent, '0');
  assert.equal(f.node('[data-unread-count]').hidden, true);
  assert.equal(f.timers.size, 0);
});

test('membership paints while the unread summary is still pending, and survives its failure', async () => {
  const f = fixture({ progression: true });
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
  f.requests[2].resolve({ user_id: '7' }); await flush();
  assert.deepEqual(f.paints.map(paint => paint.owner), [7]);
  f.requests[1].reject(new Error('unread service unavailable')); await flush();
  assert.deepEqual(f.paints.map(paint => paint.owner), [7]);
  assert.ok([...f.timers.values()].some(timer => timer.delay === 30000));
});

test('unread badges paint before membership and survive its failure', async () => {
  const f = fixture({ progression: true });
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
  f.requests[1].resolve({ user_id: '7', messages: 5, notices: 9 }); await flush();
  assert.equal(f.node('[data-message-unread-count]').textContent, '5');
  assert.equal(f.node('[data-unread-count]').textContent, '9');
  f.requests[2].reject(new Error('membership unavailable')); await flush();
  assert.equal(f.node('[data-home-member-state]').textContent, '会员状态暂不可用');
  assert.equal(f.node('[data-unread-count]').textContent, '9');
});

test('partial counts preserve only the current account and later zero clears its badges', async () => {
  const f = fixture();
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'First' }); await flush();
  f.requests[1].resolve({ user_id: '7', messages: 2, notices: 3 }); await flush();
  f.channel.onmessage(); f.requests[2].resolve({ authenticated: true, id: 7, name: 'First' }); await flush();
  f.requests[3].resolve({ user_id: '7', messages: 4, notices: null }); await flush();
  assert.equal(f.node('[data-message-unread-count]').textContent, '4');
  assert.equal(f.node('[data-unread-count]').textContent, '3');
  f.channel.onmessage(); f.requests[4].resolve({ authenticated: true, id: 8, name: 'Second' }); await flush();
  f.requests[5].resolve({ user_id: '8', messages: 1, notices: null }); await flush();
  assert.equal(f.node('[data-message-unread-count]').textContent, '1');
  assert.equal(f.node('[data-unread-count]').hidden, true);
  assert.equal(f.node('[data-menu-unread]').hidden, false);
  f.channel.onmessage(); f.requests[6].resolve({ authenticated: true, id: 8, name: 'Second' }); await flush();
  f.requests[7].resolve({ user_id: '8', messages: 0, notices: 0 }); await flush();
  assert.equal(f.node('[data-menu-unread]').hidden, true);
  assert.equal(f.node('[data-message-unread-count]').hidden, true);
  assert.equal(f.node('[data-drawer-open="message-drawer"]').attributes.get('aria-label'), '打开私信');
});

test('a count response for another account cannot populate the current account', async () => {
  const f = fixture();
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'Current' }); await flush();
  f.requests[1].resolve({ user_id: '8', messages: 99, notices: 99 }); await flush();
  assert.equal(f.node('[data-message-unread-count]').hidden, true);
  assert.equal(f.node('[data-unread-count]').hidden, true);
});

for (const invalid of [null, undefined, -1, 1.5, '2', Number.MAX_SAFE_INTEGER + 1]) {
  test(`invalid count ${String(invalid)} keeps the last valid value`, async () => {
    const f = fixture();
    f.requests[0].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
    f.requests[1].resolve({ user_id: '7', messages: 2, notices: 3 }); await flush();
    f.channel.onmessage(); f.requests[2].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
    f.requests[3].resolve({ user_id: '7', messages: invalid, notices: invalid }); await flush();
    assert.equal(f.node('[data-message-unread-count]').textContent, '2');
    assert.equal(f.node('[data-unread-count]').textContent, '3');
  });
}

test('confirmed member data and the account display download overlap on a cold homepage', async () => {
  const f = fixture({ progression: true, holdView: true });
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
  assert.deepEqual(f.requests.slice(1).map(r => r.url), ['/api/v1/social/notice-center/unread', '/api/v1/social/progression/home']);
  f.requests[1].resolve({ user_id: '7', messages: 4, notices: 6 });
  f.requests[2].resolve({ user_id: '7' }); await flush();
  assert.equal(f.paints.length, 0);
  f.releaseView(); await flush();
  assert.equal(f.node('[data-account-name]').textContent, 'Reader');
  assert.equal(f.node('[data-unread-count]').textContent, '6');
  assert.deepEqual(f.paints.map(x => x.owner), [7]);
  assert.equal(f.requests.length, 3);
});

test('summary timeouts during a slow account download still show the confirmed reader and allow a fresh retry', async () => {
  const f = fixture({ progression: true, holdView: true });
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
  const deadline = [...f.timers.values()].find(timer => timer.delay === 8000);
  deadline.callback();
  assert.ok(f.requests.slice(1).every(r => r.signal.aborted));
  f.requests[1].resolve({ user_id: '7', notices: 99 }); f.requests[2].reject(new Error('timeout'));
  f.releaseView(); await flush();
  assert.equal(f.node('[data-account-name]').textContent, 'Reader');
  assert.equal(f.node('[data-unread-count]').hidden, true);
  assert.equal(f.paints.length, 0);
  f.channel.onmessage(); f.requests[3].resolve({ authenticated: true, id: 7, name: 'Reader' }); await flush();
  assert.ok(f.requests.slice(4).every(r => !r.signal.aborted));
  f.requests[4].resolve({ user_id: '7', notices: 2 }); f.requests[5].resolve({ user_id: '7' }); await flush();
  assert.equal(f.node('[data-unread-count]').textContent, '2');
  assert.deepEqual(f.paints.map(x => x.owner), [7]);
});

test('a logout in another tab discards summaries that completed before the account script', async () => {
  const f = fixture({ progression: true, holdView: true });
  f.requests[0].resolve({ authenticated: true, id: 7, name: 'Previous reader' }); await flush();
  f.requests[1].resolve({ user_id: '7', notices: 8 }); f.requests[2].resolve({ user_id: '7' }); await flush();
  f.channel.onmessage(); f.requests[3].resolve({ authenticated: false }); await flush();
  f.releaseView(); await flush();
  assert.equal(f.node('[data-account-menu]').hidden, true);
  assert.equal(f.node('[data-account-name]').textContent, '');
  assert.equal(f.paints.length, 0);
  assert.equal(f.timers.size, 0);
});
