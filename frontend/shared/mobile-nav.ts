// A single decorative lens. Links keep their native tap, keyboard and new-window behavior.
(() => {
  type Item = HTMLAnchorElement | (HTMLButtonElement & { host?: never; href?: never });
  type Slot = { item: Item; half: number; center: number };
  const bar = document.querySelector<HTMLElement & { chunnelSelect?: () => void }>('html[data-style="liquid-glass"] .mobile-bottom-nav');
  if (!bar || bar.chunnelSelect || !window.PointerEvent || document.body.matches('.theme-mobile-gesture-off')) return;
  const slots: Slot[] = [...bar.querySelectorAll<Item>('a, button')].filter(item => !item.classList.contains('mobile-create'))
    .map(item => ({ item, half: 0, center: 0 }));
  if (!slots.length) return;
  const lens = document.createElement('span');
  lens.className = 'nav-lens'; lens.setAttribute('aria-hidden', 'true'); bar.prepend(lens);
  const reduced = matchMedia('(prefers-reduced-motion: reduce)');
  let press: PointerEvent | null | undefined, frame = 0, suppressed: number | null | undefined;
  let source: Slot, x = 0, y = 0, quiet = false, dragging = false;
  let bounds: DOMRect, preview: Item | undefined, origin: number, width: number;
  const current = () => slots.find(slot => slot.item.matches('[aria-current=page]'));
  const highlight = (slot?: Slot) => {
    const next = slot?.item;
    if (preview === next) return;
    preview?.classList.remove('is-target'); preview = next; next?.classList.add('is-target');
  };
  const paint = (slot?: Slot, offset = 0, dy = 0) => {
    lens.style.opacity = slot ? '1' : '0';
    if (!slot) return;
    const stretch = press && !quiet ? 1.05 : 1;
    lens.style.transform = `translate3d(${slot.center - origin - width / 2 + offset}px,${dy}px,0) scale(${2 * slot.half / width * stretch},${stretch})`;
  };
  const settle = (slot = current()) => {
    cancelAnimationFrame(frame); frame = 0;
    const old = press; press = null;
    if (old && bar.hasPointerCapture(old.pointerId)) bar.releasePointerCapture(old.pointerId);
    bar.classList.remove('is-pressing', 'is-dragging'); highlight(slot === current() ? undefined : slot);
    paint(slot);
  };
  // The observer also delivers an initial notification. If the geometry still
  // matches, leave an already-moving finger and its pending frame alone.
  const measure = (force: boolean) => {
    const next = bar.getBoundingClientRect(), nextOrigin = next.left + bar.clientLeft;
    let changed = force || !bounds || nextOrigin !== origin || next.left !== bounds.left || next.right !== bounds.right || next.top !== bounds.top || next.bottom !== bounds.bottom;
    for (const slot of slots) {
      const box = slot.item.getBoundingClientRect();
      const half = box.width / 2, center = box.left + half;
      if (slot.center !== center || slot.half !== half) changed = true;
      slot.center = center; slot.half = half;
    }
    if (!changed) return;
    bounds = next; origin = nextOrigin;
    width = 2 * slots[0]!.half || 1;
    lens.classList.remove('is-ready');
    lens.style.width = width + 'px';
    bar.classList.toggle('has-lens', bounds.width > 0);
    if (press) suppressed = press.pointerId;
    settle();
  };
  const realign = bar.chunnelSelect = () => measure(true);
  const cancel = () => { if (press) { suppressed = press.pointerId; settle(); } };
  const targetAt = (x: number, y: number) => {
    if (x < bounds.left || x > bounds.right || y < bounds.top - 12 || y > bounds.bottom + 12) return;
    const nearest = slots.reduce((best, slot) => Math.abs(x - slot.center) < Math.abs(x - best.center) ? slot : best);
    if (Math.abs(x - nearest.center) <= nearest.half + 3) return nearest;
  };
  const move = () => {
    frame = 0;
    if (!press) return;
    const target = dragging ? targetAt(x, y) : source;
    highlight(target);
    if (!target || quiet) { paint(target); return; }
    // Follow the finger from its original contact point, with attraction to the destination.
    const inset = target.half + 6;
    const center = Math.max(bounds.left + inset, Math.min(bounds.right - inset,
      source.center + (x - press.clientX) * (dragging ? 1 : .25)));
    paint(target, (center - target.center) * .72, Math.max(-6, Math.min(6, (y - press.clientY) * .18)));
  };
  bar.addEventListener('pointerdown', (event) => {
    if (!event.isPrimary || event.button !== 0 || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    const item = event.target instanceof Element ? event.target.closest<Item>('a, button') : null;
    const slot = slots.find(slot => slot.item === item);
    if (!slot) return;
    // Input may arrive before the first layout notification. Only that early
    // press needs a synchronous measurement; normal startup uses the observer.
    if (!bounds) realign();
    if (bounds.width === 0) return;
    suppressed = null; lens.classList.add('is-ready'); settle(slot);
    press = event; source = slot; x = event.clientX; y = event.clientY; dragging = false;
    quiet = reduced.matches || document.body.matches('.theme-force-reduced-motion, .theme-motion-minimal');
    bar.classList.add('is-pressing'); move();
  });
  bar.addEventListener('pointermove', (event) => {
    if (!press || press.pointerId !== event.pointerId) return;
    if (event.buttons === 0) { cancel(); return; }
    const dx = Math.abs(event.clientX - press.clientX), dy = Math.abs(event.clientY - press.clientY);
    if (!dragging && dy > 10 && dy > dx) { cancel(); return; }
    if (!dragging && dx > 8 && dx > dy) {
      dragging = true; bar.setPointerCapture(event.pointerId); bar.classList.add('is-dragging');
    }
    x = event.clientX; y = event.clientY;
    if (!frame) frame = requestAnimationFrame(move);
  });
  bar.addEventListener('pointerup', (event) => {
    if (!press || press.pointerId !== event.pointerId) return;
    const dragged = dragging;
    const target = targetAt(event.clientX, event.clientY);
    const destination = target && (dragged ? target : source);
    if (dragged || !target) suppressed = event.pointerId;
    // Keep a different document selected while it loads. Anchors and external
    // handlers stay on this page, as do new-window and download links.
    settle(destination?.item.host && !destination.item.matches('[target=_blank],[download]') && destination.item.href.split('#')[0] !== location.href.split('#')[0] ? destination : current());
    // Click synchronously in the user activation so target=_blank and lazy drawers still work.
    if (dragged && target) { target.item.focus({ preventScroll: true }); target.item.click(); }
  });
  bar.addEventListener('pointercancel', event => { if (press?.pointerId === event.pointerId) cancel(); });
  bar.addEventListener('pointerleave', () => { if (!dragging) cancel(); });
  // Touch starts with implicit capture on the link. Its transfer to the bar is not cancellation.
  bar.addEventListener('lostpointercapture', event => { if (event.target === bar && press?.pointerId === event.pointerId) cancel(); });
  bar.addEventListener('dragstart', event => { if (press) event.preventDefault(); });
  bar.addEventListener('contextmenu', cancel);
  document.addEventListener('pointerdown', event => {
    suppressed = null;
    if (press && (!event.isPrimary || !(event.target instanceof Node) || !bar.contains(event.target))) cancel();
  }, true);
  // Capturing precedes the homepage's lazy click handler. Never consume keyboard or replayed clicks.
  document.addEventListener('click', event => {
    if (suppressed != null && event.detail > 0 && (event.pointerId === suppressed || event.target instanceof Node && bar.contains(event.target))) {
      suppressed = null; event.preventDefault(); event.stopImmediatePropagation();
    }
  }, true);
  document.addEventListener('keydown', event => { if (event.key === 'Escape') cancel(); });
  document.addEventListener('visibilitychange', cancel);
  window.addEventListener('pagehide', cancel);
  // The first pageshow can follow a press while unrelated images are still loading.
  window.addEventListener('pageshow', event => { if (event.persisted) realign(); });
  window.addEventListener('resize', () => measure(false));
  window.addEventListener('blur', cancel);
  reduced.addEventListener('change', cancel);
  new ResizeObserver(() => measure(false)).observe(bar);
})();
