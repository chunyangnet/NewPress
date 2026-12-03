import type { HomeLoad } from './home-types';
import { $ } from './home-dom';

export function createHomeLoader(entry: URL): HomeLoad {
  // The color control supplies its own versioned URL, which may use a separate CDN.
  const version = entry.search;
  const scripts = new Map<string, Promise<void>>();
  const attempts = new Map<string, number>();
  const load: HomeLoad = (asset, ready = () => true) => {
    const external = typeof asset !== 'string';
    const name = external ? asset.href : asset;
    const style = !external && name.endsWith('.css');
    if (!style && ready()) return Promise.resolve();
    const existing = scripts.get(name); if (existing) return existing;
    const task = new Promise<void>((resolve, reject) => {
      const url = external ? new URL(asset.href) : new URL((style ? '../css/' : '') + name + version, entry);
      const retry = attempts.get(name) || 0; attempts.set(name, retry + 1);
      // A removed element can leave its network request in flight. Give the
      // next explicit retry its own URL instead of joining that stalled read.
      if (retry) url.searchParams.set(external ? '_np_color_retry' : '_chunnel_retry', String(retry));
      const script = document.createElement(style ? 'link' : 'script');
      if (style) {
        // The same discriminator selects the DOM tag above.
        const link = script as HTMLLinkElement;
        link.rel = 'stylesheet'; link.href = url.href;
      } else (script as HTMLScriptElement).src = url.href;
      let settled = false;
      const done = (success = false) => {
        if (settled) return;
        settled = true;
        clearTimeout(timer); script.onload = script.onerror = null;
        // A runtime can finish before its load callback. Its initialized API
        // is sufficient at the deadline; CSS still requires its own load event.
        if (success || !style && script.isConnected && ready()) resolve();
        else { script.remove(); reject(new Error()); }
      };
      const timer = setTimeout(done, 15000);
      script.onload = () => done(!!ready());
      script.onerror = () => done();
      if (style) document.head.insertBefore(script, $('link[href^="/theme-settings.css"]'));
      else document.head.append(script);
    }).catch((error) => { scripts.delete(name); throw error; });
    scripts.set(name, task);
    return task;
  };
  return load;
}
