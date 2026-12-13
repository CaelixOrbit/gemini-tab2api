import { GeminiError, enabled, isGenerating, normalize, only, uiError, visible, waitFor } from './gemini-dom';

const MODE_HOST = '[data-test-id="bard-mode-menu-button"]';
const MODE_BUTTON = `button${MODE_HOST}, gem-button${MODE_HOST} button`;
const MODE_PICKER = /(?:模式|模型)\s*(?:选择器|菜单)|选择\s*(?:模式|模型)|\b(?:mode|model) (?:selector|picker|menu)\b/i;
const CURRENT_MODE = /(?:当前(?:\s*(?:模式|模型)(?:为|是)?)?|\bcurrent(?: (?:mode|model)(?: is)?)?)\s*[:：]?\s*(?:[“"‘']([^”"’']+)[”"’']|([^,，。.!?]+))/i;
const MODE_LABEL = /^(?:Gemini )?(?:4 )?(Hydrogen|Neon|Carbon|Auto|自动)(?: (.+))?$/i;
const EFFORT_MENU = /^(?:思考(?:等级|级别)|(?:thinking|reasoning) (?:levels?|effort))(?=$|[\s:：–—-])/i;
const MODELS = {
  'gemini-4-hydrogen': { id: 'bard-mode-option-56fdd199312815e2', name: 'hydrogen', label: /(?:^(?:Gemini )?Hydrogen\b|\b4 Hydrogen\b)/i, effort: true },
  'gemini-4-neon': { id: 'bard-mode-option-e6fa609c3fa255c0', name: 'neon', label: /(?:^(?:Gemini )?Neon\b|\b4 Neon\b)/i, effort: true },
  'gemini-auto': { id: '', name: 'auto', label: /^(?:Gemini )?(?:Auto|自动)/i, effort: false },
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

function labels(element: HTMLElement): string[] {
  const labelledBy = element.getAttribute('aria-labelledby')?.split(/\s+/u)
    .map((id) => document.getElementById(id)?.textContent ?? '').join(' ');
  return [element.getAttribute('aria-label'), labelledBy, element.innerText, element.textContent]
    .map((label) => normalize(label ?? '')).filter(Boolean);
}

function modeButton(): HTMLButtonElement | undefined {
  return visible<HTMLButtonElement>(MODE_BUTTON)[0] ?? only(visible<HTMLButtonElement>('bard-mode-switcher button[aria-label], button[aria-expanded][aria-label]')
    .filter((button) => labels(button).some((label) => MODE_PICKER.test(label))));
}

function capsule(button: HTMLElement): { model: string; suffix: string } | undefined {
  const current = CURRENT_MODE.exec(normalize(pickerAttribute(button, 'aria-label') ?? ''));
  const scope = button.closest(MODE_HOST) ?? button;
  const secondary = normalize(scope.querySelector('.picker-secondary-text')?.textContent ?? '');
  for (const label of [current?.[1] ?? current?.[2], secondary, ...labels(button)]) {
    const match = label && MODE_LABEL.exec(normalize(label));
    if (match && match[1]) {
      const suffix = EFFORT_IDS.some(id => EFFORTS[id].test(secondary)) ? secondary : match[2] ?? '';
      return { model: match[1].toLowerCase(), suffix };
    }
  }
}

// The interactive button and its ARIA state can live on different elements.
// Stop at the picker boundary so an enclosing panel never acts as its menu.
function pickerAttribute(button: HTMLElement, name: string): string | null {
  const host = button.closest('bard-mode-switcher') ?? button.closest(MODE_HOST);
  const source = button.closest('[' + name + ']');
  return source && (source === button || host?.contains(source)) ? source.getAttribute(name) : null;
}

function menuOpen(button?: HTMLElement): boolean | undefined {
  if (!button) return;
  const state = pickerAttribute(button, 'aria-expanded');
  if (state === 'true' || state === 'false') return state === 'true';
  // A thinking-level submenu alone does not identify an open model picker.
  if (button.getAttribute('role') === 'menuitem') return;
  return radios(button).some(item =>
    item.getAttribute('data-test-id')?.startsWith('bard-mode-option-') ||
    labels(item).some(label => /^(?:Gemini )?(?:4 )?(?:Hydrogen|Neon|Carbon)\b/i.test(label)));
}

const expanded = (button?: HTMLElement) => menuOpen(button) === true;
const closed = (button?: HTMLElement) => menuOpen(button) === false;
const checked = (element?: HTMLElement) => element?.getAttribute('aria-checked') === 'true';
const menuScope = (button: HTMLElement) => document.getElementById(pickerAttribute(button, 'aria-controls') ?? '') ?? document;
const radios = (button: HTMLElement) => visible('[role="menuitemradio"]', menuScope(button));

function modelOption(button: HTMLElement, model: Model): HTMLElement | undefined {
  const items = radios(button);
  if (model.id) {
    const byId = items.filter((item) => item.getAttribute('data-test-id') === model.id);
    if (byId.length) return only(byId);
  }
  return only(items.filter((item) => {
    const names = labels(item);
    if (!names.some((label) => model.label.test(label))) return false;
    if (!model.effort) return true;
    return !names.some((label) => /\b(?:auto|carbon|upgrade)\b|自动|升级/i.test(label));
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

export async function selectModel(modelId: string, effortId: string, signal: AbortSignal, onEffort: () => void): Promise<void> {
  const modelKey = MODEL_IDS.find((id) => id === modelId);
  const modelError = new GeminiError('unsupported_model', 'The requested Gemini model is unavailable.', 400);
  const effortError = new GeminiError('unsupported_reasoning_effort', 'The requested Gemini thinking level is unavailable.', 400);
  if (!modelKey) throw modelError;
  const model = MODELS[modelKey];
  const effort = EFFORT_IDS.find((id) => id === effortId);
  if (model.effort && !effort) throw effortError;
  const button = await waitFor(modeButton, 12_000, signal, uiError('The Gemini model picker is unavailable.'));
  const current = capsule(button);
  if (current?.model === model.name) {
    if (!model.effort) return;
    if (effort && current.suffix && EFFORTS[effort].exec(current.suffix)?.[0] === current.suffix) return;
  }

  await withModeMenu(async () => {
    const revealMain = () => expand(modeButton, signal);
    const readModel = () => {
      const main = modeButton();
      if (main && expanded(main)) return modelOption(main, model);
    };
    await choose(revealMain, readModel, () => closed(modeButton()), signal, modelError);
    if (!model.effort || !effort) return;

    onEffort();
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

export function modelPickerReady(): boolean {
  const button = modeButton();
  return !!button && enabled(button) && closed(button) && !isGenerating();
}

// Read only a model menu opened by a user or by the current chat.
export function visibleModels(): string[] | undefined {
  const menu = modeButton();
  if (!menu || !expanded(menu) || !radios(menu).length) return;
  const models = MODEL_IDS.filter((id) => {
    const option = modelOption(menu, MODELS[id]);
    return option && enabled(option) && !labels(option).some((label) => /\bupgrade\b|升级/i.test(label));
  });
  if (models.length) return models;
}
