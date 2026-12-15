package gateway

import (
	"fmt"
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/CaelixOrbit/gemini-tab2api/internal/logs"
)

type chatDiagnostic struct {
	capture      *failureCapture
	logger       *logs.Store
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
	progress     *chatProgress
	ended        bool
}

func (d *chatDiagnostic) end(outcome, reason string, fault *apiError) {
	d.ended = true
	d.progress.stop()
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
	elapsed := time.Since(d.start).Milliseconds()
	level, message := logs.Info, "对话请求已完成"
	switch {
	case outcome == "cancelled":
		level, message = logs.Warn, "对话请求已取消"
	case outcome == "error":
		level, message = logs.Error, chatFailure(code, reason)
	case checkpoint == "failed":
		level, message = logs.Warn, "对话已完成，但未能保存续聊记录"
	}
	var progress logs.Details
	if d.progress != nil {
		progress = d.progress.snapshot()
		if stage, ok := progress["last_stage"].(string); ok && outcome != "success" {
			message += "，最后阶段为" + stageNames[stage]
		}
	}
	if slices.Contains(defaultModels, d.model) {
		message = d.model + " · " + message
	}
	if elapsed >= 1000 {
		message += fmt.Sprintf("，耗时 %.1f 秒", float64(elapsed)/1000)
	} else {
		message += fmt.Sprintf("，耗时 %d 毫秒", elapsed)
	}
	details := logs.Details{
		"request_id": d.requestID, "connection_id": d.connectionID, "outcome": outcome, "phase": d.phase, "route": d.route, "model": d.model,
		"stream": d.stream, "sse_started": sseStarted, "status": status, "error_code": code, "source": source, "reason": reason, "checkpoint": checkpoint,
		"queue_ms": d.queueTime.Milliseconds(), "prepare_ms": d.prepareTime.Milliseconds(), "elapsed_ms": elapsed, "reply_bytes": replyBytes,
	}
	maps.Copy(details, progress)
	if d.capture != nil && ((outcome == "error" && fault != nil && captureFailure(code, status)) ||
		(outcome == "cancelled" && reason == "client_cancelled")) {
		d.capture.persist(d.start, details, d.progress.timingEvents())
	}
	d.logger.Record(level, "gateway.chat_end", message, details)
}

func chatFailure(code, reason string) string {
	switch code {
	case "bridge_busy":
		if reason == "queue_timeout" {
			return "对话请求排队超时"
		}
		return "请求队列已满，请稍后重试"
	case "rate_limit_exceeded":
		return "Gemini 使用额度已用尽"
	case "gemini_login_required":
		return "请先登录 Gemini"
	case "gemini_account_restricted", "gemini_access_denied":
		return "当前账号无法访问 Gemini"
	case "gemini_network_reply_inconsistent":
		return "Gemini 改写了已发送的回复，请丢弃本次结果并使用非流式请求重试"
	case "gemini_submit_unconfirmed":
		return "未能确认消息已发送，未自动重发"
	case "gemini_reply_unavailable":
		if reason == "empty_stream_interrupted" {
			return "所有候选响应流均已中断，未收到有效回复正文"
		}
		return "未收到 Gemini 的有效回复正文"
	case "gemini_reply_timeout", "gemini_prepare_timeout":
		return "等待 Gemini 响应超时"
	case "extension_unavailable", "extension_disconnected":
		return "浏览器扩展未连接"
	case "extension_upgrade_required":
		return "请重新加载扩展并刷新 Gemini 页面"
	case "unsupported_model":
		return "请求的模型不可用"
	case "invalid_messages", "invalid_json", "unsupported_parameter", "unsupported_reasoning_effort", "invalid_tools", "invalid_tool_choice":
		return "对话请求格式或参数有误"
	case "request_too_large", "attachments_too_large":
		return "请求或附件超出大小限制"
	case "conversation_storage_error":
		return "无法读写续聊记录"
	default:
		return "对话请求失败"
	}
}

func (d *chatDiagnostic) reject(w http.ResponseWriter, fault *apiError) {
	d.end("error", "", fault)
	fault.write(w)
}

func extensionLogCode(code string) string {
	switch code {
	case "bridge_busy", "unsupported_model", "unsupported_reasoning_effort", "rate_limit_exceeded",
		"gemini_login_required", "gemini_account_restricted", "gemini_access_denied", "gemini_conversation_changed",
		"gemini_tab_unavailable", "gemini_ui_unavailable", "gemini_submit_unconfirmed", "gemini_rpc_error", "gemini_reply_timeout", "gemini_reply_unavailable", "gemini_network_reply_inconsistent",
		"gemini_attachment_input_failed", "gemini_attachment_ui_unavailable", "gemini_attachment_unconfirmed", "gemini_attachment_upload_failed":
		return code
	default:
		return "extension_error"
	}
}

func extensionLogReason(code, message string) string {
	switch {
	case code == "gemini_reply_unavailable" && message == "All response streams were interrupted without reply text.":
		return "empty_stream_interrupted"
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
