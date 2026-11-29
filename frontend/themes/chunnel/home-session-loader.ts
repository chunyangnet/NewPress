import type { HomeLoad } from './home-types';

export function initHomeSessionLoader(load: HomeLoad, featuresReady: () => boolean, deferred: boolean): void {
  const lifecycle = new AbortController(), options = { signal: lifecycle.signal };
  let timer: ReturnType<typeof setTimeout> | undefined, pending = false, paused = false;
  const cancel = () => { clearTimeout(timer); timer = undefined; };
  const start = async () => {
    cancel();
    if (lifecycle.signal.aborted || pending || paused || document.hidden) return;
    pending = true;
    try {
      await load('chunnel-home-session.js', () => window.ChunnelHomeSession);
      if (paused || document.hidden) return;
      window.ChunnelHomeSession?.(load, featuresReady);
      lifecycle.abort(); // The session module now owns visibility and navigation.
    } catch {
      if (!paused && !document.hidden) timer = setTimeout(start, 30000);
    } finally { pending = false; }
  };
  const schedule = () => {
    cancel();
    if (paused || document.hidden) return;
    // A slow third-party resource must not leave account controls stale forever.
    if (deferred && document.readyState !== 'complete') timer = setTimeout(start, 3000);
    else void start();
  };
  window.addEventListener('load', () => { void start(); }, { ...options, once: true });
  window.addEventListener('online', () => { void start(); }, options);
  window.addEventListener('pagehide', () => { paused = true; cancel(); }, options);
  window.addEventListener('pageshow', event => { if (event.persisted) { paused = false; schedule(); } }, options);
  document.addEventListener('visibilitychange', () => { if (document.hidden) cancel(); else schedule(); }, options);
  schedule();
}
