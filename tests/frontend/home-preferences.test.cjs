const nodeTest = require('node:test');
const vm = require('node:vm');
const {readFileSync} = require('node:fs');
const {join} = require('node:path');
const assert = require('node:assert/strict');
const {loadModule} = require('./helpers/typescript.cjs');

for (const variant of ['TypeScript', 'generated']) {
const test = (name, run) => nodeTest(variant+': '+name, run);
function fixture(preferences, cards, authors = []) {
  const document = new EventTarget(), window = new EventTarget();
  let raw = JSON.stringify(preferences), parses = 0;
  class Node {
    constructor(data = {}) { this.dataset = data; this.attributes = new Map(); this.lastChild = {textContent: ''}; this.classList = {toggle() {}}; }
    getAttribute(name) { return this.attributes.get(name) ?? null; }
    setAttribute(name, value) { this.attributes.set(name, value); }
    querySelector() { return null; }
  }
  const favorites = cards.map(({title, url}) => {
    const card = new Node({contentUrl: url});
    card.querySelector = () => ({textContent: title});
    const button = new Node(); button.closest = () => card;
    return button;
  });
  const follows = authors.map(follow => new Node({follow}));
  document.querySelector = () => null;
  document.querySelectorAll = selector => selector === '[data-favorite]' ? favorites : selector === '[data-follow]' ? follows : [];
  const globals = {
    document, window, AbortController,
    URL: class extends URL { constructor(...args) { parses++; super(...args); } },
    location: {origin: 'https://example.test'},
    localStorage: {getItem: () => { if (raw instanceof Error) throw raw; return raw; }},
    BroadcastChannel: class { close() {} },
    setTimeout: () => 1, clearTimeout() {},
    fetch: () => new Promise(() => {}),
  };
  let paintHomePreferences;
  if (variant === 'TypeScript') ({paintHomePreferences} = loadModule('frontend/themes/chunnel/home-preferences.ts', globals));
  else { vm.runInNewContext(readFileSync(join(__dirname, '../../themes/chunnel/assets/js/chunnel-home-preferences.js'), 'utf8'), globals); paintHomePreferences = window.ChunnelHomePreferences; }
  paintHomePreferences();
  return {
    favorites, follows, get parses() { return parses; },
    refresh(value) {
      raw = value instanceof Error ? value : typeof value === 'string' ? value : JSON.stringify(value);
      paintHomePreferences();
    },
    saved: () => favorites.map(button => button.attributes.get('aria-pressed') === 'true'),
    following: () => follows.map(button => button.attributes.get('aria-pressed') === 'true'),
  };
}

test('homepage local preferences retain canonical paths, legacy titles and exact follow matching', () => {
  const f = fixture({saved: [
    {title: 'canonical', url: 'https://example.test/posts/one/?q=discarded#part'},
    {title: 'legacy title', url: '/'},
    {title: 'market legacy', url: '/market/'},
    {title: '', url: '/posts/empty-title/'},
  ], following: ['Alice', 'alice', null]}, [
    {title: 'different', url: '/posts/one/#part'},
    {title: 'same path but other hash', url: '/posts/one/'},
    {title: 'legacy title', url: '/posts/legacy/'},
    {title: 'market legacy', url: '/posts/market/'},
    {title: '', url: '/posts/empty-title/'},
    {title: 'canonical', url: '/posts/missing/'},
  ], ['Alice', 'alice', ' ALICE ', undefined]);
  assert.deepEqual(f.saved(), [true, false, true, true, true, false]);
  assert.deepEqual(f.following(), [true, true, false, false]);
  assert.equal(f.favorites[2].attributes.get('aria-label'), '取消本机收藏：legacy title');
});

test('invalid and foreign preferences cannot create homepage favorite state', () => {
  const f = fixture({saved: [null, false, [], {}, {title: 7, url: '/'}, {title: 'x', url: 1},
    {title: 'x', url: ' '}, {title: 'x', url: 'https://elsewhere.test/'},
    {title: 'x', url: 'javascript:alert(1)'}, {title: 'x', url: 'blob:https://example.test/object'},
    {title: 'x', url: 'http://['},
  ], following: 'x'}, [{title: 'x', url: '/posts/x/'}, {title: 'x', url: undefined}], ['x']);
  assert.deepEqual(f.saved(), [false, false]);
  assert.deepEqual(f.following(), [false]);
});

test('legacy title matching cannot collide with a canonical path or lose an empty title', () => {
  const f = fixture({saved: [
    {title: '/posts/other/', url: '/'},
    {title: 'a canonical title', url: '/posts/canonical/'},
    {title: '', url: '/market/'},
  ]}, [
    {title: 'other', url: '/posts/other/'},
    {title: '/posts/canonical/', url: '/posts/missing/'},
    {title: '/posts/other/', url: '/posts/legacy/'},
    {title: '', url: '/posts/empty/'},
    {title: 'missing URL', url: undefined},
  ]);
  assert.deepEqual(f.saved(), [false, false, true, true, false]);
});

test('duplicate and invalid entries still consume the existing 200-record boundary', () => {
  const saved = Array.from({length: 200}, (_, index) => index % 2 ? null : {title: 'duplicate', url: '/posts/one/'});
  saved.push({title: 'outside', url: '/posts/outside/'});
  const following = Array(200).fill('same'); following.push('outside');
  const f = fixture({saved, following}, [{title: 'one', url: '/posts/one/'}, {title: 'outside', url: '/posts/outside/'}], ['same', 'outside']);
  assert.deepEqual(f.saved(), [true, false]);
  assert.deepEqual(f.following(), [true, false]);
  f.refresh({saved: [], following: []});
  assert.deepEqual(f.saved(), [false, false]);
  assert.deepEqual(f.following(), [false, false]);
});

test('bounded homepage preferences parse stored URLs once per refresh regardless of card count', () => {
  const saved = Array.from({length: 201}, (_, i) => ({title: `saved ${i}`, url: `/posts/saved-${i}/`}));
  const cards = Array.from({length: 100}, (_, i) => ({title: `card ${i}`, url: `/posts/unmatched-${i}/`}));
  cards.push({title: 'saved 200', url: '/posts/saved-200/'});
  const following = Array.from({length: 201}, (_, i) => `author ${i}`);
  const f = fixture({saved, following}, cards, ['author 0', 'author 199', 'author 200']);
  assert.equal(f.parses, 200, 'a refresh must not reparse every saved URL for every card');
  f.refresh({saved, following});
  assert.equal(f.parses, 200, 'unchanged storage must reuse the parsed index during account polls');
  assert.ok(f.saved().every(value => value === false));
  assert.deepEqual(f.following(), [true, true, false]);
  f.refresh({saved: [{title: 'updated', url: '/posts/unmatched-0/'}], following: []});
  assert.equal(f.parses, 201);
  assert.equal(f.saved()[0], true);
  assert.ok(f.saved().slice(1).every(value => value === false));
  assert.deepEqual(f.following(), [false, false, false]);
  for (const invalid of ['{broken', 'null', '[]', new Error('local storage disabled')]) {
    f.refresh(invalid);
    assert.ok(f.saved().every(value => value === false));
  }
});

}
