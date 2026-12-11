package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"
	"github.leon123858.instagramCLI/internal/service"
)

func newListCmd(opts *AppOptions) *cobra.Command {
	var (
		syncLimit    int
		sinceMinutes int
		noSync       bool
		listLimit    int
		unreadOnly   bool
	)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "Sync recent conversations and list recent or unread DM threads",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runList(cmd, opts, syncLimit, sinceMinutes, noSync, listLimit, unreadOnly)
		},
	}

	cmd.Flags().IntVarP(&syncLimit, "sync-limit", "n", 20, "Number of recent conversations to scan during sync (0 to skip sync)")
	cmd.Flags().IntVar(&sinceMinutes, "since-minutes", 0, "Sync all conversations updated within the last X minutes (early-stops pagination)")
	cmd.Flags().BoolVar(&noSync, "no-sync", false, "Skip Graph API sync and list directly from local SQLite database")
	cmd.Flags().IntVarP(&listLimit, "limit", "l", 20, "Maximum number of conversations to return")
	cmd.Flags().BoolVar(&unreadOnly, "unread", false, "Only return unread conversations (is_read = false)")
	return cmd
}

func newUnreadCmd(opts *AppOptions) *cobra.Command {
	var (
		syncLimit    int
		sinceMinutes int
		noSync       bool
		listLimit    int
	)

	cmd := &cobra.Command{
		Use:   "unread",
		Short: "Shortcut for `list --unread`: sync and list unread fan DM conversations",
		RunE: func(cmd *cobra.Command, args []string) error {
			return runList(cmd, opts, syncLimit, sinceMinutes, noSync, listLimit, true)
		},
	}

	cmd.Flags().IntVarP(&syncLimit, "sync-limit", "n", 20, "Number of recent conversations to scan during sync (0 to skip sync)")
	cmd.Flags().IntVar(&sinceMinutes, "since-minutes", 0, "Sync all conversations updated within the last X minutes (early-stops pagination)")
	cmd.Flags().BoolVar(&noSync, "no-sync", false, "Skip Graph API sync and list directly from local SQLite database")
	cmd.Flags().IntVarP(&listLimit, "limit", "l", 20, "Maximum number of unread conversations to return")
	return cmd
}

func runList(cmd *cobra.Command, opts *AppOptions, syncLimit, sinceMinutes int, noSync bool, listLimit int, unreadOnly bool) error {
	if listLimit <= 0 {
		return newCLIValidationErr("--limit must be positive (%d)", listLimit)
	}
	syncOpts, err := buildSyncOptions(cmd, syncLimit, sinceMinutes, noSync)
	if err != nil {
		return err
	}

	st, err := openExistingStore(cmd.Context(), opts)
	if err != nil {
		return err
	}
	defer st.Close()

	svc := service.NewInboxService(st, opts.HTTPClient)
	res, err := svc.List(cmd.Context(), service.ListOptions{
		Account:    opts.Account,
		Sync:       syncOpts,
		ListLimit:  listLimit,
		UnreadOnly: unreadOnly,
	})
	if err != nil {
		return err
	}

	if isJSONOutput(opts.Output) {
		return writeJSONSuccess(cmd.OutOrStdout(), res)
	}

	if len(res.Conversations) == 0 {
		if unreadOnly {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), "No unread conversations.")
		} else {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), "No conversations found.")
		}
		return nil
	}

	for _, c := range res.Conversations {
		status := "[READ]"
		if !c.IsRead {
			status = "[UNREAD]"
		}
		who := "@" + c.ParticipantUsername
		if c.ParticipantUsername == "" {
			who = c.ParticipantIGSID
		}
		senderPrefix := ""
		if c.LastSenderIsSelf {
			senderPrefix = "You: "
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s %s (%s) — %s%s\n  conv_id=%s igsid=%s\n",
			status, who, c.UpdatedTime.Format(time.RFC3339), senderPrefix, c.LastMessageText, c.ConversationID, c.ParticipantIGSID)
	}
	return nil
}
