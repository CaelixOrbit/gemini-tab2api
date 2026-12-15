package gateway

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/CaelixOrbit/gemini-tab2api/internal/logs"
	"github.com/CaelixOrbit/gemini-tab2api/internal/storage"
)

const (
	maxQueued     = 6
	maxChatBytes  = 64 << 20
	maxReplyBytes = 64 << 20
)

type Options struct {
	DB              *storage.DB
	Env             string
	InstanceID      string
	PairingKey      string
	ExtensionOrigin string
	ListenHost      string
	Port            int
	APIKey          string
	DefaultModel    string
	DefaultEffort   string
	QueueTimeout    time.Duration
	RunTimeout      time.Duration
	MaxConcurrency  int
	MaxQueued       int
	MinWarmTabs     int
	MaxWarmTabs     int
	IdleTabTimeout  time.Duration
	Logger          *logs.Store
	CaptureDir      string
	CaptureFailures bool
}

type Server struct {
	opts   Options
	http   *http.Server
	ctx    context.Context
	stop   context.CancelFunc
	paired sync.Once

	mu            sync.Mutex
	addr          net.Addr
	active        *extension
	quota         *quotaStatus
	inFlightURLs  map[string]bool
	captures      map[*failureCapture]bool
	captureBytes  int
	captureWrites sync.RWMutex
}

func New(opts Options) *Server {
	if opts.Env == "" {
		opts.Env = "prod"
	}
	if opts.ListenHost == "" || strings.EqualFold(opts.ListenHost, "localhost") {
		opts.ListenHost = "127.0.0.1"
	}
	if opts.Port == 0 {
		opts.Port = 18765
		if opts.Env == "dev" {
			opts.Port = 28765
		}
	}
	if opts.DefaultModel == "" {
		opts.DefaultModel = "gemini-4-neon"
	}
	if opts.DefaultEffort == "" {
		opts.DefaultEffort = "high"
	}
	if opts.QueueTimeout <= 0 {
		opts.QueueTimeout = 30 * time.Second
	}
	if opts.RunTimeout <= 0 {
		opts.RunTimeout = 330 * time.Second
	}
	if opts.MaxConcurrency <= 0 {
		opts.MaxConcurrency = 6
	}
	if opts.MaxQueued <= 0 {
		opts.MaxQueued = maxQueued
	}
	if opts.MaxWarmTabs <= 0 {
		opts.MaxWarmTabs = 8
	}
	opts.MinWarmTabs = min(max(0, opts.MinWarmTabs), opts.MaxWarmTabs)
	if opts.IdleTabTimeout <= 0 {
		opts.IdleTabTimeout = 5 * time.Minute
	}
	ctx, stop := context.WithCancel(context.Background())
	s := &Server{opts: opts, ctx: ctx, stop: stop, inFlightURLs: make(map[string]bool)}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /ws", s.serveWS)
	mux.HandleFunc("/v1/models", s.authenticate("/v1/models", http.MethodGet, s.models))
	mux.HandleFunc("/v1/chat/completions", s.authenticate("/v1/chat/completions", http.MethodPost, s.chatCompletions))
	s.http = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, ErrorLog: log.New(io.Discard, "", 0)}
	return s
}

func (s *Server) Start() (net.Addr, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return nil, http.ErrServerClosed
	}
	if s.addr != nil {
		return s.addr, nil
	}
	if !net.ParseIP(s.opts.ListenHost).IsLoopback() {
		return nil, errors.New("gateway must listen on a loopback address")
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(s.opts.ListenHost, strconv.Itoa(s.opts.Port)))
	if err != nil {
		return nil, err
	}
	s.addr = ln.Addr()
	port := s.addr.(*net.TCPAddr).Port
	s.opts.Logger.Record(logs.Info, "gateway.started", fmt.Sprintf("本地网关已启动，正在监听端口 %d", port), logs.Details{"env": s.opts.Env, "browser": "chromium", "port": port})
	go func() {
		if err := s.http.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.opts.Logger.Record(logs.Error, "gateway.http_serve_failed", "网关已停止接收请求，请重启应用", nil)
		}
	}()
	return s.addr, nil
}

func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	ext := s.active
	s.detachLocked(ext)
	s.stop()
	s.mu.Unlock()
	if ext != nil {
		_ = ext.conn.CloseNow()
	}
	if err := s.http.Shutdown(ctx); err != nil {
		_ = s.http.Close()
		return err
	}
	return nil
}

func (s *Server) NotifyBrowserStopped() {
	s.mu.Lock()
	ext := s.active
	s.detachLocked(ext)
	s.mu.Unlock()
	if ext != nil {
		_ = ext.conn.CloseNow()
	}
}

// ExtensionStatus reports the handshake and tab state from the same connection.
func (s *Server) ExtensionStatus() (connected, resumable bool, access string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active == nil {
		return false, false, "unknown"
	}
	return true, s.active.resumeConversations, s.active.access
}

func (s *Server) detachLocked(ext *extension) {
	if ext != nil && s.active == ext {
		s.active = nil
		ext.cancel()
	}
}

func (s *Server) disconnect(ext *extension) {
	s.mu.Lock()
	s.detachLocked(ext)
	s.mu.Unlock()
}

func (s *Server) quotaErrorLocked() *apiError {
	if s.quota == nil {
		return nil
	}
	fault := newAPIError(http.StatusTooManyRequests, "rate_limit_exceeded", "The managed Gemini profile has reached its usage limit.").withDiagnostic("gemini_quota_reached")
	fault.retryAfter = 60
	if remaining := time.Until(time.UnixMilli(s.quota.ResetAt)); remaining > 0 && remaining <= 48*time.Hour {
		fault.retryAfter = int((remaining + time.Second - 1) / time.Second)
	}
	return fault
}

func (s *Server) quotaError() *apiError {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.quotaErrorLocked()
}

func (s *Server) acquire(ctx context.Context, requestID string) (*extension, *chatRun, *apiError) {
	s.mu.Lock()
	if s.active != nil && s.active.access == "restricted" {
		s.mu.Unlock()
		return nil, nil, accessError("restricted")
	}
	if fault := s.quotaErrorLocked(); fault != nil {
		s.mu.Unlock()
		return nil, nil, fault
	}
	ext := s.active
	if ext == nil {
		s.mu.Unlock()
		return nil, nil, newAPIError(http.StatusServiceUnavailable, "extension_unavailable", "The Gemini extension is not connected.")
	}
	if !ext.resumeConversations {
		s.mu.Unlock()
		return nil, nil, newAPIError(http.StatusServiceUnavailable, "extension_upgrade_required", "Reload the Gemini extension and refresh the managed Gemini tab to enable conversation routing.")
	}
	if fault := accessError(ext.access); fault != nil {
		s.mu.Unlock()
		return nil, nil, fault
	}
	if len(ext.runs) < ext.maxConcurrency && len(ext.queue) == 0 {
		run := ext.beginLocked(requestID)
		s.mu.Unlock()
		return ext, run, nil
	}
	if len(ext.queue) >= ext.maxQueued {
		s.mu.Unlock()
		return nil, nil, bridgeBusy.withDiagnostic("queue_full")
	}
	ready := make(chan struct{}, 1)
	ext.queue = append(ext.queue, ready)
	depth := len(ext.queue)
	s.mu.Unlock()

	wait, cancel := context.WithTimeout(ctx, s.opts.QueueTimeout)
	defer cancel()
	s.opts.Logger.Record(logs.Info, "gateway.chat_queued", fmt.Sprintf("请求已排队，当前排在第 %d 位", depth), logs.Details{"request_id": requestID, "queue_depth": depth})
	select {
	case <-ready:
	case <-wait.Done():
	case <-ext.ctx.Done():
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.Index(ext.queue, ready)
	if i < 0 {
		// The restriction handler drained this queue. Even a rapid recovery
		// must not dispatch a request that was waiting at that time.
		return nil, nil, accessError("restricted")
	}
	ext.queue = slices.Delete(ext.queue, i, i+1)
	if s.active != ext {
		return nil, nil, extensionDisconnected
	}
	if fault := s.quotaErrorLocked(); fault != nil {
		ext.wakeNextLocked()
		return nil, nil, fault
	}
	if wait.Err() != nil {
		ext.wakeNextLocked()
		return nil, nil, bridgeBusy.withDiagnostic("queue_timeout")
	}
	if fault := accessError(ext.access); fault != nil {
		ext.wakeNextLocked()
		return nil, nil, fault
	}
	if len(ext.runs) >= ext.maxConcurrency {
		ext.wakeNextLocked()
		return nil, nil, bridgeBusy.withDiagnostic("queue_full")
	}
	return ext, ext.beginLocked(requestID), nil
}

func (s *Server) release(ext *extension, run *chatRun) {
	s.mu.Lock()
	delete(ext.runs, run.id)
	delete(s.inFlightURLs, run.targetURL)
	ext.wakeNextLocked()
	s.mu.Unlock()
}

func (s *Server) tryClaimURL(url string) bool {
	if url == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inFlightURLs[url] {
		return false
	}
	s.inFlightURLs[url] = true
	return true
}
