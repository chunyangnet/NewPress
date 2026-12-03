// Polling and cross-tab refreshes commonly repeat the same state. Avoid waking
// DOM observers or replacing text nodes unless a displayed value changed.
export function paintHomeValue<T, K extends keyof T>(node: T, key: K, value: T[K]): void {
  if (node[key] !== value) node[key] = value;
}

export function paintHomeAttribute(node: Element, name: string, value: string): void {
  if (node.getAttribute(name) !== value) node.setAttribute(name, value);
}
