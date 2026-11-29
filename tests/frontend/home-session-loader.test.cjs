const test = require('node:test');
const assert = require('node:assert/strict');
const { loadModule } = require('./helpers/typescript.cjs');
const flush = () => new Promise(resolve => setImmediate(resolve));

function fixture({ deferred = true, complete = false, hidden = false } = {}) {
  const window = new EventTarget(), document = new EventTarget(), timers = new Map(), loads = [];
  document.readyState = complete ? 'complete' : 'interactive'; document.hidden = hidden;
  let next = 0, initialized = 0, ready = false, enhanced = false;
  const { initHomeSessionLoader } = loadModule('frontend/themes/chunnel/home-session-loader.ts', {
    window, document, AbortController,
    setTimeout(callback, delay) { timers.set(++next, { callback, delay }); return next; },
    clearTimeout(id) { timers.delete(id); },
  });
  initHomeSessionLoader((name, check) => {
    if (check()) return Promise.resolve();
    return new Promise((resolve, reject) => loads.push({ name, reject, resolve() {
      window.ChunnelHomeSession = (_load, isReady) => { initialized++; enhanced = isReady(); }; resolve();
    } }));
  }, () => ready, deferred);
  return {
    window, document, loads, timers, get initialized() { return initialized; }, get enhanced() { return enhanced; },
    handoff() { ready = true; },
    emit(target, type, fields = {}) { target.dispatchEvent(Object.assign(new Event(type), fields)); },
    fire(delay) {
      const [id, timer] = [...timers].find(([, value]) => value.delay === delay) || [];
      assert.ok(timer, `missing ${delay}ms timer`); timers.delete(id); timer.callback();
    },
  };
}

test('deferred account code waits for page resources and initializes only once', async () => {
  const f = fixture();
  assert.equal(f.loads.length, 0);
  f.emit(f.window, 'pageshow', { persisted: false });
  assert.equal(f.loads.length, 0);
  f.document.readyState = 'complete'; f.emit(f.window, 'load');
  assert.equal(f.loads[0].name, 'chunnel-home-session.js');
  f.emit(f.window, 'online');
  assert.equal(f.loads.length, 1);
  f.loads[0].resolve(); await flush();
  f.emit(f.window, 'online'); f.emit(f.document, 'visibilitychange');
  assert.equal(f.initialized, 1); assert.equal(f.timers.size, 0);
});

for (const options of [{ deferred: false }, { complete: true }]) {
  test(`immediate account loading for ${JSON.stringify(options)}`, async () => {
    const f = fixture(options);
    assert.equal(f.loads.length, 1);
    f.loads[0].resolve(); await flush();
    assert.equal(f.initialized, 1);
  });
}

test('a slow resource cannot delay account loading beyond three seconds', async () => {
  const f = fixture(); f.fire(3000);
  assert.equal(f.document.readyState, 'interactive'); assert.equal(f.loads.length, 1);
  f.loads[0].resolve(); await flush(); assert.equal(f.initialized, 1);
});

test('an earlier interaction retains member refreshes in enhanced mode', async () => {
  const f = fixture(); f.handoff(); f.fire(3000);
  assert.equal(f.loads.length, 1);
  f.loads[0].resolve(); await flush();
  assert.equal(f.initialized, 1); assert.equal(f.enhanced, true);
  f.emit(f.window, 'load'); assert.equal(f.timers.size, 0);
});

test('a late optional script sees the latest interaction ownership', async () => {
  const f = fixture({ deferred: false }); f.handoff();
  f.loads[0].resolve(); await flush();
  assert.equal(f.initialized, 1); assert.equal(f.enhanced, true);
});

test('failed optional code retries and online recovery cancels the retry timer', async () => {
  const f = fixture({ deferred: false });
  f.loads[0].reject(new Error('offline')); await flush();
  f.fire(30000); assert.equal(f.loads.length, 2);
  f.loads[1].reject(new Error('offline')); await flush();
  f.emit(f.window, 'online'); assert.equal(f.loads.length, 3); assert.equal(f.timers.size, 0);
  f.loads[2].resolve(); await flush(); assert.equal(f.initialized, 1);
});

test('hidden tabs wait for visibility, including a script already in flight', async () => {
  const f = fixture({ complete: true, hidden: true });
  assert.equal(f.loads.length, 0);
  f.document.hidden = false; f.emit(f.document, 'visibilitychange');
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
  f.document.readyState = 'complete'; f.emit(f.window, 'pageshow', { persisted: true });
  assert.equal(f.loads.length, 1);
  f.emit(f.window, 'pagehide'); f.loads[0].resolve(); await flush();
  assert.equal(f.initialized, 0);
  f.emit(f.window, 'pageshow', { persisted: true }); await flush();
  assert.equal(f.initialized, 1);
});
