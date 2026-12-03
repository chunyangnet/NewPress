// Navigation loaders need a visible error even when their optional runtime fails.
export function navigationError(region: Element, message: string): void {
  if (window.Chunnel?.showToast) { window.Chunnel.showToast(message, 'error'); return; }
  let status = region.querySelector<HTMLElement>('[data-navigation-error]');
  if (!status) {
    status = document.createElement('p');
    status.dataset.navigationError = '';
    status.setAttribute('role', 'status');
    region.append(status);
  }
  status.textContent = message;
}
