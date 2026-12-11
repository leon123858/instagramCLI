package store

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestStorePermissionsCascadeAndIsReadStateMachine(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "igcli.db")

	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer st.Close()

	info, err := os.Stat(dbPath)
	if err != nil {
		t.Fatalf("stat db: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("expected 0600 db permission, got %o", perm)
	}

	acc := Account{
		IGUserID:    "ig_100",
		AppScopedID: "app_100",
		Username:    "my_creator",
		AccessToken: "secret_token_123",
	}
	if err := st.UpsertAccount(ctx, acc); err != nil {
		t.Fatalf("UpsertAccount: %v", err)
	}

	t1 := time.Date(2026, 12, 11, 1, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	t3 := t1.Add(10 * time.Minute)

	// 1. Sync: fan_alice sent message (unread), fan_bob last message was sent by self (read)
	err = st.UpsertSyncedConversations(ctx, "ig_100", []SyncedConversationInput{
		{
			ConversationID:      "conv_alice",
			ParticipantIGSID:    "igsid_alice",
			ParticipantUsername: "Fan_Alice",
			UpdatedTime:         t2,
			LastMessageID:       "m_alice_1",
			LastMessageText:     "你好！想合作",
			LastMessageAt:       t2,
			LastSenderIGSID:     "igsid_alice",
			LastSenderIsSelf:    false,
		},
		{
			ConversationID:      "conv_bob",
			ParticipantIGSID:    "igsid_bob",
			ParticipantUsername: "fan_bob",
			UpdatedTime:         t1,
			LastMessageID:       "m_bob_reply",
			LastMessageText:     "不客氣！",
			LastMessageAt:       t1,
			LastSenderIGSID:     "ig_100",
			LastSenderIsSelf:    true,
		},
	})
	if err != nil {
		t.Fatalf("UpsertSyncedConversations: %v", err)
	}

	// Unread list should ONLY contain conv_alice
	unread, err := st.ListConversations(ctx, "ig_100", 10, true)
	if err != nil {
		t.Fatalf("ListConversations unread: %v", err)
	}
	if len(unread) != 1 || unread[0].ConversationID != "conv_alice" || unread[0].IsRead {
		t.Fatalf("expected 1 unread conversation (conv_alice), got %+v", unread)
	}

	// Search by @username (case-insensitive)
	found, err := st.SearchTarget(ctx, "ig_100", "@fan_alice")
	if err != nil {
		t.Fatalf("SearchTarget @fan_alice: %v", err)
	}
	if found.IGSID != "igsid_alice" || found.ConversationID != "conv_alice" || found.IsRead {
		t.Fatalf("unexpected SearchTarget result: %+v", found)
	}

	// 2. Mark conv_alice read at m_alice_1
	if err := st.MarkConversationRead(ctx, "ig_100", "conv_alice", "m_alice_1", t2); err != nil {
		t.Fatalf("MarkConversationRead: %v", err)
	}

	// Re-sync with identical latest message m_alice_1 -> should STAY is_read = true!
	err = st.UpsertSyncedConversations(ctx, "ig_100", []SyncedConversationInput{
		{
			ConversationID:      "conv_alice",
			ParticipantIGSID:    "igsid_alice",
			ParticipantUsername: "Fan_Alice",
			UpdatedTime:         t2,
			LastMessageID:       "m_alice_1",
			LastMessageText:     "你好！想合作",
			LastMessageAt:       t2,
			LastSenderIGSID:     "igsid_alice",
			LastSenderIsSelf:    false,
		},
	})
	if err != nil {
		t.Fatalf("re-sync: %v", err)
	}
	unreadAfterMark, err := st.ListConversations(ctx, "ig_100", 10, true)
	if err != nil || len(unreadAfterMark) != 0 {
		t.Fatalf("expected 0 unread after mark + re-sync, got %+v (err=%v)", unreadAfterMark, err)
	}

	// 3. Fan Alice sends a new message m_alice_2 -> is_read MUST flip back to false, while LastSeenMessageID stays m_alice_1!
	err = st.UpsertSyncedConversations(ctx, "ig_100", []SyncedConversationInput{
		{
			ConversationID:      "conv_alice",
			ParticipantIGSID:    "igsid_alice",
			ParticipantUsername: "Fan_Alice",
			UpdatedTime:         t3,
			LastMessageID:       "m_alice_2",
			LastMessageText:     "請問有收到嗎？",
			LastMessageAt:       t3,
			LastSenderIGSID:     "igsid_alice",
			LastSenderIsSelf:    false,
		},
	})
	if err != nil {
		t.Fatalf("sync new msg: %v", err)
	}
	foundAfterNew, err := st.SearchTarget(ctx, "ig_100", "fan_alice")
	if err != nil {
		t.Fatalf("SearchTarget after new msg: %v", err)
	}
	if foundAfterNew.IsRead || foundAfterNew.LastSeenMessageID != "m_alice_1" {
		t.Fatalf("expected IsRead=false and LastSeenMessageID=m_alice_1, got %+v", foundAfterNew)
	}

	// 4. Logout / DeleteAccount -> remaining == 0 -> RemoveAllFiles cleans up everything
	remaining, err := st.DeleteAccount(ctx, "ig_100")
	if err != nil || remaining != 0 {
		t.Fatalf("DeleteAccount failed: remaining=%d err=%v", remaining, err)
	}
	if err := st.RemoveAllFiles(); err != nil {
		t.Fatalf("RemoveAllFiles: %v", err)
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("expected db file removed on final logout, got err=%v", err)
	}

	// 5. Regression: OpenExisting on non-existent DB must return ErrNoAccountLoggedIn WITHOUT creating a file
	if _, err := OpenExisting(ctx, dbPath); err != ErrNoAccountLoggedIn {
		t.Fatalf("expected ErrNoAccountLoggedIn from OpenExisting, got %v", err)
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("OpenExisting must NOT create an empty db file on disk")
	}
}

func TestStoreRegressionUsernamePreservationAndAccountIDSwitch(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "reg.db")
	st, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	// Account logs in under ID 1, then re-logs with same username under canonical ID 2 (must not hit UNIQUE error)
	if err := st.UpsertAccount(ctx, Account{IGUserID: "id_v1", Username: "same_handle", AccessToken: "tok1"}); err != nil {
		t.Fatalf("UpsertAccount 1: %v", err)
	}
	if err := st.UpsertAccount(ctx, Account{IGUserID: "id_v2", Username: "same_handle", AccessToken: "tok2"}); err != nil {
		t.Fatalf("UpsertAccount 2 (same username, new ID) failed: %v", err)
	}

	now := time.Now().UTC()
	// First sync has full username "fan_real"; second sync omits username ("") -> must NOT overwrite "fan_real" with IGSID!
	if err := st.UpsertSyncedConversations(ctx, "id_v2", []SyncedConversationInput{{
		ConversationID:      "c1",
		ParticipantIGSID:    "9990001",
		ParticipantUsername: "fan_real",
		UpdatedTime:         now,
		LastMessageID:       "m1",
		LastMessageText:     "hi",
	}}); err != nil {
		t.Fatalf("sync 1: %v", err)
	}
	if err := st.UpsertSyncedConversations(ctx, "id_v2", []SyncedConversationInput{{
		ConversationID:      "c1",
		ParticipantIGSID:    "9990001",
		ParticipantUsername: "",
		UpdatedTime:         now,
		LastMessageID:       "m1",
		LastMessageText:     "hi",
	}}); err != nil {
		t.Fatalf("sync 2: %v", err)
	}

	res, err := st.SearchTarget(ctx, "id_v2", "@fan_real")
	if err != nil || res.Username != "fan_real" {
		t.Fatalf("expected @fan_real preserved across partial sync, got res=%+v err=%v", res, err)
	}
}
