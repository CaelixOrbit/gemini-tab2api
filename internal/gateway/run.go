package gateway

import (
	"context"
	"net/http"
	"time"
)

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
