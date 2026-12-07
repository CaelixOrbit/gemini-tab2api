const QUILL = 'rich-textarea .ql-editor[contenteditable="true"]';
const EDITOR = `${QUILL}, rich-textarea [contenteditable="true"], [contenteditable="true"][role="textbox"], textarea[aria-label]`;
const SEND = 'button.send-button, button[data-test-id="send-button"], button[aria-label="Send message" i], button[aria-label^="发送"]';
const STOP = 'button.stop-button, button[data-test-id="stop-button"], button[aria-label^="Stop response" i], button[aria-label^="Stop generating" i], button[aria-label^="停止"]';
const UPLOAD = 'button[aria-label="上传和工具"], button[aria-label="Upload and tools" i], button[aria-label="Upload files and tools" i]';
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
type Model = (typeof MODELS)[keyof typeof MODELS];

export class GeminiError extends Error {
  constructor(readonly code: string, message: string, readonly httpStatus: number) {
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

export async function submit(
  prompt: string, model: string, effort: string, signal: AbortSignal, beforeClick: () => void,
): Promise<void> {
  const editorError = uiError('The Gemini editor is unavailable.');
  writable(await waitFor(() => editorIn(), 12_000, signal, editorError));
  await selectModel(model, effort, signal);
  const editor = await waitFor(() => editorIn(), 12_000, signal, editorError);
  writable(editor);
  editor.focus();
  writable(editor);
  insertPrompt(editor, prompt);

  const sendError = uiError('The Gemini send button is unavailable.');
  const button = await waitFor(() => sendButton(editor), 8_000, signal, sendError);
  signal.throwIfAborted();
  if (sendButton(editor) !== button) throw sendError;
  beforeClick();
  button.click();
}
