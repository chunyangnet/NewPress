import type { HomeLoad } from './home-types';
import { $ } from './home-dom';

export function initHomeFeedLoader(load: HomeLoad): void {
  const feedLinks = '#latest .home-filters a, #latest .home-sort-links a, #latest .home-view-switch a, #latest .pagination a';
  // Fixed status markup belongs to the document. A custom template without it
  // retains ordinary links, including when optional code cannot be downloaded.
  const status = $('[data-home-feed-error]');
  if (!status) return;
  let feedIntent: object | null | undefined;
  const clear = () => {
    feedIntent = null;
    status.hidden = true;
    $('#latest')?.removeAttribute('aria-busy');
  };
  document.addEventListener('click', async (event) => {
    if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
    const link = event.target instanceof Element && event.target.closest<HTMLAnchorElement>(feedLinks);
    if (!link || (link.target && link.target !== '_self') || link.hasAttribute('download')) return;
    const url = new URL(link.href, location.href);
    if (url.origin !== location.origin || url.pathname !== '/') return;
    // The runtime may initialize before its script load callback. A new action
    // already belongs to it and must retire any older pending replay.
    if (window.ChunnelHomeFeedReady) { if (feedIntent) clear(); return; }
    event.preventDefault();
    clear();
    const intent = {}; feedIntent = intent;
    $('#latest')?.setAttribute('aria-busy', 'true');
    try {
      await load('chunnel-home-feed.js', () => window.ChunnelHomeFeedReady);
      if (feedIntent !== intent) return;
      clear();
      if (link.isConnected) link.click();
    } catch {
      if (feedIntent === intent) {
        clear();
        if (window.Chunnel?.showToast) window.Chunnel.showToast(status.textContent || '', 'error');
        else status.hidden = false;
      }
    }
  });
  window.addEventListener('pagehide', clear);

}
