// Shared by the quiet feedback and dialog bridges. A single bounded attempt
// installs CSS before its runtime; late events cannot settle a newer attempt.
export function createPresentationLoader(
  kind: 'feedback' | 'dialog', stylesheet: string, runtime: string,
  ready: () => unknown, complete: () => void, invalid?: () => void,
): () => void {
  let active: HTMLScriptElement | undefined, attempts = 0;
  return () => {
    if (active || ready()) return;
    const retry = attempts++;
    const assetURL = (source: string) => {
      if (!retry) return source;
      const url = new URL(source);
      url.searchParams.set('_np_' + kind + '_retry', String(retry));
      return url.href;
    };
    const style = document.createElement('link'); style.rel = 'stylesheet'; style.href = assetURL(stylesheet);
    const script = document.createElement('script'); script.src = assetURL(runtime);
    active = script;
    const current = () => active === script;
    script.setAttribute('data-' + kind + '-runtime', '');
    const settle = () => {
      if (!current()) return;
      clearTimeout(timeout);
      style.onload = style.onerror = script.onload = script.onerror = null;
      active = undefined;
      // Execution and the element's load event are separate completion points.
      // A deadline between them must keep the CSS of the ready presenter.
      if (script.isConnected && ready()) complete();
      else { style.remove(); script.remove(); }
    };
    style.onerror = script.onerror = settle;
    style.onload = () => { if (current()) document.head.append(script); };
    script.onload = () => {
      if (!current()) return;
      if (!ready()) invalid?.();
      settle();
    };
    const timeout = setTimeout(settle, 15000);
    document.head.append(style);
  };
}
