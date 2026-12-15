package gateway

import (
	"context"
	"unicode/utf8"

	"github.com/CaelixOrbit/gemini-tab2api/internal/storage"
)

type conversationRoute struct {
	db         *storage.DB
	namespace  string
	targetURL  string
	checkpoint storage.Checkpoint
}

// A non-empty targetURL is claimed until the request releases its slot, including cancellation.
func (s *Server) lookupConversation(ctx context.Context, cacheKey, prefixHash string, diagnostic *chatDiagnostic) (conversationRoute, *apiError) {
	route := conversationRoute{db: s.opts.DB}
	if cacheKey != "" {
		route.namespace = "pc:" + cacheKey
	}
	diagnostic.phase, diagnostic.route = "checkpoint_lookup", "no_prefix"
	if prefixHash == "" {
		return route, nil
	}
	if route.db == nil {
		diagnostic.route = "storage_unavailable"
		return route, nil
	}
	checkpoint, err := route.db.FindCheckpoint(ctx, route.namespace, prefixHash)
	if err != nil {
		diagnostic.route = "lookup_failed"
		return route, checkpointError
	}
	switch {
	case checkpoint.URL == "":
		diagnostic.route = "checkpoint_miss"
	case !geminiConversationURL.MatchString(checkpoint.URL):
		diagnostic.route = "checkpoint_url_rejected"
	case !s.tryClaimURL(checkpoint.URL):
		diagnostic.route = "checkpoint_busy_fork"
	default:
		route.targetURL = checkpoint.URL
		route.checkpoint = checkpoint
		diagnostic.route = "checkpoint_hit"
	}
	return route, nil
}

func (route conversationRoute) confirm(confirmedURL, model string, diagnostic *chatDiagnostic) (bool, storage.ToolRefresh, string) {
	if route.targetURL == "" {
		return false, storage.ToolRefresh{}, ""
	}
	if confirmedURL != route.targetURL {
		diagnostic.route = "fallback_full"
		return false, storage.ToolRefresh{}, ""
	}
	diagnostic.route = "resume"
	if route.checkpoint.Model == model {
		return true, route.checkpoint.ToolRefresh, route.checkpoint.ToolTagID
	}
	return true, storage.ToolRefresh{}, route.checkpoint.ToolTagID
}

func (route conversationRoute) bindCheckpoint(reply *chatReply, history chatHistory, model, effort, toolTagID string, toolRefresh storage.ToolRefresh, diagnostic *chatDiagnostic) {
	if route.db == nil {
		return
	}
	reply.saveCheckpoint = func(ctx context.Context, url string, message chatOutput) *apiError {
		refresh := toolRefresh
		if refresh.CompactTurns > 0 && message.Content != nil {
			refresh.Chars += utf8.RuneCountInString(*message.Content)
		}
		fullHash, err := history.replyHash(message)
		if err != nil {
			diagnostic.phase = "checkpoint_save"
			return checkpointError.withDiagnostic("history_hash_failed")
		}
		if route.db.SaveCheckpoint(ctx, route.namespace, fullHash, url, model, effort, toolTagID, refresh) != nil {
			diagnostic.phase = "checkpoint_save"
			return checkpointError
		}
		return nil
	}
}
