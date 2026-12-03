import type { FeedbackAPI, FeedbackControl, FeedbackHandle, FeedbackOptions } from './feedback-types';
import { feedbackErrors as errorSelector } from './feedback-selectors';

// One presentation for explicit notices and existing server/client form errors.
// Observe feedback elements, never requests: controllers still decide which
// failures belong to the current action and which cancellations stay silent.
(() => {
  // A timed-out loader can remove a script after its download was scheduled.
  // Do not let that detached runtime initialize without its paired stylesheet.
  const entry = document.currentScript;
  if (entry?.hasAttribute('data-feedback-runtime') && !entry.isConnected) return;
  if (window.NewPressFeedback?.ready) return;
  const ignored = '[data-feedback-stack], .toast-stack, .admin-toast-stack, [data-feedback-silent], template';
  const metadata = {
    error: { title: '操作未完成', icon: '!', duration: 0 },
    warning: { title: '请留意', icon: '!', duration: 6000 },
    success: { title: '操作完成', icon: '✓', duration: 4000 },
    info: { title: '提示', icon: 'i', duration: 4500 },
    loading: { title: '处理中', icon: '…', duration: 0 },
  };
  type Notice = FeedbackHandle & { element: HTMLElement; source?: HTMLElement; restart(): void; pause(reason: string, active: boolean): void };
  const notices = new Map<string, Notice>();
  const sources = new Map<HTMLElement, { message: string; handle: FeedbackHandle }>();
  const pending = new Map<HTMLElement, boolean>();
  const invalidForms = new Map<HTMLFormElement | FeedbackControl, FeedbackControl>();
  const validations = new Map<FeedbackControl, FeedbackHandle>();
  let stack: HTMLElement | undefined, timer: ReturnType<typeof setTimeout> | undefined;

  function topDialog(): HTMLDialogElement | undefined {
    const dialogs = [...document.querySelectorAll<HTMLDialogElement>('dialog[open]')];
    return dialogs.find(dialog => dialog.contains(document.activeElement)) || dialogs.at(-1);
  }
  function positionStack() {
    if (!stack) return;
    const dialog = topDialog();
    const panel = dialog?.querySelector<HTMLElement>(':scope > section') || dialog;
    const parent = panel?.querySelector<HTMLElement>(':scope > .np-dialog-body, :scope > .shop-dialog-body') || panel || document.body;
    // Modal summaries occupy space in the content scroller. A viewport popover
    // can cover a modal's close or retry action, especially on narrow screens.
    const inline = !!dialog;
    const header = !inline && document.body.matches('.admin-workbench:not(.is-writing-workspace)') ? document.querySelector('.admin-topbar') : null;
    if (header) stack.style.setProperty('--np-feedback-clearance', Math.max(0, Math.ceil(header.getBoundingClientRect().bottom)) + 'px');
    else stack.style.removeProperty('--np-feedback-clearance');
    const popover = typeof stack.showPopover === 'function';
    if (popover && stack.matches(':popover-open') && (inline || !notices.size || stack.parentElement !== parent)) stack.hidePopover?.();
    if (inline || !popover) stack.removeAttribute('popover'); else if (!stack.hasAttribute('popover')) stack.setAttribute('popover', 'manual');
    stack.classList.toggle('np-feedback-inline', inline);
    if (stack.parentElement !== parent) {
      const header = inline ? parent.querySelector(':scope > header') : null;
      if (header) header.after(stack); else if (inline) parent.prepend(stack); else parent.append(stack);
    }
    if (!inline && notices.size && popover && !stack.matches(':popover-open')) stack.showPopover();
  }
  function getStack() {
    if (!stack) {
      stack = document.createElement('div');
      stack.className = 'np-feedback-stack'; stack.dataset.feedbackStack = '';
      stack.setAttribute('popover', 'manual'); stack.setAttribute('aria-label', '操作提示');
      document.body.append(stack);
    }
    return stack;
  }
  function visible(source: HTMLElement) {
    return source.isConnected && !source.closest('[hidden], [aria-hidden="true"], dialog:not([open])') &&
      source.getClientRects().length > 0 && getComputedStyle(source).visibility !== 'hidden';
  }
  function details(source: HTMLElement) {
    const section = source.closest<HTMLElement>('[data-settings-section]');
    if (section?.hidden) [...document.querySelectorAll<HTMLElement>('[data-settings-target]')]
      .find(link => link.dataset.settingsTarget === section.getAttribute('id'))?.click();
    for (let parent = source.parentElement; parent; parent = parent.parentElement) {
      if (parent instanceof HTMLDetailsElement) parent.open = true;
    }
    if (!visible(source)) return;
    source.scrollIntoView({ block: 'center', behavior: 'instant' });
    if (!source.hasAttribute('tabindex')) source.tabIndex = -1;
    source.focus({ preventScroll: true });
  }
  const show: FeedbackAPI['show'] = (message, tone = 'info', options: FeedbackOptions = {}) => {
    message = message.trim();
    if (!message) return { dismiss() {} };
    const kind = Object.hasOwn(metadata, tone) ? tone as keyof typeof metadata : 'info', meta = metadata[kind];
    const key = JSON.stringify([kind, message]);
    const existing = notices.get(key);
    if (existing) { existing.source ||= options.source; existing.restart(); positionStack(); return existing; }
    while (notices.size >= 3) notices.values().next().value?.dismiss();
    const element = document.createElement('div'); element.className = 'np-feedback'; element.dataset.tone = kind;
    const mark = document.createElement('span'); mark.className = 'np-feedback-icon'; mark.textContent = meta.icon; mark.setAttribute('aria-hidden', 'true');
    const copy = document.createElement('div'); copy.className = 'np-feedback-copy';
    const announcement = document.createElement('div'); announcement.setAttribute('role', kind === 'error' || kind === 'warning' ? 'alert' : 'status'); announcement.setAttribute('aria-atomic', 'true');
    const title = document.createElement('strong'); title.textContent = options.title || meta.title;
    const text = document.createElement('p'); text.textContent = message;
    announcement.append(title, text); copy.append(announcement);
    const jump = document.createElement('button'); jump.type = 'button'; jump.className = 'np-feedback-details'; jump.textContent = '查看详情'; jump.hidden = !options.source;
    copy.append(jump);
    const close = document.createElement('button'); close.type = 'button'; close.className = 'np-feedback-close'; close.setAttribute('aria-label', '关闭提示'); close.textContent = '×';
    element.append(mark, copy, close);
    const trigger = options.trigger || (document.activeElement instanceof HTMLElement ? document.activeElement : undefined);
    const requested = Number(options.duration);
    const duration = options.duration !== undefined && Number.isFinite(requested) ? Math.max(0, requested) : meta.duration;
    let timeout: ReturnType<typeof setTimeout> | undefined, remaining = duration, started = 0;
    const pauses = new Set(document.hidden ? ['document'] : []);
    const resume = () => { if (duration && !pauses.size) { started = Date.now(); timeout = setTimeout(() => notice.dismiss(), remaining); } };
    const notice: Notice = {
      element, source: options.source,
      dismiss() {
        if (notices.get(key) !== notice) return;
        clearTimeout(timeout);
        let focus: HTMLElement | undefined | null;
        if (element.contains(document.activeElement)) {
          const neighbor = element.nextElementSibling || element.previousElementSibling;
          focus = neighbor?.querySelector<HTMLButtonElement>('.np-feedback-close') || (trigger?.isConnected ? trigger : undefined);
        }
        element.remove(); notices.delete(key); positionStack();
        focus?.focus({ preventScroll: true });
      },
      restart() { clearTimeout(timeout); remaining = duration; jump.hidden = !notice.source; resume(); },
      pause(reason, active) {
        if (active) {
          if (!pauses.size) { clearTimeout(timeout); remaining = Math.max(0, remaining - (Date.now() - started)); }
          pauses.add(reason);
        } else if (pauses.delete(reason) && !pauses.size) resume();
      },
    };
    close.addEventListener('click', () => {
      notice.dismiss();
      // WebKit pointer clicks need not focus a button before it is removed.
      const dialog = topDialog();
      if (trigger?.isConnected && (!dialog || dialog.contains(trigger))) trigger.focus({ preventScroll: true });
    });
    jump.addEventListener('click', () => { if (notice.source?.isConnected) details(notice.source); });
    element.addEventListener('pointerenter', () => notice.pause('pointer', true));
    element.addEventListener('pointerleave', () => notice.pause('pointer', false));
    element.addEventListener('focusin', () => notice.pause('focus', true));
    element.addEventListener('focusout', event => { if (!(event.relatedTarget instanceof Node) || !element.contains(event.relatedTarget)) notice.pause('focus', false); });
    notices.set(key, notice); getStack().append(element); positionStack(); resume();
    const source = options.source;
    if (source instanceof HTMLInputElement || source instanceof HTMLTextAreaElement || source instanceof HTMLSelectElement) validations.set(source, notice);
    return notice;
  };
  function validate(control: FeedbackControl) {
    const form = control.form || control;
    if (!invalidForms.has(form)) invalidForms.set(form, control);
    schedule();
  }
  window.NewPressFeedback = Object.freeze({ show, validate, ready: true });

  function message(source: HTMLElement): string {
    // Action labels (retry, close, locate) are not part of the error copy.
    const copy = source.cloneNode(true) as HTMLElement;
    copy.querySelectorAll('button, svg, [hidden], [aria-hidden="true"]').forEach(node => node.remove());
    return (copy.textContent || '').replace(/\s+/g, ' ').trim();
  }
  function collect(root: Element, changed = false) {
    if (root.closest(ignored)) return;
    const source = root.closest<HTMLElement>(errorSelector);
    if (source) pending.set(source, changed || pending.get(source) || false);
    if (sources.has(root as HTMLElement)) pending.set(root as HTMLElement, changed || pending.get(root as HTMLElement) || false);
    root.querySelectorAll<HTMLElement>(errorSelector).forEach(node => {
      if (!node.closest(ignored)) pending.set(node, changed || pending.get(node) || false);
    });
  }
  function flush() {
    timer = undefined;
    const retired = new Set<FeedbackHandle>();
    // Keep notices attached to live form errors only. A successful retry,
    // region replacement or dialog closure must not leave a stale error toast.
    for (const [source, previous] of sources) {
      if (!source.matches(errorSelector) || !visible(source) || !message(source)) {
        retired.add(previous.handle); sources.delete(source);
      }
    }
    for (const [source, changed] of pending) {
      if (!source.matches(errorSelector) || !visible(source) || source.closest(ignored)) continue;
      const text = message(source), previous = sources.get(source);
      if (!text || previous?.message === text && !changed) continue;
      if (previous && previous.message !== text) retired.add(previous.handle);
      sources.set(source, { message: text, handle: show(text, 'error', { source }) });
    }
    retired.forEach(handle => { if (![...sources.values()].some(source => source.handle === handle)) handle.dismiss(); });
    for (const notice of notices.values()) {
      const owners = [...sources].filter(([, source]) => source.handle === notice);
      if (owners.length && !owners.some(([source]) => source === notice.source)) notice.source = owners[0]![0];
    }
    for (const [control, handle] of validations) {
      if (!visible(control) || control.validity.valid) { handle.dismiss(); validations.delete(control); }
    }
    for (const control of invalidForms.values()) {
      if (control.validity.valid || !visible(control)) continue;
      const label = (control.getAttribute('aria-label') || control.labels?.[0]?.textContent || control.name || '').replace(/\s+/g, ' ').trim();
      validations.get(control)?.dismiss();
      validations.set(control, show((label ? label + '：' : '') + control.validationMessage, 'error', { source: control, title: '请检查表单' }));
    }
    invalidForms.clear();
    pending.clear(); positionStack();
  }
  function schedule() { if (timer === undefined) timer = setTimeout(flush, 0); }
  const observer = new MutationObserver(records => {
    let relevant = false;
    for (const record of records) {
      const target = record.target instanceof Element ? record.target : record.target.parentElement;
      if (!target || target.closest(ignored)) continue;
      relevant = true;
      if (record.type === 'childList') {
        const source = target.closest<HTMLElement>(errorSelector);
        if (source) pending.set(source, true);
        record.addedNodes.forEach(node => { if (node instanceof Element) collect(node); });
      } else collect(target, record.type === 'characterData');
    }
    if (relevant) schedule();
  });
  function start() {
    collect(document.body);
    observer.observe(document.body, { childList: true, subtree: true, characterData: true, attributes: true,
      attributeFilter: ['hidden', 'open', 'class', 'style', 'aria-hidden', 'role', 'data-tone', 'data-error', 'data-feedback-error'] });
    schedule();
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', start, { once: true }); else start();
  document.addEventListener('visibilitychange', () => notices.forEach(notice => notice.pause('document', document.hidden)));
  window.addEventListener('resize', () => { if (notices.size) positionStack(); }, {passive:true});
  let validationRequested = false, validationTimer: ReturnType<typeof setTimeout> | undefined;
  const requestValidation = () => {
    validationRequested = true; clearTimeout(validationTimer);
    validationTimer = setTimeout(() => { validationRequested = false; }, 0);
  };
  // checkValidity() also runs while typing and while painting disabled buttons.
  // Only a submission/action should turn native invalid events into a notice.
  document.addEventListener('click', event => {
    if (event.target instanceof Element && event.target.closest('button, input[type="submit"], input[type="image"]')) requestValidation();
  }, true);
  document.addEventListener('keydown', event => {
    if (event.key === 'Enter' && !event.isComposing && event.target instanceof Element &&
      (!event.target.matches('textarea, [contenteditable]') || event.ctrlKey || event.metaKey)) requestValidation();
  }, true);
  document.addEventListener('submit', requestValidation, true);
  document.addEventListener('invalid', event => {
    if (!validationRequested) return;
    const control = event.target;
    if (!(control instanceof HTMLInputElement || control instanceof HTMLSelectElement || control instanceof HTMLTextAreaElement)) return;
    validate(control);
  }, true);
  document.addEventListener('input', () => { if (validations.size) schedule(); });
  document.addEventListener('change', () => { if (validations.size) schedule(); });
  document.addEventListener('reset', schedule);
  document.addEventListener('close', schedule, true);
  window.addEventListener('pageshow', () => { collect(document.body); schedule(); });
})();
