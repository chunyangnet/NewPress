export interface FeedbackOptions {
  title?: string;
  duration?: string | number;
  trigger?: HTMLElement;
  source?: HTMLElement;
}
export interface FeedbackHandle { dismiss(): void }
export interface FeedbackAPI {
  readonly ready?: boolean;
  show(message: string, tone?: string, options?: FeedbackOptions): FeedbackHandle;
}
