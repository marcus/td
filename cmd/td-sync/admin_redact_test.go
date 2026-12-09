package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tddb "github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/serverdb"
	tdsync "github.com/marcus/td/internal/sync"
)

func TestAdminRedactNoLeakAndExplicitConfirmation(t *testing.T) {
	secret := "sk-proj-abcdefghijklmnopqrstuvwxyz0123456789"
	dir := t.TempDir()
	serverPath := filepath.Join(dir, "server.db")
	store, err := serverdb.Open(serverPath)
	if err != nil {
		t.Fatal(err)
	}
	u, err := store.CreateUser("redact@test.local")
	if err != nil {
		t.Fatal(err)
	}
	p, err := store.CreateProject("test", "", u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpsertSyncCursor(p.ID, "pulled-device", 1); err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	projectDir := filepath.Join(dir, "projects", p.ID)
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}
	events, err := tddb.OpenSQLite(filepath.Join(projectDir, "events.db"), tddb.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = events.Close() }()
	if err := tdsync.InitServerEventLog(events); err != nil {
		t.Fatal(err)
	}
	if _, err := events.Exec(`INSERT INTO events(device_id,session_id,client_action_id,action_type,entity_type,entity_id,payload,client_timestamp) VALUES('dev','ses',1,'create','logs','lg-test',jsonb(?),'2026-12-01')`, `{"new_data":{"id":"lg-test","message":"`+secret+`"},"previous_data":{}}`); err != nil {
		t.Fatal(err)
	}
	base := []string{"--project", p.ID, "--entity", "lg-test", "--reason", "rotation", "--db", serverPath, "--data-dir", filepath.Join(dir, "projects")}
	var out, errOut bytes.Buffer
	if err := adminRedact(append(append([]string{}, base...), "--json"), &out, &errOut); err == nil || !strings.Contains(err.Error(), "--confirm") {
		t.Fatalf("JSON bypassed confirm: %v", err)
	}
	if err := adminRedact(append(append([]string{}, base...), "--dry-run", "--json"), &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "pulled-device") || !strings.Contains(out.String(), `"dry_run":true`) {
		t.Fatal("missing cursor/dry-run report")
	}
	var payload string
	if err := events.QueryRow(`SELECT json(payload) FROM events`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, secret) {
		t.Fatal("dry-run mutated history")
	}
	if err := adminRedactScan([]string{"--project", p.ID, "--json", "--data-dir", filepath.Join(dir, "projects")}, &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if err := adminRedact(append(append([]string{}, base...), "--confirm", "--json"), &out, &errOut); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String()+errOut.String(), secret) {
		t.Fatal("command leaked secret")
	}
	if err := events.QueryRow(`SELECT json(payload) FROM events`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(payload, secret) {
		t.Fatal("purge left plaintext")
	}
}
