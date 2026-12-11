package graph

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientEndpointsAndPayloads(t *testing.T) {
	var lastMarkBody map[string]any
	var lastSendBody map[string]any

	mux := http.NewServeMux()
	mux.HandleFunc("/v27.0/me/assigned_instagram_accounts", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"message": "Invalid OAuth access token", "code": 190},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(InstagramAccountList{Data: []InstagramAccount{{ID: "17841400001", Username: "creator_leon"}}})
	})

	mux.HandleFunc("/v27.0/17841400001/conversations", func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("platform"); got != "instagram" {
			t.Errorf("expected platform=instagram, got %q", got)
		}
		_ = json.NewEncoder(w).Encode(ConversationListResponse{
			Data: []Conversation{
				{
					ID:          "conv_1",
					UpdatedTime: "2026-12-11T02:00:00+0000",
					Participants: ParticipantList{
						Data: []Participant{
							{ID: "17841400001", Username: "creator_leon"},
							{ID: "fan_igsid_1", Username: "fan_alice"},
						},
					},
					Messages: MessageList{
						Data: []Message{
							{
								ID:          "msg_latest",
								CreatedTime: "2026-12-11T02:00:00+0000",
								From:        Participant{ID: "fan_igsid_1", Username: "fan_alice"},
								Message:     "嗨！請問還有名額嗎？",
							},
						},
					},
				},
			},
		})
	})

	mux.HandleFunc("/v27.0/conv_1", func(w http.ResponseWriter, r *http.Request) {
		fields := r.URL.Query().Get("fields")
		if !strings.Contains(fields, "messages.limit(5)") {
			t.Errorf("expected messages.limit(5) in fields, got %q", fields)
		}
		_ = json.NewEncoder(w).Encode(Conversation{
			ID:          "conv_1",
			UpdatedTime: "2026-12-11T02:00:00+0000",
			Messages: MessageList{
				Data: []Message{
					{ID: "m2", CreatedTime: "2026-12-11T02:00:00+0000", From: Participant{ID: "fan_igsid_1", Username: "fan_alice"}, Message: "第二句"},
					{ID: "m1", CreatedTime: "2026-12-11T01:59:00+0000", From: Participant{ID: "fan_igsid_1", Username: "fan_alice"}, Message: "第一句"},
				},
			},
		})
	})

	mux.HandleFunc("/v27.0/17841400001/messages", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		if body["sender_action"] == "mark_seen" {
			lastMarkBody = body
			_ = json.NewEncoder(w).Encode(map[string]any{"recipient_id": "fan_igsid_1"})
			return
		}
		lastSendBody = body
		_ = json.NewEncoder(w).Encode(SendMessageResponse{
			RecipientID: "fan_igsid_1",
			MessageID:   "m_sent_1",
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := NewClient(ClientConfig{
		BaseURL:     srv.URL,
		IGAccountID: "17841400001",
		AccessToken: "test-token",
	})

	ctx := context.Background()

	accounts, err := client.ListAssignedInstagramAccounts(ctx, "")
	if err != nil {
		t.Fatalf("ListAssignedInstagramAccounts failed: %v", err)
	}
	if len(accounts.Data) != 1 || accounts.Data[0].ID != "17841400001" {
		t.Fatalf("unexpected accounts: %+v", accounts)
	}

	convs, err := client.ListConversations(ctx, 10, "")
	if err != nil || len(convs.Data) != 1 {
		t.Fatalf("ListConversations failed: %v, data=%+v", err, convs)
	}

	conv, err := client.GetConversationMessages(ctx, "conv_1", 5)
	if err != nil || len(conv.Messages.Data) != 2 {
		t.Fatalf("GetConversationMessages failed: %v", err)
	}

	// Verify mark_seen sends strictly isolated payload (no "message" key)
	if err := client.MarkSeen(ctx, "fan_igsid_1"); err != nil {
		t.Fatalf("MarkSeen failed: %v", err)
	}
	if _, hasMsg := lastMarkBody["message"]; hasMsg {
		t.Fatalf("mark_seen payload must NOT include message field: %+v", lastMarkBody)
	}

	// Verify SendTextMessage with HUMAN_AGENT tag
	sent, err := client.SendTextMessage(ctx, SendMessageRequest{
		RecipientIGSID: "fan_igsid_1",
		Text:           "收到，已經幫你保留！",
		HumanAgent:     true,
	})
	if err != nil || sent.MessageID != "m_sent_1" {
		t.Fatalf("SendTextMessage failed: %v, resp=%+v", err, sent)
	}
	if lastSendBody["tag"] != "HUMAN_AGENT" || lastSendBody["messaging_type"] != "MESSAGE_TAG" {
		t.Fatalf("expected HUMAN_AGENT tag in payload, got %+v", lastSendBody)
	}

	if _, err := client.SendTextMessage(ctx, SendMessageRequest{CommentID: "comment_1", Text: "Thanks!"}); err != nil {
		t.Fatalf("private reply failed: %v", err)
	}
	recipient, ok := lastSendBody["recipient"].(map[string]any)
	if !ok || recipient["comment_id"] != "comment_1" {
		t.Fatalf("unexpected private reply recipient: %+v", recipient)
	}

	// Verify 1000-char validation
	longText := strings.Repeat("好", 1001)
	if _, err := client.SendTextMessage(ctx, SendMessageRequest{RecipientIGSID: "fan_igsid_1", Text: longText}); err == nil {
		t.Fatalf("expected error for >1000 characters")
	}
}

func TestParseGraphTimeAndErrorClassification(t *testing.T) {
	ts, err := ParseGraphTime("2026-12-11T03:05:09+0800")
	if err != nil {
		t.Fatalf("ParseGraphTime -0700 failed: %v", err)
	}
	if ts.UTC().Hour() != 19 {
		t.Fatalf("expected 19:05 UTC, got %v", ts)
	}

	// Test window expired error subcode 2534022
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]any{
				"message":       "(#10) This message is sent outside of allowed window.",
				"code":          10,
				"error_subcode": 2534022,
			},
		})
	}))
	defer srv.Close()

	client := NewClient(ClientConfig{BaseURL: srv.URL, AccessToken: "tok", IGAccountID: "17841400001"})
	err = client.MarkSeen(context.Background(), "fan_1")
	var gErr *GraphError
	if !errors.As(err, &gErr) || !gErr.IsWindowExpired() {
		t.Fatalf("expected IsWindowExpired GraphError, got %v", err)
	}
}
