import type { HomeLoad } from './home-types';
import { $ } from './home-dom';

export function initHomeSearch(load: HomeLoad, glass = false): void {
  const input = $<HTMLInputElement>('[data-search-input]');
  const form = $<HTMLFormElement>('[data-search-box]');
  const searchStatus = $('[data-home-search-status]');
  const copy = searchStatus?.children[0] as HTMLParagraphElement | undefined;
  const retry = searchStatus?.children[1] as HTMLButtonElement | undefined;
  if (!input || !form || !searchStatus || !copy || !retry) return;
  const listeners = new AbortController();
  const options = { signal: listeners.signal };
  let loading = false, composing = false, dismissed = false, canceledValue = '';
  const dismiss = () => {
    dismissed = true;
    canceledValue = input.value;
    searchStatus.hidden = true;
  };
  const open = async () => {
    if (window.ChunnelSearchReady) return;
    dismissed = false;
    searchStatus.hidden = false;
    if (loading) return;
    loading = true;
    form.setAttribute('aria-busy', 'true');
    copy.textContent = '加载预览，可回车搜索…'; retry.hidden = true;
    try {
      await Promise.all([
        load(`chunnel-home-search${glass ? '-glass' : ''}.css`),
        load('chunnel-home-search.js', () => window.ChunnelHomeSearch),
      ]);
      window.ChunnelHomeSearch!(composing, dismissed);
      listeners.abort();
      searchStatus.remove();
    } catch { copy.textContent = '预览失败，可回车搜索。'; retry.hidden = false; }
    finally { loading = false; form.removeAttribute('aria-busy'); }
  };
  // Keep the search input focused when a WebKit user presses the retry button.
  retry.addEventListener('pointerdown', event => { if (event.button === 0) event.preventDefault(); }, options);
  retry.addEventListener('click', () => { input.focus({ preventScroll: true }); void open(); }, options);
  input.addEventListener('focus', open, options);
  input.addEventListener('input', () => {
    if (!dismissed || !composing && input.value !== canceledValue) void open();
  }, options);
  input.addEventListener('compositionstart', () => { composing = true; void open(); }, options);
  input.addEventListener('compositionend', () => { composing = false; if (dismissed) canceledValue = input.value; }, options);
  form.addEventListener('keydown', event => {
    if (event.key !== 'Escape') return;
    if (event.isComposing || event.keyCode === 229 || composing) { event.stopPropagation(); return; }
    if (!searchStatus.hidden) event.preventDefault();
    dismiss();
  }, options);
  form.addEventListener('focusout', event => { if (!(event.relatedTarget instanceof Node && form.contains(event.relatedTarget))) dismiss(); }, options);
  form.addEventListener('submit', event => { if (composing) event.preventDefault(); else dismiss(); }, options);
  document.addEventListener('pointerdown', event => { if (!(event.target instanceof Node) || !form.contains(event.target)) dismiss(); }, options);
  document.addEventListener('chunnel:overlay', event => { if (event.detail.open) dismiss(); }, options);
  window.addEventListener('pagehide', dismiss, options);
}
