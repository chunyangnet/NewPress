import type { FeedbackAPI, FeedbackControl, FeedbackHandle } from './feedback-types';
import { feedbackErrors } from './feedback-selectors';
import { createPresentationLoader } from './presentation-loader';

// Quiet pages need only this bridge. Fetch the presentation and its stylesheet
// when an explicit notice or a visible error needs presentation.
export function initFeedbackBridge(source: string): void {
  if (window.NewPressFeedback) return;
  const queued = new Set<(api: FeedbackAPI) => void>();
  const events = ['keydown', 'click', 'submit'];
  let validationRequested = false, outstanding = false;
  function presenter() {
    const api = window.NewPressFeedback;
    return api?.ready && typeof api.show === 'function' ? api : undefined;
  }
  const load = createPresentationLoader('feedback',
    source.replace('/js/newpress-feedback-loader.js', '/css/newpress-feedback.css'),
    source.replace('feedback-loader.js', 'feedback.js'), presenter, () => {
      const api = presenter()!;
      observer.disconnect();
      for (const type of events) document.removeEventListener(type, action, true);
      document.removeEventListener('invalid', invalid, true);
      for (const deliver of queued) deliver(api);
      queued.clear();
    }, () => { window.NewPressFeedback = bridge; });
  const bridge: FeedbackAPI = { show(...args) {
    const api = presenter();
    if (api) return api.show(...args);
    let handle: FeedbackHandle | undefined;
    const deliver = (api: FeedbackAPI) => { handle = api.show(...args); };
    queued.add(deliver); if (document.body) load();
    return { dismiss() { queued.delete(deliver); handle?.dismiss(); } };
  } };
  window.NewPressFeedback = bridge;
  const action = (event: Event) => {
    const keyboard = event as KeyboardEvent;
    if (event.type === 'keydown' && (keyboard.key !== 'Enter' || keyboard.isComposing)) return;
    if (!(event.target instanceof Element) || !event.target.closest('form,button,input,[role=button]')) return;
    // A failed download can outlive its inline error. Recheck that error before
    // retrying on an ordinary action; explicit queued notices retain delivery.
    if (queued.size) load();
    if (outstanding) { outstanding = false; check(document.body); }
    validationRequested = true;
    setTimeout(() => { validationRequested = false; }, 0);
  };
  for (const type of events) document.addEventListener(type, action, true);
  const invalid = (event: Event) => {
    const source = event.target as FeedbackControl | null;
    if (!validationRequested || !(source instanceof HTMLElement) || !source.matches('input,textarea,select')) return;
    validationRequested = false;
    // The control may have been corrected or removed while the assets load.
    // The presenter checks its current validity and text when it is visible.
    queued.add(api => api.validate?.(source));
    load();
  };
  document.addEventListener('invalid', invalid, true);
  function check(root: Element) {
    const parent = root.closest<HTMLElement>(feedbackErrors);
    const candidates = parent ? [parent] : [...root.querySelectorAll<HTMLElement>(feedbackErrors)];
    if (candidates.some(node => node.textContent?.trim() && !node.closest('[hidden],dialog:not([open]),[data-feedback-silent]') && node.getClientRects().length)) { outstanding = true; load(); }
  }
  const observer = new MutationObserver(records => {
    const roots = new Set<Element>();
    for (const record of records) {
      for (const node of record.type === 'childList' ? record.addedNodes : [record.target]) {
        const root = node instanceof Element ? node : node.parentElement;
        if (root) roots.add(root);
      }
    }
    roots.forEach(check);
  });
  function start() {
    if (presenter()) return;
    if (queued.size) load();
    // Empty feedback outlets and hidden dialogs are common in SSR markup.
    check(document.body);
    observer.observe(document.body, { subtree: true, childList: true, characterData: true, attributes: true,
      attributeFilter: ['data-tone', 'data-error', 'data-feedback-error', 'role', 'hidden', 'open', 'class', 'style', 'aria-hidden'] });
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start, { once: true }); else start();
}
