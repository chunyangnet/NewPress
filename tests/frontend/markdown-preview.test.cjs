const test = require('node:test');
const assert = require('node:assert/strict');
const { execFileSync } = require('node:child_process');
const { loadNativeModule } = require('./helpers/typescript.cjs');
const report = loadNativeModule('frontend/shared/ai-workbench-helpers.ts');
const writing = loadNativeModule('frontend/shared/ai-writing-helpers.ts');

test('report inline preview keeps unmatched backtick runs literal and code opaque', () => {
  for (const text of ['`'.repeat(32), 'before ``unclosed` after']) {
    assert.deepEqual(report.parseInline(text), [{ kind: 'text', text }]);
  }
  assert.deepEqual(report.parseInline('``a ` b``'), [{ kind: 'code', text: 'a ` b' }]);
  assert.deepEqual(report.parseInline('`**literal** [link](https://example.test)`'),
    [{ kind: 'code', text: '**literal** [link](https://example.test)' }]);
});

test('writing preview does not format or rewrite content inside inline code', () => {
  assert.equal(writing.renderMarkdown('`**literal** [link](https://example.test) <img>`'),
    '<p><code>**literal** [link](https://example.test) &lt;img&gt;</code></p>');
  assert.equal(writing.renderMarkdown('``a ` b``'), '<p><code>a ` b</code></p>');
  assert.equal(writing.renderMarkdown('**bold** *em* [label](https://example.test) ![alt](https://image.test)'),
    '<p><strong>bold</strong> <em>em</em> label alt</p>');
});

test('failed delimiter scans do not hide valid formatting on subsequent lines', () => {
  const text = '*open * more\n*valid* [label](/admin/)';
  assert.deepEqual(report.parseInline(text), [
    { kind: 'text', text: '*open * more\n' },
    { kind: 'em', children: [{ kind: 'text', text: 'valid' }] },
    { kind: 'text', text: ' ' },
    { kind: 'a', href: '/admin/', title: '', children: [{ kind: 'text', text: 'label' }] },
  ]);
  for (const marker of ['**', '__', '~~', '*', '_']) {
    const tokens = report.parseInline((marker + 'x ').repeat(24) + '\n' + marker + 'valid' + marker);
    assert.equal(tokens.at(-1).children[0].text, 'valid');
  }
  assert.equal(report.parseMarkdown('# Heading ##   ')[0].text, 'Heading');
  assert.equal(report.parseMarkdown('# C#   ')[0].text, 'C#');
});

test('writing preview keeps every paragraph formatted and preserves escaped hostile content', () => {
  const lines = Array.from({ length: 12 }, (_, index) => '**line ' + index + '**');
  assert.equal(writing.renderMarkdown(lines.join('\n')), '<p>'
    + lines.map((_, index) => '<strong>line ' + index + '</strong>').join('<br>') + '</p>');
  const html = writing.renderMarkdown('**first**\n**second**\n**third**\n\n`<&>` [<script>](javascript:alert) ![<img>](https://tracker.test)');
  assert.match(html, /<strong>first<\/strong><br><strong>second<\/strong><br><strong>third<\/strong>/);
  assert.match(html, /<code>&lt;&amp;&gt;<\/code>/);
  assert.doesNotMatch(html, /<(?:script|img|a)\b/);
});

for (const [name, source, size] of [
  ['report', 'frontend/shared/ai-workbench-helpers.ts', 131072],
  ['writing', 'frontend/shared/ai-writing-helpers.ts', 524288],
]) {
  test(`${name} preview finishes bounded but delimiter-heavy output without blocking`, () => {
    // Isolate the real compiled parser so a reintroduced synchronous regexp
    // cannot hang the test runner (or starve its own JS timeout callback).
    const script = String.raw`
      const assert = require('node:assert/strict');
      const api = require('./tests/frontend/helpers/typescript.cjs').loadNativeModule(${JSON.stringify(source)});
      const size = ${size};
      const doc = { createElement() { return { setAttribute() {}, append() {} }; }, createTextNode() { return {}; } };
      for (const input of ['['.repeat(size), '![x]('.repeat(Math.floor(size / 5)),
        'prefix ' + '\x60'.repeat(size - 7), '*x '.repeat(Math.floor(size / 3)),
        '_x '.repeat(Math.floor(size / 3)), '~~x '.repeat(Math.floor(size / 4)),
        '# heading' + ' '.repeat(size - 9)]) {
        const started = performance.now();
        const result = api.renderMarkdown(input, doc);
        assert.ok(result);
        assert.ok(performance.now() - started < 2500, 'preview exceeded CPU responsiveness budget');
        process.stdout.write(JSON.stringify({ chars: input.length, ms: performance.now() - started }) + '\n');
      }
    `;
    assert.doesNotThrow(() => execFileSync(process.execPath, ['-e', script], {
      cwd: require('node:path').resolve(__dirname, '../..'), timeout: 15000, encoding: 'utf8',
    }));
  });
}
