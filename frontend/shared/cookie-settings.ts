import type { CookieSettings } from './consent-types';

// Only the settings dialog needs these controls. Banner choices remain bound
// by the consent controller even when this optional presentation fails to load.
export function bindCookieSettings({ dialog, analytics, save }: CookieSettings): void {
  let opener: HTMLElement | null = null;
  const updateToggle = () => {
    const state = dialog.querySelector('[data-cookie-state]');
    if (state) state.textContent = analytics.checked ? '已开启' : '已关闭';
  };
  const close = () => { if (dialog.open) dialog.close(); };
  document.querySelectorAll<HTMLElement>('[data-cookie-open]').forEach(button => {
    button.addEventListener('click', event => {
      opener = event.currentTarget instanceof HTMLElement ? event.currentTarget : null;
      analytics.checked = window.NewPressCookieConsent?.allowsAnalytics() === true;
      updateToggle();
      if (!dialog.open) {
        dialog.showModal();
        document.documentElement.classList.add('cookie-dialog-open');
      }
    });
  });
  dialog.querySelectorAll('[data-cookie-close]').forEach(button => button.addEventListener('click', close));
  dialog.querySelector('[data-cookie-save]')?.addEventListener('click', () => save(analytics.checked));
  analytics.addEventListener('change', updateToggle);
  document.addEventListener('newpress:cookie-consent', updateToggle);
  dialog.addEventListener('close', () => {
    if (dialog.open) return;
    document.documentElement.classList.remove('cookie-dialog-open');
    if (opener?.getClientRects().length) opener.focus({ preventScroll: true });
  });
  dialog.addEventListener('click', event => {
    if (dialog.hasAttribute('data-public-dialog') || event.target !== dialog) return;
    const rect = dialog.getBoundingClientRect();
    if (event.clientX < rect.left || event.clientX > rect.right || event.clientY < rect.top || event.clientY > rect.bottom) close();
  });
  updateToggle();
}
