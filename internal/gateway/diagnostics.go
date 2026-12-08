package gateway

import (
	"log"
	"net/http"
	"time"
)

type chatDiagnostic struct {
	logger       *log.Logger
	requestID    string
	connectionID string
	start        time.Time
	phase        string
	route        string
	model        string
	stream       bool
	queueTime    time.Duration
	prepareTime  time.Duration
	reply        *chatReply
	ended        bool
}

func (d *chatDiagnostic) end(outcome, reason string, fault *apiError) {
	d.ended = true
	code, source, status := "-", "-", 0
	if fault != nil {
		status = fault.status
		if fault.external {
			code, source = extensionLogCode(fault.Code), "extension"
		} else {
			code, source = fault.Code, "gateway"
			reason = fault.diagnosticReason
			if reason == "extension_cancelled" {
				outcome = "cancelled"
			}
		}
	} else if outcome == "success" {
		status = http.StatusOK
	} else {
		code, source = reason, "client"
	}
	if reason == "" {
		reason = "-"
	}
	sseStarted, replyBytes := false, 0
	if d.reply != nil {
		sseStarted, replyBytes = d.reply.started, d.reply.replyBytes
	}
	d.logger.Printf("gateway event=chat_end request_id=%s connection_id=%s outcome=%s phase=%s route=%s model=%s stream=%t sse_started=%t status=%d error_code=%s source=%s reason=%q queue_ms=%d prepare_ms=%d elapsed_ms=%d reply_bytes=%d",
		d.requestID, d.connectionID, outcome, d.phase, d.route, d.model, d.stream, sseStarted, status, code, source, reason,
		d.queueTime.Milliseconds(), d.prepareTime.Milliseconds(), time.Since(d.start).Milliseconds(), replyBytes)
}

func (d *chatDiagnostic) reject(w http.ResponseWriter, fault *apiError) {
	d.end("error", "", fault)
	fault.write(w)
}

func extensionLogCode(code string) string {
	switch code {
	case "bridge_busy", "unsupported_model", "unsupported_reasoning_effort", "rate_limit_exceeded",
		"gemini_login_required", "gemini_account_restricted", "gemini_access_denied", "gemini_conversation_changed",
		"gemini_tab_unavailable", "gemini_ui_unavailable", "gemini_rpc_error", "gemini_reply_timeout", "gemini_reply_unavailable",
		"gemini_attachment_input_failed", "gemini_attachment_ui_unavailable", "gemini_attachment_unconfirmed", "gemini_attachment_upload_failed":
		return code
	default:
		return "extension_error"
	}
}
