import '../../shared/scroll';
import { createHomeFeed } from './home-feed-controller';
// A removed request can still execute after a later retry. Keep one owner for
// history traversal and preserve any read already in progress.
if (!window.ChunnelHomeFeedReady) createHomeFeed();
