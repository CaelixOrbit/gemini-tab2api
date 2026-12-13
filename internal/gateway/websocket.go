package gateway

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/CaelixOrbit/gemini-tab2api/internal/logs"
	"github.com/coder/websocket"
)

const (
	handshakeTimeout = 5 * time.Second
	wsWriteTimeout   = 5 * time.Second
	prepareTimeout   = 20 * time.Second
	pingInterval     = 20 * time.Second
	idleTimeout      = 60 * time.Second
	abortGrace       = 7 * time.Second
)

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

func (s *Server) serveWS(w http.ResponseWriter, r *http.Request) {
	reject := func(reason string) {
		s.opts.Logger.Record(logs.Warn, "gateway.extension_rejected", "浏览器扩展连接未通过验证", logs.Details{"reason": reason})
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
	case hello.InstanceID != s.opts.InstanceID:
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
			s.opts.Logger.Record(logs.Warn, "gateway.extension_disconnected", "浏览器扩展已断开连接", logs.Details{"connection_id": ext.id, "reason": disconnectReason})
		}
	}()

	capabilities := []string{"singleTabText"}
	if resumable {
		capabilities = append(capabilities, resumeCapability)
	}
	ack := map[string]any{
		"type": "gw:hello_ack", "connectionId": ext.id, "capabilities": capabilities,
		"limits": map[string]any{
			"maxConcurrency": ext.maxConcurrency, "maxQueued": ext.maxQueued, "minWarmTabs": s.opts.MinWarmTabs, "maxWarmTabs": s.opts.MaxWarmTabs,
			"idleTabTimeoutMs": s.opts.IdleTabTimeout.Milliseconds(),
			"maxChatBytes":     maxChatBytes, "maxReplyBytes": maxReplyBytes,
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
	message := "浏览器扩展已连接"
	if !first {
		message = "浏览器扩展已重新连接"
	}
	s.opts.Logger.Record(logs.Info, "gateway.extension_connected", message, logs.Details{"connection_id": ext.id, "reconnect": !first, "replaced": replaced, "resume": resumable})

	disconnectReason = s.readMessages(ext)
}

func (s *Server) readMessages(ext *extension) (disconnectReason string) {
	ctx, conn := ext.ctx, ext.conn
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
					s.opts.Logger.Record(logs.Warn, "gateway.extension_disconnected", "浏览器扩展长时间未响应，连接已断开", logs.Details{"connection_id": ext.id, "reason": "heartbeat_timeout"})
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
					s.opts.Logger.Record(logs.Warn, "gateway.extension_disconnected", "无法向扩展发送心跳，连接已断开", logs.Details{"connection_id": ext.id, "reason": "ping_write_failed"})
				}
				return
			}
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
