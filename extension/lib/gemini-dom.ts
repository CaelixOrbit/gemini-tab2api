import { delay } from './tab-clock';
import { QUOTA_MESSAGE, type QuotaStatus } from './protocol';

const QUILL = 'rich-textarea .ql-editor[contenteditable="true"]';
const EDITOR = `${QUILL}, rich-textarea [contenteditable="true"], [contenteditable="true"][role="textbox"], textarea[aria-label]`;
const SEND = 'button.send-button, button[data-test-id="send-button"], button[aria-label="Send message" i], button[aria-label^="发送"]';
const STOP = 'button.stop-button, button[data-test-id="stop-button"], button[aria-label^="Stop response" i], button[aria-label^="Stop generating" i], button[aria-label^="停止"]';
export const UPLOAD = 'button[aria-label="上传和工具"], button[aria-label="Upload and tools" i], button[aria-label="Upload files and tools" i]';
const SIGN_IN = 'a[href*="accounts.google.com/ServiceLogin"], a[href*="accounts.google.com/signin"], [data-test-id="sign-in-button"], gem-menu-item[data-test-id="mode-picker-sign-in-button"]';
const QUOTA_ROW = ':scope > .inline-upgrade-banner-row.ai-credits-input-plate-indicator';
const QUOTA_TITLE = '.ai-credits-input-plate-indicator-title';
const QUOTA_SUBTITLE = '.ai-credits-input-plate-indicator-subtitle';

export class GeminiError extends Error {
  constructor(readonly code: string, message: string, readonly httpStatus: number, readonly quota?: QuotaStatus) {
    super(message);
  }
}

export const loginError = () => new GeminiError('gemini_login_required', 'Sign in to Gemini first.', 401);
export const uiError = (message: string) => new GeminiError('gemini_ui_unavailable', message, 503);

export function visible<T extends HTMLElement>(selector: string, scope: ParentNode = document): T[] {
  return Array.from(scope.querySelectorAll<T>(selector)).filter((element) =>
    element.isConnected && element.getClientRects().length > 0 &&
    getComputedStyle(element).visibility === 'visible' &&
    !element.closest('[hidden], [inert], [aria-hidden="true"]'));
}

export function enabled(element: HTMLElement): boolean {
  return !element.closest('[disabled], [aria-disabled="true"]');
}

export function only<T>(items: T[]): T | undefined {
  if (items.length === 1) return items[0];
}

export function editorIn(scope: ParentNode = document): HTMLElement | undefined {
  const candidates = visible(EDITOR, scope);
  if (candidates.length <= 1) {
    const editor = candidates[0];
    if (!editor || editor.matches(QUILL)) return editor;
    const input = editor.closest('.text-input-field') ?? editor.closest('rich-textarea');
    if (!input?.querySelector('rich-textarea .ql-editor')) return editor;
    return;
  }
  const quill = only(candidates.filter((element) => element.matches(QUILL)));
  if (!quill) return;
  const field = quill.closest('.text-input-field');
  const rich = quill.closest('rich-textarea');
  for (const other of candidates) {
    if (other === quill) continue;
    const otherRich = other.closest('rich-textarea');
    if (other.closest('.text-input-field') !== field || (otherRich ? otherRich !== rich : !field)) return;
    for (let parent: HTMLElement | null = other.parentElement; parent && !parent.contains(quill); parent = parent.parentElement) {
      if (parent.querySelector(SEND)) return;
    }
  }
  return quill;
}

export function readyEditor(): HTMLElement | undefined {
  const editor = editorIn();
  if (!editor || !enabled(editor) || editor.closest('[readonly], [aria-readonly="true"], [aria-busy="true"]') ||
      stopButtons().length) return;
  return editor;
}

export function composer(editor: HTMLElement): ParentNode {
  let nearest: HTMLElement | undefined;
  for (let parent = editor.parentElement; parent && !parent.matches('html, body, main, [role="main"]'); parent = parent.parentElement) {
    if (visible(UPLOAD, parent).length !== 1 || editorIn(parent) !== editor) continue;
    if (parent.querySelector(SEND)) return parent;
    nearest ??= parent;
  }
  return nearest ?? editor.closest('.text-input-field') ?? document;
}

export function hasEditorDraft(editor: HTMLElement): boolean {
  if (editor instanceof HTMLTextAreaElement) return editor.value.length > 0;
  return !!editor.textContent || !!editor.querySelector('img, video, iframe, [contenteditable="false"]');
}

export function hasAttachmentDraft(editor: HTMLElement): boolean {
  // Preview cards and upload progress live outside the editable element.
  const scope = editor.closest('input-area-v2') ?? composer(editor);
  // The upload picker can be hosted outside the composer.
  if (Array.from(document.querySelectorAll<HTMLInputElement>('input[type="file"]')).some(input => input.files?.length)) return true;
  if (visible('.gem-attachment-tile, .file-preview-container', scope).some(tile =>
    tile.matches('.gem-attachment-tile') || tile.querySelector('img') || tile.textContent?.trim())) return true;

  const progress = '[aria-busy="true"], [role="progressbar"], progress, mat-progress-bar, mat-progress-spinner, .uploading, .upload-error, .attachment-error';
  if (visible(progress, scope).length || (scope instanceof HTMLElement && scope.matches(progress))) return true;
  const states = visible('[data-upload-state], [data-upload-status]', scope);
  if (scope instanceof HTMLElement) states.push(scope);
  return states.some(node => {
    const state = node.dataset.uploadState || node.dataset.uploadStatus;
    return state && !/^(ready|idle|empty)$/i.test(state);
  });
}

export function stopButtons() {
  return visible<HTMLButtonElement>(STOP);
}

export function hasLoginPrompt(): boolean {
  return visible(SIGN_IN).length > 0;
}

export function isLoggedIn(): boolean {
  return !hasLoginPrompt() && !!editorIn();
}

function generatingButtons() {
  return stopButtons().filter((button) => {
    for (let element: HTMLElement | null = button; element; element = element.parentElement) {
      if (getComputedStyle(element).opacity === '0') return false;
    }
    return true;
  });
}

export function isGenerating(): boolean {
  return generatingButtons().length > 0;
}

export function stop(): boolean {
  const button = only(generatingButtons());
  if (!button || !enabled(button)) return false;
  button.click();
  return true;
}

export async function waitFor<T>(read: () => T | undefined | false, timeout: number, signal: AbortSignal, error: GeminiError): Promise<T> {
  const deadline = performance.now() + timeout;
  do {
    signal.throwIfAborted();
    if (hasLoginPrompt()) throw loginError();
    const value = read();
    if (value) return value;
    await delay(150, signal);
  } while (performance.now() < deadline);
  signal.throwIfAborted();
  throw error;
}

export const normalize = (label: string) => label.normalize('NFKC').replace(/\s+/gu, ' ').trim();

function quotaVisible(row: HTMLElement): boolean {
  if (!row.isConnected || !row.getClientRects().length || getComputedStyle(row).visibility !== 'visible' ||
      row.closest('[hidden]')) return false;
  for (let parent: HTMLElement | null = row; parent; parent = parent.parentElement) {
    if (getComputedStyle(parent).opacity === '0') return false;
  }
  return true;
}

function quotaResetAt(subtitle: string): number | undefined {
  const match = /^额度将于\s*([01]?\d|2[0-3])\s*:\s*([0-5]\d)\s*重置$/u.exec(subtitle);
  if (!match) return;
  const [, hours, minutes] = match;
  const now = new Date();
  const reset = new Date(now);
  reset.setHours(Number(hours), Number(minutes), 0, 0);
  if (reset.getHours() === Number(hours) && reset.getMinutes() === Number(minutes) && reset > now) return reset.getTime();
}

export function quotaStatus(editor = editorIn()): QuotaStatus | undefined {
  const host = editor?.closest('input-area-v2');
  const scope = editor?.closest('.input-area');
  if (!editor || !host || scope?.parentElement !== host) return;
  for (const row of scope.querySelectorAll<HTMLElement>(QUOTA_ROW)) {
    if (!quotaVisible(row) || normalize(row.querySelector(QUOTA_TITLE)?.textContent ?? '') !== '已达到上限') continue;
    const resetAt = quotaResetAt(normalize(row.querySelector(QUOTA_SUBTITLE)?.textContent ?? ''));
    return resetAt === undefined ? { reached: true } : { reached: true, resetAt };
  }
  if (document.readyState === 'complete' && !hasLoginPrompt() && !isGenerating() && enabled(editor) &&
      !editor.hasAttribute('readonly') && !editor.closest('[aria-busy="true"]') && visible(UPLOAD, scope).some(enabled)) {
    return { reached: false };
  }
}

export function requireQuotaAvailable(editor = editorIn()): void {
  const quota = quotaStatus(editor);
  if (quota?.reached) throw new GeminiError('rate_limit_exceeded', QUOTA_MESSAGE, 429, quota);
}

export const expanded = (element?: HTMLElement) => element?.getAttribute('aria-expanded') === 'true';

export function sendButton(editor: HTMLElement): HTMLButtonElement | undefined {
  if (editorIn() !== editor || stopButtons().length) return;
  const button = only(visible<HTMLButtonElement>(SEND, composer(editor)));
  if (button && !button.disabled && enabled(button)) return button;
}
