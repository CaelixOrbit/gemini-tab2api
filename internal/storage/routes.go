package storage

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

func (d *DB) FindCheckpoint(ctx context.Context, profileID, namespaceID, prefixHash string) (string, error) {
	var url string
	err := d.conn.QueryRowContext(ctx, `
SELECT c.conversation_url
FROM route_pointers AS p JOIN conversations AS c
    ON c.conversation_id = p.conversation_id AND c.profile_id = p.profile_id
WHERE p.profile_id = ? AND p.namespace_id = ? AND p.prefix_hash = ? AND c.state = 'ready'`,
		profileID, namespaceID, prefixHash).Scan(&url)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return url, err
}

func (d *DB) ForgetCheckpoint(ctx context.Context, profileID, url string) error {
	_, err := d.conn.ExecContext(ctx, `
DELETE FROM route_pointers WHERE conversation_id = (
    SELECT conversation_id FROM conversations WHERE profile_id = ? AND conversation_url = ?
)`, profileID, url)
	return err
}

func (d *DB) SaveCheckpoint(ctx context.Context, profileID, namespaceID, prefixHash, url, model, effort string) error {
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
INSERT INTO conversations (conversation_id, profile_id, conversation_url, model, effort, state, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, 'ready', ?, ?)
ON CONFLICT (profile_id, conversation_url) DO UPDATE SET
    model = excluded.model, effort = excluded.effort, state = excluded.state, updated_at = excluded.updated_at
RETURNING conversation_id`, id, profileID, url, model, effort, now, now).Scan(&conversationID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM route_pointers WHERE conversation_id = ?`, conversationID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO route_pointers (profile_id, namespace_id, prefix_hash, conversation_id, updated_at)
VALUES (?, ?, ?, ?, ?)
ON CONFLICT (profile_id, namespace_id, prefix_hash) DO UPDATE SET
    conversation_id = excluded.conversation_id, updated_at = excluded.updated_at`,
		profileID, namespaceID, prefixHash, conversationID, now); err != nil {
		return err
	}
	return tx.Commit()
}
