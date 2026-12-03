import type { HomeLoad } from './home-types';
import { initHomeFeatures } from './home-features-loader';
import { initHomeSearch } from './home-search-loader';
import { initHomeSessionLoader } from './home-session-loader';
import { initHomeFeedLoader } from './home-feed-loader';
import { initHomeMobileNavigation } from './home-mobile-nav-loader';
import { homeGlass } from './home-variant';
import { initPublicDialogBridge } from '../../shared/public-dialogs-bridge';

export function initHome(script: HTMLScriptElement, load: HomeLoad): void {
  if (script.dataset.newpressFeedback) {
    const core = new URL(script.dataset.newpressFeedback, document.baseURI).href;
    initPublicDialogBridge(core.replace('newpress-feedback-loader.js', 'newpress-dialogs.js'));
  }
  const glass = homeGlass ?? new URL(script.src).pathname.split('/').pop()!.includes('-glass');
  const ready = initHomeFeatures(glass, load);
  initHomeSearch(load, glass);
  initHomeSessionLoader(load, () => ready() || !!window.ChunnelHomeFeaturesReady, script.dataset.homeDeferSession === 'true');
  initHomeFeedLoader(load);
  if (glass) initHomeMobileNavigation(load);
}
