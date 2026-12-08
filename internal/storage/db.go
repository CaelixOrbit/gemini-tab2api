package storage

import (
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS meta (
    key TEXT PRIMARY KEY,
    value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS conversations (
    conversation_id TEXT PRIMARY KEY,
    profile_id TEXT NOT NULL,
    conversation_url TEXT NOT NULL,
    model TEXT NOT NULL,
    effort TEXT NOT NULL,
    state TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    UNIQUE (profile_id, conversation_url)
);
CREATE TABLE IF NOT EXISTS route_pointers (
    profile_id TEXT NOT NULL,
    namespace_id TEXT NOT NULL,
    prefix_hash TEXT NOT NULL,
    conversation_id TEXT NOT NULL UNIQUE REFERENCES conversations(conversation_id) ON DELETE CASCADE,
    previous_tool_call_ids_json TEXT NOT NULL DEFAULT '[]',
    tool_refresh_json TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (profile_id, namespace_id, prefix_hash)
);`

type DB struct {
	conn *sql.DB
}

func OpenDB(path string) (*DB, error) {
	dsn := path + "?_busy_timeout=5000&_journal_mode=WAL&_foreign_keys=ON"
	conn, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(1)
	tx, err := conn.Begin()
	if err == nil {
		if err = initSchema(tx); err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
	}
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("initialize state database: %w", err)
	}
	return &DB{conn: conn}, nil
}

func initSchema(tx *sql.Tx) error {
	var legacy bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('route_pointers') WHERE name = 'tools_hash')`).Scan(&legacy); err != nil {
		return err
	}
	if legacy {
		if _, err := tx.Exec(`ALTER TABLE route_pointers RENAME TO route_pointers_legacy`); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(schema); err != nil {
		return err
	}
	var hasToolRefresh bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('route_pointers') WHERE name = 'tool_refresh_json')`).Scan(&hasToolRefresh); err != nil {
		return err
	}
	if !hasToolRefresh {
		_, err := tx.Exec(`ALTER TABLE route_pointers ADD COLUMN tool_refresh_json TEXT NOT NULL DEFAULT ''`)
		return err
	}
	return nil
}

func (d *DB) EnsureIdentity(browserKind string) (instanceID, profileID string, err error) {
	tx, err := d.conn.Begin()
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	instanceID, err = ensureID(tx, "instance_id")
	if err != nil {
		return "", "", err
	}
	profileID, err = ensureID(tx, "profile_id:"+browserKind)
	if err != nil {
		return "", "", err
	}
	if err := tx.Commit(); err != nil {
		return "", "", err
	}
	return instanceID, profileID, nil
}

func ensureID(tx *sql.Tx, key string) (string, error) {
	var id string
	err := tx.QueryRow("SELECT value FROM meta WHERE key = ?", key).Scan(&id)
	if !errors.Is(err, sql.ErrNoRows) {
		return id, err
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	id = fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
	_, err = tx.Exec("INSERT INTO meta (key, value) VALUES (?, ?)", key, id)
	return id, err
}

func (d *DB) Close() error {
	return d.conn.Close()
}
