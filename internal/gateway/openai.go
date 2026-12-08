package gateway

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/CaelixOrbit/gemini-tab2api/internal/storage"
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

func (s *Server) authenticate(route, method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || s.opts.APIKey == "" ||
			subtle.ConstantTimeCompare([]byte(token), []byte(s.opts.APIKey)) != 1 {
			s.opts.Logger.Printf("gateway event=http_rejected route=%s error_code=invalid_api_key status=401", route)
			newAPIError(http.StatusUnauthorized, "invalid_api_key", "A valid Bearer API key is required.").write(w)
			return
		}
		if r.Method != method {
			s.opts.Logger.Printf("gateway event=http_rejected route=%s error_code=method_not_allowed status=405", route)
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

type preparedPrompt struct {
	text         string
	tools        *toolProtocol
	toolTags     toolBlockTags
	attachments  []attachment
	logicalChars int
	toolRefresh  storage.ToolRefresh
}

type chatHistory struct {
	messagesXML  string
	messageCount int
	suffixOffset int
	newChars     int
	prefixHash   string
	digest       hash.Hash
	previousIDs  []string
	tools        *toolProtocol
	attachments  []attachment
}

func (req *chatRequest) history() (chatHistory, *apiError) {
	var messages []chatMessage
	if json.Unmarshal(req.Messages, &messages) != nil || len(messages) == 0 {
		return chatHistory{}, invalidMessages
	}
	lastAssistant := -1
	for i, msg := range messages {
		if msg.Role == "assistant" {
			lastAssistant = i
		}
	}
	history := chatHistory{messageCount: len(messages), digest: sha256.New()}
	encoder := json.NewEncoder(history.digest)
	hasToolResults := false
	var prompt strings.Builder
	prompt.WriteString("<messages>")
	for i, msg := range messages {
		switch msg.Role {
		case "system", "developer", "user", "assistant", "tool":
		default:
			return chatHistory{}, invalidMessages
		}
		if len(msg.ToolCalls) > 0 && msg.Role != "assistant" {
			return chatHistory{}, invalidMessages
		}
		if i > 0 {
			prompt.WriteByte('\n')
		}
		if lastAssistant >= 0 && i == lastAssistant+1 {
			history.suffixOffset = prompt.Len()
		}
		prompt.WriteString(`<message role="` + xmlAttribute(msg.Role) + `"`)
		if msg.Role == "tool" {
			if msg.ToolCallID == "" {
				return chatHistory{}, invalidMessages
			}
			hasToolResults = hasToolResults || i > lastAssistant
			prompt.WriteString(` call_id="` + xmlAttribute(msg.ToolCallID) + `"`)
		}
		prompt.WriteByte('>')
		toolOnly := len(msg.ToolCalls) > 0 && (len(msg.Content) == 0 || string(msg.Content) == "null")
		if !toolOnly {
			var latest *[]attachment
			if i > lastAssistant && msg.Role == "user" {
				latest = &history.attachments
			}
			var chars *int
			if lastAssistant >= 0 && i > lastAssistant {
				chars = &history.newChars
			}
			text, fault := msg.text(latest, chars)
			if fault != nil {
				return chatHistory{}, fault
			}
			prompt.WriteString(xmlCdata(text))
			if msg.Content[0] == '"' {
				msg.Content, _ = json.Marshal(text)
			}
		}
		if len(msg.ToolCalls) > 0 && !writeToolHistory(&prompt, msg.ToolCalls) {
			return chatHistory{}, invalidMessages
		}
		prompt.WriteString("</message>")
		if err := encoder.Encode(msg); err != nil {
			return chatHistory{}, invalidMessages
		}
		if i == lastAssistant && i+1 < len(messages) {
			history.prefixHash = hex.EncodeToString(history.digest.Sum(nil))
		}
	}
	prompt.WriteString("</messages>")
	history.messagesXML = prompt.String()
	if history.prefixHash != "" && hasToolResults {
		for _, call := range messages[lastAssistant].ToolCalls {
			history.previousIDs = append(history.previousIDs, call.ID)
		}
	}
	tools, fault := req.toolProtocol()
	if fault != nil {
		return chatHistory{}, fault
	}
	history.tools = tools
	return history, nil
}

func (h chatHistory) replyHash(reply chatOutput) (string, error) {
	content, _ := json.Marshal(reply.Content)
	message := chatMessage{Role: reply.Role, Content: content, ToolCalls: reply.ToolCalls}
	if err := json.NewEncoder(h.digest).Encode(message); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.digest.Sum(nil)), nil
}

func (h chatHistory) prompt(resume bool, requestID string, previous storage.ToolRefresh) (preparedPrompt, *apiError) {
	contextText := h.messagesXML
	if resume {
		contextText = "<messages>" + h.messagesXML[h.suffixOffset:]
		if len(h.previousIDs) > 0 {
			ids, _ := json.Marshal(h.previousIDs)
			contextText += "\n\nThe preceding reply's tool-call IDs in order are " + string(ids) + ". Match the new tool results by call_id."
		}
	}
	var functions, rules string
	var tags toolBlockTags
	var refresh storage.ToolRefresh
	if h.tools != nil {
		definitions, next, err := h.tools.promptDefinitions(previous, h.newChars)
		if err != nil {
			return preparedPrompt{}, invalidTools
		}
		refresh = next
		functions = "\n\n<functions>" + xmlCdata(string(definitions)) + "</functions>"
		tags = turnToolBlockTags(requestID)
		rules = "\n\n" + h.tools.instructions(tags)
	}
	contextText += functions
	ruleChars := utf8.RuneCountInString(rules)
	prepared := preparedPrompt{
		tools: h.tools, toolTags: tags, attachments: h.attachments, toolRefresh: refresh,
		logicalChars: utf8.RuneCountInString(contextText) + ruleChars,
	}
	if prepared.logicalChars <= maxInlinePromptChars {
		prepared.text = contextText + rules
		return prepared, nil
	}
	if len(h.attachments) >= maxAttachments {
		message := fmt.Sprintf("长文本转文件需要保留一个附件槽位，最多支持 %d 个用户附件。", maxAttachments-1)
		return preparedPrompt{}, newAPIError(http.StatusBadRequest, "invalid_attachment", message)
	}

	contents := []byte(contextText)
	hash := sha256.Sum256(contents)
	names := make(attachmentNames, len(h.attachments)+1)
	for _, item := range h.attachments {
		names[strings.ToLower(item.Filename)] = 2
	}
	filename := names.unique(fmt.Sprintf("gt2a_context_m%d_%x.txt", h.messageCount, hash[:3]))
	prepared.attachments = append(h.attachments, attachment{
		Filename: filename, MIMEType: "text/plain", Base64: base64.StdEncoding.EncodeToString(contents),
	})
	intro := fmt.Sprintf("The conversation history and available <functions> are provided in the attached file `%s`. Read it carefully and respond to the latest turn.", filename)
	if h.tools != nil && utf8.RuneCountInString(intro)+utf8.RuneCountInString(functions)+ruleChars <= maxInlinePromptChars {
		intro += functions
	}
	prepared.text = intro + rules
	return prepared, nil
}

func (msg chatMessage) text(attachments *[]attachment, chars *int) (string, *apiError) {
	if len(msg.Content) == 0 {
		return "", invalidMessages
	}
	switch msg.Content[0] {
	case '"':
		var text string
		if json.Unmarshal(msg.Content, &text) == nil {
			if chars != nil {
				*chars += utf8.RuneCountInString(text)
			}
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
				if chars != nil {
					*chars += utf8.RuneCountInString(*part.Text)
				}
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

	diagnostic.phase = "queue"
	queueStart := time.Now()
	ext, run, fault := s.acquire(ctx, diagnostic.requestID)
	diagnostic.queueTime = time.Since(queueStart)
	if fault != nil {
		if ctx.Err() == nil {
			diagnostic.reject(w, fault)
		}
		return
	}
	diagnostic.connectionID = ext.id
	abort := false
	defer func() {
		if abort {
			go s.abortAndRelease(ext, run)
		} else {
			s.release(ext, run)
		}
	}()
	diagnostic.phase = "extension_ready"
	select {
	case <-ext.ready:
	case <-ext.ctx.Done():
		diagnostic.reject(w, extensionDisconnected)
		return
	case <-ctx.Done():
		return
	}

	namespace := ""
	if req.PromptCacheKey != "" {
		namespace = "pc:" + req.PromptCacheKey
	}

	db, profileID := s.opts.DB, s.opts.ProfileID
	var checkpoint storage.Checkpoint
	targetURL := ""
	diagnostic.phase, diagnostic.route = "checkpoint_lookup", "no_prefix"
	if history.prefixHash != "" {
		diagnostic.route = "storage_unavailable"
	}
	if db != nil && history.prefixHash != "" {
		var err error
		checkpoint, err = db.FindCheckpoint(ctx, profileID, namespace, history.prefixHash)
		if err != nil {
			diagnostic.route = "lookup_failed"
			if ctx.Err() == nil {
				diagnostic.reject(w, checkpointError)
			}
			return
		}
		diagnostic.route = "checkpoint_miss"
		if geminiConversationURL.MatchString(checkpoint.URL) {
			if s.tryClaimURL(checkpoint.URL) {
				targetURL = checkpoint.URL
				claimedURL := checkpoint.URL
				defer s.releaseURL(claimedURL)
				diagnostic.route = "checkpoint_hit"
			} else {
				diagnostic.route = "checkpoint_busy_fork"
			}
		} else if checkpoint.URL != "" {
			diagnostic.route = "checkpoint_url_rejected"
		}
	}
	if ctx.Err() != nil {
		return
	}
	if fault := s.quotaError(); fault != nil {
		diagnostic.phase = "quota"
		diagnostic.reject(w, fault)
		return
	}
	abort = true
	diagnostic.phase = "prepare"
	prepareStart := time.Now()
	confirmedURL, fault := s.prepareChat(ctx, ext, run, targetURL)
	diagnostic.prepareTime = time.Since(prepareStart)
	if ctx.Err() != nil {
		return
	}
	if fault != nil {
		diagnostic.reject(w, fault)
		return
	}

	resume := targetURL != "" && confirmedURL == targetURL
	if resume {
		diagnostic.route = "resume"
	} else if targetURL != "" {
		diagnostic.route = "fallback_full"
	}
	var previous storage.ToolRefresh
	if resume && checkpoint.Model == model {
		previous = checkpoint.ToolRefresh
	}
	diagnostic.phase = "pack"
	prepared, fault := history.prompt(resume, run.id, previous)
	if fault != nil {
		diagnostic.reject(w, fault)
		return
	}
	payload, _ := json.Marshal(chatTask{
		Type: "gw:chat_request", RequestID: run.id, Model: model, ReasoningEffort: effort,
		Prompt: prepared.text, Attachments: prepared.attachments, ConversationURL: confirmedURL,
	})
	if len(payload) > maxChatBytes {
		diagnostic.reject(w, newAPIError(http.StatusRequestEntityTooLarge, "request_too_large", "The serialized chat request exceeds 64 MiB."))
		return
	}
	if ctx.Err() != nil {
		return
	}
	if run.finished() {
		diagnostic.phase = "prepare"
		diagnostic.reject(w, run.prepareFailure())
		return
	}
	if fault := s.quotaError(); fault != nil {
		diagnostic.phase = "quota"
		diagnostic.reject(w, fault)
		return
	}
	if resume {
		diagnostic.phase = "checkpoint_invalidate"
		if err := db.ForgetCheckpoint(ctx, profileID, confirmedURL); err != nil {
			if ctx.Err() == nil {
				diagnostic.reject(w, checkpointError)
			}
			return
		}
	}
	if ctx.Err() != nil {
		return
	}
	diagnostic.phase = "dispatch"
	dispatchStart := time.Now()
	writeCtx, cancel := context.WithTimeout(ext.ctx, wsWriteTimeout)
	err := ext.conn.Write(writeCtx, websocket.MessageText, payload)
	cancel()
	if err != nil {
		s.disconnect(ext)
		diagnostic.reject(w, extensionDisconnected.withDiagnostic("chat_write_failed"))
		return
	}
	s.opts.Logger.Printf("gateway event=chat_dispatched request_id=%s connection_id=%s route=%s history_messages=%d prompt_chars=%d attachments=%d dispatch_ms=%d",
		run.id, ext.id, diagnostic.route, history.messageCount, prepared.logicalChars, len(prepared.attachments), time.Since(dispatchStart).Milliseconds())

	reply := &chatReply{
		w: w, stream: req.Stream, includeUsage: req.StreamOptions.IncludeUsage,
		promptTokens: estimateTokens(prepared.logicalChars),
		response:     chatResponse{ID: "chatcmpl-" + run.id, Created: time.Now().Unix(), Model: model},
	}
	if resume {
		reply.resumeURL = confirmedURL
	}
	if db != nil {
		reply.saveCheckpoint = func(ctx context.Context, url string, message chatOutput) *apiError {
			refresh := prepared.toolRefresh
			if refresh.CompactTurns > 0 && message.Content != nil {
				refresh.Chars += utf8.RuneCountInString(*message.Content)
			}
			fullHash, err := history.replyHash(message)
			if err != nil {
				diagnostic.phase = "checkpoint_save"
				return checkpointError.withDiagnostic("history_hash_failed")
			}
			if db.SaveCheckpoint(ctx, profileID, namespace, fullHash, url, model, effort, refresh) != nil {
				diagnostic.phase = "checkpoint_save"
				return checkpointError
			}
			return nil
		}
	}
	if prepared.tools != nil {
		reply.parser = &toolCallParser{protocol: prepared.tools, tags: prepared.toolTags}
	}
	diagnostic.phase, diagnostic.reply = "reply", reply
	fault, abort = s.relayChat(ctx, ext, run, reply)
	if fault != nil {
		if !fault.external && (fault.Code == "invalid_tool_call" || fault.Code == "tool_call_required") {
			diagnostic.phase = "tool_parse"
		}
		diagnostic.end("error", "", fault)
		if ctx.Err() == nil {
			reply.fail(fault)
		}
	} else if reply.finishReason != "" {
		diagnostic.end("success", reply.finishReason, nil)
	} else if ctx.Err() == nil {
		diagnostic.phase = "client_write"
		diagnostic.end("error", "client_write_failed", nil)
	}
}
