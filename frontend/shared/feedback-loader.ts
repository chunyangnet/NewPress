import type { FeedbackHandle, FeedbackOptions } from './feedback-types';
import { feedbackErrors } from './feedback-selectors';

// Quiet pages need only this bridge. Fetch the presentation and its stylesheet
// on an explicit notice, an actual error, or interaction with a form.
(() => {
  if (window.NewPressFeedback) return;
  const entry = document.currentScript as HTMLScriptElement;
  const queued: { message: string; tone?: string; options?: FeedbackOptions; cancelled?: boolean; handle?: FeedbackHandle }[] = [];
  let pending = false;
  let validationRequested = false;
  function load() {
    if (pending || window.NewPressFeedback?.ready) return;
    pending = true;
    const style = document.createElement('link'); style.rel = 'stylesheet'; style.href = entry.src.replace(/\/js\/newpress-feedback-loader\.js/, '/css/newpress-feedback.css');
    const script = document.createElement('script'); script.src = entry.src.replace(/feedback-loader\.js/, 'feedback.js');
    script.onload = () => {
      observer.disconnect();
      for (const type of ['pointerdown', 'keydown', 'click', 'submit']) document.removeEventListener(type, warm, true);
      document.removeEventListener('invalid', invalid, true);
      for (const item of queued.splice(0)) if (!item.cancelled) item.handle = window.NewPressFeedback?.show(item.message, item.tone, item.options);
    };
    style.onerror = script.onerror = () => { pending = false; script.remove(); style.remove(); };
    style.onload = () => document.head.append(script);
    document.head.append(style);
  }
  window.NewPressFeedback = { show(message, tone, options) {
    const item: typeof queued[number] = { message, tone, options, cancelled: false }; queued.push(item); load();
    return { dismiss() { item.cancelled = true; item.handle?.dismiss(); } };
  } };
  const warm = (event: Event) => {
    if (event.target instanceof Element && event.target.closest('form, button, [role="button"]')) {
      load();
      if (event.type === 'click' || event.type === 'submit' || event instanceof KeyboardEvent && event.key === 'Enter' && !event.isComposing) {
        validationRequested = true; setTimeout(() => { validationRequested = false; }, 0);
      }
    }
  };
  for (const type of ['pointerdown', 'keydown', 'click', 'submit']) document.addEventListener(type, warm, true);
  const invalid = (event: Event) => {
    const source = event.target;
    if (!validationRequested || !(source instanceof HTMLInputElement || source instanceof HTMLTextAreaElement || source instanceof HTMLSelectElement)) return;
    validationRequested = false;
    const label = source.getAttribute('aria-label') || source.labels?.[0]?.textContent?.trim() || source.name;
    window.NewPressFeedback?.show((label ? label + '：' : '') + source.validationMessage, 'error', { source, title: '请检查表单' });
  };
  document.addEventListener('invalid', invalid, true);
  function check(root: Element) {
    const candidates = [...root.querySelectorAll<HTMLElement>(feedbackErrors)];
    if (root.matches(feedbackErrors)) candidates.unshift(root as HTMLElement);
    if (candidates.some(node => node.textContent?.trim() && !node.closest('[hidden],dialog:not([open]),[data-feedback-silent]') && node.getClientRects().length)) load();
  }
  const observer = new MutationObserver(records => {
    for (const record of records) {
      if (record.type === 'attributes') check(record.target as Element);
      else record.addedNodes.forEach(node => { if (node instanceof Element) check(node); else if (node.parentElement?.matches(feedbackErrors)) check(node.parentElement); });
    }
  });
  function start() {
    // Empty feedback outlets and hidden dialogs are common in SSR markup.
    check(document.body);
    observer.observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: ['data-tone', 'data-error', 'hidden', 'open', 'class'] });
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start, { once: true }); else start();
})();
