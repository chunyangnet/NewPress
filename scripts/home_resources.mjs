import postcss from 'postcss';
import selectorParser from 'postcss-selector-parser';

// Only move rules that require an overlay component. Dialog shells and their
// controls are hidden until the existing feature loader has both JS and CSS.
// Page buttons, generic inputs, navigation, states and shared :is() branches
// stay in the first sheet. Keep mixed selector lists together: moving a reset
// branch after a component rule can change its cascade. Never descend into
// :not() or :has() to infer ownership. Deferred CSS stays before theme settings.
// On home, emoji editors and their controls are created by the deferred feature
// script inside conversations; the feed renders content with .newpress-emoji.
const internal = /^(?:ui-(?:modal|drawer)$|modal-(?:backdrop|close|icon)$|drawer-(?:backdrop|notices)$|oauth-|message-(?!unread)|conversation-|contact-|saved-|notification-(?:settings-|open$|icon$|copy$|item$|mark-read$)|interaction-(?:login|register|info|drawer|tabs|notices|connection|error|load-more|empty|loading$|select$|inline-empty$)|thread-(?:messages|log|welcome)$|password-input$|quick-actions|toast(?:$|-)|emoji-|icon-button$|fluent-input-group$)/;
function requiresOverlay(selector) {
  return selector.nodes.some(node =>
    node.type === 'class' && internal.test(node.value) ||
    // Home renders no select or textarea outside its deferred conversations.
    node.type === 'tag' && ['textarea', 'select'].includes(node.value.toLowerCase()) ||
    node.type === 'pseudo' && [':is', ':where'].includes(node.value) && node.nodes.length && node.nodes.every(requiresOverlay));
}

function splitRequiredRules(css, required) {
  const initial = postcss.parse(css), overlays = postcss.root();
  const parents = new Map([[initial, overlays]]);
  const destination = parent => {
    if (!parents.has(parent)) {
      const clone = parent.clone({ nodes: [] });
      destination(parent.parent).append(clone);
      parents.set(parent, clone);
    }
    return parents.get(parent);
  };
  initial.walkRules(rule => {
    if (rule.parent.type === 'atrule' && rule.parent.name.endsWith('keyframes')) return;
    const selectors = selectorParser().astSync(rule.selector);
    if (selectors.nodes.length && selectors.nodes.every(required)) {
      destination(rule.parent).append(rule.clone());
      rule.remove();
    }
  });
  initial.walkAtRules(rule => { if (rule.nodes && !rule.nodes.length) rule.remove(); });
  return { initial: initial.toString(), overlays: overlays.toString() };
}

export function splitHomeOverlays(css) {
  const result = splitRequiredRules(css, requiresOverlay);
  const initial = postcss.parse(result.initial), overlays = postcss.parse(result.overlays);
  const tokens = tree => {
    const values = new Set();
    tree.walkDecls(declaration => declaration.value.split(/[^\w-]+/).forEach(value => values.add(value)));
    return values;
  };
  const first = tokens(initial), later = tokens(overlays);
  // These named animations are CSS-owned; scripts never set their names.
  // Shared navigation/search animations keep their original first-sheet owner.
  const dialogAnimations = new Set(['pop-in', 'slide-in', 'toast-spin', 'interaction-spin']);
  initial.walkAtRules(rule => {
    if (rule.parent === initial && rule.name.endsWith('keyframes') && dialogAnimations.has(rule.params) && !first.has(rule.params) && later.has(rule.params)) {
      overlays.append(rule.clone()); rule.remove();
    }
  });
  return { initial: initial.toString(), overlays: overlays.toString() };
}

export function pruneHomeLegacy(css) {
  // Template words such as "article" and "hero", and shared icon definitions,
  // can look like class usage to a text extractor. Home now uses home-hero and
  // home-feed-item; these original components have no route renderer. Match
  // complete class names and preserve every mixed/negative/relational rule.
  const obsolete = new Set(['hero', 'article', 'avatar-row', 'theme-mark', 'notice-widget', 'rating-stars', 'admin-login-heading', 'button']);
  const requiresLegacy = selector => selector.nodes.some(node =>
    node.type === 'class' && obsolete.has(node.value) ||
    node.type === 'pseudo' && [':is', ':where'].includes(node.value) && node.nodes.length && node.nodes.every(requiresLegacy));
  return splitRequiredRules(css, requiresLegacy).initial;
}

export function pruneOtherHomeStyle(css, style) {
  if (!['classic', 'liquid-glass'].includes(style)) throw new Error('Unknown homepage style');
  const other = style === 'classic' ? 'liquid-glass' : 'classic';
  return splitRequiredRules(css, selector => {
    const end = selector.nodes.findIndex(node => node.type === 'combinator');
    const root = end < 0 ? selector.nodes : selector.nodes.slice(0, end);
    return root.some(node => node.type === 'tag' && node.value === 'html') &&
      root.some(node => node.type === 'attribute' && node.attribute === 'data-style' && node.operator === '=' && node.value === other);
  }).initial;
}

export function splitHomeSearch(css) {
  const internal = /^(?:search-preview-(?:heading|list|result|footer)$|search-result-)/;
  const requiresSearch = selector => selector.nodes.some(node =>
    node.type === 'class' && internal.test(node.value) ||
    node.type === 'pseudo' && [':is', ':where'].includes(node.value) && node.nodes.length && node.nodes.every(requiresSearch));
  // The initial loading/error panel still needs the preview shell, status and
  // retry button. Only result content created by the optional search JS moves.
  return splitRequiredRules(css, requiresSearch);
}

export function splitHomeReading(css) {
  // These optional blocks are absent from the default layout. Their CSS is
  // linked by SSR whenever either block is actually rendered in any region.
  // Shared focus/hover lists stay here so their cascade order is unchanged.
  const requiresReading = selector => selector.nodes.some(node =>
    node.type === 'class' && /^home-(?:guide(?:-|$)|updated-)/.test(node.value) ||
    node.type === 'pseudo' && [':is', ':where'].includes(node.value) && node.nodes.length && node.nodes.every(requiresReading));
  return splitRequiredRules(css, requiresReading);
}

export function splitCookieDialog(css) {
  const requiresDialog = selector => selector.nodes.some(node =>
    node.type === 'class' && /^cookie-(?:dialog(?:-|$)|categor(?:y|ies)(?:-|$)|required$|switch(?:-|$))/.test(node.value) ||
    node.type === 'pseudo' && [':is', ':where'].includes(node.value) && node.nodes.length && node.nodes.every(requiresDialog));
  // Shared buttons, focus states and the first-visit banner remain immediate.
  return splitRequiredRules(css, requiresDialog);
}

export function deduplicateHomeCSS(css) {
  const tree = postcss.parse(css), rules = [], seen = new Set();
  tree.walkRules(rule => rules.push(rule));
  for (const rule of rules.reverse()) {
    const context = [];
    let parent = rule.parent;
    while (parent.type === 'atrule' && ['media', 'supports', 'container'].includes(parent.name)) {
      context.unshift([parent.name, parent.params]); parent = parent.parent;
    }
    // Layer registration, keyframes and nested selectors have their own order.
    if (parent.type !== 'root' || rule.nodes.some(node => node.type === 'rule' || node.type === 'atrule')) continue;
    for (const declaration of [...rule.nodes].reverse()) {
      if (declaration.type !== 'decl') continue;
      const key = JSON.stringify([context, rule.selector, declaration.prop, declaration.value, !!declaration.important]);
      // Remove only an identical earlier declaration for the identical
      // selector and conditions. Preserve fallbacks, priority and later order.
      if (seen.has(key)) declaration.remove(); else seen.add(key);
    }
    if (!rule.nodes.length) rule.remove();
  }
  tree.walkAtRules(rule => {
    if (['media', 'supports', 'container'].includes(rule.name) && !rule.nodes?.length) rule.remove();
  });
  return tree.toString();
}
