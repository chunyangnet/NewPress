import { $$ } from './home-dom';
import { paintHomeAttribute as attribute, paintHomeValue } from './home-paint';

function entries(value: unknown): unknown[] { return Array.isArray(value) ? value.slice(0, 200) : []; }

let lastRaw: string | null | undefined;
const saved = new Set<string>(), legacy = new Set<string>();
let following = new Set<unknown>();

function readPreferences() {
  let raw = null;
  try { raw = localStorage.getItem('chunnel.preferences'); } catch { /* Use empty preferences. */ }
  if (raw === lastRaw) return;
  lastRaw = raw;
  let value: { saved?: unknown; following?: unknown } | null = null;
  try { if (raw) value = JSON.parse(raw); } catch { /* Discard invalid local data. */ }
  saved.clear(); legacy.clear();
  following = new Set(entries(value?.following));
  for (const candidate of entries(value?.saved)) {
    const item = candidate as { title?: unknown; url?: unknown } | null;
    if (typeof item?.title !== 'string' || typeof item.url !== 'string' || !item.url.trim()) continue;
    try {
      const url = new URL(item.url, location.origin);
      if (url.origin === location.origin && ['http:', 'https:'].includes(url.protocol)) {
        saved.add(url.pathname + url.hash);
        if (['/', '/market/'].includes(item.url)) legacy.add(item.title);
      }
    } catch { /* Ignore invalid local URLs. */ }
  }
}

function paintToggle(button: HTMLElement, active: boolean, className: string, icon: string): void {
  attribute(button, 'aria-pressed', String(active));
  button.classList.toggle(className, active);
  const use = button.querySelector('use');
  if (use) attribute(use, 'href', '#icon-' + icon);
}

export function paintHomePreferences(): void {
  readPreferences();
  $$('[data-favorite]').forEach((button) => {
    const card = button.closest('article'); if (!card) return;
    const title = card.querySelector('h3')?.textContent?.trim() || '';
    const active = saved.has(card.dataset.contentUrl || '') || legacy.has(title);
    paintToggle(button, active, 'is-favorite', active ? 'heart-fill' : 'heart');
    attribute(button, 'aria-label', `${active ? '取消本机收藏' : '收藏到本机'}：${title}`);
  });
  $$('[data-follow]').forEach((button) => {
    const active = following.has(button.dataset.follow);
    paintToggle(button, active, 'is-following', active ? 'check' : 'plus');
    if (button.lastChild) paintHomeValue(button.lastChild, 'textContent', active ? '已关注' : '关注');
  });
}
