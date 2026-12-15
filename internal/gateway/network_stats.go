package gateway

import (
	"encoding/json"
	"slices"
)

// Only these typed fields may be copied from an extension snapshot to logs.
// Gateway counters are kept separately and cannot be set by the extension.
type networkStats struct {
	Requests          uint64       `json:"requests"`
	FetchRequests     uint64       `json:"fetch_requests"`
	XHRRequests       uint64       `json:"xhr_requests"`
	Chunks            uint64       `json:"chunks"`
	Bytes             uint64       `json:"bytes"`
	Tokens            uint64       `json:"tokens"`
	TooLong           uint64       `json:"too_long"`
	BadBase64         uint64       `json:"bad_base64"`
	NoLeaf            uint64       `json:"no_leaf"`
	BadUTF8           uint64       `json:"bad_utf8"`
	EmptyText         uint64       `json:"empty_text"`
	FilteredControl   uint64       `json:"filtered_control"`
	Matched           uint64       `json:"matched"`
	Early             uint64       `json:"early"`
	Accepted          uint64       `json:"accepted"`
	Snapshots         uint64       `json:"snapshots"`
	DroppedSnapshots  uint64       `json:"dropped_snapshots"`
	RejectedTexts     uint64       `json:"rejected_texts"`
	Texts             uint64       `json:"texts"`
	Deltas            uint64       `json:"deltas"`
	OutputBytes       uint64       `json:"output_bytes"`
	Rewrites          uint64       `json:"rewrites"`
	LastRewriteStart  *uint64      `json:"last_rewrite_start,omitempty"`
	LastRewriteLength *uint64      `json:"last_rewrite_length,omitempty"`
	EmittedRewrite    bool         `json:"emitted_rewrite"`
	SawStop           bool         `json:"saw_stop"`
	SelectedID        *uint64      `json:"selected_id,omitempty"`
	FirstTextMs       *uint64      `json:"first_text_ms,omitempty"`
	OffsetsMs         []int64      `json:"offsets_ms"`
	Ends              []networkEnd `json:"ends"`
}

type networkEnd struct {
	ID        uint64  `json:"id"`
	Transport string  `json:"transport"`
	Reason    string  `json:"reason"`
	Status    *uint16 `json:"status,omitempty"`
	Skip      string  `json:"skip,omitempty"`
	Bytes     uint64  `json:"bytes"`
	Matched   uint64  `json:"matched"`
}

type networkDetails struct {
	*networkStats
	GatewayDeltas uint64 `json:"gateway_deltas"`
	GatewayBytes  uint64 `json:"gateway_bytes"`
}

func (p *chatProgress) updateNetwork(raw json.RawMessage) {
	var stats networkStats
	if len(raw) > 4096 || json.Unmarshal(raw, &stats) != nil || stats.OffsetsMs == nil || stats.Ends == nil ||
		len(stats.OffsetsMs) > 5 || len(stats.Ends) > 5 {
		return
	}
	for _, end := range stats.Ends {
		if (end.Transport != "fetch" && end.Transport != "xhr") ||
			!slices.Contains([]string{"load", "abort", "error", "timeout"}, end.Reason) ||
			!slices.Contains([]string{"", "urlMismatch", "nonTextResponseType"}, end.Skip) {
			return
		}
	}

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped.IsZero() {
		p.network.networkStats = &stats
		// A later empty snapshot must never erase evidence of an earlier reply
		// or a restricted response when deciding whether to keep a cancellation.
		if stats.Matched != 0 || stats.Texts != 0 || stats.SelectedID != nil || stats.FirstTextMs != nil ||
			stats.Deltas != 0 || stats.OutputBytes != 0 {
			p.skipCancelCapture = true
		}
		for _, end := range stats.Ends {
			if end.Matched != 0 || (end.Status != nil && excludedStatus(int(*end.Status))) {
				p.skipCancelCapture = true
			}
		}
	}
}

func (p *chatProgress) receivedDelta(size int) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped.IsZero() {
		p.network.GatewayDeltas++
		p.network.GatewayBytes += uint64(size)
	}
}
