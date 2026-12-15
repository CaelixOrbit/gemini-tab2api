package gateway

import (
	"time"

	"github.com/CaelixOrbit/gemini-tab2api/internal/logs"
)

func (s *Server) updateQuotaLocked(quota *quotaStatus, ready bool) {
	if quota == nil || quota.Reached == nil {
		return
	}
	if *quota.Reached {
		if s.quota == nil {
			details := logs.Details{}
			if quota.ResetAt > 0 {
				details["reset_at"] = quota.ResetAt
			}
			s.opts.Logger.Record(logs.Warn, "gateway.quota_reached", "Gemini 使用额度已用尽，新请求将暂停受理", details)
		}
		s.quota = quota
	} else if ready && s.quota != nil {
		s.opts.Logger.Record(logs.Info, "gateway.quota_restored", "Gemini 使用额度已恢复", nil)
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
	if ext.access == "restricted" && msg.Access == "unknown" {
		s.mu.Unlock()
		return
	}
	previous := ext.access
	ext.access, ext.models = msg.Access, msg.AvailableModels
	if msg.Access == "restricted" {
		// Keep this connection alive for recovery. The extension stops the
		// corresponding page tasks; complete only unfinished gateway requests.
		for _, ready := range ext.queue {
			close(ready)
		}
		ext.queue = nil
		fault := accessError("restricted")
		for _, run := range ext.runs {
			if run.finished() {
				continue
			}
			run.progress.stop()
			run.result = extensionMessage{Type: "ext:stream_error", RequestID: run.id, Code: fault.Code, Message: fault.Message, HTTPStatus: fault.status}
			close(run.done)
		}
	}
	s.updateQuotaLocked(msg.Quota, msg.Access == "ready")
	s.mu.Unlock()
	if previous != msg.Access {
		level, message := logs.Info, "正在检测 Gemini 页面状态"
		switch msg.Access {
		case "login_required":
			level, message = logs.Warn, "请在受管浏览器中登录 Gemini"
		case "restricted":
			level, message = logs.Warn, "Gemini 账号受限，请在浏览器中查看详情"
		case "ready":
			message = "Gemini 页面已就绪"
		}
		s.opts.Logger.Record(level, "gateway.extension_access", message, logs.Details{"connection_id": ext.id, "from": previous, "to": msg.Access})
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
	case "ext:capture":
		if run := ext.runs[msg.RequestID]; run != nil && !run.finished() && s.captures[run.capture] {
			run.capture.appendLocked(msg)
		}
	case "ext:timing":
		if run := ext.runs[msg.RequestID]; run != nil && run.progress != nil && !run.finished() {
			run.progress.updateTiming(msg.Timing)
		}
	case "ext:network_stats":
		if run := ext.runs[msg.RequestID]; run != nil && run.progress != nil && !run.finished() {
			run.progress.updateNetwork(msg.Network)
		}
	case "ext:chat_progress":
		run := ext.runs[msg.RequestID]
		if run != nil && run.progress != nil && !run.finished() {
			run.progress.update(msg)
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
				run.progress.receivedDelta(len(msg.Delta))
				return run
			}
			return nil
		}
		run.progress.stop()
		s.updateQuotaLocked(msg.Quota, false)
		run.result = msg
		close(run.done)
	default:
		return nil
	}
	return nil
}
