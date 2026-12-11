package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"
	"github.leon123858.instagramCLI/internal/service"
)

func newReadCmd(opts *AppOptions) *cobra.Command {
	var (
		msgLimit     int
		syncLimit    int
		sinceMinutes int
		noSync       bool
	)

	cmd := &cobra.Command{
		Use:   "read <@username|conversation_id>",
		Short: "Sync and read m recent messages of a conversation (marking the last_seen message)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if msgLimit <= 0 {
				return newCLIValidationErr("--limit (-m) must be positive (%d)", msgLimit)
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
			res, err := svc.Read(cmd.Context(), service.ReadOptions{
				Account:      opts.Account,
				Target:       args[0],
				Sync:         syncOpts,
				MessageLimit: msgLimit,
			})
			if err != nil {
				return err
			}

			if isJSONOutput(opts.Output) {
				return writeJSONSuccess(cmd.OutOrStdout(), res)
			}

			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Conversation %s with @%s (%d messages):\n",
				res.ConversationID, res.ParticipantUsername, len(res.Messages))
			if res.ClampedToOfficialMax20 {
				_, _ = fmt.Fprintln(cmd.OutOrStdout(), "Note: Meta official Graph API limits conversation message reads to the 20 most recent messages.")
			}

			for _, m := range res.Messages {
				who := "@" + m.FromUsername
				if m.IsSelf {
					who = "You"
				} else if m.FromUsername == "" {
					who = m.FromIGSID
				}
				seenTag := ""
				if m.IsLastSeen {
					seenTag = "  <-- [LAST SEEN]"
				}
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "[%s] %s: %s (id=%s)%s\n",
					m.CreatedTime.Format(time.RFC3339), who, m.Summary, m.ID, seenTag)
			}
			return nil
		},
	}

	cmd.Flags().IntVarP(&msgLimit, "limit", "m", 10, "Number of recent messages m to read (Meta official max: 20)")
	cmd.Flags().IntVarP(&syncLimit, "sync-limit", "n", 20, "Number of recent conversations to scan during pre-read sync (0 to skip sync)")
	cmd.Flags().IntVar(&sinceMinutes, "since-minutes", 0, "Sync conversations updated within the last X minutes before reading")
	cmd.Flags().BoolVar(&noSync, "no-sync", false, "Skip Graph API sync before reading")
	return cmd
}
