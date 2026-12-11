package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.leon123858.instagramCLI/internal/graph"
	"github.leon123858.instagramCLI/internal/service"
)

func TestUnifiedLoginAuthErrorFromIGToken(t *testing.T) {
	t.Setenv("IG_TOKEN", "mock-instagram-token")
	t.Setenv("IGCLI_ACCESS_TOKEN", "")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v27.0/me/assigned_instagram_accounts" || r.Header.Get("Authorization") != "Bearer mock-instagram-token" {
			t.Errorf("unexpected Instagram login request")
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":190,"message":"Invalid OAuth access token: mock-instagram-token"}}`))
	}))
	defer srv.Close()

	var out bytes.Buffer
	cmd := NewRootCmd(&AppOptions{Stdout: &out, Stderr: &out, HTTPClient: srv.Client()})
	cmd.SetArgs([]string{"auth", "login", "--db-path", filepath.Join(t.TempDir(), "login.db"), "--base-url", srv.URL})
	var appErr *service.AppError
	if err := cmd.Execute(); !errors.As(err, &appErr) || appErr.Code != graph.ErrKindAuth ||
		!strings.Contains(appErr.Message, "code 190") || !strings.Contains(appErr.Message, "API setup with Unified login") ||
		strings.Contains(appErr.Message, "mock-instagram-token") {
		t.Fatalf("unexpected Instagram login error: %v", err)
	}
}

func TestUnifiedLoginSelectsAssignedAccount(t *testing.T) {
	t.Setenv("IGCLI_ACCESS_TOKEN", "mock-unified-token")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v27.0/me/assigned_instagram_accounts" || r.URL.Query().Get("fields") != "id,username" {
			t.Errorf("unexpected account discovery request: %s", r.URL)
		}
		switch r.URL.Query().Get("after") {
		case "":
			_, _ = w.Write([]byte(`{"data":[{"id":"100","username":"first"}],"paging":{"next":"https://unused.example","cursors":{"after":"cursor"}}}`))
		case "cursor":
			_, _ = w.Write([]byte(`{"data":[{"id":"200","username":"second"}]}`))
		default:
			t.Errorf("unexpected pagination cursor: %s", r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	var stdout bytes.Buffer
	dbPath := filepath.Join(t.TempDir(), "unified.db")
	run := func(args ...string) error {
		stdout.Reset()
		cmd := NewRootCmd(&AppOptions{Stdout: &stdout, HTTPClient: srv.Client()})
		cmd.SetArgs(append([]string{"--db-path", dbPath, "-o", "json"}, args...))
		return cmd.Execute()
	}
	var appErr *service.AppError
	err := run("auth", "login", "--base-url", srv.URL)
	if !errors.As(err, &appErr) || appErr.Code != graph.ErrKindValidation ||
		!strings.Contains(appErr.Message, "@first (100)") || !strings.Contains(appErr.Message, "@second (200)") {
		t.Fatalf("login without an account selector returned %v", err)
	}
	if err := run("auth", "login", "--base-url", srv.URL, "--account", "@SECOND"); err != nil {
		t.Fatalf("login with an account selector: %v", err)
	}
	if err := run("auth", "status"); err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(stdout.String(), `"ig_user_id": "200"`) ||
		!strings.Contains(stdout.String(), `"verified": true`) || strings.Contains(stdout.String(), "mock-unified-token") {
		t.Fatalf("unexpected status output: %s", stdout.String())
	}
}

func TestCLIEndToEndJSONWorkflow(t *testing.T) {
	nowStr := time.Now().UTC().Format("2006-01-02T15:04:05+0000")
	olderStr := time.Now().UTC().Add(-2 * time.Minute).Format("2006-01-02T15:04:05+0000")

	var latestMsgID = "msg_1"

	mux := http.NewServeMux()
	mux.HandleFunc("/v27.0/me/assigned_instagram_accounts", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(graph.InstagramAccountList{Data: []graph.InstagramAccount{{ID: "ig_1", Username: "my_ig_creator"}}})
	})
	mux.HandleFunc("/v27.0/ig_1/conversations", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(graph.ConversationListResponse{
			Data: []graph.Conversation{
				{
					ID:          "conv_fan_1",
					UpdatedTime: nowStr,
					Participants: graph.ParticipantList{
						Data: []graph.Participant{
							{ID: "ig_1", Username: "my_ig_creator"},
							{ID: "fan_igsid_99", Username: "super_fan"},
						},
					},
					Messages: graph.MessageList{
						Data: []graph.Message{
							{
								ID:          latestMsgID,
								CreatedTime: nowStr,
								From:        graph.Participant{ID: "fan_igsid_99", Username: "super_fan"},
								Message:     "很喜歡你的作品！",
							},
						},
					},
				},
			},
		})
	})
	mux.HandleFunc("/v27.0/conv_fan_1", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(graph.Conversation{
			ID:          "conv_fan_1",
			UpdatedTime: nowStr,
			Messages: graph.MessageList{
				Data: []graph.Message{
					{ID: "msg_2", CreatedTime: nowStr, From: graph.Participant{ID: "fan_igsid_99", Username: "super_fan"}, Message: "請問有開放委託嗎？"},
					{ID: "msg_1", CreatedTime: olderStr, From: graph.Participant{ID: "fan_igsid_99", Username: "super_fan"}, Message: "很喜歡你的作品！"},
				},
			},
		})
	})
	mux.HandleFunc("/v27.0/ig_1/messages", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["sender_action"] == "mark_seen" {
			_ = json.NewEncoder(w).Encode(map[string]any{"recipient_id": "fan_igsid_99"})
			return
		}
		_ = json.NewEncoder(w).Encode(graph.SendMessageResponse{
			RecipientID: "fan_igsid_99",
			MessageID:   "msg_out_1",
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	dbPath := filepath.Join(t.TempDir(), "e2e.db")

	runCLI := func(stdin string, args ...string) (map[string]any, string) {
		t.Helper()
		var stdout, stderr bytes.Buffer
		opts := &AppOptions{
			Stdin:      strings.NewReader(stdin),
			Stdout:     &stdout,
			Stderr:     &stderr,
			HTTPClient: srv.Client(),
		}
		fullArgs := append([]string{"--db-path", dbPath, "-o", "json"}, args...)
		cmd := NewRootCmd(opts)
		cmd.SetArgs(fullArgs)
		if err := cmd.Execute(); err != nil {
			t.Fatalf("CLI %v failed: %v (stderr=%s)", args, err, stderr.String())
		}
		var env map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
			t.Fatalf("invalid JSON output for %v: %v\nraw: %s", args, err, stdout.String())
		}
		if ok, _ := env["ok"].(bool); !ok {
			t.Fatalf("expected ok=true for %v, got %s", args, stdout.String())
		}
		return env, stdout.String()
	}

	// 1. Login via --token-stdin
	runCLI("IGQV_MOCK_TOKEN_9999\n", "auth", "login", "--token-stdin", "--base-url", srv.URL)

	// 2. List unread with --since-minutes 60
	listEnv, _ := runCLI("", "list", "--unread", "--since-minutes", "60")
	data := listEnv["data"].(map[string]any)
	if int(data["total_returned"].(float64)) != 1 {
		t.Fatalf("expected 1 unread conversation, got %v", data)
	}

	// 3. Mark @super_fan read (marks msg_1)
	runCLI("", "mark", "@super_fan")

	// 4. Fan sends msg_2 -> Read -m 5 should flag msg_1 with is_last_seen=true
	latestMsgID = "msg_2"
	readEnv, _ := runCLI("", "read", "@super_fan", "-m", "5", "-n", "5")
	readData := readEnv["data"].(map[string]any)
	msgs := readData["messages"].([]any)
	if len(msgs) != 2 {
		t.Fatalf("expected 2 messages from read, got %v", msgs)
	}
	firstMsg := msgs[0].(map[string]any)
	if firstMsg["id"] != "msg_1" || firstMsg["is_last_seen"] != true {
		t.Fatalf("expected msg_1 is_last_seen=true, got %v", firstMsg)
	}

	// 5. Send reply via --text-stdin
	sendEnv, _ := runCLI("謝謝支持！目前有開放委託喔 😊\n", "send", "@super_fan", "--text-stdin")
	sendData := sendEnv["data"].(map[string]any)
	if sendData["message_id"] != "msg_out_1" || sendData["sent"] != true {
		t.Fatalf("unexpected send output: %v", sendData)
	}

	// 6. Logout cleans up DB file
	runCLI("", "auth", "logout")
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("expected db file %s deleted after logout", dbPath)
	}

	// 7. Regression: running `auth status` while logged out returns AUTH_ERROR (exit 2) and does NOT recreate dbPath
	var outBuf, errBuf bytes.Buffer
	opts := &AppOptions{Stdout: &outBuf, Stderr: &errBuf, HTTPClient: srv.Client()}
	cmd := NewRootCmd(opts)
	args := []string{"--db-path", dbPath, "auth", "status", "-o", "json"}
	cmd.SetArgs(args)
	execErr := cmd.Execute()
	if execErr == nil {
		t.Fatalf("expected error when logged out")
	}
	code := writeErrorOutput(&outBuf, &errBuf, opts.Output, args, execErr)
	if code != 2 {
		t.Fatalf("expected exit code 2 for logged-out status, got %d (out=%s)", code, outBuf.String())
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("logged-out command must NOT recreate empty db file %s", dbPath)
	}

	// 8. Regression: unknown flag with `-o json` trailing after bad flag still emits JSON VALIDATION_ERROR (exit 3)
	outBuf.Reset()
	errBuf.Reset()
	opts2 := &AppOptions{Stdout: &outBuf, Stderr: &errBuf}
	cmd2 := NewRootCmd(opts2)
	badArgs := []string{"list", "--not-a-real-flag", "-o", "json"}
	cmd2.SetArgs(badArgs)
	badErr := cmd2.Execute()
	if badErr == nil {
		t.Fatalf("expected flag parse error")
	}
	badCode := writeErrorOutput(&outBuf, &errBuf, opts2.Output, badArgs, badErr)
	if badCode != 3 {
		t.Fatalf("expected exit code 3 for validation error, got %d", badCode)
	}
	var errEnv map[string]any
	if err := json.Unmarshal(outBuf.Bytes(), &errEnv); err != nil || errEnv["ok"] != false {
		t.Fatalf("expected valid JSON error envelope even on unknown flag, got: %s", outBuf.String())
	}
}
