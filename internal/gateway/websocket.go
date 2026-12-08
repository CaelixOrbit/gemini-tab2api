package gateway

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"time"

	"github.com/coder/websocket"
)

const (
	handshakeTimeout = 5 * time.Second
	wsWriteTimeout   = 5 * time.Second
	prepareTimeout   = 20 * time.Second
	pingInterval     = 20 * time.Second
	idleTimeout      = 60 * time.Second
	abortGrace       = 5 * time.Second

	resumeCapability = "resumeConversations"
	geminiAppURL     = "https://gemini.google.com/app"
)

var geminiConversationURL = regexp.MustCompile(`^https://gemini\.google\.com/app/[A-Za-z0-9_-]+$`)

type extension struct {
	id                  string
	conn                *websocket.Conn
	ctx                 context.Context
	cancel              context.CancelFunc
	ready               chan struct{}
	resumeConversations bool
	maxConcurrency      int
	maxQueued           int

	access       string
	models       []string
	pendingNonce uint64
	lastPong     time.Time
	queue        []chan struct{}
	runs         map[string]*chatRun
}

type chatRun struct {
	id       string
	prepared chan string
	deltas   chan string
	done     chan struct{}
	discard  chan struct{}
	result   extensionMessage
}

func (e *extension) beginLocked(requestID string) *chatRun {
	run := &chatRun{
		id: requestID, prepared: make(chan string, 1), deltas: make(chan string, 16), done: make(chan struct{}), discard: make(chan struct{}),
	}
	e.runs[requestID] = run
	return run
}

func (e *extension) wakeNextLocked() {
	if len(e.runs) < e.maxConcurrency && len(e.queue) != 0 {
		select {
		case e.queue[0] <- struct{}{}:
		default:
		}
	}
}

func (r *chatRun) finished() bool {
	select {
	case <-r.done:
		return true
	default:
		return false
	}
}

type extensionHello struct {
	Type         string   `json:"type"`
	Protocol     int      `json:"protocol"`
	Env          string   `json:"env"`
	InstanceID   string   `json:"instanceId"`
	ProfileID    string   `json:"profileId"`
	PairingKey   string   `json:"pairingKey"`
	Capabilities []string `json:"capabilities"`
}

type prepareTask struct {
	Type            string `json:"type"`
	RequestID       string `json:"requestId"`
	ConversationURL string `json:"conversationUrl,omitempty"`
}

type chatTask struct {
	Type            string       `json:"type"`
	RequestID       string       `json:"requestId"`
	Model           string       `json:"model"`
	ReasoningEffort string       `json:"reasoningEffort"`
	Prompt          string       `json:"prompt"`
	Attachments     []attachment `json:"attachments,omitempty"`
	ConversationURL string       `json:"conversationUrl"`
}

type quotaStatus struct {
	Reached *bool `json:"reached"`
	ResetAt int64 `json:"resetAt"`
}

type extensionMessage struct {
	Type            string       `json:"type"`
	Nonce           *uint64      `json:"nonce"`
	Access          string       `json:"access"`
	Quota           *quotaStatus `json:"quota"`
	AvailableModels []string     `json:"availableModels"`
	RequestID       string       `json:"requestId"`
	ConversationURL string       `json:"conversationUrl"`
	Channel         string       `json:"channel"`
	Delta           string       `json:"delta"`
	Code            string       `json:"code"`
	Message         string       `json:"message"`
	HTTPStatus      int          `json:"httpStatus"`
	RetryAfterSec   int          `json:"retryAfterSec"`
}

func (s *Server) serveWS(w http.ResponseWriter, r *http.Request) {
	reject := func(reason string) {
		s.opts.Logger.Printf("gateway event=extension_rejected reason=%s", reason)
	}
	origins := r.Header.Values("Origin")
	if s.opts.ExtensionOrigin == "" || len(origins) != 1 || origins[0] != s.opts.ExtensionOrigin {
		reject("origin_not_allowed")
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{s.opts.ExtensionOrigin}})
	if err != nil {
		reject("upgrade_failed")
		return
	}
	conn.SetReadLimit(maxReplyBytes)
	defer conn.CloseNow()

	ctx, stop := context.WithCancel(s.ctx)
	defer stop()
	helloCtx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	kind, data, err := conn.Read(helloCtx)
	if err != nil {
		if helloCtx.Err() == context.DeadlineExceeded {
			reject("hello_timeout")
		} else if ctx.Err() == nil {
			reject("hello_read_failed")
		}
		return
	}
	if kind != websocket.MessageText {
		reject("hello_not_text")
		return
	}
	var hello extensionHello
	switch {
	case json.Unmarshal(data, &hello) != nil || hello.Type != "ext:hello":
		reject("invalid_hello")
		return
	case hello.Protocol != 1:
		reject("protocol_mismatch")
		return
	case hello.Env != s.opts.Env:
		reject("environment_mismatch")
		return
	case hello.InstanceID != s.opts.InstanceID || hello.ProfileID != s.opts.ProfileID:
		reject("identity_mismatch")
		return
	case s.opts.PairingKey == "" || subtle.ConstantTimeCompare([]byte(hello.PairingKey), []byte(s.opts.PairingKey)) != 1:
		reject("pairing_key_invalid")
		return
	}

	resumable := slices.Contains(hello.Capabilities, resumeCapability)
	ext := &extension{
		id: uuidV4(), conn: conn, ctx: ctx, cancel: stop, ready: make(chan struct{}), resumeConversations: resumable,
		maxConcurrency: s.opts.MaxConcurrency, maxQueued: s.opts.MaxQueued,
		access: "unknown", lastPong: time.Now(), runs: make(map[string]*chatRun),
	}
	s.mu.Lock()
	if helloCtx.Err() != nil {
		s.mu.Unlock()
		reject("hello_expired")
		return
	}
	replaced := s.active != nil
	s.detachLocked(s.active)
	s.active = ext
	s.mu.Unlock()
	disconnectReason := ""
	defer func() {
		s.disconnect(ext)
		if disconnectReason != "" {
			s.opts.Logger.Printf("gateway event=extension_disconnected connection_id=%s reason=%s", ext.id, disconnectReason)
		}
	}()

	capabilities := []string{"singleTabText"}
	if resumable {
		capabilities = append(capabilities, resumeCapability)
	}
	ack := map[string]any{
		"type": "gw:hello_ack", "connectionId": ext.id, "capabilities": capabilities,
		"limits": map[string]any{
			"maxConcurrency": ext.maxConcurrency, "maxQueued": ext.maxQueued, "maxWarmTabs": s.opts.MaxWarmTabs,
			"maxChatBytes": maxChatBytes, "maxReplyBytes": maxReplyBytes,
			"queueTimeoutMs": s.opts.QueueTimeout.Milliseconds(), "runTimeoutMs": s.opts.RunTimeout.Milliseconds(),
		},
	}
	if ext.write(helloCtx, ack) != nil {
		disconnectReason = "hello_ack_write_failed"
		return
	}
	if ext.write(helloCtx, map[string]string{"type": "gw:get_status"}) != nil {
		disconnectReason = "initial_status_write_failed"
		return
	}
	cancel()
	close(ext.ready)
	go s.heartbeat(ext)
	first := false
	s.paired.Do(func() { first = true })
	s.opts.Logger.Printf("gateway event=extension_connected connection_id=%s reconnect=%t replaced=%t resume=%t", ext.id, !first, replaced, resumable)

	for {
		kind, data, err := conn.Read(ctx)
		if err != nil {
			if ctx.Err() == nil {
				switch websocket.CloseStatus(err) {
				case websocket.StatusNormalClosure, websocket.StatusGoingAway:
					disconnectReason = "peer_closed"
				default:
					disconnectReason = "read_failed"
				}
			}
			return
		}
		if kind != websocket.MessageText {
			disconnectReason = "unexpected_frame_type"
			return
		}
		var msg extensionMessage
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		if run := s.dispatch(ext, msg); run != nil {
			select {
			case run.deltas <- msg.Delta:
			case <-run.discard:
			case <-ctx.Done():
				return
			}
		}
	}
}

func (e *extension) write(ctx context.Context, msg any) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return e.conn.Write(ctx, websocket.MessageText, data)
}

func (s *Server) updateQuotaLocked(quota *quotaStatus, ready bool) {
	if quota == nil || quota.Reached == nil {
		return
	}
	if *quota.Reached {
		s.quota = quota
	} else if ready {
		s.quota = nil
	}
}

func (s *Server) updateExtensionStatus(ext *extension, msg extensionMessage) {
	switch msg.Access {
	case "unknown", "ready", "login_required", "restricted":
	default:
		return
	}
	s.mu.Lock()
	if s.active != ext {
		s.mu.Unlock()
		return
	}
	previous := ext.access
	ext.access, ext.models = msg.Access, msg.AvailableModels
	s.updateQuotaLocked(msg.Quota, msg.Access == "ready")
	s.mu.Unlock()
	if previous != msg.Access {
		s.opts.Logger.Printf("gateway event=extension_access connection_id=%s from=%s to=%s", ext.id, previous, msg.Access)
	}
}

func (s *Server) dispatch(ext *extension, msg extensionMessage) *chatRun {
	if msg.Type == "ext:status" {
		s.updateExtensionStatus(ext, msg)
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active != ext {
		return nil
	}
	switch msg.Type {
	case "ext:pong":
		if ext.pendingNonce != 0 && msg.Nonce != nil && *msg.Nonce == ext.pendingNonce {
			ext.pendingNonce = 0
			ext.lastPong = time.Now()
		}
	case "ext:chat_ready", "ext:stream_delta", "ext:stream_done", "ext:stream_error", "ext:request_cancelled":
		run := ext.runs[msg.RequestID]
		if run == nil || run.finished() {
			return nil
		}
		if msg.Type == "ext:chat_ready" {
			select {
			case run.prepared <- msg.ConversationURL:
			default:
			}
			return nil
		}
		if msg.Type == "ext:stream_delta" {
			if msg.Channel != "text" && msg.Channel != "thinking" {
				return nil
			}
			if msg.Channel == "text" && msg.Delta != "" {
				return run
			}
			return nil
		}
		s.updateQuotaLocked(msg.Quota, false)
		run.result = msg
		close(run.done)
	default:
		return nil
	}
	return nil
}

func (r *chatRun) prepareFailure() *apiError {
	if r.result.Type == "ext:stream_error" {
		return r.result.apiError()
	}
	reason := "extension_ended_prepare"
	if r.result.Type == "ext:request_cancelled" {
		reason = "extension_cancelled"
	}
	return newAPIError(http.StatusServiceUnavailable, "gemini_tab_unavailable", "The extension did not prepare the Gemini tab.").withDiagnostic(reason)
}

func (s *Server) prepareChat(ctx context.Context, ext *extension, run *chatRun, target string) (string, *apiError) {
	writeCtx, cancel := context.WithTimeout(ext.ctx, wsWriteTimeout)
	err := ext.write(writeCtx, prepareTask{Type: "gw:prepare_chat", RequestID: run.id, ConversationURL: target})
	cancel()
	if err != nil {
		s.disconnect(ext)
		return "", extensionDisconnected.withDiagnostic("prepare_write_failed")
	}

	timer := time.NewTimer(prepareTimeout)
	defer timer.Stop()
	select {
	case url := <-run.prepared:
		if run.finished() {
			return "", run.prepareFailure()
		}
		if url == geminiAppURL || (target != "" && url == target) {
			return url, nil
		}
		return "", newAPIError(http.StatusServiceUnavailable, "gemini_tab_unavailable", "The extension did not confirm the requested Gemini page or a blank conversation.").withDiagnostic("target_not_confirmed")
	case <-run.done:
		return "", run.prepareFailure()
	case <-ctx.Done():
		return "", nil
	case <-ext.ctx.Done():
		return "", extensionDisconnected
	case <-timer.C:
		return "", newAPIError(http.StatusGatewayTimeout, "gemini_prepare_timeout", "Gemini did not confirm a page before the preparation deadline.")
	}
}

func (s *Server) heartbeat(ext *extension) {
	ticker := time.NewTicker(pingInterval)
	defer ticker.Stop()
	idle := time.NewTimer(idleTimeout)
	defer idle.Stop()
	var nonce uint64
	for {
		select {
		case <-ext.ctx.Done():
			return
		case <-idle.C:
			s.mu.Lock()
			left := idleTimeout - time.Since(ext.lastPong)
			expired := left <= 0 && s.active == ext
			if left <= 0 {
				s.detachLocked(ext)
			}
			s.mu.Unlock()
			if left <= 0 {
				_ = ext.conn.CloseNow()
				if expired {
					s.opts.Logger.Printf("gateway event=extension_disconnected connection_id=%s reason=heartbeat_timeout", ext.id)
				}
				return
			}
			idle.Reset(left)
		case <-ticker.C:
			nonce++
			s.mu.Lock()
			ext.pendingNonce = nonce
			s.mu.Unlock()
			ctx, cancel := context.WithTimeout(ext.ctx, wsWriteTimeout)
			err := ext.write(ctx, map[string]any{"type": "gw:ping", "nonce": nonce})
			cancel()
			if err != nil {
				alreadyDisconnected := ext.ctx.Err() != nil
				s.disconnect(ext)
				if !alreadyDisconnected {
					s.opts.Logger.Printf("gateway event=extension_disconnected connection_id=%s reason=ping_write_failed", ext.id)
				}
				return
			}
		}
	}
}

func (s *Server) abortAndRelease(ext *extension, run *chatRun) {
	defer s.release(ext, run)
	close(run.discard)
	if run.finished() || ext.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ext.ctx, abortGrace)
	defer cancel()
	if ext.write(ctx, map[string]string{"type": "gw:abort_request", "requestId": run.id}) != nil {
		s.disconnect(ext)
		s.opts.Logger.Printf("gateway event=chat_abort_failed request_id=%s connection_id=%s reason=abort_write_failed", run.id, ext.id)
		return
	}
	select {
	case <-run.done:
		s.opts.Logger.Printf("gateway event=chat_abort_settled request_id=%s connection_id=%s", run.id, ext.id)
	case <-ctx.Done():
		if !run.finished() {
			reason := "extension_disconnected"
			if ctx.Err() == context.DeadlineExceeded {
				reason = "abort_timeout"
			}
			s.disconnect(ext)
			s.opts.Logger.Printf("gateway event=chat_abort_failed request_id=%s connection_id=%s reason=%s", run.id, ext.id, reason)
		}
	}
}

func uuidV4() string {
	var id [16]byte
	_, _ = rand.Read(id[:])
	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}
