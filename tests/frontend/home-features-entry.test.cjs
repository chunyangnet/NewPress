const test = require('node:test');
const assert = require('node:assert/strict');

test('home interactions retain reader actions without bundling unrelated route controllers', async () => {
  const { compileFrontendEntry } = await import('../../scripts/frontend_entries.mjs');
  const { code, inputs } = await compileFrontendEntry('home-features');
  for (const name of ['guest-preferences', 'interactions', 'engagement', 'emoji', 'motion']) {
    assert.ok(inputs.includes(`frontend/shared/${name}.ts`), `homepage needs ${name}`);
  }
  assert.ok(inputs.includes('frontend/themes/chunnel/home-widgets.ts'), 'homepage rewards remain available');
  for (const name of ['experience', 'comments', 'community-list', 'community-composer', 'community-submit', 'discovery']) {
    assert.ok(!inputs.includes(`frontend/shared/${name}.ts`), `${name} belongs to another route`);
  }
  assert.ok(!/import\(/.test(code), 'omitted route code must not become another automatic download');
});

test('public experience entry still owns comments and community publishing', async () => {
  const { compileFrontendEntry } = await import('../../scripts/frontend_entries.mjs');
  const { inputs } = await compileFrontendEntry('experience');
  for (const name of ['guest-preferences', 'comments', 'community-list', 'community-composer', 'community-submit', 'discovery']) {
    assert.ok(inputs.includes(`frontend/shared/${name}.ts`), `public routes still need ${name}`);
  }
});
