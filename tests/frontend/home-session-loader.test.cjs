const test = require('node:test');
const assert = require('node:assert/strict');
const { loadModule } = require('./helpers/typescript.cjs');
const flush = () => new Promise(resolve => setImmediate(resolve));

function fixture({ deferred = true, complete = false, hidden = false, preferences = false, autoIdentity = { authenticated: true, id: 7 }, member = false, controls = ['favorite', 'follow'] } = {}) {
  const summaries = [];
  const window = new EventTarget(), document = new EventTarget(), timers = new Map(), loads = [], requests = [], scripts = new Map();
  document.querySelector = selector => (selector === '[data-home-progression]' ? member : controls.some(name => selector === `[data-${name}]`)) ? {} : null;
  document.readyState = complete ? 'complete' : 'interactive'; document.hidden = hidden;
  let next = 0, initialized = 0, ready = false, enhanced = false, seed, channel, paints = 0, preferencePaints = 0;
  const { initHomeSessionLoader } = loadModule('frontend/themes/chunnel/home-session-loader.ts', {
    window, document, AbortController,
    CustomEvent: class extends Event { constructor(type, options) { super(type); this.detail = options?.detail; } },
    localStorage: { getItem: () => typeof preferences === 'string' ? preferences : preferences ? '{"saved":[{"url":"/posts/a","title":"A"}]}' : null },
    BroadcastChannel: class { constructor() { channel = this; } close() { this.closed = true; } },
    fetch: (url, options) => new Promise((resolve, reject) => {
      if (!url.endsWith('/session')) { summaries.push(url); resolve({ok: true, json: async () => ({user_id: '7'})}); return; }
      requests.push({ url, signal: options.signal, reject, resolve: (value, ok = true) => resolve({ ok, json: async () => value }) });
      if (autoIdentity) requests.at(-1).resolve(autoIdentity);
    }),
    setTimeout(callback, delay) { timers.set(++next, { callback, delay }); return next; },
    clearTimeout(id) { timers.delete(id); },
  });
  initHomeSessionLoader((name, check) => {
    if (check()) return Promise.resolve();
    if (!scripts.has(name)) scripts.set(name, new Promise((resolve, reject) => loads.push({ name, reject(error) { scripts.delete(name); reject(error); }, resolve() {
      if (name === 'chunnel-home-preferences.js') { window.ChunnelHomePreferences = () => { preferencePaints++; }; resolve(); return; }
      if (name === 'chunnel-home-account.js') window.ChunnelHomeMember = {};
      window.ChunnelHomeSession = isReady => {
        initialized++; enhanced = isReady();
        return { preferences() { preferencePaints++; }, async paint(value) { seed = value; paints++; } };
      }; resolve();
    } })));
    return scripts.get(name);
  }, () => ready, deferred);
  return {
    window, document, loads, timers, requests, summaries, channel, get initialized() { return initialized; }, get enhanced() { return enhanced; }, get seed() { return seed; },
    get paints() { return paints; }, get preferencePaints() { return preferencePaints; },
    savePreferences(value = true) { preferences = value; },
    setControls(value) { controls = value; },
    addMember() { member = true; },
    handoff() { ready = true; },
    emit(target, type, fields = {}) { target.dispatchEvent(Object.assign(new Event(type), fields)); },
    fire(delay) {
      const [id, timer] = [...timers].find(([, value]) => value.delay === delay) || [];
      assert.ok(timer, `missing ${delay}ms timer`); timers.delete(id); timer.callback();
    },
  };
}

for (const [key, control, other] of [['saved', 'favorite', 'follow'], ['following', 'follow', 'favorite']]) {
  for (const controls of [[], [other]]) test(`${key} preferences wait for a matching ${control} control (${controls})`, async () => {
    const f = fixture({ complete: true, preferences: JSON.stringify({ [key]: ['stored'] }), controls, autoIdentity: null });
    assert.equal(f.loads.length, 0);
    f.emit(f.window, 'storage', { key: 'chunnel.preferences' });
    assert.equal(f.loads.length, 0);
    f.setControls([control]); f.window.ChunnelHome.refreshFeed();
    assert.deepEqual(f.loads.map(row => row.name), ['chunnel-home-preferences.js']);
    assert.equal(f.requests.length, 1); assert.equal(f.requests[0].signal.aborted, false);
    f.window.ChunnelHome.refreshFeed(); assert.equal(f.loads.length, 1);
    f.loads[0].resolve(); await flush(); assert.equal(f.preferencePaints, 1);
    f.savePreferences(false); f.window.ChunnelHome.refreshFeed();
    assert.equal(f.preferencePaints, 2, 'clearing the final item still paints existing controls');
  });
}

test('a feed refresh can initialize preferences first saved after startup', async () => {
  const f = fixture({ complete: true, autoIdentity: { authenticated: false } }); await flush();
  assert.equal(f.loads.length, 0);
  f.savePreferences(); f.window.ChunnelHome.refreshFeed();
  assert.equal(f.loads.length, 1);
  f.loads[0].resolve(); await flush(); assert.equal(f.preferencePaints, 1);
});

test('preference retry rechecks current controls and preserves later feed activation', async () => {
  const f = fixture({ complete: true, preferences: true, autoIdentity: null });
  f.loads[0].reject(new Error('offline')); await flush();
  f.setControls([]); f.fire(30000);
  assert.equal(f.loads.length, 1, 'removed controls retire the obsolete retry');
  assert.equal([...f.timers.values()].some(timer => timer.delay === 30000), false);
  f.setControls(['favorite']); f.window.ChunnelHome.refreshFeed();
  assert.equal(f.loads.length, 2); assert.equal(f.requests[0].signal.aborted, false);
  f.loads[1].resolve(); await flush(); assert.equal(f.preferencePaints, 1);
});

test('a paused feed waits for page restoration before its first preference download', async () => {
  const f = fixture({ complete: true, preferences: true, controls: [], autoIdentity: { authenticated: false } }); await flush();
  f.emit(f.window, 'pagehide'); f.setControls(['favorite']); f.window.ChunnelHome.refreshFeed();
  assert.equal(f.loads.length, 0);
  f.emit(f.window, 'pageshow', { persisted: true }); await flush();
  assert.equal(f.loads.length, 1); f.loads[0].resolve(); await flush();
  assert.equal(f.preferencePaints, 1);
});

test('enhanced feed refresh remains available after the initial loader retires', async () => {
  const f = fixture({ complete: true, preferences: true, controls: [], autoIdentity: { authenticated: false } }); await flush();
  let notices = 0; f.document.addEventListener('chunnel:guest-preferences', () => notices++);
  f.handoff(); f.window.ChunnelHome.stop(); f.setControls(['favorite']); f.window.ChunnelHome.refreshFeed();
  assert.equal(notices, 1); assert.equal(f.loads.length, 0);
});

test('deferred account code waits for page resources and keeps one request owner after painting', async () => {
  const f = fixture();
  assert.equal(f.loads.length, 0);
  f.emit(f.window, 'pageshow', { persisted: false });
  assert.equal(f.loads.length, 0);
  f.document.readyState = 'complete'; f.emit(f.window, 'load'); await flush();
  assert.equal(f.loads[0].name, 'chunnel-home-session.js');
  f.emit(f.window, 'online');
  assert.equal(f.loads.length, 1);
  f.loads[0].resolve(); await flush();
  f.emit(f.window, 'online'); f.emit(f.document, 'visibilitychange'); await flush();
  assert.equal(f.initialized, 1); assert.deepEqual([...f.timers.values()].map(t => t.delay), [30000]);
  assert.equal(f.channel.closed, undefined);
});

for (const options of [{ deferred: false }, { complete: true }]) {
  test(`immediate account loading for ${JSON.stringify(options)}`, async () => {
    const f = fixture(options); await flush();
    assert.equal(f.loads.length, 1);
    f.loads[0].resolve(); await flush();
    assert.equal(f.initialized, 1);
  });
}

test('a slow resource cannot delay account loading beyond three seconds', async () => {
  const f = fixture(); f.fire(3000); await flush();
  assert.equal(f.document.readyState, 'interactive'); assert.equal(f.loads.length, 1);
  f.loads[0].resolve(); await flush(); assert.equal(f.initialized, 1);
});

for (const deferred of [false, true]) for (const authenticated of [false, true]) {
  test(`page load does not repeat an already completed identity read (deferred=${deferred}, authenticated=${authenticated})`, async () => {
    const f = fixture({ deferred, autoIdentity: { authenticated, id: 7 } });
    if (deferred) f.fire(3000);
    await flush();
    if (authenticated) { f.loads[0].resolve(); await flush(); }
    const requests = f.requests.length, paints = f.paints, timers = [...f.timers.keys()];
    assert.equal(requests, 1);
    f.document.readyState = 'complete'; f.emit(f.window, 'load'); await flush();
    assert.equal(f.requests.length, requests);
    assert.equal(f.paints, paints);
    assert.deepEqual([...f.timers.keys()], timers, 'load must preserve the existing polling deadline');
    f.emit(f.window, 'online'); await flush();
    assert.equal(f.requests.length, requests + 1, 'actual connectivity changes still refresh identity');
  });
}

test('page load preserves recovery after an initial identity failure', async () => {
  const f = fixture({ deferred: false, autoIdentity: null });
  f.requests[0].reject(new Error('offline')); await flush();
  const timers = [...f.timers.keys()];
  f.document.readyState = 'complete'; f.emit(f.window, 'load'); await flush();
  assert.equal(f.requests.length, 1);
  assert.deepEqual([...f.timers.keys()], timers);
  f.fire(30000); assert.equal(f.requests.length, 2);
});

test('an earlier interaction retains member refreshes in enhanced mode', async () => {
  const f = fixture({ autoIdentity: { authenticated: false } }); f.handoff(); f.fire(3000); await flush();
  assert.equal(f.loads.length, 1);
  f.loads[0].resolve(); await flush();
  assert.equal(f.initialized, 1); assert.equal(f.enhanced, true);
  f.emit(f.window, 'load'); await flush(); assert.equal(f.timers.size, 0);
});

test('a late optional script sees the latest interaction ownership', async () => {
  const f = fixture({ deferred: false }); await flush(); f.handoff();
  f.loads[0].resolve(); await flush();
  assert.equal(f.initialized, 1); assert.equal(f.enhanced, true);
});

test('failed optional code retries and online recovery cancels the retry timer', async () => {
  const f = fixture({ deferred: false }); await flush();
  f.loads[0].reject(new Error('offline')); await flush();
  f.fire(30000); await flush(); assert.equal(f.loads.length, 2);
  f.loads[1].reject(new Error('offline')); await flush();
  f.emit(f.window, 'online'); await flush(); assert.equal(f.loads.length, 3);
  assert.equal(f.timers.size, 0, 'completed identity releases its HTTP deadline while code downloads');
  f.loads[2].resolve(); await flush(); assert.equal(f.initialized, 1);
});

test('hidden tabs wait for visibility, including a script already in flight', async () => {
  const f = fixture({ complete: true, hidden: true });
  assert.equal(f.loads.length, 0);
  f.document.hidden = false; f.emit(f.document, 'visibilitychange'); await flush();
  assert.equal(f.loads.length, 1);
  f.document.hidden = true; f.emit(f.document, 'visibilitychange');
  f.loads[0].resolve(); await flush(); assert.equal(f.initialized, 0);
  f.document.hidden = false; f.emit(f.document, 'visibilitychange'); await flush();
  assert.equal(f.initialized, 1); assert.equal(f.loads.length, 1);
});

test('navigation cancels scheduled work and bfcache restore resumes it', async () => {
  const f = fixture(); f.emit(f.window, 'pagehide');
  assert.equal(f.timers.size, 0);
  f.emit(f.window, 'load'); assert.equal(f.loads.length, 0);
  f.document.readyState = 'complete'; f.emit(f.window, 'pageshow', { persisted: true }); await flush();
  assert.equal(f.loads.length, 1);
  f.emit(f.window, 'pagehide'); f.loads[0].resolve(); await flush();
  assert.equal(f.initialized, 0);
  f.emit(f.window, 'pageshow', { persisted: true }); await flush();
  assert.equal(f.initialized, 1);
});

test('a fresh anonymous reader checks identity without downloading a session runtime or polling', async () => {
  const f = fixture({ complete: true, autoIdentity: null });
  assert.equal(f.requests.length, 1); assert.equal(f.loads.length, 0);
  f.requests[0].resolve({ authenticated: false }); await flush();
  assert.equal(f.loads.length, 0); assert.equal(f.initialized, 0); assert.equal(f.timers.size, 0);
  assert.notEqual(f.channel.closed, true);
});

test('cross-tab login loads the view once and the existing owner keeps refreshing identity', async () => {
  const f = fixture({ complete: true, autoIdentity: null });
  f.requests[0].resolve({ authenticated: false }); await flush();
  f.channel.onmessage();
  const identity = { authenticated: true, id: 7, name: 'Reader' };
  f.requests[1].resolve(identity); await flush();
  assert.equal(f.loads.length, 1); f.loads[0].resolve(); await flush();
  assert.deepEqual(f.seed, identity); assert.equal(f.initialized, 1); assert.notEqual(f.channel.closed, true);
  f.emit(f.window, 'online'); assert.equal(f.requests.length, 3);
  f.requests[2].resolve({ authenticated: false }); await flush();
  assert.equal(f.seed.authenticated, false); assert.equal(f.initialized, 1); assert.equal(f.timers.size, 0);
});

test('changing a saved item in another tab leaves an in-flight identity read alone', async () => {
  const f = fixture({ complete: true, autoIdentity: null });
  f.savePreferences(); f.emit(f.window, 'storage', { key: 'chunnel.preferences' });
  assert.equal(f.requests.length, 1); assert.equal(f.requests[0].signal.aborted, false);
  assert.equal(f.loads[0].name, 'chunnel-home-preferences.js');
  f.loads[0].resolve(); await flush(); assert.equal(f.preferencePaints, 1);
  f.requests[0].resolve({ authenticated: true, id: 7 }); await flush();
  f.loads[1].resolve(); await flush(); assert.equal(f.seed.id, 7);
  f.savePreferences(false); f.emit(f.window, 'storage', { key: 'chunnel.preferences' });
  assert.equal(f.preferencePaints, 2); assert.equal(f.requests.length, 1);
});

for (const raw of ['{}', '{"saved":[],"following":[],"likes":["post:4"]}', '{"following_ids":[5]}', '{"saved":"wrong shape"}', 'corrupt']) {
  test(`no preference runtime or retry for a store with nothing to paint: ${raw}`, async () => {
    const f = fixture({ complete: true, preferences: raw, autoIdentity: { authenticated: false } });
    await flush(); assert.equal(f.loads.length, 0); assert.equal(f.timers.size, 0);
    f.emit(f.window, 'storage', { key: 'chunnel.preferences' });
    assert.equal(f.loads.length, 0); assert.equal(f.requests.length, 1);
    f.savePreferences('{"following":["reader"]}'); f.emit(f.window, 'storage', { key: 'chunnel.preferences' });
    assert.deepEqual(f.loads.map(item => item.name), ['chunnel-home-preferences.js']);
  });
}

test('a failed preference request retries independently of a slow identity read', async () => {
  const f = fixture({ complete: true, preferences: true, autoIdentity: null });
  f.loads[0].reject(new Error('offline')); await flush();
  f.fire(30000); assert.equal(f.requests.length, 1); assert.equal(f.requests[0].signal.aborted, false);
  assert.equal(f.loads.length, 2); f.loads[1].resolve(); await flush();
  assert.equal(f.preferencePaints, 1);
});

test('a feature handoff loads member refresh support even after an anonymous read', async () => {
  const f = fixture({ complete: true, autoIdentity: null });
  f.requests[0].resolve({ authenticated: false }); await flush();
  f.handoff(); f.emit(f.document, 'chunnel:session', { detail: { authenticated: false } });
  assert.equal(f.loads.length, 1); f.loads[0].resolve(); await flush();
  assert.equal(f.enhanced, true); assert.equal(f.requests.length, 1);
  assert.equal(f.seed.authenticated, false);
});

test('local saved items paint before identity returns without loading account or member code', async () => {
  const f = fixture({ complete: true, preferences: true, autoIdentity: null });
  assert.deepEqual(f.loads.map(item => item.name), ['chunnel-home-preferences.js']);
  assert.equal(f.requests.length, 1);
  f.loads[0].resolve(); await flush();
  assert.equal(f.preferencePaints, 1); assert.equal(f.initialized, 0);
  assert.equal(f.requests.length, 1);
  f.requests[0].resolve({ authenticated: false }); await flush();
  assert.equal(f.loads.length, 1); assert.equal(f.timers.size, 0);
  f.savePreferences(false); f.emit(f.window, 'storage', { key: 'chunnel.preferences' });
  assert.equal(f.preferencePaints, 2, 'removing the last saved item still clears its existing UI');
  assert.equal(f.requests.length, 1);
});

test('a member with local saved items downloads preferences and one combined account entry', async () => {
  const f = fixture({ complete: true, preferences: true, member: true });
  f.loads[0].resolve(); await flush();
  assert.equal(f.preferencePaints, 1);
  assert.deepEqual(f.loads.map(item => item.name), ['chunnel-home-preferences.js', 'chunnel-home-account.js']);
  f.loads[1].resolve(); await flush();
  assert.equal(f.initialized, 1); assert.equal(f.seed.id, 7);
  assert.equal(f.requests.length, 1);
});

test('a member without local preferences does not download the preference renderer', async () => {
  const f = fixture({ complete: true, member: true }); await flush();
  assert.deepEqual(f.loads.map(item => item.name), ['chunnel-home-account.js']);
  f.loads[0].resolve(); await flush();
  assert.equal(f.initialized, 1); assert.equal(f.preferencePaints, 0);
});

for (const fail of [false, true]) {
  test(`${fail ? 'failed' : 'pending'} preference code cannot block the authenticated display`, async () => {
    const f = fixture({ complete: true, preferences: true, member: true });
    if (fail) f.loads[0].reject(new Error('offline'));
    await flush();
    assert.deepEqual(f.loads.map(item => item.name), ['chunnel-home-preferences.js', 'chunnel-home-account.js']);
    f.loads[1].resolve(); await flush();
    assert.equal(f.initialized, 1); assert.equal(f.seed.id, 7);
    if (!fail) { f.loads[0].resolve(); await flush(); assert.equal(f.preferencePaints, 1); }
    assert.equal(f.requests.length, 1);
  });
}

test('completed identity reads release their deadline while the local script is still pending', async () => {
  const f = fixture({ complete: true, preferences: true, autoIdentity: { authenticated: false } });
  await flush();
  assert.equal([...f.timers.values()].some(timer => timer.delay === 8000), false);
  f.loads[0].resolve(); await flush();
  assert.equal(f.preferencePaints, 1); assert.equal(f.timers.size, 0);
});

for (const member of [false, true]) {
  test(`completed identity cannot expire while ${member ? 'member' : 'account'} code downloads`, async () => {
    const f = fixture({ complete: true, member }); await flush();
    assert.equal(f.loads.length, 1);
    // Account assets have their own 15-second resource deadline. An already
    // completed identity request must not keep an 8-second abort behind it.
    const stale = [...f.timers.values()].find(timer => timer.delay === 8000);
    if (stale) stale.callback();
    f.loads[0].resolve(); await flush();
    assert.equal(f.initialized, 1);
    assert.equal(f.paints, 1);
    assert.equal(f.seed.id, 7);
    assert.equal(f.requests[0].signal.aborted, false);
  });
}

test('identity timeout cannot discard independent local preferences on the same visible page', async () => {
  const f = fixture({ complete: true, preferences: true, autoIdentity: null });
  f.fire(8000); f.requests[0].reject(new Error('timeout')); await flush();
  f.loads[0].resolve(); await flush();
  assert.equal(f.preferencePaints, 1); assert.equal(f.initialized, 0);
  assert.deepEqual([...f.timers.values()].map(timer => timer.delay), [30000]);
});

test('adding a member card upgrades the display without resetting the existing account owner', async () => {
  const f = fixture({ complete: true }); await flush();
  assert.equal(f.loads[0].name, 'chunnel-home-session.js');
  f.loads[0].resolve(); await flush(); assert.equal(f.initialized, 1);
  f.addMember(); f.channel.onmessage(); await flush();
  assert.equal(f.loads[1].name, 'chunnel-home-account.js');
  f.loads[1].resolve(); await flush();
  assert.equal(f.initialized, 1); assert.equal(f.paints, 2);
});

test('late preferences cannot paint a page that left, and restore paints the current local state', async () => {
  const f = fixture({ complete: true, preferences: true, autoIdentity: null });
  f.emit(f.window, 'pagehide'); f.loads[0].resolve(); await flush();
  assert.equal(f.preferencePaints, 0); assert.equal(f.requests.length, 1);
  assert.equal(f.requests[0].signal.aborted, true);
  f.requests[0].resolve({ authenticated: true, id: 99 }); await flush();
  assert.equal(f.initialized, 0);
  f.savePreferences(false); f.emit(f.window, 'pageshow', { persisted: true }); await flush();
  assert.equal(f.preferencePaints, 1); assert.equal(f.loads.length, 1);
  f.requests[1].resolve({ authenticated: false }); await flush();
  assert.equal(f.timers.size, 0);
});

test('preferences that finish after an interaction handoff notify the current renderer', async () => {
  const f = fixture({ complete: true, preferences: true, autoIdentity: { authenticated: false } });
  let notices = 0;
  f.document.addEventListener('chunnel:guest-preferences', () => notices++);
  f.handoff(); f.loads[0].resolve(); await flush();
  assert.equal(f.preferencePaints, 0); assert.equal(notices, 1);
  f.loads[1].resolve(); await flush();
  assert.equal(f.enhanced, true);
});

test('a changed identity retires the seed while its runtime is still downloading', async () => {
  const f = fixture({ complete: true, autoIdentity: null });
  f.requests[0].resolve({ authenticated: true, id: 7 }); await flush();
  f.channel.onmessage(); f.requests[1].resolve({ authenticated: false }); await flush();
  f.loads[0].resolve(); await flush();
  assert.equal(f.initialized, 0); assert.equal(f.timers.size, 0);
  f.channel.onmessage(); f.requests[2].resolve({ authenticated: true, id: 9 }); await flush();
  assert.equal(f.initialized, 1); assert.equal(f.seed.id, 9);
});

test('hide and restore abandon a pending probe and read the current identity', async () => {
  const f = fixture({ complete: true, autoIdentity: null });
  f.emit(f.window, 'pagehide'); assert.equal(f.requests[0].signal.aborted, true);
  f.requests[0].resolve({ authenticated: true, id: 7 }); await flush();
  assert.equal(f.loads.length, 0); assert.equal(f.timers.size, 0);
  f.emit(f.window, 'pageshow', { persisted: true });
  f.requests[1].resolve({ authenticated: false }); await flush();
  assert.equal(f.loads.length, 0); assert.equal(f.timers.size, 0);
});

test('a timed-out identity body cannot seed the runtime and remains retryable', async () => {
  const f = fixture({ complete: true, autoIdentity: null }); f.fire(8000);
  f.requests[0].resolve({ authenticated: true, id: 7 }); await flush();
  assert.equal(f.loads.length, 0); f.fire(30000); assert.equal(f.requests.length, 2);
  f.requests[1].resolve({ authenticated: false }); await flush(); assert.equal(f.timers.size, 0);
});

for (const value of [null, [], {}, { authenticated: 'false' }, { authenticated: true, id: 0 }, { authenticated: true, id: '7' }]) {
  test(`invalid anonymous probe ${JSON.stringify(value)} retries without loading account code`, async () => {
    const f = fixture({ complete: true, autoIdentity: null }); f.requests[0].resolve(value); await flush();
    assert.equal(f.loads.length, 0); f.fire(30000); assert.equal(f.requests.length, 2);
    f.requests[1].resolve({ authenticated: false }); await flush(); assert.equal(f.timers.size, 0);
  });
}
