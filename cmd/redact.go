package cmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/session"
	"github.com/spf13/cobra"
)

var redactCmd = &cobra.Command{
	Use: "redact <entity-id> --reason <text>", Short: "Irreversibly remove an entry's text and sync its replacement", GroupID: "system", Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		reason, _ := cmd.Flags().GetString("reason")
		field, _ := cmd.Flags().GetString("field")
		req, err := db.RedactRequest(args[0], field, reason)
		if err != nil {
			return err
		}
		database, err := db.Open(getBaseDir())
		if err != nil {
			return err
		}
		defer func() { _ = database.Close() }()
		dry, _ := cmd.Flags().GetBool("dry-run")
		manifest, _ := cmd.Flags().GetString("manifest")
		actor := "local"
		if !dry {
			sess, err := session.GetOrCreate(database)
			if err != nil {
				return err
			}
			actor = sess.ID
		}
		report, err := database.Redact(req, actor, dry, manifest)
		if err != nil {
			return err
		}
		if jsonMode(cmd) {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(report)
		}
		action := "Redacted"
		if dry {
			action = "Would redact"
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s %s: fields=%v bytes=%d copies=%d\nPeer exposure: %s\n", action, report.EntityID, report.Fields, report.Bytes, report.Copies, report.PeerExposure)
		return err
	},
}

var redactScanCmd = &cobra.Command{
	Use: "scan", Short: "Find credential shapes without printing their values", Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		sinceText, _ := cmd.Flags().GetString("since")
		sess, _ := cmd.Flags().GetString("session")
		all, _ := cmd.Flags().GetBool("all-projects")
		var since time.Time
		if sinceText != "" {
			var err error
			since, err = time.Parse(time.RFC3339, sinceText)
			if err != nil {
				dur, e := session.ParseDuration(sinceText)
				if e != nil {
					return errors.New("invalid --since; use RFC3339 or duration")
				}
				since = time.Now().Add(-dur)
			}
		}
		dirs := []string{getBaseDir()}
		if all {
			dirs = nil
			seen := map[string]bool{}
			err := filepath.WalkDir(getBaseDir(), func(path string, entry fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if !entry.IsDir() {
					return nil
				}
				switch entry.Name() {
				case ".git", "node_modules", "vendor":
					return filepath.SkipDir
				case ".todos":
					dir := db.ResolveBaseDir(filepath.Dir(path))
					if !seen[dir] {
						seen[dir] = true
						dirs = append(dirs, dir)
					}
					return filepath.SkipDir
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		type projectFindings struct {
			Project  string             `json:"project"`
			Findings []db.RedactFinding `json:"findings"`
		}
		results := []projectFindings{}
		for _, dir := range dirs {
			database, err := db.Open(dir)
			if err != nil {
				return err
			}
			findings, err := database.ScanRedactions(since, sess)
			_ = database.Close()
			if err != nil {
				return err
			}
			results = append(results, projectFindings{dir, findings})
		}
		if jsonMode(cmd) {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(results)
		}
		for _, project := range results {
			for _, f := range project.Findings {
				for _, match := range f.Findings {
					if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s %s %s %s offset=%d length=%d\n", project.Project, f.EntityID, f.Field, match.Kind, match.Start, match.Length); err != nil {
						return err
					}
				}
			}
		}
		return nil
	},
}

var redactStatusCmd = &cobra.Command{
	Use: "status <entity-id>", Short: "Show fields already redacted locally", Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		// Validate the id/type without ever echoing arbitrary input in an error.
		if _, err := db.RedactRequest(args[0], "", "status"); err != nil {
			return err
		}
		database, err := db.Open(getBaseDir())
		if err != nil {
			return err
		}
		defer func() { _ = database.Close() }()
		fields, err := database.RedactionStatus(args[0])
		if err != nil {
			return err
		}
		if jsonMode(cmd) {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{"entity_id": args[0], "fields": fields})
		}
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: %d redacted fields\n", args[0], len(fields))
		return err
	},
}

func init() {
	rootCmd.AddCommand(redactCmd)
	redactCmd.Flags().String("reason", "", "Reason for irreversible redaction (required)")
	redactCmd.Flags().String("field", "", "Redact one supported text field; defaults to all text fields")
	redactCmd.Flags().Bool("dry-run", false, "Report changes without writing or showing content")
	redactCmd.Flags().String("manifest", "", "Write rotation fingerprints to a new private file (0600)")
	redactCmd.AddCommand(redactScanCmd, redactStatusCmd)
	redactScanCmd.Flags().String("since", "", "Scan entries since RFC3339 timestamp or duration")
	redactScanCmd.Flags().String("session", "", "Scan one writing session")
	redactScanCmd.Flags().Bool("all-projects", false, "Scan projects beneath the current work directory")
}
