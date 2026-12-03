import { initCookieConsent } from './cookie-consent-controller';
import { bindCookieSettings } from './cookie-settings';

// Non-home pages ship their settings controls with the consent entry.
initCookieConsent(bindCookieSettings);
