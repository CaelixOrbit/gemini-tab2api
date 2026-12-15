import type { RequestTiming } from './timing';
import { confirmLease } from './tab-clock';
import type { Attachment, ChatStage } from './protocol';
import { uploadAttachments } from './gemini-attachments';
import { modelPickerReady, selectModel } from './gemini-models';
import {
  editorIn, hasAttachmentDraft, hasEditorDraft, hasLoginPrompt, loginError, readyEditor, requireQuotaAvailable, sendButton, stopButtons, uiError, waitFor,
} from './gemini-dom';

function writable(editor: HTMLElement): void {
  if (hasLoginPrompt()) throw loginError();
  if (readyEditor() !== editor || hasEditorDraft(editor) || hasAttachmentDraft(editor)) {
    throw uiError('The Gemini editor is busy or already contains a draft.');
  }
}

function insertPrompt(editor: HTMLElement, prompt: string): void {
  if (editor instanceof HTMLTextAreaElement) {
    editor.value = prompt;
  } else {
    // An unfocused Chromium document may refuse the selection or report a
    // successful insertText without changing the actual editor.
    try {
      const selection = window.getSelection();
      if (selection) {
        const range = document.createRange();
        range.selectNodeContents(editor);
        selection.removeAllRanges();
        selection.addRange(range);
        if (document.execCommand('insertText', false, prompt) && editor.textContent) return;
      }
    } catch {
      // Use the editor's input event path below without activating the window.
    }
    if (editor.matches('.ql-editor')) {
      const fragment = document.createDocumentFragment();
      for (const line of prompt.split(/\r?\n/)) {
        const paragraph = document.createElement('p');
        if (line) paragraph.textContent = line;
        else paragraph.append(document.createElement('br'));
        fragment.append(paragraph);
      }
      editor.replaceChildren(fragment);
    } else {
      editor.textContent = prompt;
    }
  }
  editor.dispatchEvent(new InputEvent('input', { bubbles: true, data: prompt, inputType: 'insertText' }));
}

export async function submit(
  requestId: string, prompt: string, model: string, effort: string, signal: AbortSignal, beforeClick: () => number,
  attachments: readonly Attachment[], progress: (stage: ChatStage) => void, timing?: RequestTiming,
): Promise<() => boolean> {
  const root = document.documentElement;
  const url = location.href;
  const editorError = uiError('The Gemini editor is unavailable.');
  progress('editor');
  // Require two stable samples so a transient placeholder cannot receive the prompt.
  let previous: HTMLElement | undefined;
  const initial = await waitFor(() => {
    const current = readyEditor();
    const stable = current && current === previous && modelPickerReady();
    previous = current;
    return stable ? current : undefined;
  }, 12_000, signal, editorError);
  requireQuotaAvailable(initial);
  writable(initial);
  progress('model');
  await selectModel(model, effort, signal, () => progress('effort'));
  const editor = await waitFor(readyEditor, 12_000, signal, editorError);
  requireQuotaAvailable(editor);
  writable(editor);
  if (attachments.length) {
    progress('attachments');
    await uploadAttachments(editor, attachments, signal);
    if (editorIn() !== editor || stopButtons().length) throw editorError;
    requireQuotaAvailable(editor);
  }
  signal.throwIfAborted();
  progress('input');
  editor.focus({ preventScroll: true });
  if (!attachments.length) writable(editor);
  if (document.documentElement !== root || location.href !== url || editorIn() !== editor || hasEditorDraft(editor)) {
    throw editorError;
  }
  timing?.mark('input_start');
  insertPrompt(editor, prompt);
  timing?.mark('input_end');

  progress('send_button');
  const sendError = uiError('The Gemini send button is unavailable.');
  // Quill represents line breaks using separate elements; textContent omits them.
  const plain = (text: string) => text.replace(/[\r\n]/g, '').replace(/\u00a0/g, ' ');
  const expected = plain(prompt);
  function matchingButton() {
    if (root !== document.documentElement || location.href !== url || readyEditor() !== editor) return;
    const text = editor instanceof HTMLTextAreaElement ? editor.value : editor.textContent ?? '';
    if (plain(text) !== expected) return;
    return sendButton(editor);
  }
  let prior: HTMLButtonElement | undefined;
  const button = await waitFor(() => {
    requireQuotaAvailable(editor);
    const current = matchingButton();
    const stable = current && current === prior;
    prior = current;
    return stable ? current : undefined;
  }, 8_000, signal, sendError);
  timing?.mark('button_ready');
  // A suspended page can resume long after the gateway cancelled its lease.
  const active = await confirmLease(requestId, signal);
  signal.throwIfAborted();
  if (!active) throw uiError('The Gemini request is no longer active.');
  requireQuotaAvailable(editor);
  if (matchingButton() !== button) throw sendError;
  progress('click');
  const submittedAt = beforeClick();
  timing?.mark('before_click', button, submittedAt);
  try {
    button.click();
  } finally {
    timing?.mark('after_click');
  }
  // Only the same, previously populated editor can prove that the draft cleared.
  return () => expected.length > 0 && document.documentElement === root && location.href === url &&
    readyEditor() === editor && !hasEditorDraft(editor);
}
