const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const { compile } = require('./helpers/typescript.cjs');

const variants = {
  TypeScript: { loader: compile('frontend/shared/public-dialogs-loader.ts'), runtime: compile('frontend/shared/public-dialogs.ts') },
  generated: {
    loader: fs.readFileSync('internal/coreui/assets/js/newpress-dialogs.js', 'utf8'),
    runtime: fs.readFileSync('internal/coreui/assets/js/newpress-dialogs-runtime.js', 'utf8'),
  },
};

function fixture(code, src = 'https://newpress.test/core-assets/release/js/newpress-dialogs.js') {
  const created = [], timers = new Map(), listeners = new Map();
  let timerID = 0;
  class Element {
    constructor(tag) { this.tagName = tag; this.children = []; this.attributes = new Map(); }
    get isConnected() { return !!this.parentElement; }
    append(node) { node.parentElement = this; this.children.push(node); }
    remove() { if (this.parentElement) this.parentElement.children = this.parentElement.children.filter(child => child !== this); this.parentElement = null; }
    setAttribute(name, value) { this.attributes.set(name, value); }
    hasAttribute(name) { return this.attributes.has(name); }
    matches(selector) { return selector === '[aria-haspopup=dialog]' ? this.attributes.get('aria-haspopup') === 'dialog' : selector === 'dialog[open]' && this.tagName === 'dialog' && this.open; }
    querySelector() { return null; }
    closest(selector) { return selector === 'dialog[open]' ? this.dialog || null : this; }
  }
  const observer = { disconnected: false, observe() {}, disconnect() { this.disconnected = true; } };
  const document = { head: new Element('head'), body: new Element('body'), currentScript: { src },
    querySelector() { return null; },
    createElement(tag) { const element = new Element(tag); created.push(element); return element; },
    addEventListener(type, fn) { listeners.set(type, [...(listeners.get(type) || []), fn]); },
    removeEventListener(type, fn) { listeners.set(type, (listeners.get(type) || []).filter(listener => listener !== fn)); },
  };
  const window = {}, context = { document, window, URL, Element,
    MutationObserver: class { constructor(callback) { observer.notify = callback; return observer; } },
    setTimeout(callback, delay) { const id = ++timerID; timers.set(id, { callback, delay }); return id; },
    clearTimeout(id) { timers.delete(id); },
  };
  vm.runInNewContext(code.loader, context);
  return { document, window, created, timers, listeners, observer,
    get styles() { return created.filter(element => element.tagName === 'link'); },
    get scripts() { return created.filter(element => element.tagName === 'script'); },
    warm({ declared = true, inside = false, tag = 'button', type = 'click' } = {}) {
      const target = new Element(tag);
      if (declared) target.setAttribute('aria-haspopup', 'dialog');
      if (inside) { target.dialog = new Element('dialog'); target.dialog.open = true; }
      for (const fn of listeners.get(type) || []) fn({ target }); return target;
    },
    open() { const dialog = new Element('dialog'); dialog.open = true; observer.notify([{ type: 'attributes', target: dialog }]); return dialog; },
    expire() {
      const timer = [...timers].find(([, timer]) => timer.delay > 0);
      assert.ok(timer, 'loading needs a finite deadline');
      assert.ok(timer[1].delay <= 15000);
      timers.delete(timer[0]); timer[1].callback();
    },
    activate() { window.NewPressDialogsReady = true; },
    runRuntime(script) { document.currentScript = script; vm.runInNewContext(code.runtime, context); },
  };
}

for (const [variant, code] of Object.entries(variants)) {
  const check = (title, run) => test(`${variant}: public dialogs ${title}`, run);

  check('ordinary controls retain the launcher without fetching dialog presentation', () => {
    const f = fixture(code);
    for (const tag of ['button', 'a', 'input']) for (const type of ['pointerdown', 'keydown', 'click']) {
      const target = f.warm({ declared: false, tag, type });
      assert.equal(f.window.NewPressDialogLauncher, target);
      assert.equal(f.created.length, 0); assert.equal(f.timers.size, 0);
    }
    f.open();
    assert.equal(f.styles.length, 1); assert.equal(f.scripts.length, 1);
  });

  check('an interaction inside an open dialog can retry without replacing its launcher', () => {
    const f = fixture(code), launcher = f.warm({ declared: false });
    f.open(); f.styles[0].onerror();
    f.warm({ declared: false, inside: true, tag: 'input' });
    assert.equal(f.styles.length, 2); assert.equal(f.window.NewPressDialogLauncher, launcher);
    assert.equal(new URL(f.styles[1].href).searchParams.get('_np_dialog_retry'), '1');
  });

  check('declared dialog intent shares a successful attempt before opening', () => {
    const f = fixture(code);
    assert.equal(f.created.length, 0); assert.equal(f.timers.size, 0);
    const launcher = f.warm(); f.warm();
    assert.equal(f.styles.length, 1); assert.equal(f.scripts.length, 1);
    assert.equal(f.scripts[0].isConnected, false, 'CSS must arrive before runtime');
    f.styles[0].onload(); f.activate(); f.scripts[0].onload();
    assert.equal(f.timers.size, 0); assert.equal(f.observer.disconnected, true);
    assert.equal(f.window.NewPressDialogLauncher, undefined);
    f.warm(); f.observer.notify([]);
    assert.equal(f.styles.length, 1); assert.ok(launcher);
  });

  check('release stalled CSS and ignore its captured late completion', () => {
    const f = fixture(code); f.warm();
    const late = f.styles[0].onload; f.expire();
    assert.equal(f.document.head.children.length, 0);
    assert.equal(f.styles[0].onload, null); assert.equal(f.timers.size, 0);
    assert.equal(f.observer.disconnected, false);
    f.warm(); late();
    assert.equal(f.styles.length, 2); assert.equal(f.document.head.children.length, 1);
    assert.equal(f.scripts[0].isConnected, false);
    f.styles[1].onload(); f.activate(); f.scripts[1].onload();
    assert.equal(f.timers.size, 0); assert.equal(f.observer.disconnected, true);
  });

  check('release a stalled runtime without automatic retry', () => {
    const f = fixture(code); f.warm(); f.styles[0].onload(); f.expire();
    assert.equal(f.document.head.children.length, 0); assert.equal(f.styles.length, 1);
    assert.equal(f.observer.disconnected, false);
    f.warm(); assert.equal(f.styles.length, 2);
  });

  check('a deadline after runtime initialization retains the loaded presentation and settles once', () => {
    const f = fixture(code); f.warm(); f.styles[0].onload();
    const lateLoad = f.scripts[0].onload, lateError = f.scripts[0].onerror;
    f.activate(); f.expire();
    assert.equal(f.styles[0].isConnected, true, 'ready dialog presentation must retain its stylesheet');
    assert.equal(f.scripts[0].isConnected, true);
    assert.equal(f.observer.disconnected, true);
    assert.equal(f.window.NewPressDialogLauncher, undefined);
    assert.equal(f.timers.size, 0);
    lateLoad(); lateError(); f.warm();
    assert.equal(f.styles.length, 1);
    assert.equal(f.scripts.length, 1);
  });

  check('retry an HTTP success that never initialized presentation', () => {
    const f = fixture(code); f.warm(); f.styles[0].onload(); f.scripts[0].onload();
    assert.equal(f.observer.disconnected, false);
    assert.equal(f.document.head.children.length, 0);
    assert.ok((f.listeners.get('click') || []).length);
    f.warm(); f.styles[1].onload(); f.activate(); f.scripts[1].onload();
    assert.equal(f.observer.disconnected, true); assert.equal(f.timers.size, 0);
  });

  check('keep the new attempt when an old error or success arrives', () => {
    for (const outcome of ['onload', 'onerror']) {
      const f = fixture(code); f.warm(); f.styles[0].onload();
      const stale = f.scripts[0][outcome]; f.scripts[0].onerror();
      f.warm(); stale(); f.warm();
      assert.equal(f.styles.length, 2, outcome);
      assert.equal(f.observer.disconnected, false, outcome);
      assert.equal(f.document.head.children.length, 1, outcome);
      f.styles[1].onload(); f.activate(); f.scripts[1].onload();
      assert.equal(f.timers.size, 0);
    }
  });

  check('retry either asset failure with a distinct URL while retaining version queries', () => {
    for (const asset of ['style', 'script']) {
      const f = fixture(code, 'https://newpress.test/core-assets/release/js/newpress-dialogs.js?v=release%2B1#asset');
      f.warm();
      assert.equal(new URL(f.styles[0].href).searchParams.has('_np_dialog_retry'), false);
      if (asset === 'script') { f.styles[0].onload(); f.scripts[0].onerror(); } else f.styles[0].onerror();
      assert.equal(f.timers.size, 0); f.warm();
      for (const target of [new URL(f.styles[1].href), new URL(f.scripts[1].src)]) {
        assert.equal(target.origin, 'https://newpress.test');
        assert.equal(target.searchParams.get('v'), 'release+1');
        assert.equal(target.searchParams.get('_np_dialog_retry'), '1');
        assert.equal(target.hash, '#asset');
      }
      assert.equal(new URL(f.styles[1].href).pathname, '/core-assets/release/css/newpress-dialogs.css');
      assert.equal(new URL(f.scripts[1].src).pathname, '/core-assets/release/js/newpress-dialogs-runtime.js');
    }
  });

  check('cannot initialize a detached runtime or a second ready presenter', () => {
    const f = fixture(code); f.warm(); f.styles[0].onload();
    const script = f.scripts[0]; script.remove();
    assert.doesNotThrow(() => f.runRuntime(script));
    assert.notEqual(f.window.NewPressDialogsReady, true);
    f.activate(); f.document.head.append(script);
    assert.doesNotThrow(() => f.runRuntime(script));
  });
}
