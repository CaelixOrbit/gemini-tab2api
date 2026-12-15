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
    conversation_url TEXT NOT NULL UNIQUE,
    model TEXT NOT NULL,
    effort TEXT NOT NULL,
    tool_tag_id TEXT NOT NULL DEFAULT '',
    state TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS route_pointers (
    namespace_id TEXT NOT NULL,
    prefix_hash TEXT NOT NULL,
    conversation_id TEXT NOT NULL UNIQUE REFERENCES conversations(conversation_id) ON DELETE CASCADE,
    tool_refresh_json TEXT NOT NULL DEFAULT '',
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (namespace_id, prefix_hash)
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
		if _, err = tx.Exec(schema); err == nil {
			err = ensureToolTagColumn(tx)
		}
		if err == nil {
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

func ensureToolTagColumn(tx *sql.Tx) error {
	rows, err := tx.Query("PRAGMA table_info(conversations)")
	if err != nil {
		return err
	}
	hasColumn := false
	for rows.Next() {
		var (
			cid     int
			name    string
			colType string
			notNull int
			dflt    sql.NullString
			pk      int
		)
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
			rows.Close()
			return err
		}
		if name == "tool_tag_id" {
			hasColumn = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if hasColumn {
		return nil
	}
	_, err = tx.Exec("ALTER TABLE conversations ADD COLUMN tool_tag_id TEXT NOT NULL DEFAULT ''")
	return err
}

func (d *DB) EnsureInstanceID() (string, error) {
	tx, err := d.conn.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var id string
	err = tx.QueryRow("SELECT value FROM meta WHERE key = 'instance_id'").Scan(&id)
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
	if _, err = tx.Exec("INSERT INTO meta (key, value) VALUES ('instance_id', ?)", id); err != nil {
		return "", err
	}
	return id, tx.Commit()
}

func (d *DB) Close() error {
	return d.conn.Close()
}
