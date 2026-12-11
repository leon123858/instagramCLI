package cli

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/spf13/cobra"
	"github.leon123858.instagramCLI/internal/graph"
	"github.leon123858.instagramCLI/internal/service"
	"github.leon123858.instagramCLI/internal/store"
)

// AppOptions holds global flags and dependencies injectable for CLI execution and local mock testing.
type AppOptions struct {
	Account    string
	Output     string
	DBPath     string
	Stdin      io.Reader
	Stdout     io.Writer
	Stderr     io.Writer
	HTTPClient *http.Client
}

// NewRootCmd constructs the root Cobra command for `igcli`.
func NewRootCmd(opts *AppOptions) *cobra.Command {
	if opts == nil {
		opts = &AppOptions{}
	}
	if opts.Stdin == nil {
		opts.Stdin = os.Stdin
	}
	if opts.Stdout == nil {
		opts.Stdout = os.Stdout
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}

	rootCmd := &cobra.Command{
		Use:           "igcli",
		Short:         "Official Instagram Graph API DM CLI for AI Agents",
		Long:          "igcli manages Instagram Professional account Direct Messages via Meta's official Graph API and local SQLite state.",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	rootCmd.SetIn(opts.Stdin)
	rootCmd.SetOut(opts.Stdout)
	rootCmd.SetErr(opts.Stderr)

	rootCmd.PersistentFlags().StringVarP(&opts.Account, "account", "u", "", "Instagram username or account ID")
	rootCmd.PersistentFlags().StringVarP(&opts.Output, "output", "o", "", "Output format: text or json (or set IGCLI_OUTPUT=json)")
	rootCmd.PersistentFlags().StringVar(&opts.DBPath, "db-path", "", "Custom SQLite database file path (defaults to ~/.local/share/igcli/igcli.db)")

	rootCmd.AddCommand(
		newAuthCmd(opts),
		newListCmd(opts),
		newUnreadCmd(opts),
		newReadCmd(opts),
		newMarkCmd(opts),
		newSendCmd(opts),
	)
	return rootCmd
}

// Execute runs the CLI with os.Args and returns the semantic exit code.
func Execute() int {
	opts := &AppOptions{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
	}
	cmd := NewRootCmd(opts)
	if err := cmd.Execute(); err != nil {
		return writeErrorOutput(opts.Stdout, opts.Stderr, opts.Output, os.Args[1:], err)
	}
	return service.ExitOK
}

// openOrCreateStore is used exclusively by `auth login` to initialize the SQLite file on disk.
func openOrCreateStore(ctx context.Context, opts *AppOptions) (*store.Store, error) {
	return store.Open(ctx, opts.DBPath)
}

// openExistingStore opens the SQLite database without creating an empty file if the user is not logged in.
func openExistingStore(ctx context.Context, opts *AppOptions) (*store.Store, error) {
	return store.OpenExisting(ctx, opts.DBPath)
}

func newCLIValidationErr(format string, args ...any) error {
	return &service.AppError{
		Code:    graph.ErrKindValidation,
		Message: fmt.Sprintf(format, args...),
	}
}

func buildSyncOptions(cmd *cobra.Command, syncLimit, sinceMinutes int, noSync bool) (service.SyncOptions, error) {
	if syncLimit < 0 {
		return service.SyncOptions{}, newCLIValidationErr("--sync-limit cannot be negative (%d)", syncLimit)
	}
	if sinceMinutes < 0 {
		return service.SyncOptions{}, newCLIValidationErr("--since-minutes cannot be negative (%d)", sinceMinutes)
	}
	limitExplicit := cmd.Flags().Changed("sync-limit")
	if noSync || (limitExplicit && syncLimit == 0 && sinceMinutes == 0) {
		return service.SyncOptions{SkipSync: true}, nil
	}
	effLimit := 0
	if limitExplicit && syncLimit > 0 {
		effLimit = syncLimit
	} else if sinceMinutes == 0 {
		effLimit = syncLimit
	}
	return service.SyncOptions{
		Limit:        effLimit,
		SinceMinutes: sinceMinutes,
	}, nil
}
