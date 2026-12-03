export interface ConsentChoice { necessary: true; analytics: boolean; version: 1; savedAt: string }
export interface CookieConsentAPI { allowsAnalytics(): boolean }
export interface CookieSettings {
  dialog: HTMLDialogElement;
  analytics: HTMLInputElement;
  save(enabled: boolean): void;
  ready?: boolean;
}
