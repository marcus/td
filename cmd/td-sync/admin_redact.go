package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"strings"

	"github.com/marcus/td/internal/api"
	"github.com/marcus/td/internal/serverdb"
)

func runAdminRedact(args []string) {
	if err := adminRedact(args, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

// adminRedact is separated from exit handling so every output mode can be
// exercised without a child process or a production database.
func adminRedact(args []string, out, errOut io.Writer) error {
	cfg := api.LoadConfig()
	fs := flag.NewFlagSet("admin redact", flag.ContinueOnError)
	fs.SetOutput(errOut)
	project := fs.String("project", "", "project ID")
	entity := fs.String("entity", "", "one log, comment, handoff or issue ID")
	seq := fs.Int64("seq", 0, "optional exact server sequence")
	field := fs.String("field", "", "optional target field (default: entity text fields)")
	reason := fs.String("reason", "", "redaction reason, never the secret")
	confirm := fs.Bool("confirm", false, "confirm irreversible history rewrite")
	dryRun := fs.Bool("dry-run", false, "report affected entries without writing")
	asJSON := fs.Bool("json", false, "structured output")
	dataDir := fs.String("data-dir", cfg.ProjectDataDir, "project data directory")
	dbPath := fs.String("db", cfg.ServerDBPath, "server.db containing peer sync cursors")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if *project == "" || *entity == "" || strings.TrimSpace(*reason) == "" {
		return errors.New("--project, --entity and --reason are required")
	}
	if !*dryRun && !*confirm {
		return errors.New("--confirm is required for irreversible history purge (or use --dry-run)")
	}
	actor := "host-operator"
	if u, err := user.Current(); err == nil {
		actor = u.Username
	}
	fields := []string(nil)
	if *field != "" {
		fields = []string{*field}
	}
	// Resolve the cursor DB before mutating history: an incorrect path should
	// neither create a fresh server.db nor hide missing blast-radius evidence.
	if _, err := os.Stat(*dbPath); err != nil {
		return errors.New("server cursor database not found; set --db")
	}
	store, err := serverdb.OpenRedactionCursorDB(*dbPath)
	if err != nil {
		return fmt.Errorf("open server cursor database: %w", err)
	}
	defer func() { _ = store.Close() }()
	opts := api.HistoryRedactOptions{ProjectID: *project, EntityID: *entity, Fields: fields, Seq: *seq, Reason: *reason, Actor: actor, DryRun: *dryRun}
	// Obtain the exposure report from a dry resolution before beginning writes.
	previewOpts := opts
	previewOpts.DryRun = true
	preview, err := api.RedactServerHistory(*dataDir, previewOpts)
	if err != nil {
		return err
	}
	exposure, err := store.RedactionExposure(*project, preview.FirstSeq)
	if err != nil {
		return err
	}
	report := preview
	if !*dryRun {
		report, err = api.RedactServerHistory(*dataDir, opts)

		if err != nil {
			return err
		}
		exposure, err = store.RedactionExposure(*project, report.FirstSeq)
		if err != nil {
			return err
		}
	}
	result := struct {
		api.HistoryRedactReport
		ExposedPeers []serverdb.RedactionExposure `json:"exposed_peers"`
		ExposureNote string                       `json:"exposure_note"`
	}{report, exposure, "Recorded cursors only; backups and exports require separate cleanup. Run td redact and sync peers before purging history."}
	if *asJSON {
		return json.NewEncoder(out).Encode(result)
	}
	verb := "Purged"
	if *dryRun {
		verb = "Would purge"
	}
	_, err = fmt.Fprintf(out, "%s %d events for %s; sequences %d..%d; %d cached snapshots; %d recorded peers exposed\n", verb, report.Events, report.EntityID, report.FirstSeq, report.LastSeq, report.Snapshots, len(exposure))
	return err
}

func runAdminRedactScan(args []string) {
	if err := adminRedactScan(args, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func adminRedactScan(args []string, out, errOut io.Writer) error {
	cfg := api.LoadConfig()
	fs := flag.NewFlagSet("admin redact-scan", flag.ContinueOnError)
	fs.SetOutput(errOut)
	project := fs.String("project", "", "project ID")
	allProjects := fs.Bool("all-projects", false, "scan all project event databases")
	asJSON := fs.Bool("json", false, "structured output")
	dataDir := fs.String("data-dir", cfg.ProjectDataDir, "project data directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if (*project == "" && !*allProjects) || (*project != "" && *allProjects) {
		return errors.New("choose --project or --all-projects")
	}
	projects := []string{*project}
	if *allProjects {
		var err error
		projects, err = api.RedactionProjectIDs(*dataDir)
		if err != nil {
			return fmt.Errorf("list project history: %w", err)
		}
	}
	type projectFindings struct {
		ProjectID string               `json:"project_id"`
		Findings  []api.HistoryFinding `json:"findings"`
	}
	results := []projectFindings{}
	for _, id := range projects {
		db, err := api.OpenRedactionHistory(*dataDir, id)
		if err != nil {
			return err
		}
		findings, err := api.ScanRedactionHistory(db)
		_ = db.Close()
		if err != nil {
			return err
		}
		results = append(results, projectFindings{id, findings})
	}
	if *asJSON {
		return json.NewEncoder(out).Encode(results)
	}
	for _, result := range results {
		if _, err := fmt.Fprintf(out, "%s: %d affected event entries\n", result.ProjectID, len(result.Findings)); err != nil {
			return err
		}
		for _, finding := range result.Findings {
			if _, err := fmt.Fprintf(out, "  sequence %d %s/%s: %d credential-shaped matches\n", finding.ServerSeq, finding.EntityType, finding.EntityID, len(finding.Matches)); err != nil {
				return err
			}
		}
	}
	return nil
}
