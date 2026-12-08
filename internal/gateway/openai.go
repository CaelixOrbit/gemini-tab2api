package gateway

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

const (
	maxRequestBytes      = 64 << 20
	maxInlinePromptChars = 128_000
)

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
	invalidMessages       = newAPIError(http.StatusBadRequest, "invalid_messages", "Provide a non-empty messages list with valid roles and content.")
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
	Model             string          `json:"model"`
	ReasoningEffort   string          `json:"reasoning_effort"`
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
	ToolCalls  []toolCall      `json:"tool_calls"`
	ToolCallID string          `json:"tool_call_id"`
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

type preparedPrompt struct {
	text         string
	tools        *toolProtocol
	attachments  []attachment
	logicalChars int
}

func (req *chatRequest) prompt() (preparedPrompt, *apiError) {
	var messages []chatMessage
	if json.Unmarshal(req.Messages, &messages) != nil || len(messages) == 0 {
		return preparedPrompt{}, invalidMessages
	}
	lastAssistant, userTurns := -1, 0
	for i, msg := range messages {
		if msg.Role == "assistant" {
			lastAssistant = i
		} else if msg.Role == "user" {
			userTurns++
		}
	}
	var attachments []attachment
	var prompt strings.Builder
	prompt.WriteString("<messages>")
	for i, msg := range messages {
		switch msg.Role {
		case "system", "developer", "user", "assistant", "tool":
		default:
			return preparedPrompt{}, invalidMessages
		}
		if len(msg.ToolCalls) > 0 && msg.Role != "assistant" {
			return preparedPrompt{}, invalidMessages
		}
		if i > 0 {
			prompt.WriteByte('\n')
		}
		prompt.WriteString(`<message role="` + xmlAttribute(msg.Role) + `"`)
		if msg.Role == "tool" {
			if msg.ToolCallID == "" {
				return preparedPrompt{}, invalidMessages
			}
			prompt.WriteString(` call_id="` + xmlAttribute(msg.ToolCallID) + `"`)
		}
		prompt.WriteByte('>')
		toolOnly := len(msg.ToolCalls) > 0 && (len(msg.Content) == 0 || string(msg.Content) == "null")
		if !toolOnly {
			var latest *[]attachment
			if i > lastAssistant && msg.Role == "user" {
				latest = &attachments
			}
			text, fault := msg.text(latest)
			if fault != nil {
				return preparedPrompt{}, fault
			}
			prompt.WriteString(xmlCdata(text))
		}
		if len(msg.ToolCalls) > 0 && !writeToolHistory(&prompt, msg.ToolCalls) {
			return preparedPrompt{}, invalidMessages
		}
		prompt.WriteString("</message>")
	}
	prompt.WriteString("</messages>")

	tools, fault := req.toolProtocol()
	if fault != nil {
		return preparedPrompt{}, fault
	}
	var functions, rules string
	if tools != nil {
		definitions, err := json.Marshal(tools.functions)
		if err != nil {
			return preparedPrompt{}, invalidTools
		}
		functions = "\n\n<functions>" + xmlCdata(string(definitions)) + "</functions>"
		rules = "\n\n" + tools.instructions()
	}
	prompt.WriteString(functions)
	contextText := prompt.String()
	ruleChars := utf8.RuneCountInString(rules)
	prepared := preparedPrompt{
		tools: tools, attachments: attachments,
		logicalChars: utf8.RuneCountInString(contextText) + ruleChars,
	}
	if prepared.logicalChars <= maxInlinePromptChars {
		prepared.text = contextText + rules
		return prepared, nil
	}
	if len(attachments) >= maxAttachments {
		message := fmt.Sprintf("长文本转文件需要保留一个附件槽位，最多支持 %d 个用户附件。", maxAttachments-1)
		return preparedPrompt{}, newAPIError(http.StatusBadRequest, "invalid_attachment", message)
	}

	contents := []byte(contextText)
	hash := sha256.Sum256(contents)
	names := make(attachmentNames, len(attachments)+1)
	for _, item := range attachments {
		names[strings.ToLower(item.Filename)] = 2
	}
	filename := names.unique(fmt.Sprintf("gt2a_context_t%02d_%x.txt", userTurns, hash[:3]))
	prepared.attachments = append(attachments, attachment{
		Filename: filename, MIMEType: "text/plain", Base64: base64.StdEncoding.EncodeToString(contents),
	})
	intro := fmt.Sprintf("The conversation history and available <functions> are provided in the attached file `%s`. Read it carefully and respond to the latest turn.", filename)
	if tools != nil && utf8.RuneCountInString(intro)+utf8.RuneCountInString(functions)+ruleChars <= maxInlinePromptChars {
		intro += functions
	}
	prepared.text = intro + rules
	return prepared, nil
}

func (msg chatMessage) text(attachments *[]attachment) (string, *apiError) {
	if len(msg.Content) == 0 {
		return "", invalidMessages
	}
	switch msg.Content[0] {
	case '"':
		var text string
		if json.Unmarshal(msg.Content, &text) == nil {
			return text, nil
		}
	case '[':
		var parts []contentPart
		if json.Unmarshal(msg.Content, &parts) != nil {
			return "", invalidMessages
		}
		text := make([]string, 0, len(parts))
		var placeholders []string
		names := make(attachmentNames)
		if attachments != nil {
			for _, item := range *attachments {
				names[strings.ToLower(item.Filename)] = 2
			}
		}
		for _, part := range parts {
			switch part.Type {
			case "text":
				if part.Text == nil {
					return "", invalidMessages
				}
				text = append(text, *part.Text)
			case "image_url", "file", "input_file":
				if attachments != nil && len(*attachments) >= maxAttachments {
					return "", tooManyAttachments
				}
				item, fault := part.attachment(attachments != nil)
				if fault != nil {
					return "", fault
				}
				item.Filename = names.unique(item.Filename)
				if attachments == nil {
					placeholders = append(placeholders, "[attachment: "+item.Filename+"]")
				} else {
					*attachments = append(*attachments, item)
				}
			default:
				return "", newAPIError(http.StatusBadRequest, "invalid_attachment", "Only text, image_url, file and input_file content parts are supported.")
			}
		}
		return strings.Join(append(text, placeholders...), "\n"), nil
	}
	return "", invalidMessages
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
	prepared, fault := req.prompt()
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

	payload, _ := json.Marshal(chatTask{
		Type: "gw:chat_request", RequestID: run.id, Model: model, ReasoningEffort: effort,
		Prompt: prepared.text, Attachments: prepared.attachments,
	})
	if len(payload) > maxChatBytes {
		newAPIError(http.StatusRequestEntityTooLarge, "request_too_large", "The serialized chat request exceeds 64 MiB.").write(w)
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
		promptTokens: estimateTokens(prepared.logicalChars),
		response:     chatResponse{ID: "chatcmpl-" + run.id, Created: time.Now().Unix(), Model: model},
	}
	if prepared.tools != nil {
		reply.parser = &toolCallParser{protocol: prepared.tools}
	}
	fault, abort = s.relayChat(r.Context(), ext, run, reply)
	if abort {
		go s.abortAndRelease(ext, run)
	}
	if fault != nil {
		reply.fail(fault)
	}
}
