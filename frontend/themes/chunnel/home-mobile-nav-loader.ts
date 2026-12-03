import type { HomeLoad } from './home-types';

// The lens is only visible below the navigation's CSS breakpoint. Desktop
// reading needs neither its pointer handlers nor its ResizeObserver.
export function initHomeMobileNavigation(load: HomeLoad): void {
  const bar = document.querySelector<HTMLElement & { chunnelSelect?: () => void }>('html[data-style="liquid-glass"] .mobile-bottom-nav');
  if (!bar || !window.PointerEvent || document.body.matches('.theme-mobile-gesture-off')) return;
  const mobile = matchMedia('(max-width: 700px)');
  const lifecycle = new AbortController(), options = { signal: lifecycle.signal };
  let pending = false, paused = false;
  const prepare = async () => {
    if (!mobile.matches || pending || paused || document.hidden || lifecycle.signal.aborted) return;
    pending = true;
    try {
      await load('chunnel-mobile-nav.js', () => typeof bar.chunnelSelect === 'function');
      lifecycle.abort();
    } catch { /* Native links remain usable; retry on a later viewport/online event. */ }
    finally { pending = false; }
  };
  mobile.addEventListener('change', prepare, options);
  window.addEventListener('online', prepare, options);
  window.addEventListener('pagehide', () => { paused = true; }, options);
  window.addEventListener('pageshow', () => { paused = false; void prepare(); }, options);
  document.addEventListener('visibilitychange', prepare, options);
  void prepare();
}
