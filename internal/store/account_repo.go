package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrNoAccountLoggedIn = errors.New("no Instagram account is logged in; run `igcli auth login --token <TOKEN>` first")
	ErrAccountNotFound   = errors.New("specified Instagram account is not logged in locally")
	ErrTargetNotFound    = errors.New("target user or conversation not found in local database")
	ErrExistingLoginMode = errors.New("an account with this ID or username uses a different login mode")
)

const UnifiedLoginProvider = "unified"

// Account stores an authenticated official Instagram account and its Access Token.
type Account struct {
	IGUserID    string
	AppScopedID string
	Provider    string
	BaseURL     string
	APIVersion  string
	PageID      string
	Username    string
	Name        string
	AccountType string
	AccessToken string
	ExpiresAt   time.Time
	IsDefault   bool
	UpdatedAt   time.Time
}

// UpsertAccount saves or updates an authenticated account and marks it as the default active account.
func (s *Store) UpsertAccount(ctx context.Context, acc Account) error {
	nowStr := time.Now().UTC().Format(time.RFC3339)
	expStr := ""
	if !acc.ExpiresAt.IsZero() {
		expStr = acc.ExpiresAt.UTC().Format(time.RFC3339)
	}
	username := strings.TrimPrefix(strings.TrimSpace(acc.Username), "@")
	if username == "" {
		username = acc.IGUserID
	}
	lower := strings.ToLower(username)
	provider := strings.TrimSpace(acc.Provider)
	if provider == "" {
		provider = "instagram"
	}
	apiVer := strings.TrimSpace(acc.APIVersion)
	if apiVer == "" {
		apiVer = "v22.0"
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `UPDATE accounts SET is_default = 0;`); err != nil {
		return fmt.Errorf("reset default accounts: %w", err)
	}

	var modeConflict bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM accounts WHERE (ig_user_id = ? OR username_lower = ?) AND provider != ?
	);`, acc.IGUserID, lower, provider).Scan(&modeConflict); err != nil {
		return fmt.Errorf("check account login mode: %w", err)
	}
	if modeConflict {
		return ErrExistingLoginMode
	}

	// Prevent UNIQUE constraint conflict on username_lower if the handle moved to a new canonical ID.
	if _, err := tx.ExecContext(ctx, `DELETE FROM accounts WHERE username_lower = ? AND ig_user_id != ?;`, lower, acc.IGUserID); err != nil {
		return fmt.Errorf("deduplicate account username: %w", err)
	}

	_, err = tx.ExecContext(ctx, `
INSERT INTO accounts (
	ig_user_id, app_scoped_id, provider, base_url, api_version, page_id,
	username, username_lower, name, account_type, access_token, expires_at, is_default, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?)
ON CONFLICT(ig_user_id) DO UPDATE SET
	app_scoped_id  = excluded.app_scoped_id,
	provider       = excluded.provider,
	base_url       = excluded.base_url,
	api_version    = excluded.api_version,
	page_id        = excluded.page_id,
	username       = excluded.username,
	username_lower = excluded.username_lower,
	name           = excluded.name,
	account_type   = excluded.account_type,
	access_token   = excluded.access_token,
	expires_at     = excluded.expires_at,
	is_default     = 1,
	updated_at     = excluded.updated_at;
`,
		acc.IGUserID, acc.AppScopedID, provider, strings.TrimSpace(acc.BaseURL), apiVer, strings.TrimSpace(acc.PageID),
		username, lower, acc.Name, acc.AccountType, acc.AccessToken, expStr, nowStr,
	)
	if err != nil {
		return fmt.Errorf("upsert account: %w", err)
	}

	return tx.Commit()
}

// GetAccount loads the specified account by username (or ig_user_id), or the default account if query is empty.
func (s *Store) GetAccount(ctx context.Context, usernameOrID string) (*Account, error) {
	q := strings.TrimPrefix(strings.TrimSpace(usernameOrID), "@")
	var row *sql.Row
	if q == "" {
		row = s.db.QueryRowContext(ctx, `
SELECT ig_user_id, app_scoped_id, provider, base_url, api_version, page_id,
       username, name, account_type, access_token, expires_at, is_default, updated_at
FROM accounts
ORDER BY is_default DESC, updated_at DESC
LIMIT 1;`)
	} else {
		row = s.db.QueryRowContext(ctx, `
SELECT ig_user_id, app_scoped_id, provider, base_url, api_version, page_id,
       username, name, account_type, access_token, expires_at, is_default, updated_at
FROM accounts
WHERE username_lower = ? OR ig_user_id = ?
LIMIT 1;`, strings.ToLower(q), q)
	}

	acc, err := scanAccount(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			if q == "" {
				return nil, ErrNoAccountLoggedIn
			}
			return nil, fmt.Errorf("%w: %s", ErrAccountNotFound, usernameOrID)
		}
		return nil, err
	}
	return acc, nil
}

// DeleteAccount deletes an account (triggering ON DELETE CASCADE across contacts & conversations).
// It returns remainingAccountsCount so the caller can remove the DB files entirely when 0 accounts remain.
func (s *Store) DeleteAccount(ctx context.Context, igUserID string) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `DELETE FROM accounts WHERE ig_user_id = ?;`, igUserID); err != nil {
		return 0, fmt.Errorf("delete account: %w", err)
	}

	var remaining int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM accounts;`).Scan(&remaining); err != nil {
		return 0, fmt.Errorf("count accounts: %w", err)
	}

	if remaining > 0 {
		// Ensure one account remains marked default
		_, err := tx.ExecContext(ctx, `
UPDATE accounts
SET is_default = 1
WHERE ig_user_id = (
	SELECT ig_user_id FROM accounts ORDER BY is_default DESC, updated_at DESC LIMIT 1
);`)
		if err != nil {
			return 0, fmt.Errorf("reassign default account: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, err
	}

	if remaining > 0 {
		// Reclaim and scrub freed pages when DB file stays on disk
		_, _ = s.db.ExecContext(ctx, `VACUUM;`)
	}
	return remaining, nil
}

func scanAccount(row *sql.Row) (*Account, error) {
	var (
		acc       Account
		expStr    string
		updStr    string
		isDefault int
	)
	err := row.Scan(
		&acc.IGUserID, &acc.AppScopedID, &acc.Provider, &acc.BaseURL, &acc.APIVersion, &acc.PageID,
		&acc.Username, &acc.Name, &acc.AccountType, &acc.AccessToken, &expStr, &isDefault, &updStr,
	)
	if err != nil {
		return nil, err
	}
	acc.IsDefault = isDefault == 1
	if expStr != "" {
		if t, err := time.Parse(time.RFC3339, expStr); err == nil {
			acc.ExpiresAt = t
		}
	}
	if updStr != "" {
		if t, err := time.Parse(time.RFC3339, updStr); err == nil {
			acc.UpdatedAt = t
		}
	}
	return &acc, nil
}
