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
	Index        int               `json:"index"`
	Message      map[string]string `json:"message,omitempty"`
	Delta        *chatDelta        `json:"delta,omitempty"`
	FinishReason *string           `json:"finish_reason"`
}

type chatDelta struct {
	Role    string `json:"role,omitempty"`
	Content string `json:"content,omitempty"`
}

type tokenUsage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type chatReply struct {
	w            http.ResponseWriter
	response     chatResponse
	stream       bool
	includeUsage bool
	started      bool
	promptTokens int
	replyChars   int
	replyBytes   int
	text         strings.Builder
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
				return reply.complete(run), false
			}
			if ext.ctx.Err() != nil {
				return extensionDisconnected, false
			}
			return newAPIError(http.StatusGatewayTimeout, "gemini_reply_timeout", "Gemini did not finish replying in time."), true
		case delta := <-run.deltas:
			if fault, ok := reply.add(delta); !ok {
				return fault, true
			}
		case <-run.done:
			return reply.complete(run), false
		case <-ext.ctx.Done():
			if run.finished() {
				return reply.complete(run), false
			}
			return extensionDisconnected, false
		}
	}
}

func (r *chatReply) add(delta string) (*apiError, bool) {
	r.replyBytes += len(delta)
	if r.replyBytes > maxReplyBytes {
		return newAPIError(http.StatusBadGateway, "gemini_rpc_error", "The Gemini reply exceeds 16 MiB."), false
	}
	r.replyChars += utf8.RuneCountInString(delta)
	if !r.stream {
		r.text.WriteString(delta)
		return nil, true
	}
	if r.beginStream() != nil {
		return nil, false
	}
	return nil, r.writeChunk(chatChoice{Delta: &chatDelta{Content: delta}}) == nil
}

func (r *chatReply) complete(run *chatRun) *apiError {
	for len(run.deltas) > 0 {
		if fault, ok := r.add(<-run.deltas); !ok {
			return fault
		}
	}
	switch run.result.Type {
	case "ext:stream_error":
		return run.result.apiError()
	case "ext:request_cancelled":
		return newAPIError(http.StatusServiceUnavailable, "gemini_tab_unavailable", "The extension cancelled the request.")
	}
	r.finish()
	return nil
}

func (r *chatReply) finish() {
	completionTokens := estimateTokens(r.replyChars)
	usage := &tokenUsage{
		PromptTokens: r.promptTokens, CompletionTokens: completionTokens, TotalTokens: r.promptTokens + completionTokens,
	}
	stop := "stop"
	if !r.stream {
		r.response.Object = "chat.completion"
		r.response.Choices = []chatChoice{{
			Message: map[string]string{"role": "assistant", "content": r.text.String()}, FinishReason: &stop,
		}}
		r.response.Usage = usage
		writeJSON(r.w, http.StatusOK, r.response)
		return
	}
	if r.beginStream() != nil || r.writeChunk(chatChoice{Delta: &chatDelta{}, FinishReason: &stop}) != nil {
		return
	}
	if r.includeUsage {
		res := r.response
		res.Choices, res.Usage = []chatChoice{}, usage
		if writeSSE(r.w, res) != nil {
			return
		}
	}
	_ = writeSSEData(r.w, "[DONE]")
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
		case "extension_unavailable", "extension_disconnected", "gemini_tab_unavailable", "gemini_ui_unavailable", "gemini_attachment_upload_failed":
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
	if status == http.StatusTooManyRequests && m.RetryAfterSec > 0 {
		fault.retryAfter = m.RetryAfterSec
	}
	return fault
}
