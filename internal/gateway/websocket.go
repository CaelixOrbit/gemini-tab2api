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
	conn                *websocket.Conn
	ctx                 context.Context
	cancel              context.CancelFunc
	ready               chan struct{}
	resumeConversations bool

	access       string
	models       []string
	pendingNonce uint64
	lastPong     time.Time
	queue        []chan struct{}
	run          *chatRun
}

type chatRun struct {
	id       string
	prepared chan string
	deltas   chan string
	done     chan struct{}
	discard  chan struct{}
	result   extensionMessage
}

func (e *extension) beginLocked() *chatRun {
	e.run = &chatRun{
		id: uuidV4(), prepared: make(chan string, 1), deltas: make(chan string, 4), done: make(chan struct{}), discard: make(chan struct{}),
	}
	return e.run
}

func (e *extension) wakeNextLocked() {
	if e.run == nil && len(e.queue) != 0 {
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

type extensionMessage struct {
	Type            string   `json:"type"`
	Nonce           *uint64  `json:"nonce"`
	Access          string   `json:"access"`
	AvailableModels []string `json:"availableModels"`
	RequestID       string   `json:"requestId"`
	ConversationURL string   `json:"conversationUrl"`
	Channel         string   `json:"channel"`
	Delta           string   `json:"delta"`
	Code            string   `json:"code"`
	Message         string   `json:"message"`
	HTTPStatus      int      `json:"httpStatus"`
	RetryAfterSec   int      `json:"retryAfterSec"`
}

func (s *Server) serveWS(w http.ResponseWriter, r *http.Request) {
	origins := r.Header.Values("Origin")
	if s.opts.ExtensionOrigin == "" || len(origins) != 1 || origins[0] != s.opts.ExtensionOrigin {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{s.opts.ExtensionOrigin}})
	if err != nil {
		return
	}
	conn.SetReadLimit(maxReplyBytes)
	defer conn.CloseNow()

	ctx, stop := context.WithCancel(s.ctx)
	defer stop()
	helloCtx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	kind, data, err := conn.Read(helloCtx)
	if err != nil || kind != websocket.MessageText {
		return
	}
	var hello extensionHello
	if json.Unmarshal(data, &hello) != nil || hello.Type != "ext:hello" || hello.Protocol != 1 ||
		hello.Env != s.opts.Env || hello.InstanceID != s.opts.InstanceID || hello.ProfileID != s.opts.ProfileID ||
		s.opts.PairingKey == "" || subtle.ConstantTimeCompare([]byte(hello.PairingKey), []byte(s.opts.PairingKey)) != 1 {
		return
	}

	resumable := slices.Contains(hello.Capabilities, resumeCapability)
	ext := &extension{
		conn: conn, ctx: ctx, cancel: stop, ready: make(chan struct{}), resumeConversations: resumable,
		access: "unknown", lastPong: time.Now(),
	}
	s.mu.Lock()
	if helloCtx.Err() != nil {
		s.mu.Unlock()
		return
	}
	s.detachLocked(s.active)
	s.active = ext
	s.mu.Unlock()
	defer s.disconnect(ext)

	capabilities := []string{"singleTabText"}
	if resumable {
		capabilities = append(capabilities, resumeCapability)
	}
	ack := map[string]any{
		"type": "gw:hello_ack", "connectionId": uuidV4(), "capabilities": capabilities,
		"limits": map[string]any{
			"maxConcurrency": 1, "maxQueued": maxQueued, "maxWarmTabs": s.opts.MaxWarmTabs,
			"maxChatBytes": maxChatBytes, "maxReplyBytes": maxReplyBytes,
			"queueTimeoutMs": s.opts.QueueTimeout.Milliseconds(), "runTimeoutMs": s.opts.RunTimeout.Milliseconds(),
		},
	}
	if ext.write(helloCtx, ack) != nil {
		return
	}
	s.paired.Do(func() { s.opts.Logger.Print("Gemini extension paired.") })
	if ext.write(helloCtx, map[string]string{"type": "gw:get_status"}) != nil {
		return
	}
	cancel()
	close(ext.ready)
	go s.heartbeat(ext)

	for {
		kind, data, err := conn.Read(ctx)
		if err != nil || kind != websocket.MessageText {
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

func (s *Server) dispatch(ext *extension, msg extensionMessage) *chatRun {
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
	case "ext:status":
		switch msg.Access {
		case "unknown", "ready", "login_required", "restricted":
			ext.access, ext.models = msg.Access, msg.AvailableModels
		default:
			return nil
		}
	case "ext:chat_ready", "ext:stream_delta", "ext:stream_done", "ext:stream_error", "ext:request_cancelled":
		run := ext.run
		if run == nil || run.id != msg.RequestID || run.finished() {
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
	return newAPIError(http.StatusServiceUnavailable, "gemini_tab_unavailable", "The extension did not prepare the Gemini tab.")
}

func (s *Server) prepareChat(ctx context.Context, ext *extension, run *chatRun, target string) (string, *apiError) {
	writeCtx, cancel := context.WithTimeout(ext.ctx, wsWriteTimeout)
	err := ext.write(writeCtx, prepareTask{Type: "gw:prepare_chat", RequestID: run.id, ConversationURL: target})
	cancel()
	if err != nil {
		s.disconnect(ext)
		return "", extensionDisconnected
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
		return "", newAPIError(http.StatusServiceUnavailable, "gemini_tab_unavailable", "The extension did not confirm the requested Gemini page or a blank conversation.")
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
			if left <= 0 {
				s.detachLocked(ext)
			}
			s.mu.Unlock()
			if left <= 0 {
				_ = ext.conn.CloseNow()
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
				s.disconnect(ext)
				return
			}
		}
	}
}

func (s *Server) abortAndRelease(ext *extension, run *chatRun) {
	defer s.release(ext)
	close(run.discard)
	if run.finished() || ext.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(ext.ctx, abortGrace)
	defer cancel()
	if ext.write(ctx, map[string]string{"type": "gw:abort_request", "requestId": run.id}) != nil {
		s.disconnect(ext)
		return
	}
	select {
	case <-run.done:
	case <-ctx.Done():
		if !run.finished() {
			s.disconnect(ext)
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
