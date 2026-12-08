import { QUOTA_MESSAGE, type Attachment, type QuotaStatus } from './protocol';

const QUILL = 'rich-textarea .ql-editor[contenteditable="true"]';
const EDITOR = `${QUILL}, rich-textarea [contenteditable="true"], [contenteditable="true"][role="textbox"], textarea[aria-label]`;
const SEND = 'button.send-button, button[data-test-id="send-button"], button[aria-label="Send message" i], button[aria-label^="发送"]';
const STOP = 'button.stop-button, button[data-test-id="stop-button"], button[aria-label^="Stop response" i], button[aria-label^="Stop generating" i], button[aria-label^="停止"]';
const UPLOAD = 'button[aria-label="上传和工具"], button[aria-label="Upload and tools" i], button[aria-label="Upload files and tools" i]';
const FILE_INPUT = 'input[type="file"]';
const ATTACHMENT_PREVIEW = '.file-preview-container, .gem-attachment-tile';
const ATTACHMENT_PROGRESS = '[aria-busy="true"], [role="progressbar"], progress, mat-progress-bar, mat-progress-spinner, .uploading';
const ATTACHMENT_ERROR = '.upload-error, .attachment-error';
const SIGN_IN = 'a[href*="accounts.google.com/ServiceLogin"], a[href*="accounts.google.com/signin"], [data-test-id="sign-in-button"], gem-menu-item[data-test-id="mode-picker-sign-in-button"]';
const MODE_BUTTON = 'button[data-test-id="bard-mode-menu-button"]';
const MODE_PICKER = /(?:模式|模型)(?:选择器|菜单)|选择(?:模式|模型)|\b(?:mode|model) (?:selector|picker|menu)\b/i;
const CURRENT_MODE = /(?:当前(?:模式|模型)(?:为|是)?|\bcurrent (?:mode|model)(?: is)?)\s*[:：]?\s*(?:[“"‘']([^”"’']+)[”"’']|([^,，。.!?]+))/i;
const MODE_LABEL = /^(?:(?:Gemini )?4 )?(Hydrogen|Neon|Carbon|Auto|自动)(?: (.+))?$/i;
const EFFORT_MENU = /^(?:思考(?:等级|级别)|(?:thinking|reasoning) (?:levels?|effort))(?=$|[\s:：–—-])/i;
const MODELS = {
  'gemini-4-hydrogen': { id: 'bard-mode-option-56fdd199312815e2', name: 'hydrogen', label: /(?:^Hydrogen\b|\b4 Hydrogen\b)/i },
  'gemini-4-neon': { id: 'bard-mode-option-e6fa609c3fa255c0', name: 'neon', label: /(?:^Neon\b|\b4 Neon\b)/i },
} as const;
const EFFORTS = {
  low: /^(?:low|低)(?=$|[\s:：、–—-])/i,
  medium: /^(?:medium|moderate|中(?:等|档)?)(?=$|[\s:：、–—-])/i,
  high: /^(?:high|高)(?=$|[\s:：、–—-])/i,
  xhigh: /^(?:x[- ]?high|extra[- ]high|very[- ]high|超高|极高)(?=$|[\s:：、–—-])/i,
};
const MODEL_IDS = Object.keys(MODELS) as (keyof typeof MODELS)[];
const EFFORT_IDS = Object.keys(EFFORTS) as (keyof typeof EFFORTS)[];
const MENU_TIMEOUT = 5_000;
const QUOTA_BUTTON = 'button, [role="button"]';
const QUOTA_ACTION = `${QUOTA_BUTTON}, a[href], [role="link"]`;
const QUOTA_NOTICE = /^已达到上限\s*[·•]\s*额度将于\s*(.{1,48}?)\s*重置$/u;
type Model = (typeof MODELS)[keyof typeof MODELS];

export class GeminiError extends Error {
  constructor(readonly code: string, message: string, readonly httpStatus: number, readonly quota?: QuotaStatus) {
    super(message);
  }
}

export const loginError = () => new GeminiError('gemini_login_required', 'Sign in to Gemini first.', 401);
const uiError = (message: string) => new GeminiError('gemini_ui_unavailable', message, 503);
export const delay = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms));

function visible<T extends HTMLElement>(selector: string, scope: ParentNode = document): T[] {
  return Array.from(scope.querySelectorAll<T>(selector)).filter((element) =>
    element.isConnected && element.getClientRects().length > 0 &&
    getComputedStyle(element).visibility === 'visible' &&
    !element.closest('[hidden], [inert], [aria-hidden="true"]'));
}

function enabled(element: HTMLElement): boolean {
  return !element.closest('[disabled], [aria-disabled="true"]');
}

function only<T>(items: T[]): T | undefined {
  if (items.length === 1) return items[0];
}

function editorIn(scope: ParentNode = document): HTMLElement | undefined {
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

function composer(editor: HTMLElement): ParentNode {
  let nearest: HTMLElement | undefined;
  for (let parent = editor.parentElement; parent && !parent.matches('html, body, main, [role="main"]'); parent = parent.parentElement) {
    if (visible(UPLOAD, parent).length !== 1 || editorIn(parent) !== editor) continue;
    if (parent.querySelector(SEND)) return parent;
    nearest ??= parent;
  }
  return nearest ?? editor.closest('.text-input-field') ?? document;
}

function stopButtons() {
  return visible<HTMLButtonElement>(STOP);
}

export function hasLoginPrompt(): boolean {
  return visible(SIGN_IN).length > 0;
}

export function isLoggedIn(): boolean {
  return !hasLoginPrompt() && !!editorIn();
}

export function isGenerating(): boolean {
  return stopButtons().some((button) => {
    for (let element: HTMLElement | null = button; element; element = element.parentElement) {
      if (getComputedStyle(element).opacity === '0') return false;
    }
    return true;
  });
}

export function stop(): void {
  stopButtons()[0]?.click();
}

async function waitFor<T>(read: () => T | undefined | false, timeout: number, signal: AbortSignal, error: GeminiError): Promise<T> {
  const deadline = performance.now() + timeout;
  do {
    signal.throwIfAborted();
    if (hasLoginPrompt()) throw loginError();
    const value = read();
    if (value) return value;
    await delay(150);
  } while (performance.now() < deadline);
  signal.throwIfAborted();
  throw error;
}

const normalize = (label: string) => label.normalize('NFKC').replace(/\s+/gu, ' ').trim();

function quotaVisible(element: HTMLElement): boolean {
  if (!element.isConnected || !element.getClientRects().length || getComputedStyle(element).visibility !== 'visible' ||
      element.closest('[hidden], [inert], [aria-hidden="true"]')) return false;
  for (let parent: HTMLElement | null = element; parent; parent = parent.parentElement) {
    if (getComputedStyle(parent).opacity === '0') return false;
  }
  return true;
}

function quotaLabel(row: HTMLElement): string {
  const walker = document.createTreeWalker(row, NodeFilter.SHOW_TEXT);
  const parts: string[] = [];
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    const parent = node.parentElement;
    if (parent && !parent.closest(QUOTA_ACTION) && quotaVisible(parent)) parts.push(node.textContent ?? '');
  }
  return normalize(parts.join(' '));
}

function quotaResetAt(label: string): number | undefined {
  const match = /^(?:(今天|今日|明天|明日)\s*)?([01]?\d|2[0-3])\s*:\s*([0-5]\d)$/u.exec(label);
  if (!match) return;
  const [, day, hours, minutes] = match;
  const now = new Date();
  const reset = new Date(now);
  if (day === '明天' || day === '明日') reset.setDate(reset.getDate() + 1);
  reset.setHours(Number(hours), Number(minutes), 0, 0);
  if (reset.getHours() === Number(hours) && reset.getMinutes() === Number(minutes) && reset > now) return reset.getTime();
}

export function quotaStatus(editor = editorIn()): QuotaStatus | undefined {
  if (!editor) return;
  const scope = composer(editor);
  if (!(scope instanceof HTMLElement)) return;
  const top = editor.getBoundingClientRect().top;
  const card = scope.getBoundingClientRect();
  const above = (element: HTMLElement) => {
    const rect = element.getBoundingClientRect();
    return rect.width > 0 && rect.height > 0 && rect.left >= card.left - 2 && rect.right <= card.right + 2 &&
      rect.bottom <= top + 4 && top - rect.bottom <= 140 && quotaVisible(element);
  };
  const labelIs = (element: HTMLElement, label: string) => normalize(element.innerText ?? '') === label ||
    normalize(element.getAttribute('aria-label') ?? '') === label;
  for (const anchor of visible(QUOTA_ACTION, scope)) {
    if (editor.contains(anchor) || !labelIs(anchor, '查看用量') || !above(anchor)) continue;
    for (let row = anchor.parentElement; row && row !== scope && !row.contains(editor); row = row.parentElement) {
      if (!above(row)) continue;
      if (!anchor.matches(QUOTA_BUTTON) && !visible(QUOTA_BUTTON, row).some((button) => labelIs(button, '升级') && above(button))) continue;
      const match = QUOTA_NOTICE.exec(quotaLabel(row));
      if (!match?.[1]) continue;
      const resetAt = quotaResetAt(match[1]);
      return resetAt === undefined ? { reached: true } : { reached: true, resetAt };
    }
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

function labels(element: HTMLElement): string[] {
  const labelledBy = element.getAttribute('aria-labelledby')?.split(/\s+/u)
    .map((id) => document.getElementById(id)?.textContent ?? '').join(' ');
  return [element.getAttribute('aria-label'), labelledBy, element.innerText, element.textContent]
    .map((label) => normalize(label ?? '')).filter(Boolean);
}

function modeButton(): HTMLButtonElement | undefined {
  return visible<HTMLButtonElement>(MODE_BUTTON)[0] ?? only(visible<HTMLButtonElement>('button[aria-expanded][aria-label]')
    .filter((button) => labels(button).some((label) => MODE_PICKER.test(label))));
}

function capsule(button: HTMLElement): { model: string; suffix: string } | undefined {
  const current = CURRENT_MODE.exec(normalize(button.getAttribute('aria-label') ?? ''));
  for (const label of [current?.[1] ?? current?.[2], ...labels(button)]) {
    const match = label && MODE_LABEL.exec(normalize(label));
    if (match && match[1]) return { model: match[1].toLowerCase(), suffix: match[2] ?? '' };
  }
}

const expanded = (element?: HTMLElement) => element?.getAttribute('aria-expanded') === 'true';
const closed = (element?: HTMLElement) => element?.getAttribute('aria-expanded') === 'false';
const checked = (element?: HTMLElement) => element?.getAttribute('aria-checked') === 'true';
const menuScope = (button: HTMLElement) => document.getElementById(button.getAttribute('aria-controls') ?? '') ?? document;
const radios = (button: HTMLElement) => visible('[role="menuitemradio"]', menuScope(button));

function modelOption(button: HTMLElement, model: Model): HTMLElement | undefined {
  const items = radios(button);
  const byId = items.filter((item) => item.getAttribute('data-test-id') === model.id);
  if (byId.length) return only(byId);
  return only(items.filter((item) => {
    const names = labels(item);
    return names.some((label) => model.label.test(label)) &&
      !names.some((label) => /\b(?:auto|carbon|upgrade)\b|自动|升级/i.test(label));
  }));
}

function effortButton(): HTMLElement | undefined {
  const button = modeButton();
  if (button && expanded(button)) {
    return only(visible('[role="menuitem"][aria-expanded]', menuScope(button))
      .filter((item) => labels(item).some((label) => EFFORT_MENU.test(label))));
  }
}

async function expand(read: () => HTMLElement | undefined, signal: AbortSignal): Promise<HTMLElement> {
  const error = uiError('The Gemini model or thinking menu is unavailable.');
  const button = await waitFor(() => {
    const item = read();
    return item && enabled(item) && (closed(item) || expanded(item)) ? item : undefined;
  }, MENU_TIMEOUT, signal, error);
  if (closed(button)) button.click();
  return waitFor(() => {
    const item = read();
    if (expanded(item)) return item;
  }, MENU_TIMEOUT, signal, error);
}

async function withModeMenu<T>(action: () => Promise<T>, signal: AbortSignal): Promise<T> {
  let result: T;
  try {
    result = await action();
  } finally {
    const button = modeButton();
    if (button && expanded(button) && enabled(button)) button.click();
  }
  await waitFor(() => closed(modeButton()), MENU_TIMEOUT, signal, uiError('The Gemini model menu did not close.'));
  return result;
}

async function choose(
  reveal: () => Promise<unknown>, read: () => HTMLElement | undefined, menuClosed: () => boolean,
  signal: AbortSignal, error: GeminiError,
): Promise<void> {
  await reveal();
  const option = await waitFor(read, MENU_TIMEOUT, signal, error);
  if (!enabled(option)) throw error;
  if (checked(option)) return;
  option.click();
  await waitFor(() => checked(read()) || menuClosed(), MENU_TIMEOUT, signal, error);
  if (!checked(read())) {
    await reveal();
    await waitFor(() => checked(read()), MENU_TIMEOUT, signal, error);
  }
}

async function selectModel(modelId: string, effortId: string, signal: AbortSignal): Promise<void> {
  const modelKey = MODEL_IDS.find((id) => id === modelId);
  const effort = EFFORT_IDS.find((id) => id === effortId);
  const modelError = new GeminiError('unsupported_model', 'The requested Gemini model is unavailable.', 400);
  const effortError = new GeminiError('unsupported_reasoning_effort', 'The requested Gemini thinking level is unavailable.', 400);
  if (!modelKey) throw modelError;
  if (!effort) throw effortError;
  const model = MODELS[modelKey];
  const button = await waitFor(modeButton, 12_000, signal, uiError('The Gemini model picker is unavailable.'));
  const current = capsule(button);
  if (current?.model === model.name && current.suffix && EFFORTS[effort].exec(current.suffix)?.[0] === current.suffix) return;

  await withModeMenu(async () => {
    const revealMain = () => expand(modeButton, signal);
    const readModel = () => {
      const main = modeButton();
      if (main && expanded(main)) return modelOption(main, model);
    };
    await choose(revealMain, readModel, () => closed(modeButton()), signal, modelError);

    await choose(async () => {
      await revealMain();
      await expand(effortButton, signal);
    }, () => {
      const main = modeButton();
      const submenu = effortButton();
      if (!main || !submenu || !expanded(submenu)) return;
      const selected = readModel();
      if (selected ? !checked(selected) : capsule(main)?.model !== model.name) return;
      return only(radios(submenu).filter((item) => {
        const names = labels(item);
        const hits = EFFORT_IDS.filter((id) => names.some((label) => EFFORTS[id].test(label)));
        return only(hits) === effort;
      }));
    }, () => closed(modeButton()) || closed(effortButton()), signal, effortError);
  }, signal);
}

export function canProbeModels(): boolean {
  const button = modeButton();
  return !!button && enabled(button) && closed(button) && !isGenerating();
}

export async function availableModels(signal: AbortSignal): Promise<string[]> {
  return withModeMenu(async () => {
    const button = await expand(modeButton, signal);
    const menu = await waitFor(() => {
      const current = modeButton() ?? button;
      if (radios(current).length) return current;
    }, MENU_TIMEOUT, signal, uiError('The Gemini model list is unavailable.'));
    return MODEL_IDS.filter((id) => {
      const option = modelOption(menu, MODELS[id]);
      return option && enabled(option) && !labels(option).some((label) => /\bupgrade\b|升级/i.test(label));
    });
  }, signal);
}

function writable(editor: HTMLElement): void {
  if (hasLoginPrompt()) throw loginError();
  const draft = editor instanceof HTMLTextAreaElement ? editor.value.length > 0 :
    !!editor.textContent || !!editor.querySelector('img, video, iframe, [contenteditable="false"]');
  if (editorIn() !== editor || !enabled(editor) || editor.hasAttribute('readonly') || stopButtons().length || draft) {
    throw uiError('The Gemini editor is busy or already contains a draft.');
  }
}

function insertPrompt(editor: HTMLElement, prompt: string): void {
  if (editor instanceof HTMLTextAreaElement) {
    editor.value = prompt;
  } else {
    const range = document.createRange();
    range.selectNodeContents(editor);
    const selection = window.getSelection();
    if (selection) {
      selection.removeAllRanges();
      selection.addRange(range);
      if (document.execCommand('insertText', false, prompt)) return;
    }
    editor.textContent = prompt;
  }
  editor.dispatchEvent(new InputEvent('input', { bubbles: true, data: prompt, inputType: 'insertText' }));
}

function sendButton(editor: HTMLElement): HTMLButtonElement | undefined {
  if (editorIn() !== editor || stopButtons().length) return;
  const button = only(visible<HTMLButtonElement>(SEND, composer(editor)));
  if (button && !button.disabled && enabled(button)) return button;
}

function attachmentTransfer(attachments: readonly Attachment[]): DataTransfer {
  try {
    const transfer = new DataTransfer();
    for (const { filename, mime_type, base64 } of attachments) {
      const binary = atob(base64);
      const bytes = new Uint8Array(binary.length);
      for (let i = 0; i < bytes.length; i++) bytes[i] = binary.charCodeAt(i);
      transfer.items.add(new File([bytes], filename, { type: mime_type }));
    }
    if (transfer.files.length === attachments.length) return transfer;
  } catch {}
  throw new GeminiError('gemini_attachment_input_failed', 'Could not prepare the Gemini attachments.', 503);
}

function attachmentInput(editor: HTMLElement, count: number): HTMLInputElement | undefined {
  const scope = composer(editor);
  const inputs = Array.from(scope.querySelectorAll<HTMLInputElement>(FILE_INPUT));
  if (scope !== document) inputs.push(...document.querySelectorAll<HTMLInputElement>(FILE_INPUT));
  const available = inputs.filter((input) => !input.matches(':disabled') && enabled(input) && !input.closest('[inert]'));
  return available.find((input) => input.multiple || count === 1) ?? available[0];
}

async function uploadViaInput(
  editor: HTMLElement, files: FileList, signal: AbortSignal, responded: () => boolean,
): Promise<void> {
  requireQuotaAvailable(editor);
  const unavailable = new GeminiError('gemini_attachment_ui_unavailable', 'The Gemini file input is unavailable.', 503);
  const findInput = () => attachmentInput(editor, files.length);
  let input: HTMLInputElement | true | undefined = findInput();
  if (!input) {
    const button = only(visible<HTMLButtonElement>(UPLOAD, composer(editor))) ?? only(visible<HTMLButtonElement>(UPLOAD));
    if (!button || !enabled(button)) throw unavailable;
    if (!expanded(button)) button.click();
    input = await waitFor(() => responded() || findInput(), 2_000, signal, unavailable);
  }
  if (input === true || responded()) return;
  signal.throwIfAborted();
  requireQuotaAvailable(editor);

  const failed = new GeminiError('gemini_attachment_input_failed', 'Could not set files on the Gemini file input.', 503);
  try {
    input.files = files;
    if (input.files?.length !== files.length) throw failed;
    input.dispatchEvent(new Event('input', { bubbles: true, composed: true }));
    input.dispatchEvent(new Event('change', { bubbles: true }));
  } catch {
    throw failed;
  }
}

async function uploadAttachments(editor: HTMLElement, attachments: readonly Attachment[], signal: AbortSignal): Promise<void> {
  const unavailable = new GeminiError('gemini_attachment_ui_unavailable', 'The Gemini attachment editor is unavailable.', 503);
  const unconfirmed = new GeminiError('gemini_attachment_unconfirmed', 'Gemini 未在 30 秒内完成附件上传。', 503);
  const state = () => {
    if (editorIn() !== editor || stopButtons().length) throw unavailable;
    if (visible(ATTACHMENT_ERROR).length) {
      throw new GeminiError('gemini_attachment_upload_failed', 'Gemini reported an attachment upload error.', 503);
    }
    const scope = composer(editor);
    const tiles = visible(ATTACHMENT_PREVIEW, scope);
    const previews = tiles.filter((tile) => !tiles.some((other) => other !== tile && tile.contains(other))).length;
    const uploading = (scope instanceof HTMLElement && scope.matches(ATTACHMENT_PROGRESS)) ||
      visible(ATTACHMENT_PROGRESS, scope).length > 0;
    return { previews, uploading };
  };
  const responded = () => {
    const { previews, uploading } = state();
    return previews > 0 || uploading;
  };
  if (responded()) throw uiError('The Gemini editor already contains attachments or an upload is in progress.');

  signal.throwIfAborted();
  const transfer = attachmentTransfer(attachments);
  let pasteDispatched = false;
  try {
    editor.dispatchEvent(new ClipboardEvent('paste', { bubbles: true, cancelable: true, clipboardData: transfer }));
    pasteDispatched = true;
  } catch (error) {
    if (error instanceof GeminiError) throw error;
  }
  const pasted = pasteDispatched && await waitFor(responded, 1_500, signal, unconfirmed).catch((error: unknown) => {
    if (error !== unconfirmed) throw error;
    return false;
  });
  if (!pasted) {
    signal.throwIfAborted();
    if (hasLoginPrompt()) throw loginError();
    if (!responded()) await uploadViaInput(editor, transfer.files, signal, responded);
  }

  await waitFor(() => {
    const { previews, uploading } = state();
    return previews >= attachments.length && !uploading && sendButton(editor);
  }, 30_000, signal, unconfirmed);
}

export async function submit(
  prompt: string, model: string, effort: string, signal: AbortSignal, beforeClick: () => void,
  attachments: readonly Attachment[] = [],
): Promise<void> {
  const editorError = uiError('The Gemini editor is unavailable.');
  const initial = await waitFor(() => editorIn(), 12_000, signal, editorError);
  requireQuotaAvailable(initial);
  writable(initial);
  await selectModel(model, effort, signal);
  const editor = await waitFor(() => editorIn(), 12_000, signal, editorError);
  requireQuotaAvailable(editor);
  writable(editor);
  if (attachments.length) {
    await uploadAttachments(editor, attachments, signal);
    if (editorIn() !== editor || stopButtons().length) throw editorError;
    requireQuotaAvailable(editor);
  }
  editor.focus();
  if (!attachments.length) writable(editor);
  insertPrompt(editor, prompt);

  const sendError = uiError('The Gemini send button is unavailable.');
  const button = await waitFor(() => {
    requireQuotaAvailable(editor);
    return sendButton(editor);
  }, 8_000, signal, sendError);
  signal.throwIfAborted();
  requireQuotaAvailable(editor);
  if (sendButton(editor) !== button) throw sendError;
  beforeClick();
  button.click();
}
