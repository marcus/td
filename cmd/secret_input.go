package cmd

import (
	"fmt"

	"github.com/marcus/td/internal/redact"
	"github.com/spf13/cobra"
)

func addAllowSecretsFlag(cmd *cobra.Command) {
	cmd.Flags().Bool("allow-secrets", false, "Keep credential-shaped text (intentional fixtures only)")
}

// scrubAgentText runs after stdin/file expansion and before persistence or JSON
// output. Warnings name only the count, so they cannot echo submitted secrets.
func scrubAgentText(cmd *cobra.Command, text string) string {
	allow, _ := cmd.Flags().GetBool("allow-secrets")
	if allow {
		return text
	}
	clean, findings := redact.ScrubText(text)
	if len(findings) > 0 {
		_, _ = fmt.Fprintf(cmd.ErrOrStderr(), "warning: scrubbed %d credential-shaped value(s); use --allow-secrets for intentional fixtures\n", len(findings))
	}
	return clean
}

func scrubAgentItems(cmd *cobra.Command, items []string) {
	for i, item := range items {
		items[i] = scrubAgentText(cmd, item)
	}
}
