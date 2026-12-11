package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.leon123858.instagramCLI/internal/graph"
	"github.leon123858.instagramCLI/internal/store"
)

func TestUnifiedLoginPreservesLegacyAccount(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "legacy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	legacy := store.Account{IGUserID: "123", Username: "creator", Provider: "instagram", AccessToken: "legacy-token"}
	if err := st.UpsertAccount(ctx, legacy); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name     string
		response string
		code     graph.ErrorKind
		message  string
	}{
		{"no accounts", `{"data":[]}`, graph.ErrKindPermission, "instagram_basic"},
		{"same ID", `{"data":[{"id":"123","username":"renamed"}]}`, graph.ErrKindValidation, "--db-path"},
		{"same username", `{"data":[{"id":"456","username":"creator"}]}`, graph.ErrKindValidation, "--db-path"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(tc.response))
			}))
			defer srv.Close()
			svc := NewAuthService(st, srv.Client())
			_, err := svc.Login(ctx, LoginOptions{Token: "mock-token", BaseURL: srv.URL})
			var appErr *AppError
			if !errors.As(err, &appErr) || appErr.Code != tc.code || !strings.Contains(appErr.Message, tc.message) {
				t.Fatalf("unexpected login result: %v", err)
			}
			saved, err := st.GetAccount(ctx, "")
			if err != nil || saved.Provider != legacy.Provider || saved.AccessToken != legacy.AccessToken || saved.Username != legacy.Username {
				t.Fatalf("legacy default account changed (lookup error: %v)", err)
			}
		})
	}
}

func TestInboxServiceFullLifecycleWithMockGraphAPI(t *testing.T) {
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

	var (
		conversationsCalls atomic.Int32
		markCalls          atomic.Int32
		sendCalls          atomic.Int32
		aliceLatestMsgID   = "m_alice_1"
		aliceLatestMsgText = "第一封粉絲來信"
		aliceUpdatedAt     = "2026-12-11T11:50:00+0000" // 10 mins ago
		markWindowExpired  = false
	)

	mux := http.NewServeMux()

	mux.HandleFunc("/v27.0/me/assigned_instagram_accounts", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(graph.InstagramAccountList{Data: []graph.InstagramAccount{{ID: "ig_creator_888", Username: "leon_creator"}}})
	})

	// Multi-page conversations mock ordered by updated_time DESC:
	// Page 1: conv_alice (10m ago, fan msg), conv_bob (20m ago, self msg)
	// Page 2: conv_old (120m ago, fan msg -> outside --since-minutes 30!)
	// Page 3: should NEVER be fetched when --since-minutes 30 stops early on Page 2!
	mux.HandleFunc("/v27.0/ig_creator_888/conversations", func(w http.ResponseWriter, r *http.Request) {
		conversationsCalls.Add(1)
		after := r.URL.Query().Get("after")
		switch after {
		case "":
			_ = json.NewEncoder(w).Encode(graph.ConversationListResponse{
				Data: []graph.Conversation{
					{
						ID:          "conv_alice",
						UpdatedTime: aliceUpdatedAt,
						Participants: graph.ParticipantList{
							Data: []graph.Participant{
								{ID: "ig_creator_888", Username: "leon_creator"},
								{ID: "igsid_alice", Username: "fan_alice"},
							},
						},
						Messages: graph.MessageList{
							Data: []graph.Message{
								{
									ID:          aliceLatestMsgID,
									CreatedTime: aliceUpdatedAt,
									From:        graph.Participant{ID: "igsid_alice", Username: "fan_alice"},
									Message:     aliceLatestMsgText,
								},
							},
						},
					},
					{
						ID:          "conv_bob",
						UpdatedTime: "2026-12-11T11:40:00+0000", // 20m ago
						Participants: graph.ParticipantList{
							Data: []graph.Participant{
								{ID: "ig_creator_888", Username: "leon_creator"},
								{ID: "igsid_bob", Username: "fan_bob"},
							},
						},
						Messages: graph.MessageList{
							Data: []graph.Message{
								{
									// Sent using ig_creator_888 to verify dual-ID self recognition!
									ID:          "m_bob_self",
									CreatedTime: "2026-12-11T11:40:00+0000",
									From:        graph.Participant{ID: "ig_creator_888", Username: "leon_creator"},
									Message:     "我已經在手機回過 Bob 了",
								},
							},
						},
					},
				},
				Paging: &graph.Paging{
					Cursors: graph.PagingCursors{After: "cursor_page_2"},
					Next:    "https://mock/page2",
				},
			})
		case "cursor_page_2":
			_ = json.NewEncoder(w).Encode(graph.ConversationListResponse{
				Data: []graph.Conversation{
					{
						ID:          "conv_charlie_old",
						UpdatedTime: "2026-12-11T10:00:00+0000", // 120m ago (< cutoff of 30m!)
						Participants: graph.ParticipantList{
							Data: []graph.Participant{
								{ID: "ig_creator_888", Username: "leon_creator"},
								{ID: "igsid_charlie", Username: "fan_charlie"},
							},
						},
						Messages: graph.MessageList{
							Data: []graph.Message{
								{
									ID:          "m_charlie_1",
									CreatedTime: "2026-12-11T10:00:00+0000",
									From:        graph.Participant{ID: "igsid_charlie", Username: "fan_charlie"},
									Message:     "兩小時前的訊息",
								},
							},
						},
					},
				},
				Paging: &graph.Paging{
					Cursors: graph.PagingCursors{After: "cursor_page_3_should_not_be_called"},
					Next:    "https://mock/page3",
				},
			})
		default:
			t.Errorf("unexpected pagination call with cursor %q (early stop failed!)", after)
			_ = json.NewEncoder(w).Encode(graph.ConversationListResponse{})
		}
	})

	mux.HandleFunc("/v27.0/conv_alice", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(graph.Conversation{
			ID:          "conv_alice",
			UpdatedTime: aliceUpdatedAt,
			Participants: graph.ParticipantList{
				Data: []graph.Participant{
					{ID: "ig_creator_888", Username: "leon_creator"},
					{ID: "igsid_alice", Username: "fan_alice"},
				},
			},
			Messages: graph.MessageList{
				// Meta returns newest-first
				Data: []graph.Message{
					{
						ID:          "m_alice_2",
						CreatedTime: "2026-12-11T11:55:00+0000",
						From:        graph.Participant{ID: "igsid_alice", Username: "fan_alice"},
						Message:     "補充問一下價格～",
					},
					{
						ID:          "m_alice_1",
						CreatedTime: "2026-12-11T11:50:00+0000",
						From:        graph.Participant{ID: "igsid_alice", Username: "fan_alice"},
						Message:     "第一封粉絲來信",
					},
				},
			},
		})
	})

	mux.HandleFunc("/v27.0/ig_creator_888/messages", func(w http.ResponseWriter, r *http.Request) {
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if payload["sender_action"] == "mark_seen" {
			markCalls.Add(1)
			if markWindowExpired {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"error": map[string]any{
						"message":       "Outside 24h window",
						"code":          10,
						"error_subcode": 2534022,
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"recipient_id": "igsid_alice"})
			return
		}
		sendCalls.Add(1)
		_ = json.NewEncoder(w).Encode(graph.SendMessageResponse{
			RecipientID: "igsid_alice",
			MessageID:   "m_reply_999",
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	dbPath := filepath.Join(t.TempDir(), "igcli.db")
	st, err := store.Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	authSvc := NewAuthService(st, srv.Client())
	inboxSvc := NewInboxService(st, srv.Client())
	inboxSvc.SetClock(func() time.Time { return fixedNow })

	// 1. Login with official IG Token
	accInfo, err := authSvc.Login(ctx, LoginOptions{
		Token:   "IGQVJ_REAL_LOOKING_TEST_TOKEN_1234",
		BaseURL: srv.URL,
	})
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}
	if accInfo.Username != "leon_creator" || accInfo.TokenMasked == "IGQVJ_REAL_LOOKING_TEST_TOKEN_1234" {
		t.Fatalf("unexpected AccountInfo (token should be masked): %+v", accInfo)
	}

	// 2. List with --since-minutes 30 (should fetch Page 1, hit cutoff on Page 2 without calling Page 3!)
	listRes, err := inboxSvc.List(ctx, ListOptions{
		Sync:       SyncOptions{SinceMinutes: 30},
		ListLimit:  10,
		UnreadOnly: true,
	})
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if !listRes.Sync.StoppedBySinceCutoff || listRes.Sync.PagesFetched != 2 || listRes.Sync.ScannedConversations != 2 {
		t.Fatalf("unexpected sync summary: %+v", listRes.Sync)
	}
	// Only conv_alice should be unread (conv_bob's last msg was sent by self via ig_creator_888!)
	if len(listRes.Conversations) != 1 || listRes.Conversations[0].ParticipantUsername != "fan_alice" {
		t.Fatalf("expected only fan_alice unread, got %+v", listRes.Conversations)
	}

	// 3. Mark @fan_alice as read (at m_alice_1)
	markRes, err := inboxSvc.Mark(ctx, MarkOptions{Target: "@fan_alice"})
	if err != nil {
		t.Fatalf("Mark failed: %v", err)
	}
	if !markRes.RemoteMarkedSeen || !markRes.LocalMarkedRead || markRes.MarkedMessageID != "m_alice_1" {
		t.Fatalf("unexpected MarkResult: %+v", markRes)
	}

	// 4. Fan Alice sends a 2nd message m_alice_2! Call Read(@fan_alice, m=5)
	aliceLatestMsgID = "m_alice_2"
	aliceLatestMsgText = "補充問一下價格～"
	aliceUpdatedAt = "2026-12-11T11:55:00+0000"

	readRes, err := inboxSvc.Read(ctx, ReadOptions{
		Target:       "@fan_alice",
		Sync:         SyncOptions{Limit: 2},
		MessageLimit: 5,
	})
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if len(readRes.Messages) != 2 {
		t.Fatalf("expected 2 messages, got %+v", readRes.Messages)
	}
	// Message[0] is m_alice_1 -> MUST be tagged IsLastSeen = true!
	// Message[1] is m_alice_2 -> IsLastSeen = false!
	if readRes.Messages[0].ID != "m_alice_1" || !readRes.Messages[0].IsLastSeen {
		t.Fatalf("expected m_alice_1 to have IsLastSeen=true, got %+v", readRes.Messages[0])
	}
	if readRes.Messages[1].ID != "m_alice_2" || readRes.Messages[1].IsLastSeen {
		t.Fatalf("expected m_alice_2 to have IsLastSeen=false, got %+v", readRes.Messages[1])
	}

	// 5. Send to @fan_alice: verify it searches DB directly (ZERO extra /conversations API calls!), supports DryRun, then actually sends
	beforeConvCalls := conversationsCalls.Load()
	dryRes, err := inboxSvc.Send(ctx, SendOptions{
		Target: "@fan_alice",
		Text:   "嗨 Alice，價格是 NT$1,200 喔！",
		DryRun: true,
	})
	if err != nil {
		t.Fatalf("Send DryRun failed: %v", err)
	}
	if !dryRes.DryRun || dryRes.Sent || sendCalls.Load() != 0 || dryRes.RecipientIGSID != "igsid_alice" {
		t.Fatalf("unexpected DryRun result: %+v", dryRes)
	}

	sendRes, err := inboxSvc.Send(ctx, SendOptions{
		Target: "@fan_alice",
		Text:   "嗨 Alice，價格是 NT$1,200 喔！",
	})
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if !sendRes.Sent || sendRes.MessageID != "m_reply_999" || conversationsCalls.Load() != beforeConvCalls {
		t.Fatalf("expected direct DB search without extra conversation sync; sendRes=%+v", sendRes)
	}

	// Verify DB immediately marked conv_alice as read after our outbound message!
	postSendUnread, err := inboxSvc.List(ctx, ListOptions{
		Sync:       SyncOptions{SkipSync: true},
		UnreadOnly: true,
	})
	if err != nil || len(postSendUnread.Conversations) != 0 {
		t.Fatalf("expected 0 unread in DB after Send, got %+v (err=%v)", postSendUnread, err)
	}

	// 6. Verify Mark graceful >24h window degradation
	markWindowExpired = true
	gracefulMark, err := inboxSvc.Mark(ctx, MarkOptions{Target: "@fan_alice"})
	if err != nil {
		t.Fatalf("expected graceful fallback on >24h mark_seen, got error: %v", err)
	}
	if gracefulMark.RemoteMarkedSeen || !gracefulMark.LocalMarkedRead {
		t.Fatalf("expected RemoteMarkedSeen=false and LocalMarkedRead=true, got %+v", gracefulMark)
	}

	// 7. Logout cleans up SQLite DB completely
	logoutRes, err := authSvc.Logout(ctx, "")
	if err != nil {
		t.Fatalf("Logout failed: %v", err)
	}
	if !logoutRes.DatabaseRemoved {
		t.Fatalf("expected DatabaseRemoved=true, got %+v", logoutRes)
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("expected SQLite DB file removed on logout, got err=%v", err)
	}
}

func TestPaginationStopsWhenNextIsEmptyAndReadRejectsUnknownUnprefixedUser(t *testing.T) {
	ctx := context.Background()
	var listCalls atomic.Int32

	mux := http.NewServeMux()
	mux.HandleFunc("/v27.0/me/assigned_instagram_accounts", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(graph.InstagramAccountList{Data: []graph.InstagramAccount{{ID: "u1", Username: "creator"}}})
	})
	mux.HandleFunc("/v27.0/u1/conversations", func(w http.ResponseWriter, r *http.Request) {
		listCalls.Add(1)
		// Simulate Meta final page: cursors.after is populated, but paging.next is empty!
		_ = json.NewEncoder(w).Encode(graph.ConversationListResponse{
			Data: []graph.Conversation{
				{
					ID:          "conv_only",
					UpdatedTime: time.Now().UTC().Format("2006-01-02T15:04:05+0000"),
					Participants: graph.ParticipantList{
						Data: []graph.Participant{{ID: "fan_1", Username: "known_fan"}},
					},
				},
			},
			Paging: &graph.Paging{
				Cursors: graph.PagingCursors{After: "FINAL_PAGE_CURSOR"},
				Next:    "",
			},
		})
	})
	mux.HandleFunc("/v27.0/typo_username", func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("Read should NOT hit Graph API /v27.0/typo_username for unprefixed unknown username!")
		w.WriteHeader(http.StatusNotFound)
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	authSvc := NewAuthService(st, srv.Client())
	if _, err := authSvc.Login(ctx, LoginOptions{Token: "tok_test_12345", BaseURL: srv.URL}); err != nil {
		t.Fatalf("login: %v", err)
	}

	inboxSvc := NewInboxService(st, srv.Client())
	// Request --since-minutes 60 (maxScan=200); since paging.next=="", it MUST stop after 1 page call!
	if _, err := inboxSvc.List(ctx, ListOptions{Sync: SyncOptions{SinceMinutes: 60}}); err != nil {
		t.Fatalf("list: %v", err)
	}
	if listCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 page call when paging.next is empty, got %d", listCalls.Load())
	}

	// Reading an unknown unprefixed username ("typo_username") must fail locally with NOT_FOUND without hitting Graph API
	_, err = inboxSvc.Read(ctx, ReadOptions{
		Target: "typo_username",
		Sync:   SyncOptions{SkipSync: true},
	})
	if appErr := WrapError(err); appErr == nil || appErr.Code != graph.ErrKindNotFound {
		t.Fatalf("expected NOT_FOUND for unprefixed unknown username, got %v", err)
	}
}
