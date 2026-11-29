// Keep local feedback available without JavaScript enhancements. The global
// presenter also picks up the error tone, including on long or scrolled forms.
export function formFeedback(target: HTMLElement | null, message: string, error = false): void {
  if (!target) return;
  target.textContent = message;
  target.dataset.tone = error ? 'error' : '';
}
