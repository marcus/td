package sync

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"
)

const testSchema = `CREATE TABLE issues (
	id         TEXT PRIMARY KEY,
	title      TEXT,
	status     TEXT,
	priority   TEXT,
	labels     TEXT DEFAULT '',
	parent_id  TEXT DEFAULT '',
	closed_by_session TEXT DEFAULT '',
	created_at DATETIME,
	updated_at DATETIME,
	closed_at DATETIME,
	deleted_at DATETIME
);
CREATE TABLE handoffs (
	id          TEXT PRIMARY KEY,
	issue_id    TEXT,
	done        TEXT DEFAULT '[]',
	remaining   TEXT DEFAULT '[]',
	decisions   TEXT DEFAULT '[]',
	uncertain   TEXT DEFAULT '[]',
	created_at  DATETIME,
	deleted_at  DATETIME
);
CREATE TABLE work_sessions (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL,
	session_id TEXT NOT NULL,
	worktree_id TEXT DEFAULT '',
	worktree_root TEXT DEFAULT '',
	repo_root TEXT DEFAULT '',
	started_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
	ended_at DATETIME,
	start_sha TEXT DEFAULT '',
	end_sha TEXT DEFAULT ''
);`

var testValidator EntityValidator = func(t string) bool {
	return t == "issues" || t == "handoffs" || t == "work_sessions"
}

func setupDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if _, err := db.Exec(testSchema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func beginTx(t *testing.T, db *sql.DB) *sql.Tx {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin tx: %v", err)
	}
	return tx
}

func TestUpsertEntity_Create(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)

	payload, _ := json.Marshal(map[string]any{
		"title":  "first issue",
		"status": "open",
	})
	_, err := upsertEntity(tx, "issues", "i1", payload)
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var title, status string
	err = db.QueryRow("SELECT title, status FROM issues WHERE id = ?", "i1").Scan(&title, &status)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if title != "first issue" || status != "open" {
		t.Fatalf("got title=%q status=%q", title, status)
	}
}

func TestUpsertEntity_Update(t *testing.T) {
	db := setupDB(t)

	// Insert
	tx := beginTx(t, db)
	p1, _ := json.Marshal(map[string]any{"title": "old", "status": "open"})
	if _, err := upsertEntity(tx, "issues", "i1", p1); err != nil {
		t.Fatalf("insert: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Upsert with new title
	tx = beginTx(t, db)
	p2, _ := json.Marshal(map[string]any{"title": "new", "status": "closed"})
	if _, err := upsertEntity(tx, "issues", "i1", p2); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var title, status string
	if err := db.QueryRow("SELECT title, status FROM issues WHERE id = ?", "i1").Scan(&title, &status); err != nil {
		t.Fatal(err)
	}
	if title != "new" || status != "closed" {
		t.Fatalf("got title=%q status=%q", title, status)
	}
}

func TestUpsertExistingEntity(t *testing.T) {
	db := setupDB(t)

	// Create with title+status
	tx := beginTx(t, db)
	p1, _ := json.Marshal(map[string]any{"title": "orig", "status": "open"})
	if _, err := upsertEntity(tx, "issues", "i1", p1); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Upsert with completely different data
	tx = beginTx(t, db)
	p2, _ := json.Marshal(map[string]any{"title": "replaced", "priority": "high"})
	if _, err := upsertEntity(tx, "issues", "i1", p2); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var title string
	var priority sql.NullString
	var status sql.NullString
	if err := db.QueryRow("SELECT title, status, priority FROM issues WHERE id = ?", "i1").Scan(&title, &status, &priority); err != nil {
		t.Fatal(err)
	}
	if title != "replaced" {
		t.Fatalf("title should be replaced, got %q", title)
	}
	if priority.Valid && priority.String != "high" {
		t.Fatalf("priority should be high, got %q", priority.String)
	}
	// status should be NULL since the new payload didn't include it (INSERT OR REPLACE replaces full row)
	if status.Valid {
		t.Fatalf("status should be NULL after full row replace, got %q", status.String)
	}
}

func TestPartialPayloadDropsColumns(t *testing.T) {
	db := setupDB(t)

	// Create with title+status+priority
	tx := beginTx(t, db)
	p1, _ := json.Marshal(map[string]any{"title": "full", "status": "open", "priority": "high"})
	if _, err := upsertEntity(tx, "issues", "i1", p1); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Upsert with only title
	tx = beginTx(t, db)
	p2, _ := json.Marshal(map[string]any{"title": "partial"})
	if _, err := upsertEntity(tx, "issues", "i1", p2); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var title string
	var status, priority sql.NullString
	if err := db.QueryRow("SELECT title, status, priority FROM issues WHERE id = ?", "i1").Scan(&title, &status, &priority); err != nil {
		t.Fatal(err)
	}
	if title != "partial" {
		t.Fatalf("title should be partial, got %q", title)
	}
	if status.Valid {
		t.Fatalf("status should be NULL, got %q", status.String)
	}
	if priority.Valid {
		t.Fatalf("priority should be NULL, got %q", priority.String)
	}
}

func TestNilPayload(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	_, err := ApplyEvent(tx, Event{
		ActionType: "create",
		EntityType: "issues",
		EntityID:   "i1",
		Payload:    nil,
	}, testValidator)
	if err == nil {
		t.Fatal("expected error for nil payload")
	}
}

func TestEmptyEntityID(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	_, err := ApplyEvent(tx, Event{
		ActionType: "create",
		EntityType: "issues",
		EntityID:   "",
		Payload:    []byte(`{"title":"test"}`),
	}, testValidator)
	if err == nil {
		t.Fatal("expected error for empty entity ID")
	}
}

func TestMalformedJSON(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	_, err := ApplyEvent(tx, Event{
		ActionType: "create",
		EntityType: "issues",
		EntityID:   "i1",
		Payload:    []byte("not json"),
	}, testValidator)
	if err == nil {
		t.Fatal("expected error for malformed JSON")
	}
}

func TestApplyEventWorkSessionScrubsLocalMetadata(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	_, err := ApplyEvent(tx, Event{
		ActionType: "create",
		EntityType: "work_sessions",
		EntityID:   "ws-local",
		Payload: []byte(`{
			"id":"ws-local",
			"name":"Remote work session",
			"session_id":"ses-remote",
			"worktree_id":"wt-remote",
			"worktree_root":"/tmp/remote-worktree",
			"repo_root":"/tmp/remote-repo",
			"start_sha":"abc123"
		}`),
	}, testValidator)
	if err != nil {
		t.Fatalf("ApplyEvent: %v", err)
	}

	var worktreeID, worktreeRoot, repoRoot string
	if err := tx.QueryRow(`
		SELECT worktree_id, worktree_root, repo_root FROM work_sessions WHERE id = ?
	`, "ws-local").Scan(&worktreeID, &worktreeRoot, &repoRoot); err != nil {
		t.Fatalf("read work_session: %v", err)
	}
	if worktreeID != "" || worktreeRoot != "" || repoRoot != "" {
		t.Fatalf("remote metadata populated local fields: id=%q root=%q repo=%q", worktreeID, worktreeRoot, repoRoot)
	}
}

func TestApplyEventWorkSessionPartialUpdateScrubsLocalMetadata(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	if _, err := ApplyEvent(tx, Event{
		ActionType: "create",
		EntityType: "work_sessions",
		EntityID:   "ws-local",
		Payload:    []byte(`{"id":"ws-local","name":"Original","session_id":"ses-local","start_sha":"abc123"}`),
	}, testValidator); err != nil {
		t.Fatalf("create work session: %v", err)
	}

	_, err := applyEventWithPrevious(tx, Event{
		ActionType: "update",
		EntityType: "work_sessions",
		EntityID:   "ws-local",
		Payload: []byte(`{
			"id":"ws-local",
			"name":"Updated",
			"session_id":"ses-local",
			"worktree_id":"wt-remote",
			"worktree_root":"/tmp/remote-worktree",
			"repo_root":"/tmp/remote-repo",
			"start_sha":"abc123"
		}`),
	}, testValidator, []byte(`{
		"id":"ws-local",
		"name":"Original",
		"session_id":"ses-local",
		"worktree_id":"wt-old",
		"worktree_root":"/tmp/old-worktree",
		"repo_root":"/tmp/old-repo",
		"start_sha":"abc123"
	}`))
	if err != nil {
		t.Fatalf("partial update work session: %v", err)
	}

	var name, worktreeID, worktreeRoot, repoRoot string
	if err := tx.QueryRow(`
		SELECT name, worktree_id, worktree_root, repo_root FROM work_sessions WHERE id = ?
	`, "ws-local").Scan(&name, &worktreeID, &worktreeRoot, &repoRoot); err != nil {
		t.Fatalf("read work_session: %v", err)
	}
	if name != "Updated" {
		t.Fatalf("name: got %q want Updated", name)
	}
	if worktreeID != "" || worktreeRoot != "" || repoRoot != "" {
		t.Fatalf("remote metadata populated local fields: id=%q root=%q repo=%q", worktreeID, worktreeRoot, repoRoot)
	}
}

func TestUpdateDoesNotRecreateAfterDelete(t *testing.T) {
	db := setupDB(t)

	// Create
	tx := beginTx(t, db)
	_, err := ApplyEvent(tx, Event{
		ActionType: "create",
		EntityType: "issues",
		EntityID:   "i1",
		Payload:    []byte(`{"title":"old","status":"open"}`),
	}, testValidator)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Delete
	tx = beginTx(t, db)
	_, err = ApplyEvent(tx, Event{
		ActionType: "delete",
		EntityType: "issues",
		EntityID:   "i1",
		Payload:    []byte(`{}`),
	}, testValidator)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Update after delete should be ignored
	tx = beginTx(t, db)
	_, err = ApplyEvent(tx, Event{
		ActionType: "update",
		EntityType: "issues",
		EntityID:   "i1",
		Payload:    []byte(`{"title":"resurrected","status":"closed"}`),
	}, testValidator)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM issues WHERE id = ?", "i1").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected issue to remain deleted, got count=%d", count)
	}
}

func TestColumnNameInjection_DroppedSilently(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	// Injection column name is not a valid table column, so it gets silently dropped.
	// With no known fields remaining, the upsert returns an error — no injection occurs.
	_, err := ApplyEvent(tx, Event{
		ActionType: "create",
		EntityType: "issues",
		EntityID:   "i1",
		Payload:    []byte(`{"bad; DROP TABLE issues": "hacked"}`),
	}, testValidator)
	if err == nil {
		t.Fatal("expected error when all fields are unknown (injection fields dropped)")
	}

	// Verify the table wasn't dropped. Query through the same transaction as
	// ApplyEvent: in-memory sqlite without shared cache gives each connection
	// its own empty database, so db.QueryRow can miss the schema created on
	// setup's connection.
	var count int
	if err := tx.QueryRow("SELECT COUNT(*) FROM issues").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected 0 rows, got %d", count)
	}
}

func TestDeleteEntity(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)
	p, _ := json.Marshal(map[string]any{"title": "bye"})
	_, _ = upsertEntity(tx, "issues", "i1", p)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	tx = beginTx(t, db)
	if err := deleteEntity(tx, "issues", "i1"); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM issues WHERE id = ?", "i1").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected 0 rows, got %d", count)
	}
}

func TestApplyEvent_DeleteIssueClearsChildParentID(t *testing.T) {
	db := setupDB(t)

	tx := beginTx(t, db)
	_, err := ApplyEvent(tx, Event{
		ActionType: "create",
		EntityType: "issues",
		EntityID:   "parent",
		Payload:    []byte(`{"title":"parent"}`),
	}, testValidator)
	if err != nil {
		t.Fatalf("create parent: %v", err)
	}
	_, err = ApplyEvent(tx, Event{
		ActionType: "create",
		EntityType: "issues",
		EntityID:   "child",
		Payload:    []byte(`{"title":"child","parent_id":"parent"}`),
	}, testValidator)
	if err != nil {
		t.Fatalf("create child: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit create: %v", err)
	}

	tx = beginTx(t, db)
	_, err = ApplyEvent(tx, Event{
		ActionType: "delete",
		EntityType: "issues",
		EntityID:   "parent",
		Payload:    []byte(`{}`),
	}, testValidator)
	if err != nil {
		t.Fatalf("delete parent: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit delete: %v", err)
	}

	var parentCount, staleRefs int
	if err := db.QueryRow("SELECT COUNT(*) FROM issues WHERE id = ?", "parent").Scan(&parentCount); err != nil {
		t.Fatalf("query deleted parent: %v", err)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM issues WHERE parent_id = ?", "parent").Scan(&staleRefs); err != nil {
		t.Fatalf("query stale refs: %v", err)
	}
	if parentCount != 0 {
		t.Fatalf("expected deleted parent row, got %d", parentCount)
	}
	if staleRefs != 0 {
		t.Fatalf("expected no stale parent refs, got %d", staleRefs)
	}

	var childParentID string
	if err := db.QueryRow("SELECT parent_id FROM issues WHERE id = ?", "child").Scan(&childParentID); err != nil {
		t.Fatalf("query child parent_id: %v", err)
	}
	if childParentID != "" {
		t.Fatalf("expected child parent_id reset to empty sentinel, got %q", childParentID)
	}
}

// TestApplyEvent_DeleteIssueSchemaCascadesChildren verifies that after
// td-0001eb removed the application-level cascade emulation, deleting an
// issue via a sync event still removes child rows in FK-backed relations
// (handoffs in this test). The deletion must be driven by the schema-level
// ON DELETE CASCADE added in migration 30 — events.go no longer issues any
// DELETE on children.
func TestApplyEvent_DeleteIssueSchemaCascadesChildren(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	// Enable FK enforcement (mirrors the CLI issues.db opener).
	if _, err := db.Exec("PRAGMA foreign_keys=ON"); err != nil {
		t.Fatalf("enable foreign_keys: %v", err)
	}

	// Schema mirrors migration 30's shape for the relevant tables: issues
	// (no parent_id FK) + handoffs (issue_id FK with ON DELETE CASCADE).
	const fkSchema = `
		CREATE TABLE issues (
			id         TEXT PRIMARY KEY,
			title      TEXT,
			parent_id  TEXT DEFAULT '',
			deleted_at DATETIME
		);
		CREATE TABLE handoffs (
			id         TEXT PRIMARY KEY,
			issue_id   TEXT NOT NULL,
			done       TEXT DEFAULT '[]',
			remaining  TEXT DEFAULT '[]',
			decisions  TEXT DEFAULT '[]',
			uncertain  TEXT DEFAULT '[]',
			FOREIGN KEY (issue_id) REFERENCES issues(id) ON DELETE CASCADE
		);`
	if _, err := db.Exec(fkSchema); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	// Seed a parent issue and a handoff that references it.
	if _, err := db.Exec(`INSERT INTO issues (id, title) VALUES ('i1', 'parent')`); err != nil {
		t.Fatalf("seed issue: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO handoffs (id, issue_id) VALUES ('h1', 'i1')`); err != nil {
		t.Fatalf("seed handoff: %v", err)
	}

	// Apply a delete event through the sync path. events.go only emits a
	// single DELETE FROM issues (plus the parent_id UPDATE) — the schema
	// cascade is what must remove the handoff.
	tx := beginTx(t, db)
	_, err = ApplyEvent(tx, Event{
		ActionType: "delete",
		EntityType: "issues",
		EntityID:   "i1",
		Payload:    []byte(`{}`),
	}, testValidator)
	if err != nil {
		t.Fatalf("apply delete: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	// Issue gone.
	var issueCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM issues WHERE id = 'i1'").Scan(&issueCount); err != nil {
		t.Fatalf("query issues: %v", err)
	}
	if issueCount != 0 {
		t.Fatalf("issue should be deleted, got %d rows", issueCount)
	}

	// Handoff must be gone too — and only the schema cascade can have done
	// it, since events.go no longer DELETEs handoffs.
	var handoffCount int
	if err := db.QueryRow("SELECT COUNT(*) FROM handoffs WHERE id = 'h1'").Scan(&handoffCount); err != nil {
		t.Fatalf("query handoffs: %v", err)
	}
	if handoffCount != 0 {
		t.Fatalf("handoff should have been removed by schema ON DELETE CASCADE, got %d rows", handoffCount)
	}
}

func TestDeleteEntity_Missing(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)
	if err := deleteEntity(tx, "issues", "nonexistent"); err != nil {
		t.Fatalf("delete missing should not error: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestSoftDeleteEntity(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)
	p, _ := json.Marshal(map[string]any{"title": "soft"})
	_, _ = upsertEntity(tx, "issues", "i1", p)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	tx = beginTx(t, db)
	if err := softDeleteEntity(tx, "issues", "i1", now); err != nil {
		t.Fatalf("soft delete: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var deletedAt sql.NullTime
	if err := db.QueryRow("SELECT deleted_at FROM issues WHERE id = ?", "i1").Scan(&deletedAt); err != nil {
		t.Fatal(err)
	}
	if !deletedAt.Valid {
		t.Fatal("deleted_at should be set")
	}
}

func TestSoftDeleteEntity_Missing(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)
	if err := softDeleteEntity(tx, "issues", "nonexistent", time.Now()); err != nil {
		t.Fatalf("soft delete missing should not error: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestApplyEvent_UnknownAction(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	_, err := ApplyEvent(tx, Event{
		ActionType: "bogus",
		EntityType: "issues",
		EntityID:   "i1",
	}, testValidator)
	if err == nil {
		t.Fatal("expected error for unknown action")
	}
}

func TestApplyEvent_InvalidEntityType(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	_, err := ApplyEvent(tx, Event{
		ActionType: "create",
		EntityType: "users",
		EntityID:   "u1",
		Payload:    []byte(`{"name":"bad"}`),
	}, testValidator)
	if err == nil {
		t.Fatal("expected error for invalid entity type")
	}
}

func TestApplyEvent_Create(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)

	payload, _ := json.Marshal(map[string]any{"title": "via apply", "status": "open"})
	_, err := ApplyEvent(tx, Event{
		ActionType: "create",
		EntityType: "issues",
		EntityID:   "i1",
		Payload:    payload,
	}, testValidator)
	if err != nil {
		t.Fatalf("apply create: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var title string
	if err := db.QueryRow("SELECT title FROM issues WHERE id = ?", "i1").Scan(&title); err != nil {
		t.Fatal(err)
	}
	if title != "via apply" {
		t.Fatalf("got title=%q", title)
	}
}

func TestApplyEvent_Update(t *testing.T) {
	db := setupDB(t)

	// Create first
	tx := beginTx(t, db)
	p1, _ := json.Marshal(map[string]any{"title": "orig", "status": "open"})
	_, _ = ApplyEvent(tx, Event{ActionType: "create", EntityType: "issues", EntityID: "i1", Payload: p1}, testValidator)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Update
	tx = beginTx(t, db)
	p2, _ := json.Marshal(map[string]any{"title": "updated", "status": "closed"})
	_, err := ApplyEvent(tx, Event{ActionType: "update", EntityType: "issues", EntityID: "i1", Payload: p2}, testValidator)
	if err != nil {
		t.Fatalf("apply update: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var title, status string
	if err := db.QueryRow("SELECT title, status FROM issues WHERE id = ?", "i1").Scan(&title, &status); err != nil {
		t.Fatal(err)
	}
	if title != "updated" || status != "closed" {
		t.Fatalf("got title=%q status=%q", title, status)
	}
}

func TestUpsertEntity_OverwriteDetection(t *testing.T) {
	db := setupDB(t)

	// First insert should not be an overwrite
	tx := beginTx(t, db)
	p1, _ := json.Marshal(map[string]any{"title": "first"})
	res, err := upsertEntity(tx, "issues", "i1", p1)
	if err != nil {
		t.Fatalf("insert: %v", err)
	}
	if res.Overwritten {
		t.Fatal("first insert should not be an overwrite")
	}
	if res.OldData != nil {
		t.Fatal("first insert should have nil OldData")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Second insert to same ID should be an overwrite
	tx = beginTx(t, db)
	p2, _ := json.Marshal(map[string]any{"title": "second"})
	res, err = upsertEntity(tx, "issues", "i1", p2)
	if err != nil {
		t.Fatalf("upsert: %v", err)
	}
	if !res.Overwritten {
		t.Fatal("second insert to same ID should be an overwrite")
	}
	if res.OldData == nil {
		t.Fatal("overwrite should capture OldData")
	}
	// Verify OldData contains the previous title
	var old map[string]any
	if err := json.Unmarshal(res.OldData, &old); err != nil {
		t.Fatalf("unmarshal OldData: %v", err)
	}
	if old["title"] != "first" {
		t.Fatalf("OldData title=%v, want 'first'", old["title"])
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Insert to different ID should not be an overwrite
	tx = beginTx(t, db)
	p3, _ := json.Marshal(map[string]any{"title": "other"})
	res, err = upsertEntity(tx, "issues", "i2", p3)
	if err != nil {
		t.Fatalf("insert i2: %v", err)
	}
	if res.Overwritten {
		t.Fatal("insert to new ID should not be an overwrite")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestApplyEvent_OverwriteTracking(t *testing.T) {
	db := setupDB(t)

	// Create
	tx := beginTx(t, db)
	p1, _ := json.Marshal(map[string]any{"title": "orig"})
	overwritten, err := ApplyEvent(tx, Event{ActionType: "create", EntityType: "issues", EntityID: "i1", Payload: p1}, testValidator)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if overwritten {
		t.Fatal("create should not report overwrite")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Update same entity
	tx = beginTx(t, db)
	p2, _ := json.Marshal(map[string]any{"title": "changed"})
	overwritten, err = ApplyEvent(tx, Event{ActionType: "update", EntityType: "issues", EntityID: "i1", Payload: p2}, testValidator)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if !overwritten {
		t.Fatal("update to existing entity should report overwrite")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestUpsertEntity_LabelsArrayNormalized(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)

	// Payload with labels as JSON array (what sync payloads send)
	payload := []byte(`{"title":"labeled","labels":["bug","urgent"]}`)
	_, err := upsertEntity(tx, "issues", "i1", payload)
	if err != nil {
		t.Fatalf("upsert with labels array: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var labels string
	if err := db.QueryRow("SELECT labels FROM issues WHERE id = ?", "i1").Scan(&labels); err != nil {
		t.Fatal(err)
	}
	if labels != "bug,urgent" {
		t.Fatalf("labels: got %q, want 'bug,urgent'", labels)
	}
}

func TestUpsertEntity_HandoffArraysNormalized(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)

	payload := []byte(`{"issue_id":"i1","done":["task A"],"remaining":["task B","task C"],"decisions":[],"uncertain":["maybe"]}`)
	_, err := upsertEntity(tx, "handoffs", "h1", payload)
	if err != nil {
		t.Fatalf("upsert handoff with arrays: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var done, remaining, decisions, uncertain string
	if err := db.QueryRow("SELECT done, remaining, decisions, uncertain FROM handoffs WHERE id = ?", "h1").
		Scan(&done, &remaining, &decisions, &uncertain); err != nil {
		t.Fatal(err)
	}

	if done != `["task A"]` {
		t.Fatalf("done: got %q, want '[\"task A\"]'", done)
	}
	if remaining != `["task B","task C"]` {
		t.Fatalf("remaining: got %q", remaining)
	}
	if decisions != `[]` {
		t.Fatalf("decisions: got %q, want '[]'", decisions)
	}
	if uncertain != `["maybe"]` {
		t.Fatalf("uncertain: got %q", uncertain)
	}
}

func TestUpsertEntity_NestedObjectNormalized(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)

	// Test that a map value gets serialized to JSON string
	payload := []byte(`{"title":"with meta","priority":{"level":"high","score":5}}`)
	_, err := upsertEntity(tx, "issues", "i1", payload)
	if err != nil {
		t.Fatalf("upsert with nested object: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var priority string
	if err := db.QueryRow("SELECT priority FROM issues WHERE id = ?", "i1").Scan(&priority); err != nil {
		t.Fatal(err)
	}
	if priority != `{"level":"high","score":5}` {
		t.Fatalf("priority: got %q", priority)
	}
}

func TestGetTableColumns(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	cols, err := getTableColumns(tx, "issues")
	if err != nil {
		t.Fatalf("getTableColumns: %v", err)
	}

	expected := []string{"id", "title", "status", "priority", "labels", "created_at", "updated_at", "deleted_at"}
	for _, col := range expected {
		if !cols[col] {
			t.Errorf("expected column %q not found", col)
		}
	}
	if cols["nonexistent"] {
		t.Error("nonexistent column should not be in set")
	}
}

func TestUpsertEntity_UnknownFieldsIgnored(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)

	payload := []byte(`{"title":"Alien","status":"open","custom_xyz":"should be ignored","another_fake":"also ignored"}`)
	_, err := upsertEntity(tx, "issues", "i1", payload)
	if err != nil {
		t.Fatalf("upsert with unknown fields: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var title, status string
	err = db.QueryRow("SELECT title, status FROM issues WHERE id = ?", "i1").Scan(&title, &status)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if title != "Alien" || status != "open" {
		t.Fatalf("got title=%q status=%q, want Alien/open", title, status)
	}
}

func TestUpsertEntity_AllFieldsUnknown(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	payload := []byte(`{"custom_xyz":"ignored","another_fake":"also ignored"}`)
	_, err := upsertEntity(tx, "issues", "i1", payload)
	if err == nil {
		t.Fatal("expected error when all fields are unknown")
	}
}

func TestUpsertEntity_ReviewUndoPayloadUnwrapped(t *testing.T) {
	db := setupDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	payload := []byte(`{
		"issue": {
			"id": "i1",
			"title": "Fix repo-wide svelte/type issues",
			"status": "closed",
			"type": "task",
			"priority": "P2"
		},
		"created_review_id": "rv-123"
	}`)
	_, err := upsertEntity(tx, "issues", "i1", payload)
	if err != nil {
		t.Fatalf("upsert with wrapped ReviewUndoPayload: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	var title, status string
	err = db.QueryRow("SELECT title, status FROM issues WHERE id = ?", "i1").Scan(&title, &status)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if title != "Fix repo-wide svelte/type issues" || status != "closed" {
		t.Fatalf("got title=%q status=%q, want 'Fix repo-wide svelte/type issues'/'closed'", title, status)
	}
}

func TestApplyEvent_IssueUpdateWrappedNewDataWithPlainPreviousClosesIssue(t *testing.T) {
	db := setupDB(t)

	tx := beginTx(t, db)
	seedPayload, _ := json.Marshal(map[string]any{
		"id":                "td-prod01",
		"title":             "production replay close",
		"status":            "in_review",
		"priority":          "P1",
		"closed_at":         nil,
		"closed_by_session": "",
	})
	if _, err := ApplyEvent(tx, Event{
		ActionType: "create",
		EntityType: "issues",
		EntityID:   "td-prod01",
		Payload:    seedPayload,
	}, testValidator); err != nil {
		t.Fatalf("seed issue: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit seed: %v", err)
	}

	closedAt := "2026-06-18T17:24:00Z"
	remotePayload, _ := json.Marshal(map[string]any{
		"schema_version": 1,
		"new_data": map[string]any{
			"issue": map[string]any{
				"id":                "td-prod01",
				"title":             "production replay close",
				"status":            "closed",
				"priority":          "P1",
				"closed_at":         closedAt,
				"closed_by_session": "ses-reviewer",
			},
			"created_review_id": "review-123",
		},
		"previous_data": map[string]any{
			"id":                "td-prod01",
			"title":             "production replay close",
			"status":            "in_review",
			"priority":          "P1",
			"closed_at":         nil,
			"closed_by_session": "",
		},
	})
	var wrapper struct {
		NewData      json.RawMessage `json:"new_data"`
		PreviousData json.RawMessage `json:"previous_data"`
	}
	if err := json.Unmarshal(remotePayload, &wrapper); err != nil {
		t.Fatalf("unmarshal remote payload: %v", err)
	}

	tx = beginTx(t, db)
	if _, err := applyEventWithPrevious(tx, Event{
		ActionType: "update",
		EntityType: "issues",
		EntityID:   "td-prod01",
		Payload:    wrapper.NewData,
	}, testValidator, wrapper.PreviousData); err != nil {
		t.Fatalf("apply wrapped issue update: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit update: %v", err)
	}

	var status, closedBySession string
	var gotClosedAt sql.NullString
	if err := db.QueryRow(
		`SELECT status, closed_at, closed_by_session FROM issues WHERE id = ?`,
		"td-prod01",
	).Scan(&status, &gotClosedAt, &closedBySession); err != nil {
		t.Fatalf("query issue: %v", err)
	}
	if status != "closed" {
		t.Fatalf("status: got %q, want closed", status)
	}
	if !gotClosedAt.Valid || gotClosedAt.String != closedAt {
		t.Fatalf("closed_at: got %q valid=%v, want %q", gotClosedAt.String, gotClosedAt.Valid, closedAt)
	}
	if closedBySession != "ses-reviewer" {
		t.Fatalf("closed_by_session: got %q, want ses-reviewer", closedBySession)
	}
}

// testSchemaWithDefer includes GTD deferral columns (defer_until, due_date, defer_count)
const testSchemaWithDefer = `CREATE TABLE issues (
	id          TEXT PRIMARY KEY,
	title       TEXT,
	status      TEXT,
	priority    TEXT,
	labels      TEXT DEFAULT '',
	defer_until TEXT,
	due_date    TEXT,
	defer_count INTEGER DEFAULT 0,
	created_at  DATETIME,
	updated_at  DATETIME,
	deleted_at  DATETIME
);`

func setupDBWithDefer(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if _, err := db.Exec(testSchemaWithDefer); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestApplyEvent_DeferFields(t *testing.T) {
	// 1. Create issue with defer fields via sync event
	db := setupDBWithDefer(t)
	tx := beginTx(t, db)

	payload, _ := json.Marshal(map[string]any{
		"title":       "deferred task",
		"status":      "open",
		"priority":    "P2",
		"defer_until": "2026-03-01",
		"due_date":    "2026-03-15",
		"defer_count": 2,
	})

	event := Event{
		ActionType: "create",
		EntityType: "issues",
		EntityID:   "td-test01",
		Payload:    payload,
	}

	_, err := ApplyEvent(tx, event, testValidator)
	if err != nil {
		t.Fatalf("apply create: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Verify all fields persisted
	var title, deferUntil, dueDate sql.NullString
	var deferCount int
	err = db.QueryRow("SELECT title, defer_until, due_date, defer_count FROM issues WHERE id = ?", "td-test01").
		Scan(&title, &deferUntil, &dueDate, &deferCount)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if !title.Valid || title.String != "deferred task" {
		t.Fatalf("title: got %q, want 'deferred task'", title.String)
	}
	if !deferUntil.Valid || deferUntil.String != "2026-03-01" {
		t.Fatalf("defer_until: got %q, want '2026-03-01'", deferUntil.String)
	}
	if !dueDate.Valid || dueDate.String != "2026-03-15" {
		t.Fatalf("due_date: got %q, want '2026-03-15'", dueDate.String)
	}
	if deferCount != 2 {
		t.Fatalf("defer_count: got %d, want 2", deferCount)
	}

	// 2. Update the defer fields
	tx2 := beginTx(t, db)

	updatePayload, _ := json.Marshal(map[string]any{
		"title":       "deferred task",
		"status":      "open",
		"priority":    "P2",
		"defer_until": "2026-04-01",
		"due_date":    "2026-04-15",
		"defer_count": 3,
	})

	updateEvent := Event{
		ActionType: "update",
		EntityType: "issues",
		EntityID:   "td-test01",
		Payload:    updatePayload,
	}

	_, err = ApplyEvent(tx2, updateEvent, testValidator)
	if err != nil {
		t.Fatalf("apply update: %v", err)
	}
	_ = tx2.Commit()

	// Verify updated fields
	err = db.QueryRow("SELECT defer_until, due_date, defer_count FROM issues WHERE id = ?", "td-test01").
		Scan(&deferUntil, &dueDate, &deferCount)
	if err != nil {
		t.Fatalf("query after update: %v", err)
	}
	if !deferUntil.Valid || deferUntil.String != "2026-04-01" {
		t.Fatalf("defer_until after update: got %q, want '2026-04-01'", deferUntil.String)
	}
	if !dueDate.Valid || dueDate.String != "2026-04-15" {
		t.Fatalf("due_date after update: got %q, want '2026-04-15'", dueDate.String)
	}
	if deferCount != 3 {
		t.Fatalf("defer_count after update: got %d, want 3", deferCount)
	}

	// 3. Clear defer_until (set to null)
	tx3 := beginTx(t, db)

	clearPayload, _ := json.Marshal(map[string]any{
		"title":       "deferred task",
		"status":      "open",
		"priority":    "P2",
		"defer_until": nil,
		"due_date":    "2026-04-15",
		"defer_count": 3,
	})

	clearEvent := Event{
		ActionType: "update",
		EntityType: "issues",
		EntityID:   "td-test01",
		Payload:    clearPayload,
	}

	_, err = ApplyEvent(tx3, clearEvent, testValidator)
	if err != nil {
		t.Fatalf("apply clear: %v", err)
	}
	_ = tx3.Commit()

	// Verify defer_until is NULL after clear
	err = db.QueryRow("SELECT defer_until, due_date, defer_count FROM issues WHERE id = ?", "td-test01").
		Scan(&deferUntil, &dueDate, &deferCount)
	if err != nil {
		t.Fatalf("query after clear: %v", err)
	}
	if deferUntil.Valid {
		t.Fatalf("defer_until should be NULL after clear, got %q", deferUntil.String)
	}
	if !dueDate.Valid || dueDate.String != "2026-04-15" {
		t.Fatalf("due_date should still be '2026-04-15', got %q", dueDate.String)
	}
	if deferCount != 3 {
		t.Fatalf("defer_count should still be 3, got %d", deferCount)
	}
}

func TestApplyEvent_DeferFieldsPartialUpdate(t *testing.T) {
	db := setupDBWithDefer(t)

	// Insert a row first via create event
	tx := beginTx(t, db)
	createPayload, _ := json.Marshal(map[string]any{
		"title":       "partial defer test",
		"status":      "open",
		"priority":    "P3",
		"defer_until": "2026-03-01",
		"due_date":    "2026-03-15",
		"defer_count": 1,
	})
	_, err := ApplyEvent(tx, Event{
		ActionType: "create",
		EntityType: "issues",
		EntityID:   "td-test02",
		Payload:    createPayload,
	}, testValidator)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	// Partial update: change only defer_until via applyEventWithPrevious
	previousData, _ := json.Marshal(map[string]any{
		"title":       "partial defer test",
		"status":      "open",
		"priority":    "P3",
		"defer_until": "2026-03-01",
		"due_date":    "2026-03-15",
		"defer_count": 1,
	})
	newData, _ := json.Marshal(map[string]any{
		"title":       "partial defer test",
		"status":      "open",
		"priority":    "P3",
		"defer_until": "2026-05-01", // changed
		"due_date":    "2026-03-15", // unchanged
		"defer_count": 2,            // changed
	})

	tx2 := beginTx(t, db)
	_, err = applyEventWithPrevious(tx2, Event{
		ActionType: "update",
		EntityType: "issues",
		EntityID:   "td-test02",
		Payload:    newData,
	}, testValidator, previousData)
	if err != nil {
		t.Fatalf("partial update: %v", err)
	}
	_ = tx2.Commit()

	// Verify only the changed fields were updated
	var title sql.NullString
	var deferUntil, dueDate sql.NullString
	var deferCount int
	err = db.QueryRow("SELECT title, defer_until, due_date, defer_count FROM issues WHERE id = ?", "td-test02").
		Scan(&title, &deferUntil, &dueDate, &deferCount)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if !title.Valid || title.String != "partial defer test" {
		t.Fatalf("title: got %q, want 'partial defer test'", title.String)
	}
	if !deferUntil.Valid || deferUntil.String != "2026-05-01" {
		t.Fatalf("defer_until: got %q, want '2026-05-01'", deferUntil.String)
	}
	if !dueDate.Valid || dueDate.String != "2026-03-15" {
		t.Fatalf("due_date: got %q, want '2026-03-15' (unchanged)", dueDate.String)
	}
	if deferCount != 2 {
		t.Fatalf("defer_count: got %d, want 2", deferCount)
	}

	// Partial update: clear defer_until via null
	previousData2, _ := json.Marshal(map[string]any{
		"title":       "partial defer test",
		"status":      "open",
		"priority":    "P3",
		"defer_until": "2026-05-01",
		"due_date":    "2026-03-15",
		"defer_count": 2,
	})
	newData2, _ := json.Marshal(map[string]any{
		"title":       "partial defer test",
		"status":      "open",
		"priority":    "P3",
		"defer_until": nil, // cleared
		"due_date":    "2026-03-15",
		"defer_count": 2,
	})

	tx3 := beginTx(t, db)
	_, err = applyEventWithPrevious(tx3, Event{
		ActionType: "update",
		EntityType: "issues",
		EntityID:   "td-test02",
		Payload:    newData2,
	}, testValidator, previousData2)
	if err != nil {
		t.Fatalf("partial update clear: %v", err)
	}
	_ = tx3.Commit()

	err = db.QueryRow("SELECT defer_until, due_date, defer_count FROM issues WHERE id = ?", "td-test02").
		Scan(&deferUntil, &dueDate, &deferCount)
	if err != nil {
		t.Fatalf("query after clear: %v", err)
	}
	if deferUntil.Valid {
		t.Fatalf("defer_until should be NULL after partial clear, got %q", deferUntil.String)
	}
	if !dueDate.Valid || dueDate.String != "2026-03-15" {
		t.Fatalf("due_date should be unchanged at '2026-03-15', got %q", dueDate.String)
	}
	if deferCount != 2 {
		t.Fatalf("defer_count should be unchanged at 2, got %d", deferCount)
	}
}

// depSchema adds the issue_dependencies table for cycle detection tests
const depSchema = `CREATE TABLE issue_dependencies (
	id           TEXT PRIMARY KEY,
	issue_id     TEXT NOT NULL,
	depends_on_id TEXT NOT NULL,
	relation_type TEXT NOT NULL DEFAULT 'depends_on',
	created_at   DATETIME
);`

func setupDepDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", ":memory:")
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if _, err := db.Exec(testSchema + depSchema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestWouldCreateCycleTx_NoCycle(t *testing.T) {
	db := setupDepDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	// Add A->B
	_, err := tx.Exec(`INSERT INTO issue_dependencies (id, issue_id, depends_on_id, relation_type) VALUES ('d1', 'A', 'B', 'depends_on')`)
	if err != nil {
		t.Fatalf("insert A->B: %v", err)
	}

	// B->C should not create cycle
	if wouldCreateCycleTx(tx, "B", "C") {
		t.Fatal("B->C should not create cycle")
	}
}

func TestWouldCreateCycleTx_DirectCycle(t *testing.T) {
	db := setupDepDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	// Add A->B
	_, err := tx.Exec(`INSERT INTO issue_dependencies (id, issue_id, depends_on_id, relation_type) VALUES ('d1', 'A', 'B', 'depends_on')`)
	if err != nil {
		t.Fatalf("insert A->B: %v", err)
	}

	// B->A would create cycle
	if !wouldCreateCycleTx(tx, "B", "A") {
		t.Fatal("B->A should create cycle with existing A->B")
	}
}

func TestWouldCreateCycleTx_TransitiveCycle(t *testing.T) {
	db := setupDepDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	// Add A->B, B->C
	_, err := tx.Exec(`INSERT INTO issue_dependencies (id, issue_id, depends_on_id, relation_type) VALUES ('d1', 'A', 'B', 'depends_on')`)
	if err != nil {
		t.Fatalf("insert A->B: %v", err)
	}
	_, err = tx.Exec(`INSERT INTO issue_dependencies (id, issue_id, depends_on_id, relation_type) VALUES ('d2', 'B', 'C', 'depends_on')`)
	if err != nil {
		t.Fatalf("insert B->C: %v", err)
	}

	// C->A would create cycle (C->A->B->C)
	if !wouldCreateCycleTx(tx, "C", "A") {
		t.Fatal("C->A should create transitive cycle")
	}
}

func TestCheckAndResolveCyclicDependency_NoConflict(t *testing.T) {
	db := setupDepDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	event := Event{
		EntityType: "issue_dependencies",
		EntityID:   "d1",
		Payload:    []byte(`{"issue_id":"A","depends_on_id":"B","relation_type":"depends_on"}`),
	}

	if checkAndResolveCyclicDependency(tx, event) {
		t.Fatal("should not skip when no cycle exists")
	}
}

func TestCheckAndResolveCyclicDependency_SkipsLargerKey(t *testing.T) {
	db := setupDepDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	// Add B->A first (larger key)
	_, err := tx.Exec(`INSERT INTO issue_dependencies (id, issue_id, depends_on_id, relation_type) VALUES ('d1', 'B', 'A', 'depends_on')`)
	if err != nil {
		t.Fatalf("insert B->A: %v", err)
	}

	// Try to add A->B (smaller key) - should win, remove B->A
	event := Event{
		EntityType: "issue_dependencies",
		EntityID:   "d2",
		Payload:    []byte(`{"issue_id":"A","depends_on_id":"B","relation_type":"depends_on"}`),
	}

	// A|B < B|A, so incoming A->B wins and B->A is removed
	if checkAndResolveCyclicDependency(tx, event) {
		t.Fatal("A->B (smaller key) should win over B->A (larger key)")
	}

	// Verify B->A was removed
	var count int
	if err := tx.QueryRow("SELECT COUNT(*) FROM issue_dependencies WHERE issue_id='B' AND depends_on_id='A'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("B->A should have been removed, got count=%d", count)
	}
}

func TestCheckAndResolveCyclicDependency_KeepsSmallerKey(t *testing.T) {
	db := setupDepDB(t)
	tx := beginTx(t, db)
	defer func() { _ = tx.Rollback() }()

	// Add A->B first (smaller key)
	_, err := tx.Exec(`INSERT INTO issue_dependencies (id, issue_id, depends_on_id, relation_type) VALUES ('d1', 'A', 'B', 'depends_on')`)
	if err != nil {
		t.Fatalf("insert A->B: %v", err)
	}

	// Try to add B->A (larger key) - should be skipped, A->B stays
	event := Event{
		EntityType: "issue_dependencies",
		EntityID:   "d2",
		Payload:    []byte(`{"issue_id":"B","depends_on_id":"A","relation_type":"depends_on"}`),
	}

	// B|A > A|B, so incoming B->A is skipped
	if !checkAndResolveCyclicDependency(tx, event) {
		t.Fatal("B->A (larger key) should be skipped in favor of existing A->B (smaller key)")
	}

	// Verify A->B still exists
	var count int
	if err := tx.QueryRow("SELECT COUNT(*) FROM issue_dependencies WHERE issue_id='A' AND depends_on_id='B'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("A->B should still exist, got count=%d", count)
	}
}

func TestNormalizeFieldsForDB_NullPointsDefaultsToZero(t *testing.T) {
	fields := map[string]any{
		"title":  "synced issue",
		"points": nil,
	}
	normalizeFieldsForDB("issues", fields, map[string]bool{"description": true})
	got, ok := fields["points"].(int)
	if !ok || got != 0 {
		t.Fatalf("fields[points] = %#v, want int(0)", fields["points"])
	}

	other := map[string]any{"points": nil}
	normalizeFieldsForDB("logs", other, nil)
	if other["points"] != nil {
		t.Fatalf("non-issues points should stay nil, got %#v", other["points"])
	}
}
