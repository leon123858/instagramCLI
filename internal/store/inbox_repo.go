package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SyncedConversationInput carries the latest snapshot of a conversation fetched during sync.
type SyncedConversationInput struct {
	ConversationID      string
	ParticipantIGSID    string
	ParticipantUsername string
	UpdatedTime         time.Time
	LastMessageID       string
	LastMessageText     string
	LastMessageAt       time.Time
	LastSenderIGSID     string
	LastSenderIsSelf    bool
}

// ConversationRecord represents a persisted conversation row in SQLite.
type ConversationRecord struct {
	AccountID           string    `json:"account_id,omitempty"`
	ConversationID      string    `json:"conversation_id"`
	ParticipantIGSID    string    `json:"participant_igsid"`
	ParticipantUsername string    `json:"participant_username"`
	UpdatedTime         time.Time `json:"updated_time"`
	LastMessageID       string    `json:"last_message_id"`
	LastMessageText     string    `json:"last_message_text"`
	LastMessageAt       time.Time `json:"last_message_at,omitempty"`
	LastSenderIGSID     string    `json:"last_sender_igsid,omitempty"`
	LastSenderIsSelf    bool      `json:"last_sender_is_self"`
	LastSeenMessageID   string    `json:"last_seen_message_id,omitempty"`
	LastSeenAt          time.Time `json:"last_seen_at,omitempty"`
	IsRead              bool      `json:"is_read"`
}

// SearchResult represents a resolved recipient/conversation from the SQLite database.
type SearchResult struct {
	IGSID             string
	Username          string
	ConversationID    string
	LastMessageID     string
	LastMessageAt     time.Time
	LastSenderIsSelf  bool
	LastSeenMessageID string
	IsRead            bool
}

// UpsertSyncedConversations atomically updates contacts and conversations during `sync`.
// Read state rule:
//   - If LastSenderIsSelf == true -> is_read = 1
//   - Else if existing LastSeenMessageID != "" && existing LastSeenMessageID == LastMessageID -> is_read = 1
//   - Else if LastMessageID == "" -> is_read = 1
//   - Otherwise -> is_read = 0
func (s *Store) UpsertSyncedConversations(ctx context.Context, accountID string, items []SyncedConversationInput) error {
	if len(items) == 0 {
		return nil
	}
	nowStr := time.Now().UTC().Format(time.RFC3339)

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin sync tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	for _, item := range items {
		convID := strings.TrimSpace(item.ConversationID)
		if convID == "" {
			continue
		}

		pIGSID := strings.TrimSpace(item.ParticipantIGSID)
		pUser := strings.TrimPrefix(strings.TrimSpace(item.ParticipantUsername), "@")

		// 1. Upsert participant info into contacts table
		if pIGSID != "" {
			if pUser != "" {
				// Ensure no stale IGSID retains this exact username_lower after a handle rename
				_, err := tx.ExecContext(ctx, `
DELETE FROM contacts
WHERE account_id = ? AND username_lower = ? AND igsid != ?;
`, accountID, strings.ToLower(pUser), pIGSID)
				if err != nil {
					return fmt.Errorf("deduplicate contact username %s: %w", pUser, err)
				}
			}
			insertUser := pUser
			if insertUser == "" {
				insertUser = pIGSID
			}
			_, err := tx.ExecContext(ctx, `
INSERT INTO contacts (account_id, igsid, username, username_lower, conversation_id, updated_at)
VALUES (?, ?, ?, ?, ?, ?)
ON CONFLICT(account_id, igsid) DO UPDATE SET
	username        = CASE WHEN ? != '' THEN ? ELSE contacts.username END,
	username_lower  = CASE WHEN ? != '' THEN ? ELSE contacts.username_lower END,
	conversation_id = excluded.conversation_id,
	updated_at      = excluded.updated_at;
`, accountID, pIGSID, insertUser, strings.ToLower(insertUser), convID, nowStr,
				pUser, pUser, strings.ToLower(pUser), strings.ToLower(pUser))
			if err != nil {
				return fmt.Errorf("upsert contact %s: %w", pIGSID, err)
			}
		}

		// 2. Check existing last_seen_message_id so we compute is_read accurately
		var existingSeenID, existingSeenAt string
		err := tx.QueryRowContext(ctx, `
SELECT last_seen_message_id, last_seen_at
FROM conversations
WHERE account_id = ? AND conversation_id = ?;
`, accountID, convID).Scan(&existingSeenID, &existingSeenAt)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("read existing conversation %s: %w", convID, err)
		}

		isRead := computeIsRead(item.LastSenderIsSelf, item.LastMessageID, existingSeenID)

		updStr := formatTimeUTC(item.UpdatedTime)
		if updStr == "" {
			updStr = nowStr
		}
		lastMsgAtStr := formatTimeUTC(item.LastMessageAt)
		selfInt := 0
		if item.LastSenderIsSelf {
			selfInt = 1
		}
		readInt := 0
		if isRead {
			readInt = 1
		}

		_, err = tx.ExecContext(ctx, `
INSERT INTO conversations (
	account_id, conversation_id, participant_igsid, participant_username,
	updated_time, last_message_id, last_message_text, last_message_at,
	last_sender_igsid, last_sender_is_self, last_seen_message_id, last_seen_at, is_read
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(account_id, conversation_id) DO UPDATE SET
	participant_igsid    = CASE WHEN excluded.participant_igsid != '' THEN excluded.participant_igsid ELSE conversations.participant_igsid END,
	participant_username = CASE WHEN excluded.participant_username != '' THEN excluded.participant_username ELSE conversations.participant_username END,
	updated_time         = excluded.updated_time,
	last_message_id      = excluded.last_message_id,
	last_message_text    = excluded.last_message_text,
	last_message_at      = excluded.last_message_at,
	last_sender_igsid    = excluded.last_sender_igsid,
	last_sender_is_self  = excluded.last_sender_is_self,
	is_read              = excluded.is_read;
`,
			accountID, convID, pIGSID, pUser,
			updStr, item.LastMessageID, item.LastMessageText, lastMsgAtStr,
			item.LastSenderIGSID, selfInt, existingSeenID, existingSeenAt, readInt,
		)
		if err != nil {
			return fmt.Errorf("upsert conversation %s: %w", convID, err)
		}
	}

	return tx.Commit()
}

func computeIsRead(lastSenderIsSelf bool, lastMessageID, lastSeenMessageID string) bool {
	if lastMessageID == "" {
		return true
	}
	if lastSenderIsSelf {
		return true
	}
	if lastSeenMessageID != "" && lastSeenMessageID == lastMessageID {
		return true
	}
	return false
}

// ListConversations queries stored conversations ordered by updated_time DESC,
// optionally filtering only unread threads (is_read = 0).
func (s *Store) ListConversations(ctx context.Context, accountID string, limit int, unreadOnly bool) ([]ConversationRecord, error) {
	if limit <= 0 {
		limit = 20
	}
	onlyUnreadInt := 0
	if unreadOnly {
		onlyUnreadInt = 1
	}

	rows, err := s.db.QueryContext(ctx, `
SELECT conversation_id, participant_igsid, participant_username, updated_time,
       last_message_id, last_message_text, last_message_at,
       last_sender_igsid, last_sender_is_self, last_seen_message_id, last_seen_at, is_read
FROM conversations
WHERE account_id = ? AND (? = 0 OR is_read = 0)
ORDER BY updated_time DESC, conversation_id ASC
LIMIT ?;
`, accountID, onlyUnreadInt, limit)
	if err != nil {
		return nil, fmt.Errorf("query conversations: %w", err)
	}
	defer rows.Close()

	var out []ConversationRecord
	for rows.Next() {
		var (
			rec                  ConversationRecord
			updStr, msgAt, seenAt string
			selfInt, readInt     int
		)
		if err := rows.Scan(
			&rec.ConversationID, &rec.ParticipantIGSID, &rec.ParticipantUsername, &updStr,
			&rec.LastMessageID, &rec.LastMessageText, &msgAt,
			&rec.LastSenderIGSID, &selfInt, &rec.LastSeenMessageID, &seenAt, &readInt,
		); err != nil {
			return nil, fmt.Errorf("scan conversation: %w", err)
		}
		rec.AccountID = accountID
		rec.UpdatedTime = parseTimeUTC(updStr)
		rec.LastMessageAt = parseTimeUTC(msgAt)
		rec.LastSeenAt = parseTimeUTC(seenAt)
		rec.LastSenderIsSelf = selfInt == 1
		rec.IsRead = readInt == 1
		out = append(out, rec)
	}
	return out, rows.Err()
}

// SearchTarget resolves a username (@username / username), igsid:<id>, conv:<id>, or conversation_id
// from local SQLite contacts & conversations tables into the IDs needed for Send / Mark / Read.
func (s *Store) SearchTarget(ctx context.Context, accountID, rawQuery string) (*SearchResult, error) {
	q := strings.TrimSpace(rawQuery)
	if q == "" {
		return nil, fmt.Errorf("%w: empty target", ErrTargetNotFound)
	}

	// Explicit igsid:<id> prefix
	if strings.HasPrefix(strings.ToLower(q), "igsid:") {
		igsid := strings.TrimSpace(q[len("igsid:"):])
		if igsid == "" {
			return nil, fmt.Errorf("%w: empty igsid", ErrTargetNotFound)
		}
		if res, err := s.searchByIGSID(ctx, accountID, igsid); err == nil {
			return res, nil
		}
		return &SearchResult{IGSID: igsid}, nil
	}

	// Explicit conv:<id> prefix
	if strings.HasPrefix(strings.ToLower(q), "conv:") {
		convID := strings.TrimSpace(q[len("conv:"):])
		return s.searchByConversationID(ctx, accountID, convID)
	}

	cleanUser := strings.TrimPrefix(q, "@")
	lowerUser := strings.ToLower(cleanUser)

	// 1. Primary lookup: by username_lower in contacts LEFT JOIN conversations
	row := s.db.QueryRowContext(ctx, `
SELECT c.igsid, c.username, COALESCE(v.conversation_id, c.conversation_id),
       COALESCE(v.last_message_id, ''), COALESCE(v.last_message_at, ''),
       COALESCE(v.last_sender_is_self, 0), COALESCE(v.last_seen_message_id, ''), COALESCE(v.is_read, 0)
FROM contacts c
LEFT JOIN conversations v
  ON v.account_id = c.account_id
 AND (v.conversation_id = c.conversation_id OR v.participant_igsid = c.igsid)
WHERE c.account_id = ? AND c.username_lower = ?
ORDER BY COALESCE(v.updated_time, c.updated_at) DESC
LIMIT 1;
`, accountID, lowerUser)

	if res, err := scanSearchResult(row); err == nil {
		return res, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}

	// 2. Fallback: if user passed a raw conversation_id or raw igsid stored in DB
	if !strings.HasPrefix(q, "@") {
		if res, err := s.searchByConversationID(ctx, accountID, q); err == nil {
			return res, nil
		}
		if res, err := s.searchByIGSID(ctx, accountID, q); err == nil {
			return res, nil
		}
	}

	return nil, fmt.Errorf("%w: %q (hint: run `igcli list` first to sync recent conversations)", ErrTargetNotFound, rawQuery)
}

func (s *Store) searchByConversationID(ctx context.Context, accountID, convID string) (*SearchResult, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT participant_igsid, participant_username, conversation_id,
       last_message_id, last_message_at, last_sender_is_self, last_seen_message_id, is_read
FROM conversations
WHERE account_id = ? AND conversation_id = ?
LIMIT 1;
`, accountID, convID)
	res, err := scanSearchResult(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: conversation %q", ErrTargetNotFound, convID)
		}
		return nil, err
	}
	return res, nil
}

func (s *Store) searchByIGSID(ctx context.Context, accountID, igsid string) (*SearchResult, error) {
	row := s.db.QueryRowContext(ctx, `
SELECT c.igsid, c.username, COALESCE(v.conversation_id, c.conversation_id),
       COALESCE(v.last_message_id, ''), COALESCE(v.last_message_at, ''),
       COALESCE(v.last_sender_is_self, 0), COALESCE(v.last_seen_message_id, ''), COALESCE(v.is_read, 0)
FROM contacts c
LEFT JOIN conversations v
  ON v.account_id = c.account_id
 AND (v.conversation_id = c.conversation_id OR v.participant_igsid = c.igsid)
WHERE c.account_id = ? AND c.igsid = ?
ORDER BY COALESCE(v.updated_time, c.updated_at) DESC
LIMIT 1;
`, accountID, igsid)
	res, err := scanSearchResult(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: igsid %q", ErrTargetNotFound, igsid)
		}
		return nil, err
	}
	return res, nil
}

func scanSearchResult(row *sql.Row) (*SearchResult, error) {
	var (
		res             SearchResult
		msgAtStr        string
		selfInt, readInt int
	)
	if err := row.Scan(
		&res.IGSID, &res.Username, &res.ConversationID,
		&res.LastMessageID, &msgAtStr, &selfInt, &res.LastSeenMessageID, &readInt,
	); err != nil {
		return nil, err
	}
	res.LastMessageAt = parseTimeUTC(msgAtStr)
	res.LastSenderIsSelf = selfInt == 1
	res.IsRead = readInt == 1
	return &res, nil
}

// MarkConversationRead updates last_seen_message_id, last_seen_at, and sets is_read = 1
// when seenMessageID matches the latest message (or when last_message_id is empty/updated).
func (s *Store) MarkConversationRead(ctx context.Context, accountID, conversationID, seenMessageID string, seenAt time.Time) error {
	if strings.TrimSpace(conversationID) == "" {
		return nil
	}
	seenAtStr := formatTimeUTC(seenAt)
	if seenAtStr == "" {
		seenAtStr = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE conversations
SET last_seen_message_id = CASE WHEN ? != '' THEN ? ELSE last_message_id END,
    last_seen_at         = ?,
    is_read              = CASE
                             WHEN ? = '' OR last_message_id = '' OR last_message_id = ? OR last_sender_is_self = 1 THEN 1
                             ELSE is_read
                           END
WHERE account_id = ? AND conversation_id = ?;
`, seenMessageID, seenMessageID, seenAtStr, seenMessageID, seenMessageID, accountID, conversationID)
	if err != nil {
		return fmt.Errorf("mark conversation read: %w", err)
	}
	return nil
}

// RecordOutboundMessage updates the conversation row after we send a DM so the latest message is ours and is_read = 1.
func (s *Store) RecordOutboundMessage(ctx context.Context, accountID, conversationID, selfIGSID, messageID, text string, sentAt time.Time) error {
	if strings.TrimSpace(conversationID) == "" {
		return nil
	}
	ts := formatTimeUTC(sentAt)
	if ts == "" {
		ts = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE conversations
SET updated_time        = ?,
    last_message_id     = CASE WHEN ? != '' THEN ? ELSE last_message_id END,
    last_message_text   = ?,
    last_message_at     = ?,
    last_sender_igsid   = ?,
    last_sender_is_self = 1,
    is_read             = 1
WHERE account_id = ? AND conversation_id = ?;
`, ts, messageID, messageID, text, ts, selfIGSID, accountID, conversationID)
	if err != nil {
		return fmt.Errorf("record outbound message: %w", err)
	}
	return nil
}

func formatTimeUTC(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func parseTimeUTC(s string) time.Time {
	if strings.TrimSpace(s) == "" {
		return time.Time{}
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC()
	}
	return time.Time{}
}
