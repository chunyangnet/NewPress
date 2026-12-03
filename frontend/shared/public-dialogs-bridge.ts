import { createPresentationLoader } from './presentation-loader';

// Preserve the quiet page budget; presentation is needed only for a dialog.
export function initPublicDialogBridge(source: string): void {
  if (window.NewPressDialogsReady) return;
  const events = ['pointerdown', 'keydown', 'click'];
  const open = 'dialog[open]';
  const load = createPresentationLoader('dialog',
    source.replace('/js/newpress-dialogs.js', '/css/newpress-dialogs.css'),
    source.replace('newpress-dialogs.js', 'newpress-dialogs-runtime.js'), () => window.NewPressDialogsReady, () => {
      observer.disconnect();
      for (const event of events) document.removeEventListener(event, warm, true);
      delete window.NewPressDialogLauncher;
    });
  const warm = (event: Event) => {
    if (!(event.target instanceof Element)) return;
    const target = event.target.closest<HTMLElement>('button, a, input, [tabindex]');
    if (!target) return;
    const inside = target.closest(open);
    if (!inside) window.NewPressDialogLauncher = target;
    // Ordinary navigation, typing and consent choices do not need dialog UI.
    // Unknown launchers are still covered by the open-dialog observer below.
    if (inside || target.matches('[aria-haspopup=dialog]')) load();
  };
  for (const event of events) document.addEventListener(event, warm, true);
  const check = (node: Node) => {
    if (node instanceof Element && (node.matches(open) || node.querySelector(open))) load();
  };
  const observer = new MutationObserver(records => {
    for (const record of records) {
      for (const node of record.type === 'childList' ? record.addedNodes : [record.target]) check(node);
    }
  });
  observer.observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: ['open'] });
  check(document.body);
}
