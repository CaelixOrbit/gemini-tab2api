package gateway

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/CaelixOrbit/gemini-tab2api/internal/logs"
)

const (
	maxRequestBytes      = 64 << 20
	maxInlinePromptChars = 128_000
)

var defaultModels = []string{"gemini-4-neon", "gemini-4-hydrogen", "gemini-auto"}

type apiError struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    string `json:"code"`

	status           int
	retryAfter       int
	external         bool
	diagnosticReason string
}

var (
	extensionDisconnected = newAPIError(http.StatusServiceUnavailable, "extension_disconnected", "The Gemini extension disconnected.")
	bridgeBusy            = newAPIError(http.StatusTooManyRequests, "bridge_busy", "The gateway is busy. Try again later.")
	invalidMessages       = newAPIError(http.StatusBadRequest, "invalid_messages", "Provide a non-empty messages list with valid roles and content.")
	checkpointError       = newAPIError(http.StatusInternalServerError, "conversation_storage_error", "The conversation checkpoint could not be accessed.")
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

func (e *apiError) withDiagnostic(reason string) *apiError {
	fault := *e
	fault.diagnosticReason = reason
	return &fault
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

func writeJSON(w http.ResponseWriter, status int, value any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	return json.NewEncoder(w).Encode(value)
}

// SetAPIKey changes authentication for subsequent requests only.
func (s *Server) SetAPIKey(key string) {
	s.mu.Lock()
	s.opts.APIKey = key
	s.mu.Unlock()
}

func (s *Server) authenticate(route, method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		s.mu.Lock()
		key := s.opts.APIKey
		s.mu.Unlock()
		if !ok || !strings.EqualFold(scheme, "Bearer") || key == "" ||
			subtle.ConstantTimeCompare([]byte(token), []byte(key)) != 1 {
			s.opts.Logger.Record(logs.Warn, "gateway.http_rejected", "API 密钥无效，请检查客户端配置", logs.Details{"route": route, "error_code": "invalid_api_key", "status": 401})
			newAPIError(http.StatusUnauthorized, "invalid_api_key", "A valid Bearer API key is required.").write(w)
			return
		}
		if r.Method != method {
			s.opts.Logger.Record(logs.Warn, "gateway.http_rejected", "接口不支持当前请求方法", logs.Details{"route": route, "error_code": "method_not_allowed", "status": 405})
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
	Model             string          `json:"model"`
	ReasoningEffort   string          `json:"reasoning_effort"`
	PromptCacheKey    string          `json:"prompt_cache_key"`
	N                 int             `json:"n"`
	ResponseFormat    json.RawMessage `json:"response_format"`
	Logprobs          json.RawMessage `json:"logprobs"`
	Functions         json.RawMessage `json:"functions"`
	Tools             json.RawMessage `json:"tools"`
	ToolChoice        json.RawMessage `json:"tool_choice"`
	ParallelToolCalls *bool           `json:"parallel_tool_calls"`
	Stream            bool            `json:"stream"`
	StreamOptions     struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
	Messages json.RawMessage `json:"messages"`
}

type chatMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  []toolCall      `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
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
	ctx := r.Context()
	diagnostic := chatDiagnostic{
		logger: s.opts.Logger, requestID: uuidV4(), start: time.Now(),
		phase: "decode", route: "not_checked", model: "unvalidated", connectionID: "-",
	}
	defer func() {
		if !diagnostic.ended && ctx.Err() != nil {
			diagnostic.end("cancelled", "client_cancelled", nil)
		}
	}()

	req, fault := decodeChat(w, r)
	if fault != nil {
		diagnostic.reject(w, fault)
		return
	}
	diagnostic.phase, diagnostic.stream = "validate", req.Stream
	model := req.Model
	if model == "" {
		model = s.opts.DefaultModel
	}
	if !s.supportsModel(model) {
		diagnostic.reject(w, newAPIError(http.StatusBadRequest, "unsupported_model", "The requested model is not supported."))
		return
	}
	diagnostic.model = "extension_model"
	if slices.Contains(defaultModels, model) {
		diagnostic.model = model
	}
	message := "收到对话请求，使用扩展提供的模型"
	if diagnostic.model != "extension_model" {
		message = "收到对话请求，使用模型 " + diagnostic.model
	}
	s.opts.Logger.Record(logs.Info, "gateway.chat_received", message, logs.Details{"request_id": diagnostic.requestID, "model": diagnostic.model, "stream": req.Stream})
	effort := req.ReasoningEffort
	if effort == "" {
		effort = s.opts.DefaultEffort
	}
	switch effort {
	case "none", "minimal":
		effort = "low"
	case "low", "medium", "high", "xhigh":
	default:
		diagnostic.reject(w, newAPIError(http.StatusBadRequest, "unsupported_reasoning_effort", "The requested reasoning_effort is not supported."))
		return
	}
	history, fault := req.history()
	if fault != nil {
		diagnostic.reject(w, fault)
		return
	}

	s.runChat(ctx, w, req, model, effort, history, &diagnostic)
}
