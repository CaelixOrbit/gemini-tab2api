package gateway

import (
	"context"
	"net/http"
	"time"

	"github.com/CaelixOrbit/gemini-tab2api/internal/logs"
)

type chatRun struct {
	targetURL string
	id        string
	prepared  chan string
	deltas    chan string
	done      chan struct{}
	discard   chan struct{}
	result    extensionMessage
	progress  *chatProgress
	capture   *failureCapture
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

func (s *Server) abortAndRelease(ext *extension, run *chatRun) {
	defer s.release(ext, run)
	if run.finished() || ext.ctx.Err() != nil {
		return
	}

	details := logs.Details{"request_id": run.id, "connection_id": ext.id}
	writeCtx, cancel := context.WithTimeout(ext.ctx, wsWriteTimeout)
	err := ext.write(writeCtx, map[string]string{"type": "gw:abort_request", "requestId": run.id})
	cancel()
	if err != nil {
		// An actual WebSocket write failure invalidates the connection.
		s.disconnect(ext)
		details["reason"] = "abort_write_failed"
		s.opts.Logger.Record(logs.Error, "gateway.chat_abort_failed", "未能向扩展发送取消请求", details)
		return
	}

	// The confirmation deadline belongs only to this request. It must not
	// cancel the shared socket or the other tabs' work.
	timer := time.NewTimer(abortGrace)
	defer timer.Stop()
	select {
	case <-run.done:
	case <-ext.ctx.Done():
	case <-timer.C:
	}
	if !run.finished() {
		message := "等待取消确认超时，已释放该请求的并发名额"
		details["reason"] = "abort_timeout"
		if ext.ctx.Err() != nil {
			message = "等待取消确认时扩展连接已断开"
			details["reason"] = "extension_disconnected"
		}
		s.opts.Logger.Record(logs.Warn, "gateway.chat_abort_failed", message, details)
		return
	}

	// A normal terminal frame can race the abort. It frees the slot but
	// cannot confirm that the extension stopped or recycled the page.
	if run.result.Type != "ext:request_cancelled" {
		return
	}
	message := "扩展已确认取消请求"
	switch run.result.Recycle {
	case "closed":
		details["recycle"] = "closed"
		message = "扩展已取消请求并关闭对应标签页"
	case "failed":
		details["recycle"] = "failed"
		s.opts.Logger.Record(logs.Warn, "gateway.chat_abort_failed", "扩展已确认取消，但未能关闭对应标签页", details)
		return
	}
	s.opts.Logger.Record(logs.Info, "gateway.chat_abort_settled", message, details)
}

// Called with a private copy of the diagnostic. Free the concurrency slot and
// conversation lock before potentially writing files.
func (s *Server) finishClientCancel(ext *extension, run *chatRun, d chatDiagnostic) {
	defer d.capture.release()
	s.abortAndRelease(ext, run)
	s.mu.Lock()
	blocked := s.active != ext || ext.access == "restricted" || ext.access == "login_required" || s.quota != nil
	s.mu.Unlock()
	if blocked || !run.progress.canCaptureCancellation() || (run.finished() && (run.result.Type != "ext:request_cancelled" || excludedStatus(run.result.HTTPStatus))) {
		d.capture = nil
	}
	d.end("cancelled", "client_cancelled", nil)
}
