package graph

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultHTTPTimeout = 30 * time.Second
	maxResponseBytes   = 8 << 20 // 8 MiB safety cap
)

// ClientConfig configures the official Meta Graph API client.
type ClientConfig struct {
	IGAccountID string
	BaseURL     string
	APIVersion  string
	AccessToken string
	HTTPClient  *http.Client
}

// Client interacts exclusively with Meta's official Instagram Graph / Messaging APIs.
type Client struct {
	igAccountID string
	baseURL     string
	apiVersion  string
	accessToken string
	httpClient  *http.Client
}

// NewClient constructs a new official Meta Graph API client.
func NewClient(cfg ClientConfig) *Client {
	baseURL := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if baseURL == "" {
		baseURL = DefaultInstagramBaseURL
	}
	version := strings.Trim(strings.TrimSpace(cfg.APIVersion), "/")
	if version == "" {
		version = DefaultAPIVersion
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = &http.Client{Timeout: defaultHTTPTimeout}
	}
	client := *hc
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &Client{
		igAccountID: strings.TrimSpace(cfg.IGAccountID),
		baseURL:     baseURL,
		apiVersion:  version,
		accessToken: strings.TrimSpace(cfg.AccessToken),
		httpClient:  &client,
	}
}

func (c *Client) versionedURL(path string, query url.Values) string {
	cleanPath := strings.TrimLeft(path, "/")
	full := fmt.Sprintf("%s/%s/%s", c.baseURL, c.apiVersion, cleanPath)
	if len(query) > 0 {
		full += "?" + query.Encode()
	}
	return full
}

// ListAssignedInstagramAccounts returns a page of professional accounts authorized by the token.
func (c *Client) ListAssignedInstagramAccounts(ctx context.Context, after string) (*InstagramAccountList, error) {
	q := url.Values{"fields": {"id,username"}}
	if after != "" {
		q.Set("after", after)
	}
	var accounts InstagramAccountList
	if err := c.doJSON(ctx, http.MethodGet, c.versionedURL("me/assigned_instagram_accounts", q), nil, &accounts); err != nil {
		return nil, err
	}
	return &accounts, nil
}

// ListConversations fetches a page of Instagram DM conversations ordered by updated_time DESC,
// expanding participants and only the single most recent message (messages.limit(1)) for lightweight sync.
func (c *Client) ListConversations(ctx context.Context, pageLimit int, afterCursor string) (*ConversationListResponse, error) {
	if pageLimit <= 0 {
		pageLimit = 20
	}
	if pageLimit > 50 {
		pageLimit = 50
	}
	q := url.Values{}
	q.Set("platform", "instagram")
	q.Set("limit", fmt.Sprintf("%d", pageLimit))
	q.Set("fields", "id,updated_time,participants,messages.limit(1){id,created_time,from,message,attachments,shares,story}")
	if strings.TrimSpace(afterCursor) != "" {
		q.Set("after", strings.TrimSpace(afterCursor))
	}

	var resp ConversationListResponse
	path := url.PathEscape(c.igAccountID) + "/conversations"
	if err := c.doJSON(ctx, http.MethodGet, c.versionedURL(path, q), nil, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// GetConversationMessages fetches a single conversation with up to limitM recent messages (official max: 20).
func (c *Client) GetConversationMessages(ctx context.Context, conversationID string, limitM int) (*Conversation, error) {
	convID := strings.TrimSpace(conversationID)
	if convID == "" {
		return nil, &GraphError{
			StatusCode: http.StatusBadRequest,
			Message:    "conversation_id is required",
			Kind:       ErrKindValidation,
		}
	}
	if limitM <= 0 {
		limitM = 10
	}
	if limitM > MaxOfficialMessageLimit {
		limitM = MaxOfficialMessageLimit
	}
	q := url.Values{}
	q.Set("fields", fmt.Sprintf("id,updated_time,participants,messages.limit(%d){id,created_time,from,to,message,attachments,shares,story}", limitM))

	var conv Conversation
	if err := c.doJSON(ctx, http.MethodGet, c.versionedURL(url.PathEscape(convID), q), nil, &conv); err != nil {
		return nil, err
	}
	return &conv, nil
}

// MarkSeen sends an isolated sender_action="mark_seen" receipt to the recipient IGSID.
// Per Meta's official Graph API specification, mark_seen MUST NOT contain a "message" field in the same payload.
func (c *Client) MarkSeen(ctx context.Context, recipientIGSID string) error {
	igsid := strings.TrimSpace(recipientIGSID)
	if igsid == "" {
		return &GraphError{
			StatusCode: http.StatusBadRequest,
			Message:    "recipient IGSID is required for mark_seen",
			Kind:       ErrKindValidation,
		}
	}
	payload := map[string]any{
		"recipient": map[string]string{
			"id": igsid,
		},
		"sender_action": "mark_seen",
	}
	path := url.PathEscape(c.igAccountID) + "/messages"
	var out map[string]any
	return c.doJSON(ctx, http.MethodPost, c.versionedURL(path, nil), payload, &out)
}

// SendTextMessage sends an official DM text message to an IGSID (or comment_id for Private Reply).
func (c *Client) SendTextMessage(ctx context.Context, req SendMessageRequest) (*SendMessageResponse, error) {
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return nil, &GraphError{
			StatusCode: http.StatusBadRequest,
			Message:    "message text cannot be empty",
			Kind:       ErrKindValidation,
		}
	}
	if utf8.RuneCountInString(text) > MaxMessageChars {
		return nil, &GraphError{
			StatusCode: http.StatusBadRequest,
			Message:    fmt.Sprintf("message exceeds official %d-character limit (%d chars)", MaxMessageChars, utf8.RuneCountInString(text)),
			Kind:       ErrKindValidation,
		}
	}

	recipient := make(map[string]string, 1)
	switch {
	case strings.TrimSpace(req.CommentID) != "":
		recipient["comment_id"] = strings.TrimSpace(req.CommentID)
	case strings.TrimSpace(req.RecipientIGSID) != "":
		recipient["id"] = strings.TrimSpace(req.RecipientIGSID)
	default:
		return nil, &GraphError{
			StatusCode: http.StatusBadRequest,
			Message:    "either recipient IGSID or comment_id is required",
			Kind:       ErrKindValidation,
		}
	}

	payload := map[string]any{
		"recipient": recipient,
		"message": map[string]string{
			"text": text,
		},
	}
	if req.HumanAgent && recipient["id"] != "" {
		payload["messaging_type"] = "MESSAGE_TAG"
		payload["tag"] = "HUMAN_AGENT"
	}

	path := url.PathEscape(c.igAccountID) + "/messages"
	var resp SendMessageResponse
	if err := c.doJSON(ctx, http.MethodPost, c.versionedURL(path, nil), payload, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

type rawErrorEnvelope struct {
	Error *struct {
		Message      string `json:"message"`
		Type         string `json:"type"`
		Code         int    `json:"code"`
		ErrorSubcode int    `json:"error_subcode"`
		FBTraceID    string `json:"fbtrace_id"`
	} `json:"error"`
}

func (c *Client) doJSON(ctx context.Context, method, endpoint string, body any, out any) error {
	var bodyReader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request body: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, endpoint, bodyReader)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	if !isInstagramEndpoint(req.URL) {
		return &GraphError{
			Kind:    ErrKindValidation,
			Message: "Graph API requests require https://graph.facebook.com or a loopback mock server",
		}
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.accessToken != "" {
		req.Header.Set("Authorization", "Bearer "+c.accessToken)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return &GraphError{
			Message: c.redactToken(fmt.Sprintf("network error calling Graph API: %v", err)),
			Kind:    ErrKindNetwork,
		}
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return &GraphError{
			StatusCode: resp.StatusCode,
			Message:    c.redactToken(fmt.Sprintf("read Graph API response: %v", err)),
			Kind:       ErrKindNetwork,
		}
	}

	var errEnv rawErrorEnvelope
	if len(respBytes) > 0 {
		_ = json.Unmarshal(respBytes, &errEnv)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || errEnv.Error != nil {
		if errEnv.Error != nil {
			return &GraphError{
				StatusCode:   resp.StatusCode,
				Message:      c.redactToken(errEnv.Error.Message),
				Type:         errEnv.Error.Type,
				Code:         errEnv.Error.Code,
				ErrorSubcode: errEnv.Error.ErrorSubcode,
				FBTraceID:    errEnv.Error.FBTraceID,
				Kind:         ClassifyGraphError(resp.StatusCode, errEnv.Error.Code, errEnv.Error.ErrorSubcode, errEnv.Error.Message),
			}
		}
		return &GraphError{
			StatusCode: resp.StatusCode,
			Message:    c.redactToken(strings.TrimSpace(string(respBytes))),
			Kind:       ClassifyGraphError(resp.StatusCode, 0, 0, string(respBytes)),
		}
	}

	if out != nil && len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, out); err != nil {
			return &GraphError{
				StatusCode: resp.StatusCode,
				Message:    fmt.Sprintf("decode Graph API JSON: %v", err),
				Kind:       ErrKindAPI,
			}
		}
	}
	return nil
}

func isInstagramEndpoint(u *url.URL) bool {
	if u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "graph.facebook.com" {
		return u.Scheme == "https" && (u.Port() == "" || u.Port() == "443")
	}
	return (u.Scheme == "http" || u.Scheme == "https") && (host == "localhost" || net.ParseIP(host).IsLoopback())
}

func (c *Client) redactToken(message string) string {
	if c.accessToken == "" {
		return message
	}
	return strings.ReplaceAll(message, c.accessToken, "[redacted]")
}
