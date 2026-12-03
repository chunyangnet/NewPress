import { parseMember, memberFields, checkInFields, type MemberData } from './home-member-data';
import type {} from './home-types';
import { paintHomeValue as paint, paintHomeAttribute as attribute } from './home-paint';

function paintFields(root: HTMLElement, fields: readonly string[], text: Record<string, string>): void {
  for (const field of fields) {
    const element = root.querySelector<HTMLElement>('[data-home-' + field + ']');
    if (element) { paint(element, 'textContent', text[field] || ''); paint(element, 'hidden', !element.textContent); }
  }
}

// Reset and paint use the same fixed field list. No previous account's member
// details or disabled check-in may survive a validated identity change.
function update(data?: MemberData): void {
  const card = document.querySelector<HTMLElement>('[data-home-member-card]');
  if (card) {
    paintFields(card, memberFields, data?.text || {});
    const block = card.querySelector<HTMLElement>('[data-home-level-block]');
    if (block) paint(block, 'hidden', !data?.text.level);
    const percent = data?.percent || 0;
    const meter = card.querySelector('[data-home-level-meter]');
    if (meter) attribute(meter, 'aria-valuenow', String(percent));
    const fill = card.querySelector<HTMLElement>('[data-home-level-fill]');
    if (fill) paint(fill.style, 'width', percent + '%');
  }
  const checkIn = document.querySelector<HTMLElement>('[data-home-checkin-card]');
  // The enhanced reward form owns its confirmed receipt and pending state.
  if (!window.ChunnelHomeFeaturesReady && checkIn?.dataset.checkinSource === 'progression') {
    paintFields(checkIn, data ? checkInFields : ['checkin-meta', 'checkin-note'], data?.text || {});
    const button = checkIn.querySelector<HTMLButtonElement>('[data-home-checkin]');
    if (button) paint(button, 'disabled', data?.check_in_disabled || false);
  }
}

window.ChunnelHomeMember = {
  reset: () => update(),
  paint(value, owner) {
    try {
      const data = parseMember(value, owner);
      update(data);
      return true;
    } catch { return false; }
  },
};
