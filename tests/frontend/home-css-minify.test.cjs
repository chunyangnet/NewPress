const test = require('node:test');
const assert = require('node:assert/strict');
const postcss = require('postcss');

const declarations = css => {
  const values = [];
  postcss.parse(css).walkDecls(node => values.push([node.prop, node.value, Boolean(node.important)]));
  return values;
};

test('homepage compression keeps precise mixed colors and unsupported-syntax fallback order', async () => {
  const { minifyHomeCSS } = await import('../../scripts/home_css_minify.mjs');
  const css = '.notice{color:red;color:color-mix(in srgb,#fff 55%,transparent);box-shadow:inset 0 1px 0 color-mix(in srgb,#fff 55%,transparent);--surface:color-mix(in srgb,var(--brand) 17.125%,transparent)}';
  const result = await minifyHomeCSS(css, 'colors.css');
  assert.deepEqual(declarations(result).filter(([name]) => name === 'color'), [
    ['color', 'red', false], ['color', 'color-mix(in srgb,#fff 55%,transparent)', false],
  ]);
  assert.ok(result.includes('color-mix(in srgb,#fff 55%,transparent)'));
  assert.ok(result.includes('17.125%'));
  assert.ok(!result.includes('#ffffff8c'), 'alpha must not be quantized before browser interpolation');
});

test('homepage compression retains transform lists, fractional lengths and motion timing', async () => {
  const { minifyHomeCSS } = await import('../../scripts/home_css_minify.mjs');
  const css = '.nav{transform:translateY(0) scale(.96);width:calc(100% - 13.125px);transition:transform .36s cubic-bezier(.25,.1,.25,1);animation:enter .12345s linear(0,.125 20%,1)}@keyframes enter{from{transform:translateY(8px) rotate(45deg)}to{transform:none}}';
  const before = declarations(css), after = declarations(await minifyHomeCSS(css, 'motion.css'));
  for (const property of ['transform', 'width', 'transition', 'animation']) {
    assert.deepEqual(after.filter(([name]) => name === property), before.filter(([name]) => name === property), property);
  }
});

test('homepage compression does not merge different conditions, layers or declaration priorities', async () => {
  const { minifyHomeCSS } = await import('../../scripts/home_css_minify.mjs');
  const css = '@layer base{.a{color:red}}@layer theme{.a{color:blue}}@supports (display:grid){.a{display:grid}}@media print{.a{color:black!important}}@media screen{.a{color:green}}';
  const output = postcss.parse(await minifyHomeCSS(css, 'scopes.css'));
  const rules = [];
  output.walkRules(rule => rules.push({ condition: [rule.parent.name, rule.parent.params], selector: rule.selector, values: declarations(rule.toString()) }));
  assert.deepEqual(rules.map(row => row.condition), [['layer', 'base'], ['layer', 'theme'], ['supports', '(display:grid)'], ['media', 'print'], ['media', 'screen']]);
  assert.deepEqual(rules[3].values, [['color', 'black', true]]);
  assert.deepEqual(rules[4].values, [['color', 'green', false]]);
});
