package gateway

import (
	"cmp"
	"encoding/json"
	"math"
	"slices"

	"github.com/CaelixOrbit/gemini-tab2api/internal/logs"
)

const maxTimingEvents = 128

// Keep complete observations out of regular logs. The only strings accepted
// into failure metadata are the fixed event and transport names below.
type timingEvent struct {
	Seq       uint64       `json:"seq"`
	Kind      string       `json:"kind"`
	StreamID  uint64       `json:"streamId,omitempty"`
	Transport string       `json:"transport,omitempty"`
	Matched   bool         `json:"matched,omitempty"`
	Main      timingClock  `json:"main"`
	Isolated  *timingClock `json:"isolated,omitempty"`
	Received  *timingClock `json:"received,omitempty"`
}

type timingClock struct {
	Origin float64  `json:"origin"`
	Now    *float64 `json:"now"`
	Wall   int64    `json:"wall"`
}

func (c timingClock) valid() bool {
	const maxMillis = 1<<53 - 1
	return c.Origin > 0 && c.Origin <= maxMillis && c.Now != nil && *c.Now >= 0 && *c.Now <= maxMillis &&
		c.Wall > 0 && c.Wall <= maxMillis
}

func (e timingEvent) valid() bool {
	if e.Seq == 0 || e.Seq >= 1<<53 || e.StreamID >= 1<<53 || !e.Main.valid() ||
		(e.Isolated != nil && !e.Isolated.valid()) || (e.Received != nil && !e.Received.valid()) ||
		(e.Transport != "" && e.Transport != "xhr" && e.Transport != "fetch") {
		return false
	}
	if e.Matched && (e.StreamID == 0 || (e.Kind != "post_prompt" && e.Kind != "xhr_send" && e.Kind != "fetch")) {
		return false
	}
	switch e.Kind {
	case "input_start", "input_end", "button_ready", "before_click", "click", "after_click", "xhr_open",
		"post_init", "post_prompt", "post_close", "post_unknown":
		return true
	case "xhr_send", "fetch", "first_chunk", "first_text", "ack", "done", "end":
		return e.StreamID != 0
	}
	return false
}

func (p *chatProgress) updateTiming(raw json.RawMessage) {
	var e timingEvent
	if len(raw) > 1024 || json.Unmarshal(raw, &e) != nil || !e.valid() {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.stopped.IsZero() {
		return
	}
	// MAIN and ISOLATED may deliver their observations in different orders.
	i, found := slices.BinarySearchFunc(p.timing, e.Seq, func(a timingEvent, seq uint64) int {
		return cmp.Compare(a.Seq, seq)
	})
	if found {
		old := &p.timing[i]
		if old.Kind == e.Kind && old.StreamID == e.StreamID {
			old.Matched = old.Matched || e.Matched
			if old.Received == nil {
				old.Received = e.Received
			}
		}
		return
	}
	if len(p.timing) == maxTimingEvents {
		p.timingTruncated = true
		return
	}
	p.timing = slices.Insert(p.timing, i, e)
}

// Called only when writing an exceptional response. Embedded clocks are immutable.
func (p *chatProgress) timingEvents() []timingEvent {
	if p == nil {
		return []timingEvent{}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]timingEvent{}, p.timing...)
}

func roundedMS(v float64) float64 {
	return math.Round(v*1000) / 1000
}

// Subtract origins first to avoid losing fractional milliseconds when
// comparing the two contexts. Neither clock affects response association.
func clockDelta(a, b timingClock) float64 {
	return roundedMS((a.Origin - b.Origin) + (*a.Now - *b.Now))
}

// Called by snapshot with p.mu held. Recompute for the selected stream as
// soon as the network counters identify it, including on a late update.
func (p *chatProgress) timingSummary() logs.Details {
	result := logs.Details{"truncated": p.timingTruncated}
	var before, request, chunk, text *timingClock
	var firstRequest, firstText, firstMatch uint64
	for i := range p.timing {
		event := &p.timing[i]
		if event.Matched && firstMatch == 0 {
			firstMatch = event.StreamID
		}
		switch event.Kind {
		case "post_init", "post_prompt", "post_close", "post_unknown", "before_click", "click", "after_click":
			if _, seen := result[event.Kind+"_seq"]; seen {
				continue
			}
			result[event.Kind+"_seq"] = event.Seq
			if event.Kind == "before_click" {
				before = &event.Main
				if event.Isolated != nil {
					result["clock_gap_ms"] = clockDelta(event.Main, *event.Isolated)
				}
			}
		case "xhr_send", "fetch":
			if firstRequest == 0 {
				firstRequest = event.StreamID
			}
		case "first_text":
			if firstText == 0 {
				firstText = event.StreamID
			}
		}
	}
	id := cmp.Or(firstMatch, firstText, firstRequest)
	if n := p.network.networkStats; n != nil && n.SelectedID != nil && *n.SelectedID != 0 {
		id = *n.SelectedID
	}
	if id == 0 {
		return result
	}
	result["stream_id"] = id
	result["channel_matched"] = false
	var matchedPrompt bool
	for i := range p.timing {
		event := &p.timing[i]
		if event.StreamID != id {
			continue
		}
		if event.Matched {
			result["channel_matched"] = true
		}
		switch event.Kind {
		case "post_prompt":
			// Prefer the paired prompt over an earlier unrelated POST.
			if event.Matched && !matchedPrompt {
				matchedPrompt = true
				result["post_prompt_seq"] = event.Seq
			}
		case "ack", "done":
			if _, seen := result[event.Kind+"_seq"]; !seen {
				result[event.Kind+"_seq"] = event.Seq
			}
		case "xhr_send", "fetch":
			if request != nil {
				continue
			}
			request = &event.Main
			result["request_seq"] = event.Seq
			if event.Received != nil {
				result["delivery_ms"] = clockDelta(*event.Received, event.Main)
			}
		case "first_chunk":
			if chunk == nil {
				chunk = &event.Main
			}
		case "first_text":
			if text == nil {
				text = &event.Main
			}
		}
	}
	if request != nil {
		if before != nil {
			result["main_offset_ms"] = roundedMS(*request.Now - *before.Now)
		}
		if chunk != nil {
			result["first_chunk_ms"] = roundedMS(*chunk.Now - *request.Now)
		}
		if text != nil {
			result["first_text_ms"] = roundedMS(*text.Now - *request.Now)
		}
	}
	return result
}
