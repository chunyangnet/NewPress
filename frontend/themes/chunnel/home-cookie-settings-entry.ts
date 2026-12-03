import { bindCookieSettings } from '../../shared/cookie-settings';
import type {} from './home-types';

// A timed-out download can still execute after a retry. Mount only once and
// leave opening to the current, explicitly requested homepage action.
const settings = window.ChunnelCookieSettings;
if (settings && !settings.ready) {
  bindCookieSettings(settings);
  settings.ready = true;
}
