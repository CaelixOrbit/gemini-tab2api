package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/CaelixOrbit/gemini-tab2api/internal/logs"
	"github.com/coder/websocket"
)

func (s *Server) runChat(ctx context.Context, w http.ResponseWriter, req *chatRequest, model, effort string, history chatHistory, diagnostic *chatDiagnostic) {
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
	var capture *failureCapture
	defer func() {
		if abort {
			close(run.discard)
		}
		// A cancelled client must return immediately, but the extension can still
		// report final counters while stopping this tab. Transfer ownership of
		// both the buffers and the single chat_end event to the cancellation task.
		if diagnostic.capture != nil && !diagnostic.ended && ctx.Err() == context.Canceled {
			diagnostic.ended = true
			go s.finishClientCancel(ext, run, *diagnostic)
			return
		}
		diagnostic.progress.stop()
		if capture != nil {
			capture.release()
		}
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

	route, fault := s.lookupConversation(ctx, req.PromptCacheKey, history.prefixHash, diagnostic)
	if fault != nil {
		if ctx.Err() == nil {
			diagnostic.reject(w, fault)
		}
		return
	}
	run.targetURL = route.targetURL
	if run.finished() {
		diagnostic.reject(w, run.prepareFailure())
		return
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
	confirmedURL, fault := s.prepareChat(ctx, ext, run, route.targetURL)
	diagnostic.prepareTime = time.Since(prepareStart)
	if ctx.Err() != nil {
		return
	}
	if fault != nil {
		diagnostic.reject(w, fault)
		return
	}

	resume, previous, existingTagID := route.confirm(confirmedURL, model, diagnostic)
	diagnostic.phase = "pack"
	prepared, fault := history.prompt(resume, run.id, previous, existingTagID)
	if fault != nil {
		diagnostic.reject(w, fault)
		return
	}
	capture = s.newCapture(ctx)
	payload, _ := json.Marshal(chatTask{
		CaptureFailures: capture != nil,
		Type:            "gw:chat_request", RequestID: run.id, Model: model, ReasoningEffort: effort, Stream: req.Stream,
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
		if err := route.db.ForgetCheckpoint(ctx, confirmedURL); err != nil {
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
	// The extension may report progress before the WebSocket write returns.
	progress := &chatProgress{dispatched: dispatchStart}
	s.mu.Lock()
	if run.finished() {
		s.mu.Unlock()
		diagnostic.reject(w, run.prepareFailure())
		return
	}
	run.progress = progress
	run.capture = capture
	s.mu.Unlock()
	diagnostic.progress = progress
	writeCtx, cancel := context.WithTimeout(ext.ctx, wsWriteTimeout)
	err := ext.conn.Write(writeCtx, websocket.MessageText, payload)
	cancel()
	if err != nil {
		s.disconnect(ext)
		diagnostic.reject(w, extensionDisconnected.withDiagnostic("chat_write_failed"))
		return
	}
	diagnostic.capture = capture
	s.opts.Logger.Record(logs.Info, "gateway.chat_dispatched", "请求已发送给浏览器扩展", logs.Details{
		"request_id": run.id, "connection_id": ext.id, "route": diagnostic.route, "history_messages": history.messageCount,
		"prompt_chars": prepared.logicalChars, "attachments": len(prepared.attachments), "dispatch_ms": time.Since(dispatchStart).Milliseconds(),
	})

	untrack := s.opts.Logger.TrackDispatch(run.id, progress.snapshot)
	defer untrack()

	reply := &chatReply{
		w: w, stream: req.Stream, includeUsage: req.StreamOptions.IncludeUsage,
		promptTokens: estimateTokens(prepared.logicalChars),
		response:     chatResponse{ID: "chatcmpl-" + run.id, Created: time.Now().Unix(), Model: model},
	}
	if resume {
		reply.resumeURL = confirmedURL
	}
	route.bindCheckpoint(reply, history, model, effort, prepared.toolTagID, prepared.toolRefresh, diagnostic)
	if prepared.tools != nil {
		reply.parser = &toolCallParser{protocol: prepared.tools, tags: prepared.toolTags}
	}
	diagnostic.phase, diagnostic.reply = "reply", reply
	fault, abort = s.relayChat(ctx, ext, run, reply)
	if diagnostic.capture != nil && ctx.Err() == context.Canceled {
		return
	}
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
