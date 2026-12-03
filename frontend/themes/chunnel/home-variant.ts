// The homepage template selects its style and consent entry before serving HTML.
// Direct source builds can still use the entry filename and the full set of controls.
declare const __CHUNNEL_HOME_GLASS__: boolean;
declare const __CHUNNEL_HOME_CONSENT__: boolean;

export const homeGlass = typeof __CHUNNEL_HOME_GLASS__ === 'undefined' ? undefined : __CHUNNEL_HOME_GLASS__;
export const homeConsent = typeof __CHUNNEL_HOME_CONSENT__ === 'undefined' || __CHUNNEL_HOME_CONSENT__;
