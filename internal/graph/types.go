package graph

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultInstagramBaseURL = "https://graph.facebook.com"
	DefaultAPIVersion       = "v27.0"
	MaxOfficialMessageLimit = 20
	MaxMessageChars         = 1000
)

// InstagramAccount identifies an Instagram professional account assigned to a Unified Login token.
type InstagramAccount struct {
	ID       string `json:"id"`
	Username string `json:"username"`
}

// InstagramAccountList represents a page of accounts shared with the app.
type InstagramAccountList struct {
	Data   []InstagramAccount `json:"data"`
	Paging *Paging            `json:"paging,omitempty"`
}

// Participant represents a user participating in an Instagram conversation.
type Participant struct {
	ID       string `json:"id"`
	Username string `json:"username,omitempty"`
	Name     string `json:"name,omitempty"`
}

// ParticipantList wraps Graph API's {"data": [...]} array for participants.
type ParticipantList struct {
	Data []Participant `json:"data"`
}

// AttachmentData holds optional media URL details.
type AttachmentData struct {
	URL string `json:"url,omitempty"`
}

// Attachment represents an attachment in a DM message.
type Attachment struct {
	ID        string          `json:"id,omitempty"`
	MimeType  string          `json:"mime_type,omitempty"`
	Name      string          `json:"name,omitempty"`
	ImageData *AttachmentData `json:"image_data,omitempty"`
	VideoData *AttachmentData `json:"video_data,omitempty"`
	FileURL   string          `json:"file_url,omitempty"`
}

// AttachmentList wraps Graph API's {"data": [...]} array for attachments.
type AttachmentList struct {
	Data []Attachment `json:"data"`
}

// Share represents a shared post/reel/link inside a message.
type Share struct {
	ID   string `json:"id,omitempty"`
	Link string `json:"link,omitempty"`
	Name string `json:"name,omitempty"`
}

// ShareList wraps Graph API's {"data": [...]} array for shares.
type ShareList struct {
	Data []Share `json:"data"`
}

// StoryItem holds story reply/mention reference URL.
type StoryItem struct {
	Link string `json:"link,omitempty"`
	ID   string `json:"id,omitempty"`
}

// StoryRef represents a story mention or reply attached to a DM.
type StoryRef struct {
	Mention *StoryItem `json:"mention,omitempty"`
	ReplyTo *StoryItem `json:"reply_to,omitempty"`
}

// Message represents a single DM returned by Graph API.
type Message struct {
	ID          string          `json:"id"`
	CreatedTime string          `json:"created_time"`
	From        Participant     `json:"from"`
	To          ParticipantList `json:"to,omitempty"`
	Message     string          `json:"message,omitempty"`
	Attachments *AttachmentList `json:"attachments,omitempty"`
	Shares      *ShareList      `json:"shares,omitempty"`
	Story       *StoryRef       `json:"story,omitempty"`
}

// DisplayText builds a human- and AI-readable text representation of a message,
// gracefully summarizing story replies, shared posts, or media attachments when plain text is empty.
func (m Message) DisplayText() string {
	var parts []string

	if m.Story != nil {
		if m.Story.ReplyTo != nil {
			if m.Story.ReplyTo.Link != "" {
				parts = append(parts, fmt.Sprintf("[限時動態回覆: %s]", m.Story.ReplyTo.Link))
			} else {
				parts = append(parts, "[限時動態回覆]")
			}
		} else if m.Story.Mention != nil {
			if m.Story.Mention.Link != "" {
				parts = append(parts, fmt.Sprintf("[限時動態提及: %s]", m.Story.Mention.Link))
			} else {
				parts = append(parts, "[限時動態提及]")
			}
		}
	}

	if text := strings.TrimSpace(m.Message); text != "" {
		parts = append(parts, text)
	}

	if m.Shares != nil {
		for _, sh := range m.Shares.Data {
			if sh.Link != "" {
				parts = append(parts, fmt.Sprintf("[分享內容: %s]", sh.Link))
			} else if sh.Name != "" {
				parts = append(parts, fmt.Sprintf("[分享內容: %s]", sh.Name))
			}
		}
	}

	if m.Attachments != nil {
		for _, att := range m.Attachments.Data {
			url := att.FileURL
			kind := "附件"
			if att.ImageData != nil && att.ImageData.URL != "" {
				url = att.ImageData.URL
				kind = "圖片"
			} else if att.VideoData != nil && att.VideoData.URL != "" {
				url = att.VideoData.URL
				kind = "影片"
			} else if strings.HasPrefix(att.MimeType, "audio/") {
				kind = "語音"
			}
			if url != "" {
				parts = append(parts, fmt.Sprintf("[%s: %s]", kind, url))
			} else {
				parts = append(parts, fmt.Sprintf("[%s]", kind))
			}
		}
	}

	if len(parts) == 0 {
		return "[非文字訊息]"
	}
	return strings.Join(parts, " ")
}

// PagingCursors holds Graph API cursor tokens.
type PagingCursors struct {
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
}

// Paging holds cursor pagination info.
type Paging struct {
	Cursors PagingCursors `json:"cursors,omitempty"`
	Next    string        `json:"next,omitempty"`
}

// MessageList wraps Graph API's {"data": [...], "paging": ...} for messages.
type MessageList struct {
	Data   []Message `json:"data"`
	Paging *Paging   `json:"paging,omitempty"`
}

// Conversation represents an Instagram DM conversation thread.
type Conversation struct {
	ID           string          `json:"id"`
	UpdatedTime  string          `json:"updated_time"`
	Participants ParticipantList `json:"participants,omitempty"`
	Messages     MessageList     `json:"messages,omitempty"`
}

// ConversationListResponse wraps GET /{ig-account-id}/conversations.
type ConversationListResponse struct {
	Data   []Conversation `json:"data"`
	Paging *Paging        `json:"paging,omitempty"`
}

// SendMessageRequest configures an outgoing Instagram message.
type SendMessageRequest struct {
	RecipientIGSID string
	CommentID      string
	Text           string
	HumanAgent     bool
}

// SendMessageResponse represents POST /{ig-account-id}/messages response.
type SendMessageResponse struct {
	RecipientID string `json:"recipient_id"`
	MessageID   string `json:"message_id"`
}

// ErrorKind categorizes errors for CLI exit codes and AI Agent handling.
type ErrorKind string

const (
	ErrKindAuth       ErrorKind = "AUTH_ERROR"
	ErrKindPermission ErrorKind = "PERMISSION_ERROR"
	ErrKindWindow     ErrorKind = "WINDOW_EXPIRED"
	ErrKindNotFound   ErrorKind = "NOT_FOUND"
	ErrKindValidation ErrorKind = "VALIDATION_ERROR"
	ErrKindRateLimit  ErrorKind = "RATE_LIMITED"
	ErrKindNetwork    ErrorKind = "NETWORK_ERROR"
	ErrKindAPI        ErrorKind = "API_ERROR"
)

// GraphError represents an error returned by Meta's Graph API.
type GraphError struct {
	StatusCode   int       `json:"status_code,omitempty"`
	Message      string    `json:"message"`
	Type         string    `json:"type,omitempty"`
	Code         int       `json:"code,omitempty"`
	ErrorSubcode int       `json:"error_subcode,omitempty"`
	FBTraceID    string    `json:"fbtrace_id,omitempty"`
	Kind         ErrorKind `json:"kind"`
}

func (e *GraphError) Error() string {
	if e.ErrorSubcode != 0 {
		return fmt.Sprintf("graph api error (HTTP %d, code %d, subcode %d): %s", e.StatusCode, e.Code, e.ErrorSubcode, e.Message)
	}
	if e.Code != 0 {
		return fmt.Sprintf("graph api error (HTTP %d, code %d): %s", e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("graph api error (HTTP %d): %s", e.StatusCode, e.Message)
}

// IsWindowExpired reports whether the error indicates Meta's 24h / 7d messaging window has closed.
func (e *GraphError) IsWindowExpired() bool {
	return e != nil && e.Kind == ErrKindWindow
}

// ClassifyGraphError categorizes a Meta Graph API error code/subcode into semantic ErrorKind.
func ClassifyGraphError(statusCode, code, subcode int, msg string) ErrorKind {
	lower := strings.ToLower(msg)
	switch {
	case subcode == 2534022 || strings.Contains(lower, "outside of allowed window") || strings.Contains(lower, "24 hour") || strings.Contains(lower, "messaging window"):
		return ErrKindWindow
	case code == 190 || code == 102 || statusCode == 401:
		return ErrKindAuth
	case code == 10 || code == 200 || (code >= 200 && code < 300) || statusCode == 403:
		return ErrKindPermission
	case code == 4 || code == 17 || code == 32 || code == 613 || statusCode == 429:
		return ErrKindRateLimit
	case code == 100 && (strings.Contains(lower, "not found") || strings.Contains(lower, "does not exist")):
		return ErrKindNotFound
	case statusCode == 404:
		return ErrKindNotFound
	default:
		return ErrKindAPI
	}
}

var graphTimeLayouts = []string{
	"2006-01-02T15:04:05-0700",
	time.RFC3339,
	time.RFC3339Nano,
	"2006-01-02T15:04:05+00:00",
	"2006-01-02T15:04:05",
}

// ParseGraphTime parses Meta Graph API timestamps (ISO-8601 with -0700, RFC3339, or unix seconds/ms)
// and guards against Meta's known microsecond-overflow year glitch (> year 3000).
func ParseGraphTime(raw string) (time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, fmt.Errorf("empty timestamp")
	}

	// Check pure numeric epoch seconds or milliseconds
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return normalizeEpoch(n), nil
	}

	for _, layout := range graphTimeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			if t.Year() > 3000 {
				// Known Meta conversations updated_time bug where ms epoch was formatted as seconds
				fixed := time.Unix(t.Unix()/1000, 0).UTC()
				if fixed.Year() >= 2010 && fixed.Year() <= 3000 {
					return fixed, nil
				}
			}
			return t.UTC(), nil
		}
	}

	// Handle abnormally large 5-digit year strings such as "56454-04-04T..."
	if idx := strings.IndexByte(s, '-'); idx > 4 {
		if yearNum, err := strconv.ParseInt(s[:idx], 10, 64); err == nil && yearNum > 3000 {
			approxSec := ((yearNum - 1970) * 31556952) / 1000
			fixed := time.Unix(approxSec, 0).UTC()
			if fixed.Year() >= 2010 && fixed.Year() <= 3000 {
				return fixed, nil
			}
		}
	}

	return time.Time{}, fmt.Errorf("unsupported graph timestamp %q", raw)
}

func normalizeEpoch(n int64) time.Time {
	switch {
	case n > 1e14: // microseconds
		return time.UnixMicro(n).UTC()
	case n > 1e11: // milliseconds
		return time.UnixMilli(n).UTC()
	default: // seconds
		return time.Unix(n, 0).UTC()
	}
}
