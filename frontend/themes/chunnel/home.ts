import { createHomeLoader } from './home-loader';
import { initHomeFeatures } from './home-features-loader';
import { initHomeSearch } from './home-search-loader';
import { initHomeSessionLoader } from './home-session-loader';
import { initHomeFeedLoader } from './home-feed-loader';
import { $ } from './home-dom';

const script = document.currentScript || $<HTMLScriptElement>('[data-home-entry]');
if (script instanceof HTMLScriptElement) {
  const entry = new URL(script.src), load = createHomeLoader(entry);
  const ready = initHomeFeatures(entry, load);
  initHomeSearch(load);
  initHomeSessionLoader(load, () => ready() || !!window.ChunnelHomeFeaturesReady, script.dataset.homeDeferSession === 'true');
  initHomeFeedLoader(load);
}
