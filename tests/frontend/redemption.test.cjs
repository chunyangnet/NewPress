const test = require('node:test');
const assert = require('node:assert/strict');
const vm = require('node:vm');
const esbuild = require('esbuild');
const source = esbuild.buildSync({entryPoints:['frontend/shared/redemption-data.ts'],bundle:true,write:false,format:'cjs',target:'es2022'}).outputFiles[0].text;
const mod = {exports:{}};
vm.runInNewContext(source,{module:mod,exports:mod.exports});
const {normalizeCode,codePreview,redemptionRecord,redemptionOutcome} = mod.exports;

function dates(zone) {
  const module = {exports: {}};
  const document = {documentElement: {getAttribute(name) {
    assert.equal(name, 'data-site-timezone');
    return zone;
  }}};
  vm.runInNewContext(source, {module, exports: module.exports, document});
  return module.exports.localDate;
}

test('redemption dates follow the site timezone across day boundaries', () => {
  const instant = '2026-12-02T01:05:00Z';
  assert.equal(dates('America/Los_Angeles')(instant), '2026-12-01 17:05');
  assert.equal(dates('Asia/Shanghai')(instant), '2026-12-02 09:05');
  for (const zone of [null, '', 'Local', 'invalid/zone']) {
    assert.equal(dates(zone)(instant), '2026-12-02 01:05');
  }
});

test('redemption dates hide zero and invalid timestamps', () => {
  const format = dates('Asia/Shanghai');
  for (const value of ['', 'not a date', '0001-01-01T00:00:00Z', '2026-02-30T00:00:00Z', '2026-12-02T01:05:00']) {
    assert.equal(format(value), '');
  }
});
test('paste tolerates case, whitespace and grouping without accepting partial codes',()=>{
  const value = 'ABCDEF234567ABCDEF234567';
  assert.equal(normalizeCode(' abcdef-234567 abcdef\n234567 '),value);
  for(const input of [value.slice(1),value+'X',value.replace('A','0'),'<script>']) assert.equal(normalizeCode(input),'');
});
test('a preview belongs to the current account and must confirm its claim status', () => {
  const data = {kind: 'title', user_id: '42', title: '读者礼', reward: '创作者 · 长期', claimed: false, pending: false};
  assert.equal(codePreview(data, '42').kind, 'title');
  assert.equal(codePreview({...data, claimed: true}, '42').claimed, true);
  assert.throws(() => codePreview(data, '43'));
  assert.throws(() => codePreview({...data, claimed: 'false'}, '42'));
  assert.throws(() => codePreview({...data, kind: 'verified'}, '42'));
  assert.equal(codePreview({...data, pending: true}, '42').pending, true);
  assert.throws(() => codePreview({...data, pending: true, claimed: true}, '42'));
  assert.throws(() => codePreview({...data, pending: 'false'}, '42'));
});
test('a success message requires a completed receipt for the current account',()=>{
  const receipt={id:'redeem-np_'+'a'.repeat(28),kind:'currency',hint:'AB23',user_id:'9007199254740993',title:'礼遇',reward:'积分 × 0.15',created_at:'2026-12-02T01:00:00Z',pending:false};
  const data = {receipt,replayed:true};
  assert.equal(redemptionOutcome(data,receipt.user_id).receipt.reward,receipt.reward);
  assert.throws(()=>redemptionOutcome(data,'2'));
  for(const invalid of [{...data,replayed:1},{receipt:{...receipt,pending:true},replayed:false},{receipt:{...receipt,kind:'verified'},replayed:false}]) assert.throws(()=>redemptionOutcome(invalid,receipt.user_id));
  assert.equal(redemptionOutcome(data, receipt.user_id, receipt.id).receipt.id, receipt.id);
  assert.throws(() => redemptionOutcome(data, receipt.user_id, 'redeem-np_' + 'b'.repeat(28)));
  for (const id of ['', '../retry', 'redeem-np_' + 'A'.repeat(28), 'redeem-np_' + 'a'.repeat(29)]) assert.throws(() => redemptionRecord({...receipt, id}));
});
