package gateway

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

const maxRequestBytes = 64 << 20

var defaultModels = []string{"gemini-4-neon", "gemini-4-hydrogen"}

type apiError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code"`

	status     int
	retryAfter int
}

var (
	extensionDisconnected = newAPIError(http.StatusServiceUnavailable, "extension_disconnected", "The Gemini extension disconnected.")
	bridgeBusy            = newAPIError(http.StatusTooManyRequests, "bridge_busy", "The gateway is busy. Try again later.")
	invalidMessages       = newAPIError(http.StatusBadRequest, "invalid_messages", "Provide a non-empty messages list with valid roles and text content.")
)

func newAPIError(status int, code, message string) *apiError {
	err := &apiError{Message: message, Code: code, status: status, Type: "invalid_request_error"}
	switch {
	case status == http.StatusUnauthorized:
		err.Type = "authentication_error"
	case status == http.StatusTooManyRequests:
		err.Type, err.retryAfter = "rate_limit_error", 1
	case status >= http.StatusInternalServerError:
		err.Type = "server_error"
	}
	return err
}

func (e *apiError) body() map[string]*apiError {
	return map[string]*apiError{"error": e}
}

func (e *apiError) write(w http.ResponseWriter) {
	if e.Code == "invalid_api_key" && e.status == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", "Bearer")
	}
	if e.retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(e.retryAfter))
	}
	writeJSON(w, e.status, e.body())
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func (s *Server) authenticate(method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || s.opts.APIKey == "" ||
			subtle.ConstantTimeCompare([]byte(token), []byte(s.opts.APIKey)) != 1 {
			newAPIError(http.StatusUnauthorized, "invalid_api_key", "A valid Bearer API key is required.").write(w)
			return
		}
		if r.Method != method {
			w.Header().Set("Allow", method)
			http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		next(w, r)
	}
}

func (s *Server) models(w http.ResponseWriter, _ *http.Request) {
	s.mu.Lock()
	models := defaultModels
	if s.active != nil && len(s.active.models) > 0 {
		models = s.active.models
	}
	s.mu.Unlock()

	type model struct {
		ID      string `json:"id"`
		Object  string `json:"object"`
		Created int64  `json:"created"`
		OwnedBy string `json:"owned_by"`
	}
	data := make([]model, 0, len(models))
	for _, id := range models {
		data = append(data, model{ID: id, Object: "model", OwnedBy: "google"})
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

func (s *Server) supportsModel(model string) bool {
	if slices.Contains(defaultModels, model) {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.active != nil && slices.Contains(s.active.models, model)
}

type chatRequest struct {
	Model           string          `json:"model"`
	ReasoningEffort string          `json:"reasoning_effort"`
	N               int             `json:"n"`
	ResponseFormat  json.RawMessage `json:"response_format"`
	Logprobs        json.RawMessage `json:"logprobs"`
	Functions       json.RawMessage `json:"functions"`
	Stream          bool            `json:"stream"`
	StreamOptions   struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
}

func decodeChat(w http.ResponseWriter, r *http.Request) (*chatRequest, *apiError) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxRequestBytes))
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		return nil, newAPIError(http.StatusRequestEntityTooLarge, "request_too_large", "The request body exceeds 64 MiB.")
	}
	var req *chatRequest
	if err != nil || json.Unmarshal(data, &req) != nil || req == nil {
		return nil, newAPIError(http.StatusBadRequest, "invalid_json", "The request must be a valid JSON object.")
	}
	var format struct {
		Type string `json:"type"`
	}
	if req.N > 1 || req.Logprobs != nil || req.Functions != nil ||
		(req.ResponseFormat != nil && (json.Unmarshal(req.ResponseFormat, &format) != nil || format.Type != "text")) {
		return nil, newAPIError(http.StatusBadRequest, "unsupported_parameter", "Only one completion and a text response are supported; logprobs and functions are not supported.")
	}
	return req, nil
}

func (req *chatRequest) prompt() (string, *apiError) {
	if len(req.Messages) == 0 {
		return "", invalidMessages
	}
	var prompt strings.Builder
	for i, msg := range req.Messages {
		switch msg.Role {
		case "system", "developer", "user", "assistant", "tool":
		default:
			return "", invalidMessages
		}
		if i > 0 {
			prompt.WriteString("\n\n")
		}
		if len(req.Messages) != 1 || msg.Role != "user" {
			prompt.WriteString("[" + msg.Role + "]\n")
		}
		if len(msg.Content) == 0 {
			return "", invalidMessages
		}
		switch msg.Content[0] {
		case '"':
			var text string
			if json.Unmarshal(msg.Content, &text) != nil {
				return "", invalidMessages
			}
			if len(req.Messages) == 1 && msg.Role == "user" {
				return text, nil
			}
			prompt.WriteString(text)
		case '[':
			var parts []struct {
				Type string  `json:"type"`
				Text *string `json:"text"`
			}
			if json.Unmarshal(msg.Content, &parts) != nil {
				return "", invalidMessages
			}
			for _, part := range parts {
				if part.Type != "text" {
					return "", newAPIError(http.StatusBadRequest, "invalid_attachment", "Only text content is supported; attachments are not supported.")
				}
				if part.Text == nil {
					return "", invalidMessages
				}
				prompt.WriteString(*part.Text)
			}
		default:
			return "", invalidMessages
		}
	}
	return prompt.String(), nil
}

func accessError(access string) *apiError {
	switch access {
	case "login_required":
		return newAPIError(http.StatusUnauthorized, "gemini_login_required", "Sign in to Gemini in the managed browser.")
	case "restricted":
		return newAPIError(http.StatusForbidden, "gemini_account_restricted", "The Gemini account in the managed browser is restricted.")
	}
	return nil
}

func (s *Server) chatCompletions(w http.ResponseWriter, r *http.Request) {
	req, fault := decodeChat(w, r)
	if fault != nil {
		fault.write(w)
		return
	}
	model := req.Model
	if model == "" {
		model = s.opts.DefaultModel
	}
	if !s.supportsModel(model) {
		newAPIError(http.StatusBadRequest, "unsupported_model", "The requested model is not supported.").write(w)
		return
	}
	effort := req.ReasoningEffort
	if effort == "" {
		effort = s.opts.DefaultEffort
	}
	switch effort {
	case "none", "minimal":
		effort = "low"
	case "low", "medium", "high", "xhigh":
	default:
		newAPIError(http.StatusBadRequest, "unsupported_reasoning_effort", "The requested reasoning_effort is not supported.").write(w)
		return
	}
	prompt, fault := req.prompt()
	if fault != nil {
		fault.write(w)
		return
	}

	ext, run, fault := s.acquire(r.Context())
	if fault != nil {
		if r.Context().Err() == nil {
			fault.write(w)
		}
		return
	}
	abort := false
	defer func() {
		if !abort {
			s.release(ext)
		}
	}()
	select {
	case <-ext.ready:
	case <-ext.ctx.Done():
		extensionDisconnected.write(w)
		return
	case <-r.Context().Done():
		return
	}

	payload, _ := json.Marshal(map[string]string{
		"type": "gw:chat_request", "requestId": run.id, "model": model, "reasoningEffort": effort, "prompt": prompt,
	})
	if len(payload) > maxChatBytes {
		newAPIError(http.StatusRequestEntityTooLarge, "request_too_large", "The serialized chat request exceeds 60 MiB.").write(w)
		return
	}
	if r.Context().Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ext.ctx, wsWriteTimeout)
	err := ext.conn.Write(ctx, websocket.MessageText, payload)
	cancel()
	if err != nil {
		s.disconnect(ext)
		extensionDisconnected.write(w)
		return
	}

	reply := &chatReply{
		w: w, stream: req.Stream, includeUsage: req.StreamOptions.IncludeUsage,
		promptTokens: estimateTokens(utf8.RuneCountInString(prompt)),
		response:     chatResponse{ID: "chatcmpl-" + run.id, Created: time.Now().Unix(), Model: model},
	}
	fault, abort = s.relayChat(r.Context(), ext, run, reply)
	if abort {
		go s.abortAndRelease(ext, run)
	}
	if fault != nil {
		reply.fail(fault)
	}
}
