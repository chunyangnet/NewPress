// Public dialog presentation is shared by the built-in UI and all bundled themes.
// Keep business controls and their cancel guards in their original controllers.
(() => {
// A timed-out download may still execute after its paired CSS was removed.
const entry = document.currentScript;
if (entry?.hasAttribute('data-dialog-runtime') && !entry.isConnected || window.NewPressDialogsReady) return;
const selectors = [
  'dialog[data-modal]', 'dialog[data-drawer]', 'dialog[data-collection-dialog]',
  'dialog[data-billing-confirm]', 'dialog[data-billing-order-dialog]',
  'dialog[data-wallet-confirm]', 'dialog[data-progression-dialog]', 'dialog[data-tip-dialog]',
  'dialog[data-cookie-dialog]', 'dialog#site-search', 'dialog.npr-checkout',
  'dialog.npw-lightbox', 'dialog.npw-packet-dialog',
].join(',');
const closeSelector = '.modal-close, [data-drawer-close]:is(button), .billing-close, .recognition-close, .cookie-dialog-close, [data-search-close], .npr-close';
type Session = { launcher: HTMLElement | null; open: boolean };
const sessions = new Map<HTMLDialogElement, Session>();
let launcher: HTMLElement | null = window.NewPressDialogLauncher || null;
let titleID = 0;
let focused = document.activeElement instanceof HTMLElement ? document.activeElement : null;

function rememberLauncher(event: Event) {
  const target = event instanceof SubmitEvent ? event.submitter : event.target;
  if (!(target instanceof Element)) return;
  launcher = target.closest<HTMLElement>('button, a, input, [tabindex]');
}
// Pointer clicks in Safari do not necessarily focus buttons.
document.addEventListener('click', rememberLauncher, true);
document.addEventListener('submit', rememberLauncher, true);
document.addEventListener('focusin', event => {
  if (!(event.target instanceof HTMLElement)) return;
  const dialog = event.target.closest('dialog');
  if (!dialog?.open || sessions.get(dialog)?.open) { focused = event.target; launcher = null; }
}, true);

function viewport() {
  document.documentElement.style.setProperty('--np-dialog-viewport', `${window.visualViewport?.height || window.innerHeight}px`);
}
function syncLock() {
  document.documentElement.classList.toggle('np-dialog-open', !!document.querySelector('dialog[open][data-public-dialog]'));
  document.body.classList.toggle('modal-open', !!document.querySelector('dialog[open][data-modal], dialog[open][data-drawer]'));
}
function requestClose(dialog: HTMLDialogElement) {
  // Dispatch the same cancellable event as Escape so submitting transactions
  // and animated overlays retain their existing close policy.
  if (dialog.open && dialog.dispatchEvent(new Event('cancel', { cancelable: true }))) dialog.close();
}
function closeIcon(button: HTMLButtonElement) {
  button.classList.add('np-dialog-close');
  if (button.querySelector('svg')) return;
  button.textContent = '';
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('viewBox', '0 0 24 24'); svg.setAttribute('aria-hidden', 'true');
  const path = document.createElementNS(svg.namespaceURI, 'path');
  path.setAttribute('d', 'M6 6l12 12M18 6L6 18');
  path.setAttribute('fill', 'none'); path.setAttribute('stroke', 'currentColor');
  path.setAttribute('stroke-width', '1.7'); path.setAttribute('stroke-linecap', 'round');
  svg.append(path); button.append(svg);
}
function frame(dialog: HTMLDialogElement) {
  const panel = dialog.matches('[data-modal], [data-drawer]') ? dialog.querySelector<HTMLElement>(':scope > section') : dialog;
  if (!panel) return;
  if (dialog.matches('[data-drawer]')) {
    panel.querySelectorAll<HTMLButtonElement>('header button[data-drawer-close]').forEach(closeIcon);
    return;
  }
  if (dialog.matches('.npw-lightbox, .npw-packet-dialog')) {
    dialog.querySelectorAll<HTMLButtonElement>(':scope > button').forEach(closeIcon);
    return;
  }
  if (panel.querySelector(':scope > .np-dialog-header')) return;
  const active = dialog.open && document.activeElement instanceof HTMLElement && panel.contains(document.activeElement) ? document.activeElement : null;
  let close = panel.querySelector<HTMLButtonElement>(closeSelector);
  if (close?.closest('form[method="dialog"]')) {
    close.type = 'button'; close.addEventListener('click', () => requestClose(dialog));
  }
  if (!close) {
    close = document.createElement('button'); close.type = 'button';
    close.setAttribute('aria-label', '关闭弹窗');
    close.addEventListener('click', () => requestClose(dialog));
  }
  closeIcon(close);
  const title = panel.querySelector<HTMLElement>('h2, h3');
  if (title) {
    title.id ||= `public-dialog-title-${++titleID}`;
    dialog.setAttribute('aria-labelledby', title.id);
  }
  const header = panel.querySelector<HTMLElement>(':scope > header, :scope > .billing-dialog-head, :scope > .cookie-dialog-header') || document.createElement('header');
  header.classList.add('np-dialog-header');
  close.remove();
  const heading = document.createElement('div'); heading.className = 'np-dialog-heading';
  heading.append(...header.childNodes);
  if (title && !heading.contains(title)) heading.append(title);
  header.append(heading, close);
  header.remove();
  const body = document.createElement('div'); body.className = 'np-dialog-body';
  body.append(...panel.childNodes);
  // The old resource close form is now empty; it has no business fields.
  body.querySelectorAll('form[method="dialog"]:empty').forEach(form => form.remove());
  panel.append(header, body); panel.classList.add('np-dialog-frame');
  active?.focus({ preventScroll: true });
}
function restoreFocus(dialog: HTMLDialogElement, session = sessions.get(dialog)) {
  if (!session || dialog.open) return;
  session.open = false;
  syncLock();
  // Follow launchers through replaced overlays (e.g. login -> registration).
  let target = session.launcher;
  const visited = new Set<HTMLElement>();
  while (target && !visited.has(target)) {
    visited.add(target);
    const parent = target.closest('dialog');
    if (!parent || parent.open) break;
    target = sessions.get(parent)?.launcher || null;
  }
  if (target?.isConnected && target.getClientRects().length && !target.closest('[hidden], [inert]') && !target.matches(':disabled')) {
    const top = [...sessions].filter(([d, s]) => s.open && d.open).at(-1)?.[0];
    if (!top || top.contains(target)) target.focus({ preventScroll: true });
  }
}
function opened(dialog: HTMLDialogElement, session: Session) {
  if (!dialog.open || session.open) return;
  session.open = true;
  session.launcher = (launcher && !dialog.contains(launcher) ? launcher : null) || (focused && !dialog.contains(focused) ? focused : session.launcher);
  // Keep insertion order equal to modal stacking order, including reopens.
  sessions.delete(dialog); sessions.set(dialog, session);
  frame(dialog);
  viewport(); syncLock();
  dialog.scrollTop = 0;
  dialog.querySelectorAll<HTMLElement>('.np-dialog-body, :scope > section').forEach(body => { body.scrollTop = 0; });
}
function prepare(dialog: HTMLDialogElement) {
  if (sessions.has(dialog)) return;
  const active = document.activeElement;
  const session = { launcher: launcher || (active instanceof HTMLElement ? active : null), open: false };
  sessions.set(dialog, session);
  dialog.dataset.publicDialog = '';
  frame(dialog);
  let backdropStart = false;
  const outside = (event: MouseEvent) => {
    if (event.target !== dialog && !(event.target instanceof Element && event.target.matches('.modal-backdrop, .drawer-backdrop'))) return false;
    const panel = dialog.matches('[data-modal], [data-drawer]') ? dialog.querySelector(':scope > section') : dialog.matches('.npw-lightbox') ? dialog.querySelector('img') : dialog;
    const rect = panel?.getBoundingClientRect();
    return !!rect && (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom);
  };
  dialog.addEventListener('pointerdown', event => { backdropStart = event.button === 0 && outside(event); });
  dialog.addEventListener('pointercancel', () => { backdropStart = false; });
  dialog.addEventListener('click', event => {
    const dismiss = backdropStart && outside(event); backdropStart = false;
    if (dismiss) requestClose(dialog);
  });
  dialog.addEventListener('close', () => queueMicrotask(() => restoreFocus(dialog, session)));
  opened(dialog, session);
}
document.querySelectorAll<HTMLDialogElement>(selectors).forEach(prepare);
new MutationObserver(records => {
  for (const record of records) {
    if (record.type === 'childList' && record.target instanceof Element) {
      const dialog = record.target.closest<HTMLDialogElement>('dialog[data-public-dialog]');
      if (dialog?.isConnected) frame(dialog);
    }
    if (record.type === 'attributes' && record.target instanceof HTMLDialogElement) {
      const dialog = record.target;
      if (!sessions.has(dialog) && dialog.matches(selectors)) prepare(dialog);
      const session = sessions.get(dialog);
      if (session) {
        if (record.oldValue === null || !dialog.open) session.open = false;
        if (dialog.open) opened(dialog, session);
      }
    }
    for (const node of record.addedNodes) {
      if (!(node instanceof Element)) continue;
      if (node.matches(selectors)) prepare(node as HTMLDialogElement);
      node.querySelectorAll<HTMLDialogElement>(selectors).forEach(prepare);
    }
  }
  for (const [dialog, session] of sessions) {
    if (!dialog.isConnected) {
      if (session.open) { session.open = false; syncLock(); }
      sessions.delete(dialog);
    }
  }
  syncLock();
}).observe(document.body, { subtree: true, childList: true, attributes: true, attributeOldValue: true, attributeFilter: ['open'] });
window.visualViewport?.addEventListener('resize', viewport);
window.addEventListener('resize', viewport);
viewport();
window.NewPressDialogsReady = true;
})();

export {};
