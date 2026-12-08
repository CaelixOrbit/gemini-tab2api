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
		reason = fault.diagnosticReason
		if fault.external {
			code, source = extensionLogCode(fault.Code), "extension"
		} else {
			code, source = fault.Code, "gateway"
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
	checkpoint := "not_attempted"
	if d.reply != nil {
		sseStarted, replyBytes = d.reply.started, d.reply.replyBytes
		if d.reply.checkpointStatus != "" {
			checkpoint = d.reply.checkpointStatus
		}
	}
	d.logger.Printf("gateway event=chat_end request_id=%s connection_id=%s outcome=%s phase=%s route=%s model=%s stream=%t sse_started=%t status=%d error_code=%s source=%s reason=%q checkpoint=%s queue_ms=%d prepare_ms=%d elapsed_ms=%d reply_bytes=%d",
		d.requestID, d.connectionID, outcome, d.phase, d.route, d.model, d.stream, sseStarted, status, code, source, reason, checkpoint,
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

func extensionLogReason(code, message string) string {
	switch {
	case code == "gemini_rpc_error" && message == "Gemini returned an unsuccessful response.":
		return "upstream_http_failure"
	case code == "gemini_rpc_error" && message == "The Gemini reply transport was interrupted.":
		return "reply_transport_interrupted"
	case code == "gemini_reply_timeout" && message == "The Gemini network response timed out.":
		return "network_timeout"
	case code == "gemini_reply_timeout" && message == "Gemini did not finish the reply in time.":
		return "reply_wait_timeout"
	case code == "rate_limit_exceeded" && message == "The managed Gemini profile has reached its usage limit.":
		return "quota_reached"
	default:
		return ""
	}
}
