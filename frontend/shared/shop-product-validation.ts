type Control = HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement;

// This error can cross the separately bundled service and product editors.
export class ProductInputError extends Error {
  constructor(readonly target: HTMLElement, message: string) { super(message); this.name = 'ProductInputError'; }
}

export function productFieldLabel(target: HTMLElement): string {
  const label = target.closest('.sa-field')?.querySelector('span')?.textContent || target.getAttribute('aria-label') || '此项';
  const groups = [['[data-shop-variant]', '规格'], ['[data-shop-tier]', '奖项'], ['[data-shop-bundle-item]', '组合商品']] as const;
  for (const [selector, name] of groups) {
    const row = target.closest(selector);
    if (row && row.parentElement) return `第 ${[...row.parentElement.querySelectorAll(selector)].indexOf(row) + 1} 个${name} · ${label}`;
  }
  return label;
}

export function productInput<T>(target: HTMLElement, read: () => T): T {
  try { return read(); }
  catch (error) { throw new ProductInputError(target, `${productFieldLabel(target)}：${error instanceof Error ? error.message : '请检查填写内容。'}`); }
}

export function validateProductControls(form: HTMLFormElement): void {
  for (const control of form.querySelectorAll<Control>('input[name],select[name],textarea[name]')) {
    if (!control.willValidate) continue;
    const state = control.validity, label = productFieldLabel(control);
    let reason = '';
    if (state.badInput || state.typeMismatch) reason = control instanceof HTMLInputElement && control.type === 'number' ? '请输入有效数字。' : '请按要求填写有效内容。';
    else if (state.valueMissing || control.required && !control.value.trim()) reason = '此项不能为空，请填写后保存。';
    else if (control instanceof HTMLInputElement && (state.rangeUnderflow || state.rangeOverflow)) reason = `请输入 ${control.min || '不限下限'} 至 ${control.max || '不限上限'} 之间的数值。`;
    else if (state.stepMismatch) reason = control instanceof HTMLInputElement && (!control.step || control.step === '1') ? '请输入整数。' : `请按 ${(control as HTMLInputElement).step} 的步长填写。`;
    else if (!(control instanceof HTMLSelectElement) && control.maxLength >= 0 && [...control.value].length > control.maxLength) reason = `最多填写 ${control.maxLength} 字，当前为 ${[...control.value].length} 字。`;
    else if (!state.valid) reason = control.validationMessage;
    if (reason) throw new ProductInputError(control, `${label}：${reason}`);
  }
}

export function createProductFeedback(form: HTMLFormElement, status: HTMLElement, reveal: (target: HTMLElement) => void) {
  let marked: HTMLElement | null = null, note: HTMLElement | null = null, previousDescription: string | null = null;
  let serial = 0;
  function clear() {
    if (marked) {
      marked.removeAttribute('aria-invalid');
      if (previousDescription === null) marked.removeAttribute('aria-describedby');
      else marked.setAttribute('aria-describedby', previousDescription);
    }
    note?.remove(); marked = null; note = null;
    status.replaceChildren(); status.dataset.error = 'false';
  }
  function focus(target: HTMLElement) {
    reveal(target);
    for (let parent = target.parentElement; parent && parent !== form; parent = parent.parentElement) if (parent instanceof HTMLDetailsElement) parent.open = true;
    target.focus({ preventScroll: true });
    target.scrollIntoView({ block: 'center', behavior: 'instant' });
  }
  function show(error: unknown) {
    clear();
    const message = error instanceof Error ? error.message : '商品保存失败，请重试。';
    status.dataset.error = 'true';
    if (error instanceof Error && error.name === 'ProductInputError' && 'target' in error && error.target instanceof HTMLElement && form.contains(error.target)) {
      const target = error.target;
      marked = target; previousDescription = target.getAttribute('aria-describedby');
      note = document.createElement('small'); note.className = 'sa-field-error'; note.id = `shop-product-error-${++serial}`; note.textContent = message;
      target.setAttribute('aria-invalid', 'true'); target.setAttribute('aria-describedby', [previousDescription, note.id].filter(Boolean).join(' '));
      (target.closest('.sa-field') || target.parentElement || target).append(note);
      status.append(document.createTextNode(message + ' '));
      const jump = document.createElement('button'); jump.type = 'button'; jump.className = 'sa-error-jump'; jump.textContent = '定位到错误';
      jump.addEventListener('click', () => { if (target.isConnected) focus(target); }); status.append(jump);
      focus(target);
    } else status.textContent = message;
  }
  const clearOnEdit = (event: Event) => {
    if (marked && event.target instanceof Node && (event.target === marked || marked.contains(event.target))) clear();
  };
  form.addEventListener('input', clearOnEdit); form.addEventListener('change', clearOnEdit);
  return { clear, show };
}
