import { initFeedbackBridge } from './feedback-bridge';

initFeedbackBridge((document.currentScript as HTMLScriptElement).src);
