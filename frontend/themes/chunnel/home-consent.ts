import { initCookieConsent } from '../../shared/cookie-consent-controller';
import type {} from './home-types';

initCookieConsent(settings => { window.ChunnelCookieSettings = settings; });
