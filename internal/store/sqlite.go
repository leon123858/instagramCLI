package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// DefaultDBPath resolves the default SQLite database path (~/.local/share/igcli/igcli.db),
// honoring IGCLI_HOME if set.
func DefaultDBPath() (string, error) {
	if customHome := strings.TrimSpace(os.Getenv("IGCLI_HOME")); customHome != "" {
		return filepath.Join(customHome, "igcli.db"), nil
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "igcli", "igcli.db"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve user home dir: %w", err)
	}
	return filepath.Join(home, ".local", "share", "igcli", "igcli.db"), nil
}

// Store wraps the pure-Go SQLite database for managing IG credentials, contacts, and conversation read state.
type Store struct {
	db     *sql.DB
	dbPath string
}

// OpenExisting opens an existing SQLite database at dbPath without creating a new empty file if absent.
// If the database file does not exist on disk, it returns ErrNoAccountLoggedIn.
func OpenExisting(ctx context.Context, dbPath string) (*Store, error) {
	if strings.TrimSpace(dbPath) == "" {
		var err error
		dbPath, err = DefaultDBPath()
		if err != nil {
			return nil, err
		}
	}
	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNoAccountLoggedIn
		}
		return nil, fmt.Errorf("stat db file %s: %w", dbPath, err)
	}
	return Open(ctx, dbPath)
}

// Open opens (or creates) the SQLite database at dbPath with strict 0600 permissions,
// configures WAL, busy_timeout, foreign_keys, and secure_delete PRAGMAs, and runs schema migrations.
func Open(ctx context.Context, dbPath string) (*Store, error) {
	if strings.TrimSpace(dbPath) == "" {
		var err error
		dbPath, err = DefaultDBPath()
		if err != nil {
			return nil, err
		}
	}

	dir := filepath.Dir(dbPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create store directory %s: %w", dir, err)
	}
	_ = os.Chmod(dir, 0o700)

	f, err := os.OpenFile(dbPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open db file %s: %w", dbPath, err)
	}
	_ = f.Close()
	if err := os.Chmod(dbPath, 0o600); err != nil {
		return nil, fmt.Errorf("chmod 0600 %s: %w", dbPath, err)
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("sql open sqlite: %w", err)
	}
	// Serialize writes cleanly in-process while WAL handles cross-process concurrency
	db.SetMaxOpenConns(1)

	s := &Store{db: db, dbPath: dbPath}
	if err := s.initPragmasAndSchema(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	// Harden permissions on any WAL/SHM sidecar files if already created
	for _, suffix := range []string{"-wal", "-shm"} {
		if _, err := os.Stat(dbPath + suffix); err == nil {
			_ = os.Chmod(dbPath+suffix, 0o600)
		}
	}
	return s, nil
}

// Path returns the filesystem path of the SQLite database.
func (s *Store) Path() string {
	return s.dbPath
}

// Close closes the underlying SQLite connection.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// RemoveAllFiles closes the database and physically removes the .db, -wal, and -shm files.
func (s *Store) RemoveAllFiles() error {
	if s == nil {
		return nil
	}
	_ = s.Close()
	s.db = nil
	for _, suffix := range []string{"", "-wal", "-shm"} {
		p := s.dbPath + suffix
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("remove %s: %w", p, err)
		}
	}
	return nil
}

func (s *Store) initPragmasAndSchema(ctx context.Context) error {
	pragmas := []string{
		`PRAGMA busy_timeout = 5000;`,
		`PRAGMA journal_mode = WAL;`,
		`PRAGMA foreign_keys = ON;`,
		`PRAGMA secure_delete = ON;`,
	}
	for _, p := range pragmas {
		if _, err := s.db.ExecContext(ctx, p); err != nil {
			return fmt.Errorf("exec %s: %w", p, err)
		}
	}

	schema := `
CREATE TABLE IF NOT EXISTS accounts (
	ig_user_id     TEXT PRIMARY KEY,
	app_scoped_id  TEXT NOT NULL DEFAULT '',
	provider       TEXT NOT NULL DEFAULT 'instagram',
	base_url       TEXT NOT NULL DEFAULT '',
	api_version    TEXT NOT NULL DEFAULT 'v22.0',
	page_id        TEXT NOT NULL DEFAULT '',
	username       TEXT NOT NULL,
	username_lower TEXT NOT NULL UNIQUE,
	name           TEXT NOT NULL DEFAULT '',
	account_type   TEXT NOT NULL DEFAULT '',
	access_token   TEXT NOT NULL,
	expires_at     TEXT NOT NULL DEFAULT '',
	is_default     INTEGER NOT NULL DEFAULT 0,
	updated_at     TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS contacts (
	account_id      TEXT NOT NULL REFERENCES accounts(ig_user_id) ON DELETE CASCADE,
	igsid           TEXT NOT NULL,
	username        TEXT NOT NULL,
	username_lower  TEXT NOT NULL,
	conversation_id TEXT NOT NULL DEFAULT '',
	updated_at      TEXT NOT NULL,
	PRIMARY KEY (account_id, igsid)
);

CREATE INDEX IF NOT EXISTS idx_contacts_username
	ON contacts(account_id, username_lower);

CREATE TABLE IF NOT EXISTS conversations (
	account_id           TEXT NOT NULL REFERENCES accounts(ig_user_id) ON DELETE CASCADE,
	conversation_id      TEXT NOT NULL,
	participant_igsid    TEXT NOT NULL DEFAULT '',
	participant_username TEXT NOT NULL DEFAULT '',
	updated_time         TEXT NOT NULL,
	last_message_id      TEXT NOT NULL DEFAULT '',
	last_message_text    TEXT NOT NULL DEFAULT '',
	last_message_at      TEXT NOT NULL DEFAULT '',
	last_sender_igsid    TEXT NOT NULL DEFAULT '',
	last_sender_is_self  INTEGER NOT NULL DEFAULT 0,
	last_seen_message_id TEXT NOT NULL DEFAULT '',
	last_seen_at         TEXT NOT NULL DEFAULT '',
	is_read              INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (account_id, conversation_id)
);

CREATE INDEX IF NOT EXISTS idx_conversations_list
	ON conversations(account_id, is_read, updated_time DESC);
`
	if _, err := s.db.ExecContext(ctx, schema); err != nil {
		return fmt.Errorf("migrate sqlite schema: %w", err)
	}
	return nil
}
