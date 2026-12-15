package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/CaelixOrbit/gemini-tab2api/internal/logs"
)

const (
	maxCaptureStreams = 16
	maxRawBytes       = 32 << 20
	maxTextBytes      = 8 << 20
	maxCaptureBytes   = 128 << 20
	captureBlock      = 64 << 10
)

type capturedStream struct {
	ID        uint64 `json:"id"`
	Transport string `json:"transport"`
	RawBytes  int    `json:"raw_bytes"`
	TextBytes int    `json:"text_bytes"`
	Truncated bool   `json:"truncated"`

	raw, text captureBody
}

type captureBody struct {
	blocks [][]byte
	full   bool
}

type failureCapture struct {
	server                         *Server
	ctx                            context.Context
	streams                        map[uint64]*capturedStream
	allocated, rawBytes, textBytes int
	truncated                      bool
}

// The write gate allows an in-progress save to finish before this call returns.
// Disabled captures are discarded, even if the user re-enables saving later.
func (s *Server) SetCaptureFailures(enabled bool) {
	s.captureWrites.Lock()
	defer s.captureWrites.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.opts.CaptureFailures = enabled
	if !enabled {
		for c := range s.captures {
			c.releaseLocked()
		}
	}
}

func (s *Server) newCapture(ctx context.Context) *failureCapture {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.opts.CaptureFailures || s.opts.CaptureDir == "" {
		return nil
	}
	if s.captures == nil {
		s.captures = make(map[*failureCapture]bool)
	}
	c := &failureCapture{server: s, ctx: ctx, streams: make(map[uint64]*capturedStream)}
	s.captures[c] = true
	return c
}

func (c *failureCapture) release() {
	c.server.mu.Lock()
	defer c.server.mu.Unlock()
	c.releaseLocked()
}

func (c *failureCapture) releaseLocked() {
	delete(c.server.captures, c)
	c.server.captureBytes -= c.allocated
	c.allocated = 0
	c.streams = nil
}

// Called by the authenticated WebSocket reader with the server mutex held.
// Budget actual allocated blocks so a flood of tiny frames stays bounded too.
func (c *failureCapture) appendLocked(m extensionMessage) {
	if m.StreamID == 0 || (m.Transport != "xhr" && m.Transport != "fetch") || (m.Kind != "raw" && m.Kind != "text" && m.Kind != "truncated") {
		return
	}
	stream := c.streams[m.StreamID]
	if stream == nil {
		if len(c.streams) >= maxCaptureStreams {
			c.truncated = true
			return
		}
		stream = &capturedStream{ID: m.StreamID, Transport: m.Transport}
		c.streams[m.StreamID] = stream
	}
	if stream.Transport != m.Transport || m.Kind == "truncated" {
		c.truncated, stream.Truncated = true, true
		return
	}
	switch m.Kind {
	case "raw":
		stream.RawBytes += c.appendBody(stream, &stream.raw, m.Data, &c.rawBytes, maxRawBytes)
	case "text":
		stream.TextBytes += c.appendBody(stream, &stream.text, m.Data, &c.textBytes, maxTextBytes)
	}
}

func (c *failureCapture) appendBody(stream *capturedStream, body *captureBody, data string, used *int, limit int) int {
	// Store a contiguous prefix only. Never close a gap if another request
	// releases memory after this stream hit the global budget.
	if body.full {
		return 0
	}
	blocks := body.blocks
	free := maxCaptureBytes - c.server.captureBytes
	if n := len(blocks); n > 0 {
		free += captureBlock - len(blocks[n-1])
	}
	// A 64 Ki UTF-16 fragment needs at most 192 KiB in UTF-8.
	available := min(limit-*used, free, 3*captureBlock)
	if available < len(data) {
		for available > 0 && !utf8.RuneStart(data[available]) {
			available--
		}
		data = data[:available]
		body.full = true
		c.truncated, stream.Truncated = true, true
	}
	size := len(data)
	*used += size
	for len(data) > 0 {
		n := len(blocks)
		if n == 0 || len(blocks[n-1]) == captureBlock {
			blocks = append(blocks, make([]byte, 0, captureBlock))
			c.allocated += captureBlock
			c.server.captureBytes += captureBlock
			n++
		}
		last := &blocks[n-1]
		take := min(len(data), captureBlock-len(*last))
		*last = append(*last, data[:take]...)
		data = data[take:]
	}
	body.blocks = blocks
	return size
}

func captureFailure(code string, status int) bool {
	if excludedStatus(status) {
		return false
	}
	switch code {
	case "gemini_reply_unavailable", "gemini_reply_timeout", "gemini_rpc_error",
		"gemini_network_reply_inconsistent", "invalid_tool_call", "tool_call_required",
		"gemini_submit_unconfirmed", "gemini_ui_unavailable", "gemini_tab_unavailable",
		"gemini_attachment_input_failed", "gemini_attachment_ui_unavailable",
		"gemini_attachment_unconfirmed", "gemini_attachment_upload_failed", "extension_disconnected":
		return true
	}
	return false
}

func excludedStatus(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusForbidden || status == http.StatusTooManyRequests
}

func (c *failureCapture) persist(start time.Time, details logs.Details, events []timingEvent) {
	s := c.server
	s.captureWrites.RLock()
	defer s.captureWrites.RUnlock()
	// Detach before doing any disk I/O. The deferred release still accounts
	// for these blocks until the save has finished.
	s.mu.Lock()
	active := s.captures[c]
	delete(s.captures, c)
	s.mu.Unlock()
	if !active || s.ctx.Err() != nil {
		return
	}
	network, _ := details["network"].(networkDetails)
	ctx := c.ctx
	if details["outcome"] == "cancelled" {
		// Never retain a routine cancellation, including replies that were
		// decoded but discarded or buffered before any client-visible delta.
		if c.rawBytes == 0 || c.textBytes != 0 {
			return
		}
		ctx = s.ctx
	}
	if ctx.Err() != nil {
		return
	}
	if network.networkStats != nil {
		for _, end := range network.Ends {
			if end.Status != nil && excludedStatus(int(*end.Status)) {
				return
			}
		}
	}

	name, err := c.save(ctx, start, details, events)
	if err != nil {
		if ctx.Err() == nil {
			details["capture_error"] = "异常响应保存失败，请检查磁盘空间和目录权限"
		}
		return
	}
	details["capture_dir"] = name
	details["capture_truncated"] = c.truncated
}

func (c *failureCapture) save(ctx context.Context, start time.Time, details logs.Details, events []timingEvent) (string, error) {
	base := c.server.opts.CaptureDir
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	if info, err := os.Lstat(base); err != nil || !info.IsDir() {
		return "", errors.New("invalid capture directory")
	}
	prefix := fmt.Sprintf("%s-%.8s-", start.Format("20060102-150405"), details["request_id"])
	dir, err := os.MkdirTemp(base, prefix)
	if err != nil {
		return "", err
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(dir)
		}
	}()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for id, stream := range c.streams {
		name := fmt.Sprintf("stream-%d", id)
		if err := writeBody(root, name+".raw", stream.raw.blocks); err != nil {
			return "", err
		}
		if err := writeBody(root, name+".txt", stream.text.blocks); err != nil {
			return "", err
		}
	}
	metadata, err := json.MarshalIndent(logs.Details{
		"started_at": start, "ended_at": time.Now(), "details": details,
		"streams": c.streams, "truncated": c.truncated, "timing_events": events,
	}, "", "  ")
	if err != nil {
		return "", err
	}
	if err := writeBody(root, "metadata.json", [][]byte{metadata}); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	complete = true
	return filepath.Base(dir), nil
}

func writeBody(root *os.Root, name string, blocks [][]byte) error {
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	for _, block := range blocks {
		if _, err = f.Write(block); err != nil {
			break
		}
	}
	return errors.Join(err, f.Close())
}
