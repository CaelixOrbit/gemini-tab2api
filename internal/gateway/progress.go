package gateway

import (
	"sync"
	"time"

	"github.com/CaelixOrbit/gemini-tab2api/internal/logs"
)

// Keys are the only page-provided values allowed to name timing fields.
var stageNames = map[string]string{
	"page_ready": "页面就绪", "editor": "查找编辑器", "model": "选择模型",
	"effort": "设置思考档位", "attachments": "处理附件", "input": "填写输入框",
	"send_button": "等待发送按钮", "click": "点击发送", "confirm_submit": "确认发送", "wait_response": "等待响应", "receiving": "接收回复",
}

// Shared by the WebSocket reader, HTTP handler and desktop log reader.
// Never call the server or journal while holding this lock.
type chatProgress struct {
	timing                     []timingEvent
	timingTruncated            bool
	skipCancelCapture          bool
	network                    networkDetails
	mu                         sync.Mutex
	dispatched, since, stopped time.Time
	first                      time.Duration
	elapsed                    map[string]time.Duration
	stage, visibility          string
	focused                    bool
}

func (p *chatProgress) update(msg extensionMessage) {
	if stageNames[msg.Stage] == "" || (msg.Visibility != "visible" && msg.Visibility != "hidden") || msg.Focused == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.stopped.IsZero() {
		return
	}
	now := time.Now()
	if p.stage == "" {
		p.first = now.Sub(p.dispatched)
		p.elapsed = make(map[string]time.Duration)
	} else {
		p.elapsed[p.stage] += now.Sub(p.since)
	}
	if msg.Stage == "receiving" {
		p.skipCancelCapture = true
	}
	p.stage, p.since = msg.Stage, now
	p.visibility, p.focused = msg.Visibility, *msg.Focused
}

// Stop at the first terminal frame, or when the local request ends first.
func (p *chatProgress) stop() {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped.IsZero() {
		p.stopped = time.Now()
	}
}

func (p *chatProgress) snapshot() logs.Details {
	p.mu.Lock()
	defer p.mu.Unlock()
	details := logs.Details{"network": p.network}
	if len(p.timing) > 0 {
		details["timing"] = p.timingSummary()
	}
	if p.stage == "" {
		return details
	}
	until := p.stopped
	if until.IsZero() {
		until = time.Now()
	}
	details["last_stage"] = p.stage
	details["visibility"] = p.visibility
	details["focused"] = p.focused
	details["first_progress_ms"] = p.first.Milliseconds()
	for stage, elapsed := range p.elapsed {
		details["stage_"+stage+"_ms"] = elapsed.Milliseconds()
	}
	details["stage_"+p.stage+"_ms"] = (p.elapsed[p.stage] + until.Sub(p.since)).Milliseconds()
	return details
}

func (p *chatProgress) canCaptureCancellation() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stage == "wait_response" && !p.skipCancelCapture && p.network.networkStats != nil &&
		p.network.Bytes != 0 && p.network.GatewayDeltas == 0 && p.network.GatewayBytes == 0
}
