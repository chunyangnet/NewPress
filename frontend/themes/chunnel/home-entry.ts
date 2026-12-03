import { initColorMode } from '../../shared/color-controller';
import './home-feedback';
import { initShell } from '../../shared/shell-controller';
import { createHomeLoader } from './home-loader';
import { initHome } from './home';

// The parser has already inserted the entry when it runs. The color control
// supplies its own absolute URL even in custom pages without the home marker.
const entry = document.querySelector<HTMLScriptElement>('[data-home-entry]');
const load = createHomeLoader(new URL(entry?.src || document.baseURI));
let reveal: Promise<void> | undefined;
initColorMode(source => {
  if (!reveal) reveal = new Promise<void>(resolve => {
    const fallback = setTimeout(resolve, 200);
    load(new URL(source, document.baseURI), () => window.ChunnelColorReveal)
      .catch(() => { reveal = undefined; })
      .finally(() => { clearTimeout(fallback); resolve(); });
  });
  return reveal;
});

document.addEventListener('DOMContentLoaded', () => {
  initShell();
  if (entry) initHome(entry, load);
}, { once: true });
