import { initFeedbackBridge } from '../../shared/feedback-bridge';

// Expose notices before deferred theme scripts run; DOM observation starts at
// DOMContentLoaded inside the shared bridge. Core and theme CDNs may differ.
const entry = document.currentScript as HTMLScriptElement;
if (entry.dataset.newpressFeedback) initFeedbackBridge(new URL(entry.dataset.newpressFeedback, document.baseURI).href);
