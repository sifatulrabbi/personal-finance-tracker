package main

import (
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"simply-finance/internal/auth"
)

func newMCPTokenCommand(random io.Reader, now func() time.Time) *cobra.Command {
	var name, email string
	command := &cobra.Command{Use: "mcp-token", Short: "Issue an MCP client token and print its configuration entry", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, args []string) error {
		secret, entry, err := auth.IssueToken(random, now(), name, email)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), `Token, shown only this once. Give it to the client as a bearer token:
%s

Add this line to .env.runtime. If MCP_TOKENS_JSON is already set, add only the {...} entry to its array:
MCP_TOKENS_JSON=[%s]
`, secret, entry)
		return err
	}}
	command.Flags().StringVar(&name, "name", "", "client name, unique among the configured tokens")
	command.Flags().StringVar(&email, "email", "", "allowed household member the client acts for")
	command.MarkFlagRequired("name")
	command.MarkFlagRequired("email")
	return command
}
