package service

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"time"

	"github.leon123858.instagramCLI/internal/graph"
	"github.leon123858.instagramCLI/internal/store"
)

// AuthService manages official Instagram token login, status verification and local logout.
type AuthService struct {
	store      *store.Store
	httpClient *http.Client
}

// NewAuthService constructs an AuthService backed by the given SQLite store.
func NewAuthService(st *store.Store, httpClient *http.Client) *AuthService {
	return &AuthService{
		store:      st,
		httpClient: httpClient,
	}
}

// LoginOptions holds parameters for official IG token login.
type LoginOptions struct {
	Account    string
	Token      string
	BaseURL    string
	APIVersion string
}

// AccountInfo is a safe, token-masked summary of an authenticated IG account.
type AccountInfo struct {
	IGUserID    string     `json:"ig_user_id"`
	AppScopedID string     `json:"app_scoped_id,omitempty"`
	Username    string     `json:"username"`
	Name        string     `json:"name,omitempty"`
	AccountType string     `json:"account_type,omitempty"`
	Provider    string     `json:"provider"`
	APIVersion  string     `json:"api_version"`
	TokenMasked string     `json:"token_masked"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	Verified    bool       `json:"verified"`
}

// LogoutResult reports what was cleaned up during logout.
type LogoutResult struct {
	IGUserID          string `json:"ig_user_id"`
	Username          string `json:"username"`
	RevokedRemote     bool   `json:"revoked_remote"`
	RemainingAccounts int    `json:"remaining_accounts"`
	DatabaseRemoved   bool   `json:"database_removed"`
}

// Login saves the selected Instagram professional account authorized by a Unified Login token.
func (s *AuthService) Login(ctx context.Context, opts LoginOptions) (*AccountInfo, error) {
	token := strings.TrimSpace(opts.Token)
	if token == "" {
		return nil, newValidationError("access token is required (pass --token, --token-stdin, or set IGCLI_ACCESS_TOKEN or IG_TOKEN)")
	}

	baseURL := resolveBaseURL(opts.BaseURL)
	apiVer := strings.TrimSpace(opts.APIVersion)
	if apiVer == "" {
		apiVer = graph.DefaultAPIVersion
	}
	client := graph.NewClient(graph.ClientConfig{
		BaseURL:     baseURL,
		APIVersion:  apiVer,
		AccessToken: token,
		HTTPClient:  s.httpClient,
	})
	accounts, err := assignedInstagramAccounts(ctx, client)
	if err != nil {
		return nil, err
	}
	selected, err := selectInstagramAccount(accounts, opts.Account)
	if err != nil {
		return nil, err
	}
	acc := store.Account{
		IGUserID:    selected.ID,
		Provider:    store.UnifiedLoginProvider,
		BaseURL:     baseURL,
		APIVersion:  apiVer,
		Username:    selected.Username,
		AccessToken: token,
	}
	if acc.Username == "" {
		acc.Username = acc.IGUserID
	}
	if err := s.store.UpsertAccount(ctx, acc); err != nil {
		if errors.Is(err, store.ErrExistingLoginMode) {
			return nil, newValidationError("an account with this ID or username uses an older login mode. Use --db-path with a new database")
		}
		return nil, WrapError(err)
	}
	info := accountInfo(&acc)
	info.Verified = true
	return info, nil
}

func assignedInstagramAccounts(ctx context.Context, client *graph.Client) ([]graph.InstagramAccount, error) {
	var accounts []graph.InstagramAccount
	seenAccounts := make(map[string]bool)
	seenCursors := make(map[string]bool)
	cursor := ""
	for {
		page, err := client.ListAssignedInstagramAccounts(ctx, cursor)
		if err != nil {
			appErr := WrapError(err)
			switch appErr.Code {
			case graph.ErrKindAuth:
				appErr.Message += ". Generate a token under API setup with Unified login in the Meta App Dashboard"
			case graph.ErrKindPermission:
				appErr.Message += ". Check instagram_basic and Instagram account access in the Business Portfolio"
			}
			return nil, appErr
		}
		for _, account := range page.Data {
			account.ID = strings.TrimSpace(account.ID)
			if account.ID != "" && !seenAccounts[account.ID] {
				seenAccounts[account.ID] = true
				accounts = append(accounts, account)
			}
		}
		if page.Paging == nil || strings.TrimSpace(page.Paging.Next) == "" {
			return accounts, nil
		}
		cursor = strings.TrimSpace(page.Paging.Cursors.After)
		if cursor == "" || seenCursors[cursor] {
			return nil, &AppError{Code: graph.ErrKindAPI, Message: "invalid pagination in the assigned Instagram accounts response"}
		}
		seenCursors[cursor] = true
	}
}

func selectInstagramAccount(accounts []graph.InstagramAccount, selector string) (graph.InstagramAccount, error) {
	if len(accounts) == 0 {
		return graph.InstagramAccount{}, &AppError{
			Code:    graph.ErrKindPermission,
			Message: "no Instagram professional accounts are assigned to this token. Check instagram_basic and Instagram account access in the Business Portfolio",
		}
	}

	selector = strings.TrimPrefix(strings.TrimSpace(selector), "@")
	if selector == "" && len(accounts) == 1 {
		return accounts[0], nil
	}
	var candidates []string
	for _, account := range accounts {
		if selector == account.ID || (selector != "" && strings.EqualFold(selector, account.Username)) {
			return account, nil
		}
		label := account.ID
		if account.Username != "" {
			label = "@" + account.Username + " (" + account.ID + ")"
		}
		candidates = append(candidates, label)
	}
	return graph.InstagramAccount{}, newValidationError("select an authorized Instagram account with --account <username-or-id>. Available accounts: %s", strings.Join(candidates, ", "))
}

// Status loads the saved account and optionally checks its current Unified Login assignment.
func (s *AuthService) Status(ctx context.Context, accountQuery string, offline bool) (*AccountInfo, error) {
	acc, err := s.store.GetAccount(ctx, accountQuery)
	if err != nil {
		return nil, WrapError(err)
	}
	info := accountInfo(acc)
	if offline {
		return info, nil
	}

	client, err := graphClientForAccount(acc, s.httpClient)
	if err != nil {
		return nil, err
	}
	accounts, err := assignedInstagramAccounts(ctx, client)
	if err != nil {
		return nil, err
	}
	for _, account := range accounts {
		if account.ID == acc.IGUserID {
			if account.Username != "" {
				info.Username = account.Username
			}
			info.Verified = true
			return info, nil
		}
	}
	return nil, &AppError{
		Code:    graph.ErrKindPermission,
		Message: "the saved Instagram account is no longer assigned to this token. Check Business Portfolio access or log in with a new Unified Login token",
	}
}

func accountInfo(acc *store.Account) *AccountInfo {
	info := &AccountInfo{
		IGUserID:    acc.IGUserID,
		AppScopedID: acc.AppScopedID,
		Username:    acc.Username,
		Name:        acc.Name,
		AccountType: acc.AccountType,
		Provider:    acc.Provider,
		APIVersion:  acc.APIVersion,
		TokenMasked: MaskToken(acc.AccessToken),
	}
	if !acc.ExpiresAt.IsZero() {
		exp := acc.ExpiresAt
		info.ExpiresAt = &exp
	}
	return info
}

// Logout deletes the account token and cascades deletion across all contacts & conversation states in SQLite.
// When no accounts remain in SQLite, it physically deletes the SQLite DB files from disk.
func (s *AuthService) Logout(ctx context.Context, accountQuery string) (*LogoutResult, error) {
	acc, err := s.store.GetAccount(ctx, accountQuery)
	if err != nil {
		return nil, WrapError(err)
	}

	remaining, err := s.store.DeleteAccount(ctx, acc.IGUserID)
	if err != nil {
		return nil, WrapError(err)
	}

	dbRemoved := false
	if remaining == 0 {
		if err := s.store.RemoveAllFiles(); err != nil {
			return nil, WrapError(err)
		}
		dbRemoved = true
	}

	return &LogoutResult{
		IGUserID:          acc.IGUserID,
		Username:          acc.Username,
		RemainingAccounts: remaining,
		DatabaseRemoved:   dbRemoved,
	}, nil
}

func graphClientForAccount(acc *store.Account, httpClient *http.Client) (*graph.Client, error) {
	if acc.Provider != store.UnifiedLoginProvider {
		return nil, &AppError{
			Code:    graph.ErrKindAuth,
			Message: "the saved account uses an older login mode. Log in with a Unified Login token and a new --db-path",
		}
	}
	return graph.NewClient(graph.ClientConfig{
		IGAccountID: acc.IGUserID,
		BaseURL:     resolveBaseURL(acc.BaseURL),
		APIVersion:  acc.APIVersion,
		AccessToken: acc.AccessToken,
		HTTPClient:  httpClient,
	}), nil
}

func resolveBaseURL(explicit string) string {
	if v := strings.TrimSpace(explicit); v != "" {
		return v
	}
	if env := strings.TrimSpace(os.Getenv("IGCLI_GRAPH_BASE_URL")); env != "" {
		return env
	}
	return ""
}

// MaskToken masks a raw access token so logs and CLI status output never leak secret tokens.
func MaskToken(token string) string {
	t := strings.TrimSpace(token)
	if len(t) <= 8 {
		return "****"
	}
	return t[:4] + "..." + t[len(t)-4:]
}
