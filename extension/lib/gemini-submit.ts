import type { Attachment } from './protocol';
import { uploadAttachments } from './gemini-attachments';
import { selectModel } from './gemini-models';
import {
  editorIn, enabled, hasLoginPrompt, loginError, requireQuotaAvailable, sendButton, stopButtons, uiError, waitFor,
} from './gemini-dom';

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
