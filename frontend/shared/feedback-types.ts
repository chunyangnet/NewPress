export type FeedbackControl = HTMLInputElement | HTMLTextAreaElement | HTMLSelectElement;
export interface FeedbackOptions {
  title?: string;
  duration?: string | number;
  trigger?: HTMLElement;
  source?: HTMLElement;
}
export interface FeedbackHandle { dismiss(): void }
export interface FeedbackAPI {
  readonly ready?: boolean;
  validate?(control: FeedbackControl): void;
  show(message: string, tone?: string, options?: FeedbackOptions): FeedbackHandle;
}
