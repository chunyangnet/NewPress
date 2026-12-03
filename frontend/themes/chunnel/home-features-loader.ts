import type { HomeLoad } from './home-types';
import { $ } from './home-dom';
import { homeConsent } from './home-variant';

export function initHomeFeatures(glass: boolean, load: HomeLoad): () => boolean {
  const controls = '[data-home-checkin], [data-saved-open], [data-favorite], [data-follow], [data-reaction], [data-share], [data-unavailable], [data-account-login], [data-account-register], [data-account-logout], [data-drawer-open], [data-modal-open], [data-message-to], [data-toast]' + (homeConsent ? ', [data-cookie-open]' : '');
  let intent: { target: HTMLElement } | null | undefined, featureReady = false, cookieReady = false;
  // The theme supplies the hidden status markup with the page, so its initial
  // script only binds behavior. Missing custom markup must not throw.
  const status = $('[data-home-feature-status]');
  const message = status?.children[0] as HTMLSpanElement | undefined;
  const retry = status?.children[1] as HTMLButtonElement | undefined;
  const dismiss = status?.children[2] as HTMLButtonElement | undefined;
  if (!status || !message || !retry || !dismiss) return () => false;
  document.body.append(status);
  const clear = (restore = false) => {
    const previous = intent; intent = null;
    previous?.target.removeAttribute('aria-busy');
    if (restore || status.contains(document.activeElement)) previous?.target.focus({ preventScroll: true });
    status.hidden = true;
  };
  const activate = async (target: HTMLElement) => {
    clear(); const action = { target }; intent = action;
    target.setAttribute('aria-busy', 'true');
    message.textContent = '正在加载…'; retry.hidden = true; status.hidden = false;
    try {
      if (homeConsent && target.hasAttribute('data-cookie-open')) {
        // Consent state and accept/reject are already available. Settings load
        // after explicit use, with the same pending/retry/cancel behavior.
        await Promise.all([
          load('cookie-dialog.css'),
          load('chunnel-cookie-settings.js', () => window.ChunnelCookieSettings?.ready),
        ]);
        cookieReady = true;
      } else {
        await Promise.all([
          load(`chunnel-home-overlays${glass ? '-glass' : ''}.css`),
          load('chunnel-home-features.js', () => window.ChunnelHomeFeaturesReady),
        ]);
        featureReady = true;
      }
      if (intent !== action) return;
      clear(); if (target.isConnected) target.click();
    } catch {
      if (intent !== action) return;
      if (!target.isConnected) { clear(); return; }
      target.removeAttribute('aria-busy');
      message.textContent = '加载失败，请重试。'; retry.hidden = false;
      if (document.activeElement === target) retry.focus({ preventScroll: true });
    }
  };
  document.addEventListener('click', (event) => {
    const target = event.target instanceof Element && event.target.closest<HTMLElement>(controls);
    if (!target || (homeConsent && target.hasAttribute('data-cookie-open') ? cookieReady : featureReady) || (target.matches('a') && (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey))) return;
    event.preventDefault(); event.stopImmediatePropagation();
    if (intent?.target !== target || !target.hasAttribute('aria-busy')) activate(target);
  }, true);
  dismiss.addEventListener('click', () => clear(true));
  retry.addEventListener('click', () => { if (intent) activate(intent.target); });
  document.addEventListener('keydown', (event) => {
    if (intent && event.key === 'Escape' && !event.isComposing) { event.preventDefault(); clear(true); }
  }, true);
  document.addEventListener('pointerdown', (event) => {
    if (intent && event.target instanceof Element && !event.target.closest(controls) && !status.contains(event.target)) clear();
  }, true);
  document.addEventListener('focusin', (event) => {
    if (intent && event.target instanceof Node && !intent.target.contains(event.target) && !status.contains(event.target)) clear();
  });
  window.addEventListener('pagehide', () => clear());
  if (homeConsent) document.addEventListener('newpress:cookie-consent', () => {
    if (intent?.target.hasAttribute('data-cookie-open')) clear();
  });

  return () => featureReady;
}
