package gateway

import "time"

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
