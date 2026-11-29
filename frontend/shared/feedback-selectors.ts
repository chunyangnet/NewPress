export const feedbackErrors = [
  '[data-tone="error"]', '[data-error="true"]', '[data-feedback-error]',
  '[role="alert"]:not([data-tone]):not([data-error="false"])',
  '.form-error', '.form-error-summary', '.admin-field-error', '.access-field-error', '.sa-field-error',
  '.admin-notice-error', '.admin-content-notice-error', '.admin-login-error',
  '.is-error:not(.np-update-log):not(input):not(select):not(textarea)',
].join(',');
