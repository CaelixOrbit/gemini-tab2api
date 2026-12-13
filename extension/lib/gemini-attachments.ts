import type { Attachment } from './protocol';
import {
  GeminiError, UPLOAD, composer, editorIn, enabled, expanded, hasLoginPrompt, loginError, only,
  requireQuotaAvailable, sendButton, stopButtons, uiError, visible, waitFor,
} from './gemini-dom';

const FILE_INPUT = 'input[type="file"]';
const ATTACHMENT_PREVIEW = '.file-preview-container, .gem-attachment-tile';
const ATTACHMENT_PROGRESS = '[aria-busy="true"], [role="progressbar"], progress, mat-progress-bar, mat-progress-spinner, .uploading';
const ATTACHMENT_ERROR = '.upload-error, .attachment-error';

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

export async function uploadAttachments(editor: HTMLElement, attachments: readonly Attachment[], signal: AbortSignal): Promise<void> {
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
