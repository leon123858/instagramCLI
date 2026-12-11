package service

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.leon123858.instagramCLI/internal/graph"
	"github.leon123858.instagramCLI/internal/store"
)

const (
	defaultSyncLimit        = 20
	defaultSinceSafetyCap   = 200
	defaultListLimit        = 20
	defaultReadMessageLimit = 10
	standardReplyWindow     = 24 * time.Hour
	humanAgentReplyWindow   = 7 * 24 * time.Hour
)

// InboxService exposes List, Mark, Send, and Read built on top of the three internal primitives:
//   - sync:   scans recent conversations (by count n and/or updated within X minutes) into SQLite
//   - search: resolves @username / conversation_id / igsid from SQLite into messaging IDs
//   - read:   fetches m messages of a conversation from Graph API and flags the last_seen message
type InboxService struct {
	store      *store.Store
	httpClient *http.Client
	nowFn      func() time.Time
}

// NewInboxService constructs an InboxService.
func NewInboxService(st *store.Store, httpClient *http.Client) *InboxService {
	return &InboxService{
		store:      st,
		httpClient: httpClient,
		nowFn:      func() time.Time { return time.Now().UTC() },
	}
}

// SetClock overrides the clock used for --since-minutes and 24h/7d window calculations (useful in tests).
func (s *InboxService) SetClock(fn func() time.Time) {
	if fn != nil {
		s.nowFn = fn
	}
}

// SyncOptions configures the internal `sync` primitive.
type SyncOptions struct {
	// Limit is the maximum number of recent conversations `n` to scan.
	// When 0 and SkipSync is false, defaults to 20 (or 200 when SinceMinutes > 0).
	Limit int
	// SinceMinutes stops pagination early once conversation updated_time is older than (now - SinceMinutes).
	SinceMinutes int
	// SkipSync skips calling Graph API and operates purely on existing SQLite data.
	SkipSync bool
}

// SyncSummary describes what `sync` scanned and updated.
type SyncSummary struct {
	Skipped              bool       `json:"skipped"`
	ScannedConversations int        `json:"scanned_conversations"`
	PagesFetched         int        `json:"pages_fetched"`
	SinceCutoff          *time.Time `json:"since_cutoff,omitempty"`
	StoppedBySinceCutoff bool       `json:"stopped_by_since_cutoff"`
}

// ReplyWindowStatus reports whether Meta's official 24h / 7d reply windows are currently open.
type ReplyWindowStatus struct {
	Standard24hOpen     bool       `json:"standard_24h_open"`
	StandardExpiresAt   *time.Time `json:"standard_expires_at,omitempty"`
	HumanAgent7dOpen    bool       `json:"human_agent_7d_open"`
	HumanAgentExpiresAt *time.Time `json:"human_agent_expires_at,omitempty"`
}

// ConversationItem is returned by List.
type ConversationItem struct {
	ConversationID      string             `json:"conversation_id"`
	ParticipantIGSID    string             `json:"participant_igsid"`
	ParticipantUsername string             `json:"participant_username"`
	UpdatedTime         time.Time          `json:"updated_time"`
	LastMessageID       string             `json:"last_message_id"`
	LastMessageText     string             `json:"last_message_text"`
	LastMessageAt       *time.Time         `json:"last_message_at,omitempty"`
	LastSenderIsSelf    bool               `json:"last_sender_is_self"`
	LastSeenMessageID   string             `json:"last_seen_message_id,omitempty"`
	IsRead              bool               `json:"is_read"`
	ReplyWindow         *ReplyWindowStatus `json:"reply_window,omitempty"`
}

// ListOptions controls InboxService.List.
type ListOptions struct {
	Account    string
	Sync       SyncOptions
	ListLimit  int
	UnreadOnly bool
}

// ListResult is returned by InboxService.List.
type ListResult struct {
	Account       string             `json:"account"`
	Sync          SyncSummary        `json:"sync"`
	UnreadOnly    bool               `json:"unread_only"`
	TotalReturned int                `json:"total_returned"`
	Conversations []ConversationItem `json:"conversations"`
}

// ReadOptions controls InboxService.Read.
type ReadOptions struct {
	Account      string
	Target       string
	Sync         SyncOptions
	MessageLimit int
}

// MessageItem represents a single message returned by Read, including the `is_last_seen` marker.
type MessageItem struct {
	ID           string    `json:"id"`
	FromIGSID    string    `json:"from_igsid"`
	FromUsername string    `json:"from_username,omitempty"`
	IsSelf       bool      `json:"is_self"`
	Text         string    `json:"text,omitempty"`
	Summary      string    `json:"summary"`
	CreatedTime  time.Time `json:"created_time"`
	IsLastSeen   bool      `json:"is_last_seen"`
}

// ReadResult is returned by InboxService.Read.
type ReadResult struct {
	Account                string        `json:"account"`
	ConversationID         string        `json:"conversation_id"`
	ParticipantIGSID       string        `json:"participant_igsid,omitempty"`
	ParticipantUsername    string        `json:"participant_username,omitempty"`
	LastSeenMessageID      string        `json:"last_seen_message_id,omitempty"`
	IsRead                 bool          `json:"is_read"`
	RequestedLimit         int           `json:"requested_limit"`
	ClampedToOfficialMax20 bool          `json:"clamped_to_official_max_20,omitempty"`
	Sync                   SyncSummary   `json:"sync"`
	Messages               []MessageItem `json:"messages"`
}

// MarkOptions controls InboxService.Mark.
type MarkOptions struct {
	Account   string
	Target    string
	LocalOnly bool
}

// MarkResult is returned by InboxService.Mark.
type MarkResult struct {
	Account             string `json:"account"`
	ConversationID      string `json:"conversation_id,omitempty"`
	ParticipantIGSID    string `json:"participant_igsid"`
	ParticipantUsername string `json:"participant_username,omitempty"`
	MarkedMessageID     string `json:"marked_message_id,omitempty"`
	RemoteMarkedSeen    bool   `json:"remote_marked_seen"`
	RemoteSkipReason    string `json:"remote_skip_reason,omitempty"`
	LocalMarkedRead     bool   `json:"local_marked_read"`
}

// SendOptions controls InboxService.Send.
type SendOptions struct {
	Account    string
	Target     string
	CommentID  string
	Text       string
	HumanAgent bool
	Force      bool
	DryRun     bool
}

// SendResult is returned by InboxService.Send.
type SendResult struct {
	Account           string             `json:"account"`
	DryRun            bool               `json:"dry_run"`
	ConversationID    string             `json:"conversation_id,omitempty"`
	RecipientIGSID    string             `json:"recipient_igsid,omitempty"`
	RecipientUsername string             `json:"recipient_username,omitempty"`
	CommentID         string             `json:"comment_id,omitempty"`
	Text              string             `json:"text"`
	HumanAgentTag     bool               `json:"human_agent_tag,omitempty"`
	MessageID         string             `json:"message_id,omitempty"`
	Sent              bool               `json:"sent"`
	ReplyWindow       *ReplyWindowStatus `json:"reply_window,omitempty"`
}

// ---------------------------------------------------------------------------
// Public Methods: List / Mark / Send / Read
// ---------------------------------------------------------------------------

// List syncs recent conversations into SQLite and returns up to ListLimit conversations
// (filtered to unread conversations when UnreadOnly is true).
func (s *InboxService) List(ctx context.Context, opts ListOptions) (*ListResult, error) {
	acc, client, err := s.loadAccountAndClient(ctx, opts.Account)
	if err != nil {
		return nil, err
	}

	syncSum, err := s.sync(ctx, acc, client, opts.Sync)
	if err != nil {
		return nil, err
	}

	listLimit := opts.ListLimit
	if listLimit <= 0 {
		listLimit = defaultListLimit
	}

	rows, err := s.store.ListConversations(ctx, acc.IGUserID, listLimit, opts.UnreadOnly)
	if err != nil {
		return nil, WrapError(err)
	}

	now := s.nowFn()
	items := make([]ConversationItem, 0, len(rows))
	for _, rec := range rows {
		item := ConversationItem{
			ConversationID:      rec.ConversationID,
			ParticipantIGSID:    rec.ParticipantIGSID,
			ParticipantUsername: rec.ParticipantUsername,
			UpdatedTime:         rec.UpdatedTime,
			LastMessageID:       rec.LastMessageID,
			LastMessageText:     rec.LastMessageText,
			LastSenderIsSelf:    rec.LastSenderIsSelf,
			LastSeenMessageID:   rec.LastSeenMessageID,
			IsRead:              rec.IsRead,
		}
		if !rec.LastMessageAt.IsZero() {
			ts := rec.LastMessageAt
			item.LastMessageAt = &ts
			if !rec.LastSenderIsSelf {
				item.ReplyWindow = evaluateReplyWindow(now, ts)
			}
		}
		items = append(items, item)
	}

	return &ListResult{
		Account:       acc.Username,
		Sync:          *syncSum,
		UnreadOnly:    opts.UnreadOnly,
		TotalReturned: len(items),
		Conversations: items,
	}, nil
}

// Read first runs `sync`, then resolves the target via `search`, and finally runs `read`
// to fetch `m` messages while tagging the message matching `last_seen_message_id`.
func (s *InboxService) Read(ctx context.Context, opts ReadOptions) (*ReadResult, error) {
	if strings.TrimSpace(opts.Target) == "" {
		return nil, newValidationError("target (@username or conversation_id) is required")
	}

	acc, client, err := s.loadAccountAndClient(ctx, opts.Account)
	if err != nil {
		return nil, err
	}

	syncSum, err := s.sync(ctx, acc, client, opts.Sync)
	if err != nil {
		return nil, err
	}

	resolved, err := s.search(ctx, acc.IGUserID, opts.Target)
	if err != nil {
		// Only allow bypassing local DB lookup when caller explicitly specifies `conv:<conversation_id>`
		trimmed := strings.TrimSpace(opts.Target)
		if strings.HasPrefix(strings.ToLower(trimmed), "conv:") {
			rawConvID := strings.TrimSpace(trimmed[len("conv:"):])
			if rawConvID != "" {
				resolved = &store.SearchResult{ConversationID: rawConvID}
			} else {
				return nil, err
			}
		} else {
			return nil, err
		}
	}
	if strings.TrimSpace(resolved.ConversationID) == "" {
		return nil, newValidationError("no conversation_id recorded for target %q; run `igcli list` first", opts.Target)
	}

	reqLimit := opts.MessageLimit
	if reqLimit <= 0 {
		reqLimit = defaultReadMessageLimit
	}

	msgs, clamped, fan, err := s.read(ctx, acc, client, resolved.ConversationID, reqLimit, resolved.LastSeenMessageID)
	if err != nil {
		return nil, err
	}

	pIGSID := resolved.IGSID
	pUser := resolved.Username
	if pIGSID == "" && fan.ID != "" {
		pIGSID = fan.ID
	}
	if pUser == "" && fan.Username != "" {
		pUser = fan.Username
	}

	return &ReadResult{
		Account:                acc.Username,
		ConversationID:         resolved.ConversationID,
		ParticipantIGSID:       pIGSID,
		ParticipantUsername:    pUser,
		LastSeenMessageID:      resolved.LastSeenMessageID,
		IsRead:                 resolved.IsRead,
		RequestedLimit:         reqLimit,
		ClampedToOfficialMax20: clamped,
		Sync:                   *syncSum,
		Messages:               msgs,
	}, nil
}

// Mark resolves the conversation/recipient via `search`, sends official `sender_action: "mark_seen"`
// (with graceful >24h window fallback), and updates SQLite `last_seen_message_id` and `is_read = 1`.
func (s *InboxService) Mark(ctx context.Context, opts MarkOptions) (*MarkResult, error) {
	if strings.TrimSpace(opts.Target) == "" {
		return nil, newValidationError("target (@username, igsid:<id>, or conv:<id>) is required")
	}

	acc, client, err := s.loadAccountAndClient(ctx, opts.Account)
	if err != nil {
		return nil, err
	}

	resolved, err := s.search(ctx, acc.IGUserID, opts.Target)
	if err != nil {
		return nil, err
	}

	latestMsgID := resolved.LastMessageID
	fanIGSID := resolved.IGSID
	fanUser := resolved.Username

	// If latest message ID or fan IGSID is missing, fetch the 1 most recent message of the conversation
	if (latestMsgID == "" || fanIGSID == "") && resolved.ConversationID != "" {
		msgs, _, fan, readErr := s.read(ctx, acc, client, resolved.ConversationID, 1, "")
		if readErr == nil {
			if len(msgs) > 0 {
				latestMsgID = msgs[len(msgs)-1].ID
			}
			if fanIGSID == "" {
				fanIGSID = fan.ID
			}
			if fanUser == "" {
				fanUser = fan.Username
			}
		}
	}

	remoteMarked := false
	remoteSkipReason := ""
	if opts.LocalOnly {
		remoteSkipReason = "skipped (--local-only)"
	} else if fanIGSID == "" {
		remoteSkipReason = "skipped (missing recipient IGSID)"
	} else {
		if err := client.MarkSeen(ctx, fanIGSID); err != nil {
			var gErr *graph.GraphError
			if errors.As(err, &gErr) && gErr.IsWindowExpired() {
				remoteMarked = false
				remoteSkipReason = gErr.Message
			} else {
				return nil, WrapError(err)
			}
		} else {
			remoteMarked = true
		}
	}

	localMarked := false
	if resolved.ConversationID != "" {
		if err := s.store.MarkConversationRead(ctx, acc.IGUserID, resolved.ConversationID, latestMsgID, s.nowFn()); err != nil {
			return nil, WrapError(err)
		}
		localMarked = true
	}

	return &MarkResult{
		Account:             acc.Username,
		ConversationID:      resolved.ConversationID,
		ParticipantIGSID:    fanIGSID,
		ParticipantUsername: fanUser,
		MarkedMessageID:     latestMsgID,
		RemoteMarkedSeen:    remoteMarked,
		RemoteSkipReason:    remoteSkipReason,
		LocalMarkedRead:     localMarked,
	}, nil
}

// Send directly runs `search` against SQLite DB to resolve `@username` -> `IGSID` (without scanning inbox),
// validates official length & reply-window rules, supports `--dry-run`, sends the DM, and marks the DB row read.
func (s *InboxService) Send(ctx context.Context, opts SendOptions) (*SendResult, error) {
	text := strings.TrimSpace(opts.Text)
	if text == "" {
		return nil, newValidationError("message text cannot be empty (use --text or --text-stdin)")
	}
	if count := utf8.RuneCountInString(text); count > graph.MaxMessageChars {
		return nil, newValidationError("message exceeds Meta official %d-character limit (%d characters)", graph.MaxMessageChars, count)
	}

	commentID := strings.TrimSpace(opts.CommentID)
	target := strings.TrimSpace(opts.Target)
	if commentID == "" && target == "" {
		return nil, newValidationError("either a target (@username / igsid:<id>) or --comment-id is required")
	}

	acc, client, err := s.loadAccountAndClient(ctx, opts.Account)
	if err != nil {
		return nil, err
	}

	// Mode A: Official Private Reply to a Post/Reel comment
	if commentID != "" {
		if opts.DryRun {
			return &SendResult{
				Account:   acc.Username,
				DryRun:    true,
				CommentID: commentID,
				Text:      text,
				Sent:      false,
			}, nil
		}
		resp, err := client.SendTextMessage(ctx, graph.SendMessageRequest{
			CommentID: commentID,
			Text:      text,
		})
		if err != nil {
			return nil, WrapError(err)
		}
		return &SendResult{
			Account:        acc.Username,
			RecipientIGSID: resp.RecipientID,
			CommentID:      commentID,
			Text:           text,
			MessageID:      resp.MessageID,
			Sent:           true,
		}, nil
	}

	// Mode B: Direct search in SQLite DB to resolve @username -> IGSID
	resolved, err := s.search(ctx, acc.IGUserID, target)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(resolved.IGSID) == "" {
		return nil, newValidationError("target %q resolved without an IGSID; run `igcli list` to sync participant info", target)
	}

	var winStatus *ReplyWindowStatus
	if !resolved.LastSenderIsSelf && !resolved.LastMessageAt.IsZero() {
		winStatus = evaluateReplyWindow(s.nowFn(), resolved.LastMessageAt)
		if !opts.Force {
			if !winStatus.HumanAgent7dOpen {
				return nil, &AppError{
					Code:    graph.ErrKindWindow,
					Message: "cannot send message: fan's last message was over 7 days ago (exceeds Meta's official messaging window; pass --force to attempt anyway)",
				}
			}
			if !winStatus.Standard24hOpen && !opts.HumanAgent {
				return nil, &AppError{
					Code:    graph.ErrKindWindow,
					Message: "cannot send message: fan's last message was over 24 hours ago (pass --human-agent to use Meta's 7-day HUMAN_AGENT tag)",
				}
			}
		}
	}

	if opts.DryRun {
		return &SendResult{
			Account:           acc.Username,
			DryRun:            true,
			ConversationID:    resolved.ConversationID,
			RecipientIGSID:    resolved.IGSID,
			RecipientUsername: resolved.Username,
			Text:              text,
			HumanAgentTag:     opts.HumanAgent,
			Sent:              false,
			ReplyWindow:       winStatus,
		}, nil
	}

	resp, err := client.SendTextMessage(ctx, graph.SendMessageRequest{
		RecipientIGSID: resolved.IGSID,
		Text:           text,
		HumanAgent:     opts.HumanAgent,
	})
	if err != nil {
		return nil, WrapError(err)
	}

	if resolved.ConversationID != "" {
		_ = s.store.RecordOutboundMessage(ctx, acc.IGUserID, resolved.ConversationID, acc.IGUserID, resp.MessageID, text, s.nowFn())
	}

	return &SendResult{
		Account:           acc.Username,
		DryRun:            false,
		ConversationID:    resolved.ConversationID,
		RecipientIGSID:    resolved.IGSID,
		RecipientUsername: resolved.Username,
		Text:              text,
		HumanAgentTag:     opts.HumanAgent,
		MessageID:         resp.MessageID,
		Sent:              true,
		ReplyWindow:       winStatus,
	}, nil
}

// ---------------------------------------------------------------------------
// Internal Three Primitives: sync / search / read
// ---------------------------------------------------------------------------

// sync scans up to `n` recent conversations (and/or stops early once `updated_time < now - SinceMinutes`),
// storing each conversation's latest message, `is_read` status, and participant mapping into SQLite.
func (s *InboxService) sync(ctx context.Context, acc *store.Account, client *graph.Client, opts SyncOptions) (*SyncSummary, error) {
	if opts.SkipSync {
		return &SyncSummary{Skipped: true}, nil
	}

	maxScan := opts.Limit
	var cutoff time.Time
	var cutoffPtr *time.Time
	if opts.SinceMinutes > 0 {
		cutoff = s.nowFn().Add(-time.Duration(opts.SinceMinutes) * time.Minute)
		c := cutoff
		cutoffPtr = &c
		if maxScan <= 0 {
			maxScan = defaultSinceSafetyCap
		}
	} else if maxScan <= 0 {
		maxScan = defaultSyncLimit
	}

	var (
		collected       []store.SyncedConversationInput
		afterCursor     string
		seenCursors     = make(map[string]struct{})
		pagesFetched    int
		stoppedByCutoff bool
	)

	for len(collected) < maxScan {
		remaining := maxScan - len(collected)
		pageSize := remaining
		if opts.SinceMinutes > 0 && pageSize > 25 {
			pageSize = 25
		}
		if pageSize > 50 {
			pageSize = 50
		}

		resp, err := client.ListConversations(ctx, pageSize, afterCursor)
		if err != nil {
			return nil, WrapError(err)
		}
		pagesFetched++

		if len(resp.Data) == 0 {
			break
		}

		for _, conv := range resp.Data {
			updTime, err := graph.ParseGraphTime(conv.UpdatedTime)
			if err != nil && len(conv.Messages.Data) > 0 {
				updTime, _ = graph.ParseGraphTime(conv.Messages.Data[0].CreatedTime)
			}

			// Early stop when conversation is older than --since-minutes X
			if !cutoff.IsZero() && !updTime.IsZero() && updTime.Before(cutoff) {
				stoppedByCutoff = true
				break
			}

			fan := extractFanParticipant(acc, conv.Participants.Data)
			input := store.SyncedConversationInput{
				ConversationID:      conv.ID,
				ParticipantIGSID:    fan.ID,
				ParticipantUsername: fan.Username,
				UpdatedTime:         updTime,
			}

			if len(conv.Messages.Data) > 0 {
				lastMsg := conv.Messages.Data[0]
				msgTime, _ := graph.ParseGraphTime(lastMsg.CreatedTime)
				if msgTime.IsZero() {
					msgTime = updTime
				}
				isSelf := isSelfParticipant(acc, lastMsg.From)
				input.LastMessageID = lastMsg.ID
				input.LastMessageText = lastMsg.DisplayText()
				input.LastMessageAt = msgTime
				input.LastSenderIGSID = lastMsg.From.ID
				input.LastSenderIsSelf = isSelf

				// Fallback if participants list omitted the fan
				if input.ParticipantIGSID == "" && !isSelf {
					input.ParticipantIGSID = lastMsg.From.ID
					input.ParticipantUsername = lastMsg.From.Username
				}
			}

			collected = append(collected, input)
			if len(collected) >= maxScan {
				break
			}
		}

		if stoppedByCutoff || len(collected) >= maxScan {
			break
		}
		if resp.Paging == nil {
			break
		}
		nextCursor := strings.TrimSpace(resp.Paging.Cursors.After)
		// Meta omits `paging.next` on the final page even when `cursors.after` is still present.
		if nextCursor == "" || strings.TrimSpace(resp.Paging.Next) == "" {
			break
		}
		if _, alreadySeen := seenCursors[nextCursor]; alreadySeen {
			break
		}
		seenCursors[nextCursor] = struct{}{}
		afterCursor = nextCursor
	}

	if err := s.store.UpsertSyncedConversations(ctx, acc.IGUserID, collected); err != nil {
		return nil, WrapError(err)
	}

	return &SyncSummary{
		Skipped:              false,
		ScannedConversations: len(collected),
		PagesFetched:         pagesFetched,
		SinceCutoff:          cutoffPtr,
		StoppedBySinceCutoff: stoppedByCutoff,
	}, nil
}

// search queries SQLite to resolve @username (or conversation_id / igsid) into messaging IDs.
func (s *InboxService) search(ctx context.Context, accountID, query string) (*store.SearchResult, error) {
	res, err := s.store.SearchTarget(ctx, accountID, query)
	if err != nil {
		return nil, WrapError(err)
	}
	return res, nil
}

// read fetches `m` recent messages of a conversation from Graph API, orders them chronologically
// (oldest -> newest), and sets `IsLastSeen = true` on the message matching `lastSeenMessageID`.
func (s *InboxService) read(
	ctx context.Context,
	acc *store.Account,
	client *graph.Client,
	conversationID string,
	limitM int,
	lastSeenMessageID string,
) ([]MessageItem, bool, graph.Participant, error) {
	clamped := false
	actualM := limitM
	if actualM <= 0 {
		actualM = defaultReadMessageLimit
	}
	if actualM > graph.MaxOfficialMessageLimit {
		actualM = graph.MaxOfficialMessageLimit
		clamped = true
	}

	conv, err := client.GetConversationMessages(ctx, conversationID, actualM)
	if err != nil {
		return nil, false, graph.Participant{}, WrapError(err)
	}

	fan := extractFanParticipant(acc, conv.Participants.Data)
	raw := conv.Messages.Data
	if len(raw) > actualM {
		raw = raw[:actualM]
	}

	// Reverse from Meta's newest-first order to natural chronological oldest-first order
	items := make([]MessageItem, 0, len(raw))
	for i := len(raw) - 1; i >= 0; i-- {
		m := raw[i]
		ts, _ := graph.ParseGraphTime(m.CreatedTime)
		self := isSelfParticipant(acc, m.From)
		if fan.ID == "" && !self {
			fan = m.From
		}
		items = append(items, MessageItem{
			ID:           m.ID,
			FromIGSID:    m.From.ID,
			FromUsername: m.From.Username,
			IsSelf:       self,
			Text:         m.Message,
			Summary:      m.DisplayText(),
			CreatedTime:  ts,
			IsLastSeen:   lastSeenMessageID != "" && m.ID == lastSeenMessageID,
		})
	}

	return items, clamped, fan, nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func (s *InboxService) loadAccountAndClient(ctx context.Context, accountQuery string) (*store.Account, *graph.Client, error) {
	acc, err := s.store.GetAccount(ctx, accountQuery)
	if err != nil {
		return nil, nil, WrapError(err)
	}
	client, err := graphClientForAccount(acc, s.httpClient)
	if err != nil {
		return nil, nil, err
	}
	return acc, client, nil
}

func isSelfParticipant(acc *store.Account, p graph.Participant) bool {
	if acc == nil {
		return false
	}
	id := strings.TrimSpace(p.ID)
	if id != "" && (id == acc.IGUserID || (acc.AppScopedID != "" && id == acc.AppScopedID)) {
		return true
	}
	u := strings.TrimPrefix(strings.TrimSpace(p.Username), "@")
	if u != "" && acc.Username != "" && strings.EqualFold(u, acc.Username) {
		return true
	}
	return false
}

func extractFanParticipant(acc *store.Account, participants []graph.Participant) graph.Participant {
	for _, p := range participants {
		if !isSelfParticipant(acc, p) {
			return p
		}
	}
	return graph.Participant{}
}

func evaluateReplyWindow(now, lastFanMsgAt time.Time) *ReplyWindowStatus {
	if lastFanMsgAt.IsZero() {
		return nil
	}
	stdExp := lastFanMsgAt.Add(standardReplyWindow)
	haExp := lastFanMsgAt.Add(humanAgentReplyWindow)
	age := now.Sub(lastFanMsgAt)
	if age < 0 {
		age = 0
	}
	return &ReplyWindowStatus{
		Standard24hOpen:     age <= standardReplyWindow,
		StandardExpiresAt:   &stdExp,
		HumanAgent7dOpen:    age <= humanAgentReplyWindow,
		HumanAgentExpiresAt: &haExp,
	}
}
