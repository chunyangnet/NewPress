import { initColorMode } from './color-controller';

let ready: Promise<void> | null | undefined, attempts = 0;
initColorMode(entry => {
  if (!ready) ready = new Promise<void>(resolve => {
    const script = document.createElement('script');
    let settled = false;
    const finish = () => {
      if (settled) return;
      settled = true;
      clearTimeout(timer); clearTimeout(deadline);
      script.onload = script.onerror = null;
      if (!window.ChunnelColorReveal) { script.remove(); ready = null; }
      resolve();
    };
    // A slow animation must not delay the choice. Keep its request bounded
    // separately, so a late success can serve the next choice, or retry.
    const timer = setTimeout(resolve, 200);
    const deadline = setTimeout(finish, 15000);
    const url = new URL(entry, document.baseURI), retry = attempts++;
    if (retry) url.searchParams.set('_np_color_retry', String(retry));
    script.src = url.href;
    script.onload = script.onerror = finish;
    document.head.append(script);
  });
  return ready;
});
