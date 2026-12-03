import { initPublicDialogBridge } from './public-dialogs-bridge';

initPublicDialogBridge((document.currentScript as HTMLScriptElement).src);
