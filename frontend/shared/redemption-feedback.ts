import { node } from './ledger-data';

type Tone = '' | 'loading' | 'preview' | 'success' | 'error';
const paths = {
  loading: 'M12 3a9 9 0 1 1-9 9',
  preview: 'M12 11v6m0-10h.01M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0',
  success: 'm5 12 4 4L19 6',
  error: 'M12 8v5m0 3h.01M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0',
};

// Keep the result in the live region. Decorative icons never repeat its text.
export function message(element: HTMLElement, text: string, tone: Tone = '') {
  element.hidden = !text;
  element.dataset.tone = tone;
  element.replaceChildren();
  if (!text) return;
  if (tone) {
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    for (const [key, value] of Object.entries({ class: 'redeem-message-icon', viewBox: '0 0 24 24', fill: 'none', stroke: 'currentColor', 'stroke-width': '1.8', 'stroke-linecap': 'round', 'stroke-linejoin': 'round', 'aria-hidden': 'true', focusable: 'false' })) svg.setAttribute(key, value);
    const path = document.createElementNS(svg.namespaceURI, 'path');
    path.setAttribute('d', paths[tone]);
    svg.append(path);
    element.append(svg);
  }
  element.append(node('span', 'redeem-message-copy', text));
}
