import type { HomeLoad, HomeSessionView } from './home-types';

function isRecord(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === 'object' && !Array.isArray(value);
}

// One request owner survives the anonymous probe and the optional account view.
// Loading the view adds painting only, never another poller or session channel.
export function initHomeSessionLoader(load: HomeLoad, featuresReady: () => boolean, deferred: boolean): void {
  const lifecycle = new AbortController(), options = { signal: lifecycle.signal };
  let timer: ReturnType<typeof setTimeout> | undefined, pending: AbortController | undefined, paused = false;
  let channel: BroadcastChannel | undefined, view: HomeSessionView | undefined;
  const cancel = () => { clearTimeout(timer); timer = undefined; };
  const paintPreferences = () => {
    if (featuresReady()) document.dispatchEvent(new CustomEvent('chunnel:guest-preferences'));
    else if (window.ChunnelHomePreferences) window.ChunnelHomePreferences();
    // A feed can introduce the first matching controls after startup.
    else void syncPreferences();
  };
  const identity = (value: unknown): Record<string, unknown> | undefined => {
    if (!isRecord(value) || typeof value.authenticated !== 'boolean') return;
    if (value.authenticated && (!Number.isSafeInteger(value.id) || Number(value.id) <= 0)) return;
    return value;
  };
  const retire = () => { cancel(); pending?.abort(); pending = undefined; };
  const visible = () => !paused && !document.hidden;
  const preferenceKey = 'chunnel.preferences';
  let preferenceTimer: ReturnType<typeof setTimeout> | undefined, loadingPreferences = false;
  const syncPreferences = async () => {
    clearTimeout(preferenceTimer);
    if (!visible() || loadingPreferences || lifecycle.signal.aborted) return;
    if (window.ChunnelHomePreferences || featuresReady()) { paintPreferences(); return; }
    try {
      const raw = localStorage.getItem(preferenceKey);
      if (!raw) return;
      const value = JSON.parse(raw);
      if (![value?.saved, value?.following].some((list, i) => Array.isArray(list) && list.length && document.querySelector(i ? '[data-follow]' : '[data-favorite]'))) return;
    } catch { return; }
    loadingPreferences = true;
    try {
      await load('chunnel-home-preferences.js', () => window.ChunnelHomePreferences);
      if (visible()) paintPreferences();
    } catch {
      if (visible() && !lifecycle.signal.aborted) preferenceTimer = setTimeout(syncPreferences, 30000);
    } finally { loadingPreferences = false; }
  };
  const start = async (initial?: Record<string, unknown>, force = false) => {
    cancel();
    if (pending || !visible() || lifecycle.signal.aborted && !force) return;
    // Load and the three-second fallback compete only for the first read.
    // Once admitted, later load events must preserve polling and retry deadlines.
    deferred = false;
    const request = new AbortController(); pending = request;
    const current = () => pending === request && visible();
    let deadline: ReturnType<typeof setTimeout> | undefined, repeat = false;
    const read = async (path: string): Promise<Record<string, unknown>> => {
      if (!current() || request.signal.aborted) throw new Error();
      deadline ??= setTimeout(() => request.abort(), 8000);
      const response = await fetch('/api/v1/social/' + path, { cache: 'no-store', headers: { Accept: 'application/json' }, signal: request.signal });
      if (!response.ok) {
        // Each summary can fail independently. Release only this response;
        // aborting their shared request would discard the healthy sibling.
        void response.body?.cancel().catch(() => {});
        throw new Error();
      }
      const data: unknown = await response.json();
      if (!current() || request.signal.aborted || !isRecord(data)) throw new Error();
      return data;
    };
    try {
      const value = initial ?? identity(await read('session'));
      if (!value) throw new Error();
      // Data and code can start together once identity is confirmed. Their
      // deadlines are independent: a slow summary cannot discard the identity.
      clearTimeout(deadline); deadline = undefined;
      repeat = value.authenticated === true;
      const member = document.querySelector('[data-home-progression]');
      const unread = repeat ? read('notice-center/unread').catch(() => null) : undefined;
      const progression = repeat && member && (force || view?.progressionOwner !== value.id)
        ? read('progression/home').catch(() => null) : undefined;
      void Promise.all([unread, progression]).then(() => clearTimeout(deadline));
      if (repeat || featuresReady()) {
        if (!view || (member && !window.ChunnelHomeMember)) {
          await load(`chunnel-home-${member ? 'account' : 'session'}.js`, () => window.ChunnelHomeSession && (!member || window.ChunnelHomeMember));
          if (!current()) return;
          view ??= window.ChunnelHomeSession?.(featuresReady);
        }
      }
      if (current()) await view?.paint(value, current, unread, progression);
    } catch { request.abort(); repeat = true; }
    finally {
      clearTimeout(deadline);
      if (pending === request) {
        pending = undefined;
        if (repeat && visible() && !lifecycle.signal.aborted) timer = setTimeout(() => { void start(); }, 30000);
      }
    }
  };
  window.ChunnelHome = {
    refreshFeed: paintPreferences,
    stop: () => { lifecycle.abort(); clearTimeout(preferenceTimer); retire(); channel?.close(); },
  };
  const refresh = (event?: Event) => {
    retire();
    const explicit = event?.type === 'chunnel:session' || event?.type === 'chunnel:checkin';
    const enhanced = featuresReady();
    if (enhanced) window.ChunnelHome?.stop();
    // A validated interaction response is already current; consume it once.
    const seed = enhanced && event?.type === 'chunnel:session' ? identity((event as CustomEvent<unknown>).detail) : undefined;
    void start(seed, explicit);
  };
  const schedule = () => {
    cancel();
    if (!visible() || lifecycle.signal.aborted) return;
    if (deferred && document.readyState !== 'complete') timer = setTimeout(() => { void start(); }, 3000);
    else void start();
  };
  try { channel = new BroadcastChannel('chunnel.social'); channel.onmessage = () => refresh(); } catch { /* Visibility and online events still refresh identity. */ }
  window.addEventListener('load', () => { if (deferred) void start(); }, { ...options, once: true });
  window.addEventListener('online', () => { void syncPreferences(); refresh(); }, options);
  window.addEventListener('storage', event => {
    if (!event.key || event.key === preferenceKey) void syncPreferences();
  }, options);
  // Explicit reward refreshes still use this owner after the interaction handoff.
  window.addEventListener('pagehide', () => { paused = true; clearTimeout(preferenceTimer); retire(); });
  window.addEventListener('pageshow', event => { if (event.persisted) { paused = false; void syncPreferences(); schedule(); } });
  document.addEventListener('visibilitychange', () => { if (document.hidden) retire(); else { void syncPreferences(); schedule(); } });
  document.addEventListener('chunnel:session', refresh);
  document.addEventListener('chunnel:checkin', refresh);
  if (featuresReady()) { window.ChunnelHome.stop(); void start(undefined, true); }
  else { void syncPreferences(); schedule(); }
}
