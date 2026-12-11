package cli

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"github.leon123858.instagramCLI/internal/graph"
	"github.leon123858.instagramCLI/internal/service"
)

func newAuthCmd(opts *AppOptions) *cobra.Command {
	authCmd := &cobra.Command{
		Use:   "auth",
		Short: "Log in with Instagram Unified Login, check status, or log out",
	}

	authCmd.AddCommand(
		newAuthLoginCmd(opts),
		newAuthStatusCmd(opts),
		newAuthLogoutCmd(opts),
	)
	return authCmd
}

func newAuthLoginCmd(opts *AppOptions) *cobra.Command {
	var (
		token      string
		tokenStdin bool
		baseURL    string
		apiVersion string
	)

	cmd := &cobra.Command{
		Use:   "login",
		Short: "Verify and save an Instagram Unified Login access token",
		RunE: func(cmd *cobra.Command, args []string) error {
			rawToken := strings.TrimSpace(token)
			if tokenStdin {
				b, err := io.ReadAll(cmd.InOrStdin())
				if err != nil {
					return fmt.Errorf("read token from stdin: %w", err)
				}
				rawToken = strings.TrimSpace(string(b))
			}
			if rawToken == "" {
				rawToken = strings.TrimSpace(os.Getenv("IGCLI_ACCESS_TOKEN"))
			}
			if rawToken == "" {
				rawToken = strings.TrimSpace(os.Getenv("IG_TOKEN"))
			}

			st, err := openOrCreateStore(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer st.Close()

			svc := service.NewAuthService(st, opts.HTTPClient)
			info, err := svc.Login(cmd.Context(), service.LoginOptions{
				Account:    opts.Account,
				Token:      rawToken,
				BaseURL:    baseURL,
				APIVersion: apiVersion,
			})
			if err != nil {
				return err
			}

			if isJSONOutput(opts.Output) {
				return writeJSONSuccess(cmd.OutOrStdout(), info)
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Logged in as @%s (IG ID: %s, Token: %s)\n",
				info.Username, info.IGUserID, info.TokenMasked)
			return nil
		},
	}

	cmd.Flags().StringVarP(&token, "token", "t", "", "Instagram Unified Login access token (or set IGCLI_ACCESS_TOKEN or IG_TOKEN)")
	cmd.Flags().BoolVar(&tokenStdin, "token-stdin", false, "Read Instagram Unified Login access token from stdin")
	cmd.Flags().StringVar(&baseURL, "base-url", "", "Override Instagram Graph API URL for local mock testing")
	cmd.Flags().StringVar(&apiVersion, "api-version", graph.DefaultAPIVersion, "Meta Graph API version")
	return cmd
}

func newAuthStatusCmd(opts *AppOptions) *cobra.Command {
	var offline bool

	cmd := &cobra.Command{
		Use:   "status",
		Short: "Check current logged-in account and token validity",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := openExistingStore(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer st.Close()

			svc := service.NewAuthService(st, opts.HTTPClient)
			info, err := svc.Status(cmd.Context(), opts.Account, offline)
			if err != nil {
				return err
			}

			if isJSONOutput(opts.Output) {
				return writeJSONSuccess(cmd.OutOrStdout(), info)
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Account: @%s (IG ID: %s, Verified: %v, Token: %s)\n",
				info.Username, info.IGUserID, info.Verified, info.TokenMasked)
			return nil
		},
	}
	cmd.Flags().BoolVar(&offline, "offline", false, "Only check local SQLite credentials without checking assigned Instagram accounts")
	return cmd
}

func newAuthLogoutCmd(opts *AppOptions) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "logout [username]",
		Short: "Logout and clean up local token and cached DM states from SQLite",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			targetAcc := opts.Account
			if len(args) == 1 {
				targetAcc = args[0]
			}

			st, err := openExistingStore(cmd.Context(), opts)
			if err != nil {
				return err
			}
			defer st.Close()

			svc := service.NewAuthService(st, opts.HTTPClient)
			res, err := svc.Logout(cmd.Context(), targetAcc)
			if err != nil {
				return err
			}

			if isJSONOutput(opts.Output) {
				return writeJSONSuccess(cmd.OutOrStdout(), res)
			}
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Logged out @%s (db_removed=%v)\n",
				res.Username, res.DatabaseRemoved)
			return nil
		},
	}
	return cmd
}
