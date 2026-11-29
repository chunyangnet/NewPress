// Preserve the quiet page budget; presentation is needed only for a dialog.
(() => {
  const entry = document.currentScript as HTMLScriptElement;
  let pending = false;
  const events = ['pointerdown', 'keydown', 'click'];
  const load = () => {
    if (pending) return;
    pending = true;
    const style = document.createElement('link'); style.rel = 'stylesheet';
    style.href = entry.src.replace('/js/newpress-dialogs.js', '/css/newpress-dialogs.css');
    const script = document.createElement('script');
    script.src = entry.src.replace('newpress-dialogs.js', 'newpress-dialogs-runtime.js');
    style.onerror = script.onerror = () => { pending = false; style.remove(); script.remove(); };
    style.onload = () => document.head.append(script);
    script.onload = () => {
      observer.disconnect();
      for (const event of events) document.removeEventListener(event, warm, true);
      delete window.NewPressDialogLauncher;
    };
    document.head.append(style);
  };
  const warm = (event: Event) => {
    if (!(event.target instanceof Element)) return;
    const target = event.target.closest<HTMLElement>('button, a, input, [tabindex]');
    if (!target) return;
    if (!target.closest('dialog[open]')) window.NewPressDialogLauncher = target;
    load();
  };
  for (const event of events) document.addEventListener(event, warm, true);
  const observer = new MutationObserver(() => { if (document.querySelector('dialog[open]')) load(); });
  observer.observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: ['open'] });
  if (document.querySelector('dialog[open]')) load();
})();

export {};
