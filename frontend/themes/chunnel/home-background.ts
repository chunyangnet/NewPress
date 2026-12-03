import { reduced, connection, quiet } from './home-block-motion';

document.querySelectorAll<HTMLElement>('[data-home-background]').forEach(root => {
  const video = root.querySelector<HTMLVideoElement>('[data-background-video]');
  const picture = root.querySelector<HTMLImageElement>('[data-background-image]');
  const available = root.dataset.homeBackground === 'gradient' || video || picture;
  if (!available || root.dataset.allowMotion !== 'true') return;
  let failed = false, visible = false, generation = 0;
  const paint = (running: boolean) => { root.dataset.running = String(running); };
  const refresh = () => {
    const version = ++generation;
    const running = !failed && !quiet() && !connection?.saveData && visible && !document.hidden;
    paint(running);
    if (picture) {
      picture.hidden = !running;
      if (running && !picture.getAttribute('src')) picture.src = picture.dataset.bgSrc || '';
    }
    if (!video) return;
    if (!running) { video.pause(); video.hidden = true; return; }
    video.muted = true;
    if (!video.getAttribute('src')) video.src = video.dataset.bgSrc || '';
    video.play().then(() => { if (version === generation) video.hidden = false; }).catch(() => {
      if (version !== generation) return;
      failed = true; video.hidden = true; paint(false);
    });
  };
  const unavailable = () => { failed = true; generation++; if (video) {video.pause(); video.hidden = true;} if (picture) picture.hidden = true; paint(false); };
  video?.addEventListener('error', unavailable);
  picture?.addEventListener('error', unavailable);
  document.addEventListener('visibilitychange', refresh);
  reduced.addEventListener('change', refresh);
  connection?.addEventListener?.('change', refresh);
  new IntersectionObserver(entries => { visible = entries[0]?.isIntersecting === true; refresh(); }, {threshold:.15}).observe(root);
  refresh();
});
