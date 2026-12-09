package api

import (
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tddb "github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/redact"
	tdsync "github.com/marcus/td/internal/sync"
)

const historySecret = "ghp_abcdefghijklmnopqrstuvwxyz0123456789AB"

func newRedactHistoryFixture(t *testing.T, materialized bool) (string, *sql.DB) {
	t.Helper()
	dir := t.TempDir()
	projectDir := filepath.Join(dir, "p_test")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatal(err)
	}
	events, err := tddb.OpenSQLite(filepath.Join(projectDir, "events.db"), tddb.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = events.Close() })
	if err := tdsync.InitServerEventLog(events); err != nil {
		t.Fatal(err)
	}
	payload := `{"schema_version":1,"new_data":{"id":"lg-test","message":"` + historySecret + `","issue_id":"td-parent","type":"progress","session_id":"ses_test","timestamp":"2026-12-01T00:00:00Z"},"previous_data":{"message":"` + historySecret + `"},"opaque":{"retained":true}}`
	for i := 1; i <= 2; i++ {
		if _, err := events.Exec(`INSERT INTO events (device_id,session_id,client_action_id,action_type,entity_type,entity_id,payload,client_timestamp) VALUES ('dev','ses',?,'create','logs',?,jsonb(?),'2026-12-01 00:00:00')`, i, []string{"lg-test", "lg-unrelated"}[i-1], payload); err != nil {
			t.Fatal(err)
		}
	}
	if materialized {
		live, err := tddb.OpenSQLite(filepath.Join(projectDir, "project.db"), tddb.OpenOptions{})
		if err != nil {
			t.Fatal(err)
		}
		_, err = live.Exec(`CREATE TABLE logs(id TEXT PRIMARY KEY,message TEXT); CREATE TABLE action_log(entity_id TEXT,previous_data TEXT,new_data TEXT); INSERT INTO logs VALUES ('lg-test',?); INSERT INTO action_log VALUES ('lg-test',?,?)`, historySecret, `{"message":"`+historySecret+`"}`, `{"message":"`+historySecret+`"}`)
		_ = live.Close()
		if err != nil {
			t.Fatal(err)
		}
		cacheDir := filepath.Join(dir, "snapshots", "p_test")
		if err := os.MkdirAll(cacheDir, 0755); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(projectDir, "project.db"))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cacheDir, "2.db"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return dir, events
}

func TestHistoryScanJSONBPositiveControlAndPurge(t *testing.T) {
	dir, events := newRedactHistoryFixture(t, true)
	findings, err := ScanRedactionHistory(events)
	if err != nil || len(findings) != 2 {
		t.Fatalf("JSONB scan: %d findings, %v", len(findings), err)
	}
	encoded, _ := json.Marshal(findings)
	if strings.Contains(string(encoded), historySecret) {
		t.Fatal("scanner output leaks secret")
	}
	var before int
	if err := events.QueryRow(`SELECT count(*) FROM events`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	preview, err := RedactServerHistory(dir, HistoryRedactOptions{ProjectID: "p_test", EntityID: "lg-test", Reason: "test rotation", DryRun: true})
	if err != nil || preview.Events != 1 || preview.Snapshots != 1 || !preview.Materialized {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	var payload string
	if err := events.QueryRow(`SELECT json(payload) FROM events WHERE server_seq=1`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(payload, historySecret) {
		t.Fatal("dry run mutated payload")
	}
	result, err := RedactServerHistory(dir, HistoryRedactOptions{ProjectID: "p_test", EntityID: "lg-test", Reason: "test rotation", Actor: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if result.Events != 1 || result.FirstSeq != 1 || result.LastSeq != 1 {
		t.Fatalf("bad report %+v", result)
	}
	var count int
	var typ, marker, opaque string
	if err := events.QueryRow(`SELECT count(*) FROM events`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if before != count {
		t.Fatal("purge changed event count")
	}
	if err := events.QueryRow(`SELECT json(payload), typeof(payload), json_extract(payload,'$.opaque.retained'),json_extract(payload,'$.new_data.message') FROM events WHERE server_seq=1`).Scan(&payload, &typ, &opaque, &marker); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(payload, historySecret) || typ != "blob" || opaque != "1" || !strings.Contains(marker, "redacted") {
		t.Fatalf("invalid rewritten payload: type=%s opaque=%s", typ, opaque)
	}
	findings, err = ScanRedactionHistory(events)
	if err != nil || len(findings) != 1 || findings[0].EntityID != "lg-unrelated" {
		t.Fatalf("post-purge scan: %+v %v", findings, err)
	}
	for _, path := range []string{filepath.Join(dir, "p_test", "project.db"), filepath.Join(dir, "snapshots", "p_test", "2.db")} {
		conn, err := tddb.OpenSQLite(path, tddb.OpenOptions{ReadOnly: true})
		if err != nil {
			t.Fatal(err)
		}
		var message, previous, next string
		err = conn.QueryRow(`SELECT message, previous_data, new_data FROM logs JOIN action_log ON logs.id=action_log.entity_id`).Scan(&message, &previous, &next)
		_ = conn.Close()
		if err != nil {
			t.Fatal(err)
		}
		if message != marker || strings.Contains(previous+next, historySecret) {
			t.Fatal("live/snapshot undo copy retained secret")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), historySecret) {
			t.Fatal("VACUUM retained raw secret bytes")
		}
	}
}

func TestHistoryPurgeSequenceScopeAndAbsentMaterialized(t *testing.T) {
	dir, events := newRedactHistoryFixture(t, false)
	_, err := RedactServerHistory(dir, HistoryRedactOptions{ProjectID: "p_test", EntityID: "lg-test", Seq: 2, Reason: "wrong seq"})
	if err == nil {
		t.Fatal("mismatched entity sequence accepted")
	}
	_, err = RedactServerHistory(dir, HistoryRedactOptions{ProjectID: "p_test", EntityID: "lg-test", Seq: 1, Reason: "rotation"})
	if err != nil {
		t.Fatal(err)
	}
	var target, other string
	if err := events.QueryRow(`SELECT json_extract(payload,'$.new_data.message') FROM events WHERE server_seq=1`).Scan(&target); err != nil {
		t.Fatal(err)
	}
	if err := events.QueryRow(`SELECT json_extract(payload,'$.new_data.message') FROM events WHERE server_seq=2`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(target, historySecret) || other != historySecret {
		t.Fatal("sequence scoped purge changed wrong row")
	}
	if _, err := os.Stat(filepath.Join(dir, "p_test", "project.db")); !os.IsNotExist(err) {
		t.Fatal("purge created materialized db")
	}
}

func TestHistoryPurgeHandoffKeepsArrayShape(t *testing.T) {
	dir, events := newRedactHistoryFixture(t, false)
	payload := `{"schema_version":1,"new_data":{"id":"ho-test","done":["` + historySecret + `"],"remaining":[],"decisions":[],"uncertain":[]},"previous_data":{}}`
	if _, err := events.Exec(`INSERT INTO events(device_id,session_id,client_action_id,action_type,entity_type,entity_id,payload,client_timestamp) VALUES('dev','ses',3,'create','handoffs','ho-test',jsonb(?),'2026-12-01 00:00:00')`, payload); err != nil {
		t.Fatal(err)
	}
	_, err := RedactServerHistory(dir, HistoryRedactOptions{ProjectID: "p_test", EntityID: "ho-test", Reason: "rotation"})
	if err != nil {
		t.Fatal(err)
	}
	var typ string
	if err := events.QueryRow(`SELECT json_type(payload,'$.new_data.done') FROM events WHERE server_seq=3`).Scan(&typ); err != nil {
		t.Fatal(err)
	}
	if typ != "array" {
		t.Fatalf("handoff shape changed: %s", typ)
	}
}

func TestHistoryPurgeWaitsForSnapshotPublication(t *testing.T) {
	dir, _ := newRedactHistoryFixture(t, false)
	release, err := acquireSnapshotRedactionLock(dir, "p_test")
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	started, done := make(chan struct{}), make(chan error, 1)
	go func() {
		close(started)
		_, err := RedactServerHistory(dir, HistoryRedactOptions{ProjectID: "p_test", EntityID: "lg-test", Reason: "rotation"})
		done <- err
	}()
	<-started
	select {
	case err := <-done:
		t.Fatalf("purge bypassed active snapshot lock: %v", err)
	case <-time.After(75 * time.Millisecond):
	}
	release()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("purge did not resume after snapshot publication")
	}
}

func TestRedactionSyncPushPullAndHistoryPurge(t *testing.T) {
	h := newTestHarness(t)
	state := h.Build().WithUser("redact-sync@test.local").WithProject("redact-sync", "redact-sync@test.local").Done()
	projectID := state.ProjectID("redact-sync")
	token := state.UserToken("redact-sync@test.local")
	issue := makeIssueEvent(t, 1, "td-abcdef", "redact sync", "open")
	payload, _ := json.Marshal(map[string]any{"new_data": map[string]any{"id": "lg-01234567", "issue_id": "td-abcdef", "session_id": "ses_test", "message": historySecret, "type": "progress", "timestamp": "2026-12-01T00:00:00Z"}})
	entry := EventInput{ClientActionID: 2, ActionType: "create", EntityType: "logs", EntityID: "lg-01234567", Payload: payload, ClientTimestamp: "2026-12-01T00:00:00Z"}
	pushed := pushIssues(t, h, token, projectID, "device-A", "ses_test", []EventInput{issue, entry})
	if pushed.Accepted != 2 {
		t.Fatal("initial sync not accepted")
	}
	req := redact.Request{EntityType: "logs", EntityID: entry.EntityID, Fields: []string{"message"}, Marker: "[redacted 2026-12-01: rotated]", Reason: "rotated"}
	payload, _ = json.Marshal(map[string]any{"new_data": req})
	correction := EventInput{ClientActionID: 3, ActionType: "redact", EntityType: "logs", EntityID: entry.EntityID, Payload: payload, ClientTimestamp: "2026-12-01T00:00:01Z"}
	pushed = pushIssues(t, h, token, projectID, "device-A", "ses_test", []EventInput{correction})
	if pushed.Accepted != 1 {
		t.Fatal("redact sync not accepted")
	}
	live, err := h.Server.projectLivePool.Acquire(projectID)
	if err != nil {
		t.Fatal(err)
	}
	var message string
	err = live.Conn().QueryRow(`SELECT message FROM logs WHERE id=?`, entry.EntityID).Scan(&message)
	h.Server.projectLivePool.Release(projectID)
	if err != nil || message != req.Marker {
		t.Fatal("API did not materialize redact action")
	}
	// Host purge removes the old payload; the normal pull path must continue
	// decoding JSONB and expose the original sequence positions to peers.
	eventsDB, err := h.Server.dbPool.Get(projectID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eventsDB.Exec(`UPDATE events SET payload=jsonb(payload)`); err != nil {
		t.Fatal(err)
	}
	if _, err := RedactServerHistory(h.Server.config.ProjectDataDir, HistoryRedactOptions{ProjectID: projectID, EntityID: entry.EntityID, Reason: "rotated", Actor: "test"}); err != nil {
		t.Fatal(err)
	}
	response := h.Do("GET", "/v1/projects/"+projectID+"/sync/pull?after=0&device_id=device-B", token, nil)
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != 200 {
		t.Fatal("pull after JSONB purge failed")
	}
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), historySecret) {
		t.Fatal("pull re-exposed purged history")
	}
	var result struct {
		Events []EventInput `json:"events"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Events) != 3 || result.Events[2].ActionType != "redact" {
		t.Fatal("purge changed event stream structure")
	}
}
