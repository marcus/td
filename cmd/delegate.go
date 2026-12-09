package cmd

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/internal/output"
	"github.com/marcus/td/internal/session"
	"github.com/spf13/cobra"
)

// selfLabel is the shorthand for "the calling session's own actor label"
// (its TD_CONTEXT_ID, else its session id).
const selfLabel = "@me"

// maxDelegationLabelLen matches the --reviewed-by cap: a label is an
// identifier for humans and agents to read, not prose.
const maxDelegationLabelLen = 120

var delegateCmd = &cobra.Command{
	Use:   "delegate <issue-id>",
	Short: "Declare who implements and who reviews an issue",
	Long: `Declare the implementer and reviewer actors for an issue.

In trusted mode, a declared implementer takes precedence over session inference
when td decides whether an approval is a self-review. In mechanical modes
(delegated, balanced, strict), declarations only tighten the gate and never
clear prior session involvement. Without a declaration, td infers the
implementer from session history exactly as before.

A label names a logical actor. Use the sub-agent's TD_CONTEXT_ID so the
declaration and the agent's session describe the same actor. "@me" means the
calling session's own label (its TD_CONTEXT_ID, else its session id).

Declaring a reviewer records intent only. The independence gate stays at
td approve.`,
	Example: `  td delegate td-a1b2 --implementer impl-auth --reviewer reviewer-1
  TD_CONTEXT_ID=impl-auth td delegate td-a1b2 --implementer @me
  td delegate td-a1b2 --show --json
  td delegate td-a1b2 --clear-implementer --reason "reassigning"`,
	GroupID: "workflow",
	Args:    cobra.ExactArgs(1),
	RunE:    runDelegate,
}

type delegationView struct {
	IssueID     string                  `json:"issue_id"`
	Implementer *models.RoleDelegation  `json:"implementer"`
	Reviewer    *models.RoleDelegation  `json:"reviewer"`
	History     []models.RoleDelegation `json:"history"`
}

func runDelegate(cmd *cobra.Command, args []string) error {
	isJSON := jsonMode(cmd)
	baseDir := getBaseDir()

	database, err := db.Open(baseDir)
	if err != nil {
		return reportFailure(isJSON, output.ErrCodeDatabaseError, err)
	}
	defer func() { _ = database.Close() }()

	issue, err := database.GetIssue(args[0])
	if err != nil {
		return reportFailure(isJSON, output.ErrCodeNotFound, err)
	}

	implementer, _ := cmd.Flags().GetString("implementer")
	reviewer, _ := cmd.Flags().GetString("reviewer")
	clearImpl, _ := cmd.Flags().GetBool("clear-implementer")
	clearRev, _ := cmd.Flags().GetBool("clear-reviewer")
	reason, _ := cmd.Flags().GetString("reason")
	setImpl := cmd.Flags().Changed("implementer")
	setRev := cmd.Flags().Changed("reviewer")

	if setImpl && clearImpl {
		return reportFailure(isJSON, output.ErrCodeInvalidInput, fmt.Errorf("--implementer and --clear-implementer conflict"))
	}
	if setRev && clearRev {
		return reportFailure(isJSON, output.ErrCodeInvalidInput, fmt.Errorf("--reviewer and --clear-reviewer conflict"))
	}

	mutating := setImpl || setRev || clearImpl || clearRev
	if mutating {
		sess, err := session.GetOrCreate(database)
		if err != nil {
			return reportFailure(isJSON, output.ErrCodeNoActiveSession, err)
		}
		reason = strings.TrimSpace(reason)

		type change struct {
			role  models.DelegationRole
			label string
		}
		var changes []change
		for _, c := range []struct {
			set, clear bool
			raw        string
			role       models.DelegationRole
			flag       string
		}{
			{setImpl, clearImpl, implementer, models.RoleImplementer, "--implementer"},
			{setRev, clearRev, reviewer, models.RoleReviewer, "--reviewer"},
		} {
			switch {
			case c.clear:
				changes = append(changes, change{c.role, ""})
			case c.set:
				label, err := normalizeDelegationLabel(c.raw, sess)
				if err != nil {
					return reportFailure(isJSON, output.ErrCodeInvalidInput, fmt.Errorf("%s: %w", c.flag, err))
				}
				changes = append(changes, change{c.role, label})
			}
		}

		callerLabel := actorLabel(sess)
		for _, c := range changes {
			resolved := ""
			if c.label != "" && (c.label == callerLabel || c.label == sess.ID) {
				resolved = sess.ID
			}
			if _, err := database.RecordDelegation(issue.ID, c.role, c.label, sess.ID, resolved, reason); err != nil {
				return reportFailure(isJSON, output.ErrCodeDatabaseError, err)
			}
		}
	}

	view, err := loadDelegationView(database, issue.ID)
	if err != nil {
		return reportFailure(isJSON, output.ErrCodeDatabaseError, err)
	}

	if isJSON {
		if mutating {
			return output.EmitResult("delegated", map[string]any{
				"issue_id":    view.IssueID,
				"implementer": view.Implementer,
				"reviewer":    view.Reviewer,
				"history":     view.History,
			})
		}
		return output.JSON(view)
	}

	if mutating {
		fmt.Printf("DELEGATED %s\n", issue.ID)
	}
	printDelegationView(view)
	return nil
}

func loadDelegationView(database *db.DB, issueID string) (delegationView, error) {
	view := delegationView{IssueID: issueID}
	var err error
	if view.Implementer, err = database.GetActiveDelegation(issueID, models.RoleImplementer); err != nil {
		return view, err
	}
	if view.Reviewer, err = database.GetActiveDelegation(issueID, models.RoleReviewer); err != nil {
		return view, err
	}
	history, err := database.ListDelegations(issueID)
	if err != nil {
		return view, err
	}
	view.History = jsonList(history)
	return view, nil
}

func printDelegationView(view delegationView) {
	line := func(role string, d *models.RoleDelegation) {
		if d == nil {
			fmt.Printf("  %-12s (inferred from sessions)\n", role+":")
			return
		}
		extra := ""
		if d.ResolvedSessionID != "" {
			extra = " [" + d.ResolvedSessionID + "]"
		}
		fmt.Printf("  %-12s %s%s (declared by %s)\n", role+":", d.ActorLabel, extra, d.DeclaredBySession)
	}
	line("implementer", view.Implementer)
	line("reviewer", view.Reviewer)
}

// normalizeDelegationLabel trims a label, expands @me and rejects labels that
// would render badly in audit output.
func normalizeDelegationLabel(raw string, sess *session.Session) (string, error) {
	label := strings.TrimSpace(raw)
	if label == selfLabel {
		label = actorLabel(sess)
	}
	if label == "" {
		return "", fmt.Errorf("label is empty (use %s for your own label, or the --clear flag)", selfLabel)
	}
	if len(label) > maxDelegationLabelLen {
		return "", fmt.Errorf("label is longer than %d characters", maxDelegationLabelLen)
	}
	for _, r := range label {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return "", fmt.Errorf("label must not contain whitespace or control characters")
		}
	}
	return label, nil
}

func init() {
	rootCmd.AddCommand(delegateCmd)
	delegateCmd.Flags().String("implementer", "", "Declare the implementer actor label (@me for yourself)")
	delegateCmd.Flags().String("reviewer", "", "Declare the reviewer actor label (@me for yourself)")
	delegateCmd.Flags().Bool("show", false, "Show the declared roles (default when no change is requested)")
	delegateCmd.Flags().Bool("clear-implementer", false, "Remove the implementer declaration (revert to session inference)")
	delegateCmd.Flags().Bool("clear-reviewer", false, "Remove the reviewer declaration")
	delegateCmd.Flags().String("reason", "", "Why the role was declared or cleared (recorded for audit)")
}
