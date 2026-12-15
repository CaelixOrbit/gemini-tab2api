package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

type ToolRefresh struct {
	Fingerprint  string `json:"fingerprint"`
	CompactTurns int    `json:"compact_turns"`
	Chars        int    `json:"chars"`
}

type Checkpoint struct {
	URL         string
	Model       string
	ToolTagID   string
	ToolRefresh ToolRefresh
}

func (d *DB) FindCheckpoint(ctx context.Context, namespaceID, prefixHash string) (Checkpoint, error) {
	var checkpoint Checkpoint
	var refresh string
	err := d.conn.QueryRowContext(ctx, `
SELECT c.conversation_url, c.model, c.tool_tag_id, p.tool_refresh_json
FROM route_pointers AS p JOIN conversations AS c
    ON c.conversation_id = p.conversation_id
WHERE p.namespace_id = ? AND p.prefix_hash = ? AND c.state = 'ready'`,
		namespaceID, prefixHash).Scan(&checkpoint.URL, &checkpoint.Model, &checkpoint.ToolTagID, &refresh)
	if errors.Is(err, sql.ErrNoRows) {
		return Checkpoint{}, nil
	}
	if err != nil {
		return Checkpoint{}, err
	}
	if refresh != "" && json.Unmarshal([]byte(refresh), &checkpoint.ToolRefresh) != nil {
		checkpoint.ToolRefresh = ToolRefresh{}
	}
	return checkpoint, nil
}

func (d *DB) ForgetCheckpoint(ctx context.Context, url string) error {
	_, err := d.conn.ExecContext(ctx, `
DELETE FROM route_pointers WHERE conversation_id = (
    SELECT conversation_id FROM conversations WHERE conversation_url = ?
)`, url)
	return err
}

func (d *DB) SaveCheckpoint(ctx context.Context, namespaceID, prefixHash, url, model, effort, toolTagID string, refresh ToolRefresh) error {
	var refreshJSON string
	if refresh.Fingerprint != "" {
		encoded, _ := json.Marshal(refresh)
		refreshJSON = string(encoded)
	}
	id, err := randomHex(16)
	if err != nil {
		return err
	}
	tx, err := d.conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Unix()
	var conversationID string
	if err := tx.QueryRowContext(ctx, `
INSERT INTO conversations (conversation_id, conversation_url, model, effort, tool_tag_id, state, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, 'ready', ?, ?)
ON CONFLICT (conversation_url) DO UPDATE SET
    model = excluded.model,
    effort = excluded.effort,
    tool_tag_id = CASE WHEN excluded.tool_tag_id <> '' THEN excluded.tool_tag_id ELSE conversations.tool_tag_id END,
    state = excluded.state,
    updated_at = excluded.updated_at
RETURNING conversation_id`, id, url, model, effort, toolTagID, now, now).Scan(&conversationID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM route_pointers WHERE conversation_id = ?`, conversationID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO route_pointers (namespace_id, prefix_hash, conversation_id, updated_at, tool_refresh_json)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (namespace_id, prefix_hash) DO UPDATE SET
    conversation_id = excluded.conversation_id, updated_at = excluded.updated_at, tool_refresh_json = excluded.tool_refresh_json`,
		namespaceID, prefixHash, conversationID, now, refreshJSON); err != nil {
		return err
	}
	return tx.Commit()
}
