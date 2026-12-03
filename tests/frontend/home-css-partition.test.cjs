const test = require('node:test');
const assert = require('node:assert/strict');

test('home style pruning requires an explicit incompatible style on the html root', async () => {
  const { pruneOtherHomeStyle } = await import('../../scripts/home_resources.mjs');
  const output = pruneOtherHomeStyle('html[data-style="classic"] .a{color:red}html[data-style="liquid-glass"] .b{color:blue}html:not([data-style="classic"]) .c{display:grid}body [data-style="classic"] .d{color:red}html[data-style="classic"] .e,.shared{color:red}', 'liquid-glass');
  assert.ok(!output.includes(' .a{'));
  for (const selector of [' .b{', 'html:not(', 'body [data-style=', ' .e,.shared{']) assert.ok(output.includes(selector), selector);
});

test('dialog animations follow deferred controls while shared and unknown names stay immediate', async () => {
  const { splitHomeOverlays } = await import('../../scripts/home_resources.mjs');
  const result = splitHomeOverlays('.interaction-loading{animation:interaction-spin 1s linear}.home-loading{animation:toast-spin 1s linear}.toast-loading{animation:toast-spin 1s linear}@keyframes interaction-spin{to{transform:rotate(360deg)}}@keyframes toast-spin{to{transform:rotate(360deg)}}@keyframes custom-runtime-name{to{opacity:1}}');
  assert.ok(!result.initial.includes('@keyframes interaction-spin'));
  assert.ok(result.overlays.includes('@keyframes interaction-spin'));
  assert.ok(result.initial.includes('@keyframes toast-spin'));
  assert.ok(result.initial.includes('@keyframes custom-runtime-name'));
});

test('home CSS deduplication preserves conditions, fallbacks, importance, keyframes and layers', async () => {
  const { deduplicateHomeCSS } = await import('../../scripts/home_resources.mjs');
  const output = deduplicateHomeCSS('.a{color:red;display:-webkit-box}.b{color:red}.a{color:blue}.a{color:red!important}.a{color:red;display:grid}@media print{.a{color:red}}@media screen{.a{color:red}}@keyframes x{from{color:red}to{color:red}}@layer x{.a{color:red}}@layer y{.a{color:red}}');
  assert.ok(output.startsWith('.a{display:-webkit-box}.b{color:red}.a{color:blue}.a{color:red!important}.a{color:red;display:grid}'));
  for (const value of ['@media print{.a{color:red}}', '@media screen{.a{color:red}}', '@keyframes x{from{color:red}to{color:red}}', '@layer x{.a{color:red}}', '@layer y{.a{color:red}}']) assert.ok(output.includes(value), value);
  assert.equal(deduplicateHomeCSS('@media screen{.a{color:red}}@media screen{.a{color:red}}'), '@media screen{.a{color:red}}');
});

test('Cookie dialog splitting retains the first-visit banner and shared button resets', async () => {
  const { splitCookieDialog } = await import('../../scripts/home_resources.mjs');
  const { initial, overlays } = splitCookieDialog(`
    .cookie-consent, .cookie-dialog { font: 14px sans-serif }
    .cookie-consent-actions, .cookie-dialog-actions { gap: 8px }
    .cookie-button { min-height: 44px }
    .cookie-dialog { padding: 28px }
    .cookie-category, .cookie-categories, .cookie-required { display: flex }
    .cookie-switch input:checked + .cookie-switch-track { background: blue }
    :is(.cookie-consent, .cookie-dialog) button:focus-visible { outline: 2px solid }
    body:has(.cookie-dialog) .cookie-consent { color: red }
    @media (max-width: 700px) { .cookie-dialog h2 { font-size: 22px } .cookie-consent { bottom: 10px } }
  `);
  for (const value of ['.cookie-consent, .cookie-dialog', '.cookie-consent-actions, .cookie-dialog-actions', '.cookie-button', ':is(.cookie-consent, .cookie-dialog)', 'body:has(.cookie-dialog)', '.cookie-consent { bottom:']) assert.ok(initial.includes(value), value);
  for (const value of ['.cookie-dialog {', '.cookie-category, .cookie-categories', '.cookie-switch input:checked', '@media (max-width: 700px)', '.cookie-dialog h2']) assert.ok(overlays.includes(value), value);
});

test('reading module CSS retains mixed selectors, conditions and scoped containers in place', async () => {
  const { splitHomeReading } = await import('../../scripts/home_resources.mjs');
  const { initial, overlays } = splitHomeReading(`
    .home-guide { padding: 24px }
    .home-updated-list li { border-top: 1px solid }
    :is(.home-guide-heading, .home-updated-meta) { display: flex }
    @container home-block (max-width: 540px) { .home-guide-links { gap: 0 } .home-category h2 { font-size: 14px } }
    .home-more, .home-updated-list a { outline: 1px solid }
    .home-portal :is(.home-guide-links a, .home-more) { color: blue }
    :not(.home-guide) .home-panel, .home-layout:has(.home-guide) { display: grid }
    .home-guidebook, .home-updated { margin: 0 }
  `);
  for (const value of ['.home-guide {', '.home-updated-list li', ':is(.home-guide-heading', '@container home-block', '.home-guide-links {']) assert.ok(overlays.includes(value), value);
  for (const value of ['.home-category h2', '.home-more, .home-updated-list a', ':is(.home-guide-links a, .home-more)', ':not(.home-guide)', ':has(.home-guide)', '.home-guidebook', '.home-updated {']) assert.ok(initial.includes(value), value);
});

test('legacy route pruning distinguishes obsolete classes from tags, prefixes and selector conditions', async () => {
  const { pruneHomeLegacy } = await import('../../scripts/home_resources.mjs');
  const output = pruneHomeLegacy(`
    article, .home-hero, .home-feed-item { display: grid }
    .hero h1 { color: red }
    .avatar-row i { border-radius: 50% }
    .article { padding: 40px }
    .button:hover { filter: brightness(1.1) }
    .ui-button, button, .cookie-button { min-height: 44px }
    @media (max-width: 700px) { .notice-widget, .rating-stars { padding: 12px } }
    :is(.article, .hero) > h2 { margin: 0 }
    .site-header, .hero { position: relative }
    :not(.hero) .home-hero, .home-panel:has(.article) { color: blue }
    :is(.home-hero, .hero) { font: inherit }
  `);
  for (const selector of ['article, .home-hero, .home-feed-item', '.site-header, .hero', ':not(.hero) .home-hero', '.home-panel:has(.article)', ':is(.home-hero, .hero)', '.ui-button, button, .cookie-button']) assert.ok(output.includes(selector), selector);
  for (const selector of ['.hero h1', '.avatar-row i', '.article {', '.notice-widget, .rating-stars', ':is(.article, .hero) > h2', '@media', '.button:hover']) assert.ok(!output.includes(selector), selector);
});

test('search splitting keeps the shell and failure/retry controls in the first stylesheet', async () => {
  const { splitHomeSearch } = await import('../../scripts/home_resources.mjs');
  const { initial, overlays } = splitHomeSearch(`
    .search-preview { position: absolute }
    .search-preview-status, .search-preview-retry { color: red }
    .search-preview-result { display: grid }
    @media (max-width: 700px) { .search-result-copy { min-width: 0 } }
    :is(.search-preview-heading, .search-preview-footer) { padding: 12px }
    .search-preview:has(.search-preview-result), .header-search { margin: 0 }
  `);
  for (const selector of ['.search-preview {', '.search-preview-status', '.search-preview-retry', ':has(.search-preview-result)', '.header-search']) assert.ok(initial.includes(selector), selector);
  for (const selector of ['.search-preview-result {', '.search-result-copy', ':is(.search-preview-heading, .search-preview-footer)', '@media (max-width: 700px)']) assert.ok(overlays.includes(selector), selector);
  assert.ok(!overlays.includes('.header-search'));
});

test('home CSS only defers selectors that require an overlay component', async () => {
  const { splitHomeOverlays } = await import('../../scripts/home_resources.mjs');
  const { initial, overlays } = splitHomeOverlays(`
    [hidden] { display: none }
    .site-header :is(.message-unread-count, .account-menu) { color: blue }
    body:not(.interaction-login) .header-search { color: red }
    :is(.interaction-login, .header-search) input { border: 1px solid }
    @media (max-width: 700px) { .interaction-login input { width: 100% } .home-feed { gap: 12px } }
    @supports (display: grid) { :is(.message-thread, .conversation-list) { display: grid } }
    .saved-list, .saved-note { padding: 12px }
    .emoji-editor, .emoji-source { white-space: pre-wrap }
    .emoji-trigger:hover, .emoji-search input, .emoji-ai-label { color: blue }
    .emoji-categories, .emoji-recent, .emoji-picker-status, .emoji-pack-notice, .emoji-no-results, .emoji-input-tools { padding: 4px }
    .notification-copy b, .thread-welcome, .password-input input, .interaction-loading { line-height: 1.5 }
    .notification-unread-count, .thread-launcher { display: inline-flex }
    .newpress-emoji { display: inline-block }
    :is(input, .emoji-editor):focus-within { outline: 1px solid }
    dialog.ui-modal, dialog.ui-drawer { padding: 0 }
    .modal-backdrop, .drawer-backdrop { position: fixed }
    dialog .modal-close, dialog.ui-drawer header button { border-radius: 8px }
    @media (max-width: 450px) { .ui-drawer > section { width: 100% } }
    body:not(.ui-modal) .site-header { margin: 0 }
    :is(.ui-modal, .cookie-dialog) > section { color: blue }
    .modal-open, .ui-modal-launcher, .drawer-backdrop-preview { color: red }
    .brand-type b, .ui-modal h2 { font: inherit }
    textarea::placeholder, .header-search input::placeholder { opacity: 1 }
    textarea:focus { outline: 1px solid }
    .fluent-input-group:has(input:disabled) { opacity: .5 }
    .home-portal:has(.icon-button) { color: red }
    @keyframes toast-in { from { opacity: 0 } to { opacity: 1 } }
  `);
  for (const selector of ['[hidden]', '.message-unread-count', ':not(.interaction-login)', ':is(.interaction-login, .header-search)', '.home-feed', '@keyframes toast-in']) assert.ok(initial.includes(selector), selector);
  assert.ok(overlays.includes('@media (max-width: 700px)'));
  assert.ok(overlays.includes('.interaction-login input'));
  assert.ok(overlays.includes('@supports (display: grid)'));
  assert.ok(overlays.includes('.message-thread'));
  assert.ok(overlays.includes('.saved-list, .saved-note'));
  assert.ok(overlays.includes('.emoji-editor, .emoji-source'));
  assert.ok(overlays.includes('.emoji-trigger:hover, .emoji-search input, .emoji-ai-label'));
  assert.ok(initial.includes('.newpress-emoji'));
  assert.ok(initial.includes('.notification-unread-count, .thread-launcher'));
  assert.ok(overlays.includes('.emoji-categories, .emoji-recent, .emoji-picker-status'));
  assert.ok(overlays.includes('.notification-copy b, .thread-welcome, .password-input input, .interaction-loading'));
  assert.ok(initial.includes(':is(input, .emoji-editor):focus-within'));
  assert.ok(!overlays.includes('.header-search'));
  assert.ok(!overlays.includes('@keyframes'));
  for (const selector of ['dialog.ui-modal, dialog.ui-drawer', '.modal-backdrop, .drawer-backdrop', 'dialog .modal-close', '.ui-drawer > section']) assert.ok(overlays.includes(selector), selector);
  for (const selector of [':not(.ui-modal)', ':is(.ui-modal, .cookie-dialog)', '.modal-open', '.ui-modal-launcher', '.drawer-backdrop-preview', '.brand-type b, .ui-modal h2', 'textarea::placeholder, .header-search input::placeholder', '.home-portal:has(.icon-button)']) assert.ok(initial.includes(selector), selector);
  for (const selector of ['textarea:focus', '.fluent-input-group:has(input:disabled)']) {
    assert.ok(overlays.includes(selector), selector);
    assert.ok(!initial.includes(selector), selector);
  }
  assert.ok(!overlays.includes('.brand-type b'));
});
