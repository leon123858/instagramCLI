package cli

import (
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.leon123858.instagramCLI/internal/service"
)

func newSendCmd(opts *AppOptions) *cobra.Command {
	var (
		text       string
		textStdin  bool
		commentID  string
		humanAgent bool
		force      bool
		dryRun     bool
	)

	cmd := &cobra.Command{
		Use:   "send [@username|igsid:id|conv:id]",
		Short: "Resolve recipient from SQLite DB and send an official Instagram Direct Message",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var target string
			if len(args) == 1 {
				target = args[0]
			}

			msgText := text
			if textStdin {
				b, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return fmt.Errorf("read message text from stdin: %w", err)
				}
				msgText = strings.TrimRight(string(b), "\r\n")
			}

			st, err := openExistingStore(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer st.Close()

			svc := service.NewInboxService(st, opts.HTTPClient)
			res, err := svc.Send(cmd.Context(), service.SendOptions{
				Account:    opts.Account,
				Target:     target,
				CommentID:  commentID,
				Text:       msgText,
				HumanAgent: humanAgent,
				Force:      force,
				DryRun:     dryRun,
			})
			if err != nil {
				return err
			}

			if isJSONOutput(opts.Output) {
				return writeJSONSuccess(cmd.OutOrStdout(), res)
			}

			if res.DryRun {
				_, _ = fmt.Fprintf(cmd.OutOrStdout(), "[DRY RUN] Would send to @%s (igsid=%s, comment_id=%s): %q\n",
					res.RecipientUsername, res.RecipientIGSID, res.CommentID, res.Text)
				return nil
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Sent message to @%s (igsid=%s, message_id=%s)\n",
				res.RecipientUsername, res.RecipientIGSID, res.MessageID)
			return nil
		},
	}

	cmd.Flags().StringVarP(&text, "text", "t", "", "Message text to send (<= 1000 characters)")
	cmd.Flags().BoolVar(&textStdin, "text-stdin", false, "Read message text from stdin (recommended for multiline AI Agent replies)")
	cmd.Flags().StringVar(&commentID, "comment-id", "", "Send an official Private Reply DM to a Post/Reel comment ID")
	cmd.Flags().BoolVar(&humanAgent, "human-agent", false, "Attach official HUMAN_AGENT tag for 24h-7d customer support window")
	cmd.Flags().BoolVar(&force, "force", false, "Bypass local reply-window precheck and let Meta Graph API evaluate directly")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Resolve recipient from SQLite and validate without actually sending")
	return cmd
}
