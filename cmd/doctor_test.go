package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcus/td/internal/agent"
)

func TestDoctorSetupRerunnable(t *testing.T) {
	dir := t.TempDir()
	checks := doctorSetup(dir, func(string) bool { return false })
	if checks[0].Status != "fail" || !strings.Contains(checks[0].Message, "td init") || checks[1].Status != "fail" {
		t.Fatalf("uninitialized checks: %+v", checks)
	}
	if _, err := os.Stat(filepath.Join(dir, ".todos")); !os.IsNotExist(err) {
		t.Fatal("check initialized project")
	}
	sidecar := "# Project\n\n<!-- sidecar-agent-instructions:start -->\nkeep this\n<!-- sidecar-agent-instructions:end -->\n"
	path := filepath.Join(dir, "AGENTS.md")
	if err := os.WriteFile(path, []byte(sidecar), 0644); err != nil {
		t.Fatal(err)
	}
	checks = doctorSetup(dir, func(string) bool { return true })
	for _, c := range checks {
		if c.Status != "ok" {
			t.Fatalf("setup fix: %+v", checks)
		}
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), agent.InstructionText) || !strings.Contains(string(content), "<!-- sidecar-agent-instructions:start -->\nkeep this\n<!-- sidecar-agent-instructions:end -->") {
		t.Fatalf("instructions: %s", content)
	}
	stat, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	checks = doctorSetup(dir, func(string) bool { t.Fatal("current setup offered a fix"); return false })
	after, _ := os.Stat(path)
	if !after.ModTime().Equal(stat.ModTime()) {
		t.Fatal("current guidance rewritten")
	}
	for _, c := range checks {
		if c.Status != "ok" {
			t.Fatalf("repeat setup: %+v", checks)
		}
	}
	for _, version := range []string{"1", "999"} {
		text := strings.Replace(string(content), agent.InstructionVersionMarker, "<!-- td-agent-instructions:version="+version+" -->", 1)
		if err := os.WriteFile(path, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
		offered := false
		checks = doctorSetup(dir, func(string) bool { offered = true; return true })
		if version == "1" && (!offered || checks[1].Status != "ok") {
			t.Fatalf("outdated block not updated: %+v", checks)
		}
		if version == "999" {
			after, _ := os.ReadFile(path)
			if offered || string(after) != text || checks[1].Status != "ok" {
				t.Fatal("newer block changed or reported unhealthy")
			}
		}
	}
}

func TestDoctorCLIJSONAndExitStatus(t *testing.T) {
	dir := t.TempDir()
	run := func(args ...string) doctorReport {
		t.Helper()
		child := exec.Command(buildTD(t), append([]string{"doctor", "--json"}, args...)...)
		child.Dir = dir
		child.Env = append(os.Environ(), "HOME="+dir, "TD_WORK_DIR="+dir, "TD_SYNC_URL=http://127.0.0.1:1", "TD_FEATURE_SYNC_AUTOSYNC=true")
		var stdout, stderr bytes.Buffer
		child.Stdout = &stdout
		child.Stderr = &stderr
		if err := child.Run(); err == nil {
			t.Fatal("doctor must fail while sync needs attention")
		}
		var report doctorReport
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
			t.Fatalf("JSON: %v; stdout=%s stderr=%s", err, &stdout, &stderr)
		}
		if report.OK || len(report.Setup) != 2 || len(report.Sync) != 6 {
			t.Fatalf("report: %+v", report)
		}
		return report
	}
	for _, args := range [][]string{{"--check"}, {}} {
		report := run(args...)
		if report.Setup[0].Status != "fail" {
			t.Fatal("report-only initialized project")
		}
	}
	report := run("--yes")
	for _, c := range report.Setup {
		if c.Status != "ok" {
			t.Fatalf("yes setup: %+v", report.Setup)
		}
	}
	report = run("--check")
	for _, c := range report.Setup {
		if c.Status != "ok" {
			t.Fatalf("subsequent check: %+v", report.Setup)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, ".config", "td", "auth.json")); !os.IsNotExist(err) {
		t.Fatal("doctor wrote login credentials")
	}
}
