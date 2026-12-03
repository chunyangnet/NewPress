export const reduced = matchMedia('(prefers-reduced-motion: reduce)');
export const connection = (navigator as Navigator & { connection?: EventTarget & { saveData?: boolean } }).connection;
export const quiet = () => reduced.matches || document.body.matches('.theme-force-reduced-motion, .theme-motion-minimal');
