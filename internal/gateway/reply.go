package gateway

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

type chatResponse struct {
	ID      string       `json:"id"`
	Object  string       `json:"object"`
	Created int64        `json:"created"`
	Model   string       `json:"model"`
	Choices []chatChoice `json:"choices"`
	Usage   *tokenUsage  `json:"usage,omitempty"`
}

type chatChoice struct {
	Index        int         `json:"index"`
	Message      *chatOutput `json:"message,omitempty"`
	Delta        *chatDelta  `json:"delta,omitempty"`
	FinishReason *string     `json:"finish_reason"`
}

type chatOutput struct {
	Role      string     `json:"role"`
	Content   *string    `json:"content"`
	ToolCalls []toolCall `json:"tool_calls,omitempty"`
}

type chatDelta struct {
	Role      string          `json:"role,omitempty"`
	Content   string          `json:"content,omitempty"`
	ToolCalls []toolCallDelta `json:"tool_calls,omitempty"`
}

type toolCallDelta struct {
	Index int `json:"index"`
	toolCall
}

type tokenUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type chatReply struct {
	w                http.ResponseWriter
	response         chatResponse
	finishReason     string
	stream           bool
	includeUsage     bool
	started          bool
	promptTokens     int
	replyChars       int
	replyBytes       int
	text             strings.Builder
	parser           *toolCallParser
	resumeURL        string
	checkpointStatus string
	saveCheckpoint   func(context.Context, string, chatOutput) *apiError
}

func (s *Server) relayChat(ctx context.Context, ext *extension, run *chatRun, reply *chatReply) (*apiError, bool) {
	timer := time.NewTimer(s.opts.RunTimeout)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, true
		case <-timer.C:
			if run.finished() {
				return reply.complete(ctx, run), false
			}
			if ext.ctx.Err() != nil {
				return extensionDisconnected, false
			}
			return newAPIError(http.StatusGatewayTimeout, "gemini_reply_timeout", "Gemini did not finish replying in time."), true
		case delta := <-run.deltas:
			if run.finished() {
				if fault := run.result.immediateFailure(); fault != nil {
					return fault, false
				}
			}
			if fault, ok := reply.add(delta); !ok {
				return fault, true
			}
		case <-run.done:
			return reply.complete(ctx, run), false
		case <-ext.ctx.Done():
			if run.finished() {
				return reply.complete(ctx, run), false
			}
			return extensionDisconnected, false
		}
	}
}

func (r *chatReply) add(delta string) (*apiError, bool) {
	r.replyBytes += len(delta)
	if r.replyBytes > maxReplyBytes {
		return newAPIError(http.StatusBadGateway, "gemini_rpc_error", "The Gemini reply exceeds 64 MiB.").withDiagnostic("reply_size_limit"), false
	}
	var fault *apiError
	if r.parser != nil {
		delta, fault = r.parser.push(delta)
	}
	return fault, r.writeContent(delta) && fault == nil
}

func (r *chatReply) writeContent(text string) bool {
	if text == "" {
		return true
	}
	r.replyChars += utf8.RuneCountInString(text)
	r.text.WriteString(text)
	return !r.stream || (r.beginStream() == nil && r.writeChunk(chatChoice{Delta: &chatDelta{Content: text}}) == nil)
}

// Never start or extend SSE with queued text invalidated by the terminal frame.
func (m extensionMessage) immediateFailure() *apiError {
	if m.Type != "ext:stream_error" {
		return nil
	}
	switch m.Code {
	case "gemini_account_restricted":
		return accessError("restricted")
	case "gemini_network_reply_inconsistent":
		return m.apiError()
	}
	return nil
}

func (r *chatReply) complete(ctx context.Context, run *chatRun) *apiError {
	if ctx.Err() != nil {
		return nil
	}
	if fault := run.result.immediateFailure(); fault != nil {
		return fault
	}
	for len(run.deltas) > 0 {
		if fault, ok := r.add(<-run.deltas); !ok {
			return fault
		}
	}
	switch run.result.Type {
	case "ext:stream_error":
		return run.result.apiError()
	case "ext:request_cancelled":
		return newAPIError(http.StatusServiceUnavailable, "gemini_tab_unavailable", "The extension cancelled the request.").withDiagnostic("extension_cancelled")
	case "ext:stream_done":
		if r.resumeURL != "" && run.result.ConversationURL != r.resumeURL {
			return newAPIError(http.StatusServiceUnavailable, "gemini_conversation_changed", "Gemini completed the reply outside the confirmed conversation.")
		}
		return r.finish(ctx, run.result.ConversationURL)
	default:
		return extensionDisconnected
	}
}

func (r *chatReply) finish(ctx context.Context, conversationURL string) *apiError {
	var calls []toolCall
	if r.parser != nil {
		text, fault := r.parser.finish()
		if fault != nil {
			return fault
		}
		if !r.writeContent(text) {
			return nil
		}
		calls = r.parser.calls
	}
	completionTokens := estimateTokens(r.replyChars)
	usage := &tokenUsage{
		PromptTokens: r.promptTokens, CompletionTokens: completionTokens, TotalTokens: r.promptTokens + completionTokens,
	}
	reason := "stop"
	if len(calls) > 0 {
		reason = "tool_calls"
	}
	message := &chatOutput{Role: "assistant", ToolCalls: calls}
	if text := r.text.String(); text != "" || len(calls) == 0 {
		message.Content = &text
	}
	if ctx.Err() != nil {
		return nil
	}
	if r.saveCheckpoint != nil {
		if !geminiConversationURL.MatchString(conversationURL) {
			r.checkpointStatus = "skipped_no_url"
		} else if fault := r.saveCheckpoint(ctx, conversationURL, *message); fault != nil {
			r.checkpointStatus = "failed"
			return fault
		} else {
			r.checkpointStatus = "saved"
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	if !r.stream {
		r.response.Object = "chat.completion"
		r.response.Choices = []chatChoice{{Message: message, FinishReason: &reason}}
		r.response.Usage = usage
		if writeJSON(r.w, http.StatusOK, r.response) == nil {
			r.finishReason = reason
		}
		return nil
	}
	if r.beginStream() != nil {
		return nil
	}
	if len(calls) > 0 {
		deltas := make([]toolCallDelta, len(calls))
		for i, call := range calls {
			deltas[i] = toolCallDelta{Index: i, toolCall: call}
		}
		if r.writeChunk(chatChoice{Delta: &chatDelta{ToolCalls: deltas}}) != nil {
			return nil
		}
	}
	if r.writeChunk(chatChoice{Delta: &chatDelta{}, FinishReason: &reason}) != nil {
		return nil
	}
	if r.includeUsage {
		res := r.response
		res.Choices, res.Usage = []chatChoice{}, usage
		if writeSSE(r.w, res) != nil {
			return nil
		}
	}
	if writeSSEData(r.w, "[DONE]") == nil {
		r.finishReason = reason
	}
	return nil
}

func (r *chatReply) fail(fault *apiError) {
	if !r.started {
		fault.write(r.w)
		return
	}
	if writeSSE(r.w, fault.body()) == nil {
		_ = writeSSEData(r.w, "[DONE]")
	}
}

func (r *chatReply) beginStream() error {
	if r.started {
		return nil
	}
	r.started = true
	r.response.Object = "chat.completion.chunk"
	r.w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	r.w.Header().Set("Cache-Control", "no-cache")
	r.w.Header().Set("X-Accel-Buffering", "no")
	r.w.WriteHeader(http.StatusOK)
	return r.writeChunk(chatChoice{Delta: &chatDelta{Role: "assistant"}})
}

func (r *chatReply) writeChunk(choice chatChoice) error {
	res := r.response
	res.Choices = []chatChoice{choice}
	return writeSSE(r.w, res)
}

func writeSSE(w http.ResponseWriter, event any) error {
	data, err := json.Marshal(event)
	if err != nil {
		return err
	}
	return writeSSEData(w, string(data))
}

func writeSSEData(w http.ResponseWriter, data string) error {
	if _, err := fmt.Fprintf(w, "data: %s\n\n", data); err != nil {
		return err
	}
	return http.NewResponseController(w).Flush()
}

func estimateTokens(chars int) int {
	return (chars + 3) / 4
}

func (m extensionMessage) apiError() *apiError {
	if m.Code == "gemini_network_reply_inconsistent" {
		fault := newAPIError(http.StatusBadGateway, m.Code, "Gemini rewrote previously emitted text. Discard this response and retry with stream=false.")
		fault.external = true
		return fault
	}
	status := m.HTTPStatus
	switch status {
	case 400, 401, 403, 409, 413, 429, 502, 503, 504:
	default:
		switch m.Code {
		case "invalid_json", "invalid_messages", "unsupported_model", "unsupported_reasoning_effort", "unsupported_parameter", "invalid_tools", "invalid_attachment":
			status = http.StatusBadRequest
		case "gemini_login_required":
			status = http.StatusUnauthorized
		case "gemini_account_restricted", "gemini_access_denied", "gemini_temporarily_blocked":
			status = http.StatusForbidden
		case "gemini_conversation_busy":
			status = http.StatusConflict
		case "request_too_large", "attachments_too_large":
			status = http.StatusRequestEntityTooLarge
		case "rate_limit_exceeded", "bridge_busy":
			status = http.StatusTooManyRequests
		case "extension_unavailable", "extension_disconnected", "gemini_tab_unavailable", "gemini_ui_unavailable", "gemini_submit_unconfirmed", "gemini_attachment_upload_failed":
			status = http.StatusServiceUnavailable
		case "bridge_queue_timeout", "gemini_reply_timeout", "gemini_reply_unavailable":
			status = http.StatusGatewayTimeout
		default:
			status = http.StatusBadGateway
		}
	}
	code, message := m.Code, m.Message
	if code == "" {
		code = "gemini_rpc_error"
	}
	if message == "" {
		message = "The Gemini extension could not complete the request."
	}
	fault := newAPIError(status, code, message)
	fault.external = true
	fault.diagnosticReason = extensionLogReason(m.Code, m.Message)
	if status == http.StatusTooManyRequests && m.RetryAfterSec > 0 {
		fault.retryAfter = m.RetryAfterSec
	}
	return fault
}
