const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const { compile, loadModule } = require('./helpers/typescript.cjs');

function member() {
  return { user_id: '7', percent: 50, check_in_disabled: false, text: {
    'member-state': '阅读会员', 'member-plan': '阅读会员', 'member-description': '每周专题', 'membership-until': '有效期至 2100.01.01',
    level: '常来常往', xp: '9,007,199,254,740,993 经验值', 'level-next': '再获得 1 经验值升级为「热心分享」',
    'checkin-amount': '10', 'checkin-unit': '经验值', 'checkin-label': '领取签到奖励', 'checkin-meta': '每天零点重置（北京时间）', 'checkin-note': '现在可以领取今日奖励。',
  } };
}
const { parseMember } = loadModule('frontend/themes/chunnel/home-member-data.ts');
const malformed = [
  ['missing owner', data => { delete data.user_id; }], ['numeric owner', data => { data.user_id = 7; }], ['zero owner', data => { data.user_id = '0'; }],
  ['missing labels', data => { delete data.text; }], ['numeric experience', data => { data.text.xp = 150; }],
  ['missing label', data => { delete data.text.level; }], ['out of range progress', data => { data.percent = 101; }],
  ['fractional progress', data => { data.percent = 1.5; }], ['negative progress', data => { data.percent = -1; }],
  ['string flag', data => { data.check_in_disabled = 'false'; }],
];
for (const [label, change] of malformed) test(`member parser rejects ${label}`, () => { const data = member(); change(data); assert.throws(() => parseMember(data, 7)); });

test('member parser requires the current safe owner and preserves validated labels', () => {
  const data = member();
  assert.deepEqual(JSON.parse(JSON.stringify(parseMember(data, 7))), data);
  for (const owner of [undefined, 0, -1, 1.5, NaN, Infinity, Number.MAX_SAFE_INTEGER + 1, 8]) {
    assert.throws(() => parseMember(data, owner));
  }
});

function fixture(source, timeAPI, standaloneCheckIn = false) {
  const nodes = new Map();
  const node = selector => {
    if (!nodes.has(selector)) nodes.set(selector, { textContent: '', hidden: false, disabled: false, style: {}, dataset: {},
      attributes: {}, querySelector: node, getAttribute(name) { return this.attributes[name] ?? null; }, setAttribute(name, value) { this.attributes[name] = value; } });
    return nodes.get(selector);
  };
  node('[data-home-checkin-card]').dataset.checkinSource = 'progression';
  const window = timeAPI ? { ChunnelTime: timeAPI } : {}, document = { querySelector: selector => standaloneCheckIn && selector === '[data-home-member-card]' ? null : node(selector), documentElement: { getAttribute: () => 'Asia/Shanghai' } };
  vm.runInNewContext(source, { window, document, Intl, Date, console });
  return { node, window, paint: window.ChunnelHomeMember.paint,
    snapshot: () => JSON.stringify([...nodes].map(([key, value]) => [key, value.textContent, value.hidden, value.disabled, value.style, value.attributes])) };
}

for (const variant of ['typescript', 'generated']) {
  const source = variant === 'typescript' ? compile('frontend/themes/chunnel/home-member.ts') : fs.readFileSync('themes/chunnel/assets/js/chunnel-home-member.js', 'utf8');
  test(`${variant}: mismatched and invalid owners never inspect member labels`, () => {
    const f = fixture(source); assert.equal(f.paint(member(), 7), true);
    const initial = f.snapshot(), data = member(), labels = data.text;
    let reads = 0;
    Object.defineProperty(data, 'text', { get() { reads++; return labels; } });
    for (const owner of [0, -1, 1.5, NaN, Infinity, Number.MAX_SAFE_INTEGER + 1, 8]) {
      assert.equal(f.paint(data, owner), false);
      assert.equal(f.snapshot(), initial);
    }
    assert.equal(reads, 0, 'foreign member labels should be rejected before parsing');
    assert.equal(f.paint(data, 7), true); assert.ok(reads > 0);
  });
  test(`${variant}: member display preserves the current owner and exact server labels`, () => {
    const f = fixture(source), data = member();
    assert.equal(f.paint(data, 7), true);
    assert.equal(f.node('[data-home-xp]').textContent, '9,007,199,254,740,993 经验值');
    assert.match(f.node('[data-home-level-next]').textContent, /再获得 1 经验值/);
    assert.equal(f.node('[data-home-level-meter]').attributes['aria-valuenow'], '50');
    assert.equal(f.node('[data-home-level-fill]').style.width, '50%');
    assert.equal(f.node('[data-home-membership-until]').textContent, '有效期至 2100.01.01');
    assert.equal(f.node('[data-home-checkin]').disabled, false);
    assert.match(f.node('[data-home-checkin-meta]').textContent, /北京时间/);
    const initial = f.snapshot();
    assert.equal(f.paint(data, 8), false); assert.equal(f.snapshot(), initial);
    assert.equal(f.paint({ ...data, user_id: '0' }, 0), false);
    assert.equal(f.snapshot(), initial);
  });
  test(`${variant}: malformed member bodies preserve the previous painted card`, () => {
    const f = fixture(source); assert.equal(f.paint(member(), 7), true);
    const initial = f.snapshot();
    for (const [, change] of malformed) { const data = member(); change(data); assert.equal(f.paint(data, 7), false); assert.equal(f.snapshot(), initial); }
    for (const value of [null, [], true, 'invalid']) { assert.equal(f.paint(value, 7), false); assert.equal(f.snapshot(), initial); }
  });
  test(`${variant}: server labels are text and never replace a global formatter`, () => {
    const timeAPI = Object.freeze({ formatDateDot: () => 'unrelated global' });
    const f = fixture(source, timeAPI), data = member();
    data.text['member-description'] = '<img src=x onerror=alert(1)>';
    data.text['checkin-meta'] = '下次可签：2100-01-01 00:30'; data.check_in_disabled = true;
    assert.equal(f.paint(data, 7), true); assert.equal(f.window.ChunnelTime, timeAPI);
    assert.equal(f.node('[data-home-member-description]').textContent, data.text['member-description']);
    assert.equal(f.node('[data-home-checkin-meta]').textContent, data.text['checkin-meta']);
    assert.equal(f.node('[data-home-checkin]').disabled, true);
    assert.equal(fixture(source).window.ChunnelTime, undefined);
  });
  test(`${variant}: disabled membership and check-in replace stale labels and hide the old countdown`, () => {
    const f = fixture(source), data = member();
    data.check_in_disabled = true; data.text['checkin-label'] = '本轮已领取';
    data.text['checkin-meta'] = '下次可签：2099-11-27 08:00'; f.paint(data, 7);
    assert.equal(f.node('[data-home-checkin]').disabled, true);
    assert.equal(f.node('[data-home-checkin-label]').textContent, '本轮已领取');
    assert.match(f.node('[data-home-checkin-meta]').textContent, /下次可签/);
    data.text['member-state'] = '社区成员'; data.text['member-plan'] = data.text['member-description'] = data.text.level = '';
    data.text['checkin-label'] = '签到暂未开放'; data.text['checkin-meta'] = ''; data.check_in_disabled = true; f.paint(data, 7);
    assert.equal(f.node('[data-home-member-state]').textContent, '社区成员');
    assert.equal(f.node('[data-home-member-plan]').hidden, true);
    assert.equal(f.node('[data-home-member-description]').hidden, true);
    assert.equal(f.node('[data-home-level-block]').hidden, true);
    assert.equal(f.node('[data-home-checkin-label]').textContent, '签到暂未开放');
    assert.equal(f.node('[data-home-checkin-meta]').hidden, true);
    assert.equal(f.node('[data-home-checkin-meta]').textContent, '');
  });
  test(`${variant}: a wallet check-in card is not overwritten by progression rewards`, () => {
    const f = fixture(source); f.node('[data-home-checkin-card]').dataset.checkinSource = 'wallet';
    f.node('[data-home-checkin-label]').textContent = '领取金币'; f.paint(member(), 7);
    assert.equal(f.node('[data-home-checkin-label]').textContent, '领取金币');
    f.node('[data-home-checkin]').disabled = true;
    f.window.ChunnelHomeMember.reset();
    assert.equal(f.node('[data-home-checkin]').disabled, true);
  });
  test(`${variant}: a standalone progression check-in card receives its saved state`, () => {
    const f = fixture(source, undefined, true), data = member();
    data.text['checkin-label'] = '本轮已领取'; data.check_in_disabled = true;
    assert.equal(f.paint(data, 7), true);
    assert.equal(f.node('[data-home-checkin-label]').textContent, '本轮已领取');
    assert.equal(f.node('[data-home-checkin]').disabled, true);
    assert.equal(f.paint(member(), 8), false);
    assert.equal(f.node('[data-home-checkin]').disabled, true);
  });
  test(`${variant}: identity changes clear old member details and release standalone check-in`, () => {
    for (const standalone of [false, true]) {
      const f = fixture(source, undefined, standalone), data = member();
      data.check_in_disabled = true; f.paint(data, 7);
      f.window.ChunnelHomeMember.reset();
      assert.equal(f.node('[data-home-checkin]').disabled, false);
      assert.equal(f.node('[data-home-checkin-meta]').textContent, '');
      assert.equal(f.node('[data-home-checkin-note]').textContent, '');
      if (!standalone) {
        assert.equal(f.node('[data-home-xp]').textContent, '');
        assert.equal(f.node('[data-home-member-plan]').textContent, '');
        assert.equal(f.node('[data-home-level-block]').hidden, true);
        assert.equal(f.node('[data-home-level-meter]').attributes['aria-valuenow'], '0');
      }
    }
  });
  test(`${variant}: full reward form owns confirmed and pending controls during member refresh`,()=>{
    const f=fixture(source);f.window.ChunnelHomeFeaturesReady=true;
    f.node('[data-home-checkin-label]').textContent='本轮已领取';f.node('[data-home-checkin]').disabled=true;
    f.node('[data-home-checkin-meta]').textContent='下次可签到时间暂未更新，请刷新查看。';
    assert.equal(f.paint(member(),7),true);
    assert.equal(f.node('[data-home-checkin-label]').textContent,'本轮已领取');assert.equal(f.node('[data-home-checkin]').disabled,true);
    assert.match(f.node('[data-home-checkin-meta]').textContent,/暂未更新/);
    f.window.ChunnelHomeMember.reset();
    assert.equal(f.node('[data-home-checkin]').disabled,true);
    assert.equal(f.node('[data-home-checkin-label]').textContent,'本轮已领取');
    assert.match(f.node('[data-home-checkin-meta]').textContent,/暂未更新/);
  });
}
