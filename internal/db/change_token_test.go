package db

import (
	"testing"

	"github.com/marcus/td/internal/models"
)

func TestChangeTokenStableWhenIdle(t *testing.T) {
	dir := t.TempDir()
	database, err := Initialize(dir)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	defer func() { _ = database.Close() }()

	tok1, err := database.ChangeToken()
	if err != nil {
		t.Fatalf("ChangeToken 1: %v", err)
	}
	if !tok1.FileExists || tok1.FileSize == 0 {
		t.Fatalf("expected file stat to be populated, got %+v", tok1)
	}

	tok2, err := database.ChangeToken()
	if err != nil {
		t.Fatalf("ChangeToken 2: %v", err)
	}
	if tok1 != tok2 {
		t.Fatalf("token changed while idle: %+v != %+v", tok1, tok2)
	}
}

func TestChangeTokenDetectsSameConnectionWrite(t *testing.T) {
	dir := t.TempDir()
	database, err := Initialize(dir)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	defer func() { _ = database.Close() }()

	before, err := database.ChangeToken()
	if err != nil {
		t.Fatalf("ChangeToken before: %v", err)
	}

	if err := database.CreateIssue(&models.Issue{
		Title:    "Same-connection write test",
		Status:   models.StatusOpen,
		Type:     models.TypeTask,
		Priority: models.PriorityP2,
	}); err != nil {
		t.Fatalf("CreateIssue: %v", err)
	}

	after, err := database.ChangeToken()
	if err != nil {
		t.Fatalf("ChangeToken after: %v", err)
	}
	if after == before {
		t.Fatalf("expected ChangeToken to change after same-connection write, still %+v", after)
	}
	if after.TotalChanges <= before.TotalChanges {
		t.Fatalf("expected TotalChanges to increment: before=%d after=%d", before.TotalChanges, after.TotalChanges)
	}
}

func TestChangeTokenDetectsExternalConnectionWrite(t *testing.T) {
	dir := t.TempDir()
	db1, err := Initialize(dir)
	if err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	defer func() { _ = db1.Close() }()

	before, err := db1.ChangeToken()
	if err != nil {
		t.Fatalf("ChangeToken before: %v", err)
	}

	db2, err := Open(dir)
	if err != nil {
		t.Fatalf("Open second connection: %v", err)
	}
	defer func() { _ = db2.Close() }()

	if err := db2.CreateIssue(&models.Issue{
		Title:    "External connection write test",
		Status:   models.StatusOpen,
		Type:     models.TypeTask,
		Priority: models.PriorityP2,
	}); err != nil {
		t.Fatalf("external CreateIssue: %v", err)
	}

	after, err := db1.ChangeToken()
	if err != nil {
		t.Fatalf("ChangeToken after: %v", err)
	}
	if after == before {
		t.Fatalf("expected ChangeToken to change after external write, still %+v", after)
	}
	if after.DataVersion == before.DataVersion {
		t.Fatalf("expected DataVersion to change after external write: before=%d after=%d", before.DataVersion, after.DataVersion)
	}
}

func TestChangeTokenNilDBReturnsError(t *testing.T) {
	var nilDB *DB
	if _, err := nilDB.ChangeToken(); err == nil {
		t.Fatal("expected error for nil *DB")
	}

	emptyDB := &DB{}
	if _, err := emptyDB.ChangeToken(); err == nil {
		t.Fatal("expected error for nil conn")
	}
}

func TestChangeTokenInMemoryDB(t *testing.T) {
	conn, err := OpenSQLite(":memory:", OpenOptions{})
	if err != nil {
		t.Fatalf("OpenSQLite :memory:: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.Exec(`CREATE TABLE items (id INTEGER PRIMARY KEY, name TEXT)`); err != nil {
		t.Fatalf("create table: %v", err)
	}

	memDB := NewWithConn(conn, "")
	tok1, err := memDB.ChangeToken()
	if err != nil {
		t.Fatalf("ChangeToken 1: %v", err)
	}
	if tok1.FileExists {
		t.Fatalf("expected FileExists=false for in-memory DB, got %+v", tok1)
	}

	if _, err := conn.Exec(`INSERT INTO items (name) VALUES ('one')`); err != nil {
		t.Fatalf("insert: %v", err)
	}

	tok2, err := memDB.ChangeToken()
	if err != nil {
		t.Fatalf("ChangeToken 2: %v", err)
	}
	if tok1 == tok2 {
		t.Fatalf("expected in-memory ChangeToken to change after insert, still %+v", tok2)
	}
}
