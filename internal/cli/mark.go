package cli

import (
	"fmt"

	"github.com/spf13/cobra"
	"github.leon123858.instagramCLI/internal/service"
)

func newMarkCmd(opts *AppOptions) *cobra.Command {
	var localOnly bool

	cmd := &cobra.Command{
		Use:     "mark <@username|conv:id|igsid:id>",
		Aliases: []string{"seen", "mark-read"},
		Short:   "Mark a conversation as read via official mark_seen action and update SQLite state",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openExistingStore(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer st.Close()

			svc := service.NewInboxService(st, opts.HTTPClient)
			res, err := svc.Mark(cmd.Context(), service.MarkOptions{
				Account:   opts.Account,
				Target:    args[0],
				LocalOnly: localOnly,
			})
			if err != nil {
				return err
			}

			if isJSONOutput(opts.Output) {
				return writeJSONSuccess(cmd.OutOrStdout(), res)
			}

			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Marked @%s (conv=%s, msg=%s) as read (remote_seen=%v, local_read=%v)\n",
				res.ParticipantUsername, res.ConversationID, res.MarkedMessageID, res.RemoteMarkedSeen, res.LocalMarkedRead)
			if res.RemoteSkipReason != "" {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "  Note: %s\n", res.RemoteSkipReason)
			}
			return nil
		},
	}

	cmd.Flags().BoolVar(&localOnly, "local-only", false, "Only mark read in local SQLite DB without calling Graph API mark_seen")
	return cmd
}
