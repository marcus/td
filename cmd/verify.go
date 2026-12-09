package cmd

import (
	"fmt"
	"strings"

	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/internal/output"
	"github.com/marcus/td/internal/session"
	"github.com/marcus/td/internal/vcs"
	"github.com/spf13/cobra"
)

var verifyCmd = &cobra.Command{
	Use:   "verify <issue-id>",
	Short: "Record or list structured verification proof for an issue",
	Long: `Record what was checked, against which commit, and the verdict.

With --verdict, td records a proof row. --ref defaults to the current git
HEAD (suffixed +dirty when the worktree has uncommitted changes). Without
--verdict, td lists the issue's proof records.

Proof records appear in td show and td show --json under "verifications".`,
	Example: `  td verify td-a1b2 --cmd "go test ./..." --verdict pass
  td verify td-a1b2 --cmd "make e2e" --verdict fail --artifact /tmp/e2e.log --note "flaky login"
  td verify td-a1b2 --json`,
	GroupID: "workflow",
	Args:    cobra.ExactArgs(1),
	RunE:    runVerify,
}

func runVerify(cmd *cobra.Command, args []string) error {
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

	verdict, _ := cmd.Flags().GetString("verdict")
	verdict = strings.ToLower(strings.TrimSpace(verdict))
	if verdict == "" {
		for _, f := range []string{"cmd", "ref", "artifact", "note"} {
			if cmd.Flags().Changed(f) {
				return reportFailure(isJSON, output.ErrCodeInvalidInput, fmt.Errorf("--%s needs --verdict pass|fail|skip", f))
			}
		}
		list, err := database.ListVerifications(issue.ID)
		if err != nil {
			return reportFailure(isJSON, output.ErrCodeDatabaseError, err)
		}
		if isJSON {
			return output.JSON(jsonList(list))
		}
		if len(list) == 0 {
			fmt.Printf("No verification records for %s\n", issue.ID)
			return nil
		}
		for _, v := range list {
			printVerification(v)
		}
		return nil
	}
	if !models.IsValidVerdict(verdict) {
		return reportFailure(isJSON, output.ErrCodeInvalidInput, fmt.Errorf("invalid --verdict %q (want pass|fail|skip)", verdict))
	}

	sess, err := session.GetOrCreate(database)
	if err != nil {
		return reportFailure(isJSON, output.ErrCodeNoActiveSession, err)
	}

	command, _ := cmd.Flags().GetString("cmd")
	ref, _ := cmd.Flags().GetString("ref")
	artifact, _ := cmd.Flags().GetString("artifact")
	note, _ := cmd.Flags().GetString("note")
	ref = strings.TrimSpace(ref)
	if ref == "" {
		ref = currentVCSRef(baseDir)
	}

	v := &models.Verification{
		IssueID:   issue.ID,
		SessionID: sess.ID,
		Command:   strings.TrimSpace(command),
		VCSRef:    ref,
		Verdict:   models.VerificationVerdict(verdict),
		Artifact:  strings.TrimSpace(artifact),
		Note:      strings.TrimSpace(note),
	}
	if err := database.RecordVerification(v); err != nil {
		return reportFailure(isJSON, output.ErrCodeDatabaseError, err)
	}

	if isJSON {
		return output.EmitResult("verified", map[string]any{"verification": v})
	}
	fmt.Printf("VERIFIED %s: %s\n", issue.ID, strings.ToUpper(verdict))
	printVerification(*v)
	return nil
}

// currentVCSRef returns the current VCS revision's short SHA, suffixed +dirty
// for an unclean worktree, or "" outside a VCS repository.
func currentVCSRef(baseDir string) string {
	state, err := vcs.Detect(baseDir).State()
	if err != nil || state == nil || state.CommitSHA == "" {
		return ""
	}
	ref := state.CommitSHA
	if len(ref) > 12 {
		ref = ref[:12]
	}
	if !state.IsClean {
		ref += "+dirty"
	}
	return ref
}

func printVerification(v models.Verification) {
	ref := v.VCSRef
	if ref == "" {
		ref = "(no ref)"
	}
	command := output.IndentContinuation(v.Command)
	if command == "" {
		command = "(no command)"
	}
	fmt.Printf("  [%s] %-4s %s @ %s by %s\n", v.CreatedAt.Format("2006-01-02 15:04"), v.Verdict, command, ref, v.SessionID)
	if v.Artifact != "" {
		fmt.Printf("         artifact: %s\n", output.IndentContinuation(v.Artifact))
	}
	if v.Note != "" {
		fmt.Printf("         note: %s\n", output.IndentContinuation(v.Note))
	}
}

func init() {
	rootCmd.AddCommand(verifyCmd)
	verifyCmd.Flags().String("cmd", "", "Check that was run (e.g. \"go test ./...\")")
	verifyCmd.Flags().String("ref", "", "VCS ref the check ran against (default: current HEAD)")
	verifyCmd.Flags().String("verdict", "", "Outcome: pass, fail or skip")
	verifyCmd.Flags().String("artifact", "", "Optional path or URL to output/evidence")
	verifyCmd.Flags().String("note", "", "Optional short note")
}
