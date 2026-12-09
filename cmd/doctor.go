package cmd

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/marcus/td/internal/agent"
	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/syncclient"
	"github.com/marcus/td/internal/syncconfig"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

type doctorCheck struct {
	Name    string `json:"name"`
	Status  string `json:"status"`
	Message string `json:"message,omitempty"`
}
type doctorReport struct {
	OK    bool          `json:"ok"`
	Setup []doctorCheck `json:"setup"`
	Sync  []doctorCheck `json:"sync"`
}

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Check and repair local setup; diagnose sync",
	Long: `Checks project setup and sync health. On a terminal, offers safe local
setup fixes. Otherwise reports only. Use --yes to initialize a missing project
and install or update td's agent instructions. Sync login is never automatic.`,
	GroupID: "system",
	Args:    cobra.NoArgs,
	// Diagnostics must not trigger startup sync, including in --check mode.
	PersistentPreRun:  func(*cobra.Command, []string) {},
	PersistentPostRun: func(*cobra.Command, []string) {},
	RunE:              runDoctor,
}

func runDoctor(cmd *cobra.Command, args []string) error {
	cmd.SilenceUsage = true
	checkOnly, _ := cmd.Flags().GetBool("check")
	yes, _ := cmd.Flags().GetBool("yes")
	asJSON := jsonMode(cmd)
	reader := bufio.NewReader(cmd.InOrStdin())
	interactive := false
	if file, ok := cmd.InOrStdin().(*os.File); ok {
		interactive = term.IsTerminal(int(file.Fd())) && !checkOnly && !asJSON
	}
	fix := func(description string) bool {
		if checkOnly {
			return false
		}
		if yes {
			return true
		}
		if !interactive {
			return false
		}
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "%s? [y/N]: ", description)
		response, _ := reader.ReadString('\n')
		response = strings.ToLower(strings.TrimSpace(response))
		return response == "y" || response == "yes"
	}
	baseDir := getBaseDir()
	report := doctorReport{Setup: doctorSetup(baseDir, fix), Sync: doctorSync(baseDir)}
	report.OK = true
	for _, checks := range [][]doctorCheck{report.Setup, report.Sync} {
		for _, c := range checks {
			if c.Status == "fail" || c.Status == "warn" {
				report.OK = false
			}
		}
	}
	if asJSON {
		if err := json.NewEncoder(cmd.OutOrStdout()).Encode(report); err != nil {
			return err
		}
	} else {
		printDoctorChecks(cmd.OutOrStdout(), "Setup", report.Setup)
		printDoctorChecks(cmd.OutOrStdout(), "Sync", report.Sync)
	}
	if !report.OK {
		return fmt.Errorf("doctor found issues needing attention: %w", errSilentExit)
	}
	return nil
}

func printDoctorChecks(w io.Writer, section string, checks []doctorCheck) {
	_, _ = fmt.Fprintln(w, section)
	for _, c := range checks {
		_, _ = fmt.Fprintf(w, "  %-23s %s", c.Name, strings.ToUpper(c.Status))
		if c.Message != "" {
			_, _ = fmt.Fprintf(w, " (%s)", c.Message)
		}
		_, _ = fmt.Fprintln(w)
	}
}

func doctorSetup(baseDir string, fix func(string) bool) []doctorCheck {
	baseDir = db.ResolveBaseDir(baseDir)
	initialized := doctorCheck{Name: "Project initialized", Status: "ok"}
	info, err := os.Stat(filepath.Join(baseDir, ".todos", "issues.db"))
	if err != nil || info.IsDir() {
		initialized.Status = "fail"
		initialized.Message = "run td init or td doctor --yes"
		// Only create missing state. Never overwrite or reinitialize an existing
		// database that cannot be read, or a directory at its path.
		if os.IsNotExist(err) && fix("Initialize td project") {
			database, initErr := db.Initialize(baseDir)
			if initErr != nil {
				initialized.Message = initErr.Error()
			} else {
				_ = database.Close()
				initialized.Status, initialized.Message = "ok", "initialized"
			}
		} else if err != nil && !os.IsNotExist(err) {
			initialized.Message = err.Error()
		}
	}
	guidance := doctorCheck{Name: "Agent instructions", Status: "ok"}
	path, current, err := agent.InstructionsStatus(baseDir)
	if err != nil {
		guidance.Status, guidance.Message = "fail", err.Error()
	} else if !current {
		guidance.Status, guidance.Message = "fail", "missing or outdated; run td doctor --yes ("+filepath.Base(path)+")"
		if fix("Install/update td guidance in " + filepath.Base(path)) {
			if err := agent.InstallInstructions(path); err != nil {
				guidance.Message = err.Error()
			} else {
				guidance.Status, guidance.Message = "ok", filepath.Base(path)+" updated"
			}
		}
	} else {
		guidance.Message = filepath.Base(path)
	}
	return []doctorCheck{initialized, guidance}
}

func doctorSync(baseDir string) []doctorCheck {
	checks := make([]doctorCheck, 0, 6)
	add := func(name, status, message string) { checks = append(checks, doctorCheck{name, status, message}) }
	auth, err := syncconfig.LoadAuth()
	authOK := err == nil && auth != nil && auth.APIKey != ""
	if authOK {
		add("Auth config", "ok", auth.Email)
	} else if err != nil {
		add("Auth config", "fail", err.Error())
	} else {
		add("Auth config", "fail", "not logged in; run td auth login")
	}
	serverURL := syncconfig.GetServerURL()
	apiKey, deviceID := "", ""
	if authOK {
		apiKey, deviceID = auth.APIKey, auth.DeviceID
	}
	client := syncclient.New(serverURL, apiKey, deviceID)
	client.HTTP.Timeout = 5 * time.Second
	_, err = client.HealthCheck()
	serverOK := err == nil
	if serverOK {
		add("Server reachable", "ok", serverURL)
	} else {
		add("Server reachable", "fail", err.Error())
	}
	if !authOK || !serverOK {
		add("Auth valid", "skip", "")
	} else {
		_, err := client.ListProjects()
		if err == nil {
			add("Auth valid", "ok", "")
		} else if errors.Is(err, syncclient.ErrUnauthorized) {
			add("Auth valid", "fail", "invalid or expired API key")
		} else {
			add("Auth valid", "fail", err.Error())
		}
	}
	// Read-only access skips migrations and all write-side pragmas.
	baseDir = db.ResolveBaseDir(baseDir)
	conn, err := db.OpenSQLite(filepath.Join(baseDir, ".todos", "issues.db"), db.OpenOptions{ReadOnly: true})
	if err != nil {
		add("Local database", "fail", err.Error())
		add("Sync linked", "skip", "")
		add("Pending events", "skip", "")
		return checks
	}
	defer func() { _ = conn.Close() }()
	database := db.NewWithConn(conn, baseDir)
	if err := database.QuickCheck(); err != nil {
		add("Local database", "fail", err.Error())
		add("Sync linked", "skip", "")
		add("Pending events", "skip", "")
		return checks
	}
	add("Local database", "ok", "")
	state, err := database.GetSyncState()
	if err != nil {
		add("Sync linked", "fail", err.Error())
	} else if state == nil || state.ProjectID == "" {
		add("Sync linked", "warn", "not linked to a project")
	} else {
		add("Sync linked", "ok", "project "+state.ProjectID)
	}
	count, err := database.CountPendingEvents()
	if err != nil {
		add("Pending events", "fail", err.Error())
	} else if count > 0 {
		add("Pending events", "warn", fmt.Sprintf("%d", count))
	} else {
		add("Pending events", "ok", "0")
	}
	return checks
}

func init() {
	doctorCmd.Flags().Bool("check", false, "Report only; exit non-zero if setup or sync needs attention")
	doctorCmd.Flags().Bool("yes", false, "Apply safe local setup fixes without prompting")
	doctorCmd.MarkFlagsMutuallyExclusive("check", "yes")
	// Ungated so setup and sync diagnostics always remain available.
	rootCmd.AddCommand(doctorCmd)
}
