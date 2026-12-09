package redact

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Request contains only replacement data, never the content being removed.
type Request struct {
	EntityType string   `json:"entity_type"`
	EntityID   string   `json:"entity_id"`
	Fields     []string `json:"fields"`
	Marker     string   `json:"marker"`
	Reason     string   `json:"reason,omitempty"`
}

func DefaultFields(table string) []string {
	switch table {
	case "logs":
		return []string{"message"}
	case "comments":
		return []string{"text"}
	case "handoffs":
		return []string{"done", "remaining", "decisions", "uncertain"}
	case "issues":
		return []string{"description"}
	}
	return nil
}

func Validate(r Request) error {
	allowed := DefaultFields(r.EntityType)
	if len(allowed) == 0 || r.EntityID == "" || len(r.Fields) == 0 || r.Marker == "" {
		return errors.New("invalid redaction request")
	}
	for _, f := range r.Fields {
		ok := false
		for _, a := range allowed {
			if a == f {
				ok = true
			}
		}
		if !ok {
			return errors.New("unsupported redaction field")
		}
	}
	return nil
}

func TableExists(tx *sql.Tx, table string) (bool, error) {
	var n int
	err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&n)
	return n > 0, err
}

// Value keeps handoff columns readable by their existing JSON-array readers.
func Value(r Request) string {
	if r.EntityType == "handoffs" {
		b, _ := json.Marshal([]string{r.Marker})
		return string(b)
	}
	return r.Marker
}

// RewriteJSON handles row snapshots, sync envelopes, and review undo wrappers.
// Unparseable historical copies are discarded rather than retained as plaintext.
func RewriteJSON(raw []byte, r Request) []byte {
	if len(raw) == 0 {
		return raw
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || obj == nil {
		return []byte(`{}`)
	}
	for _, key := range []string{"new_data", "previous_data", "issue"} {
		if nested, ok := obj[key]; ok && string(nested) != "null" {
			obj[key] = RewriteJSON(nested, r)
		}
	}
	for _, f := range r.Fields {
		if old, ok := obj[f]; ok {
			if r.EntityType == "handoffs" && len(old) > 0 && old[0] == '[' {
				obj[f], _ = json.Marshal([]string{r.Marker})
			} else {
				obj[f], _ = json.Marshal(Value(r))
			}
		}
	}
	b, _ := json.Marshal(obj)
	return b
}

// Apply clears all database copies and records a field tombstone even when the
// entity is absent. The table is additive and lazy; no wire/schema bump is needed.
func Apply(tx *sql.Tx, r Request) (int, error) {
	if err := Validate(r); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS redaction_fields (
 entity_type TEXT NOT NULL, entity_id TEXT NOT NULL, field TEXT NOT NULL,
 marker TEXT NOT NULL, PRIMARY KEY(entity_type,entity_id,field))`); err != nil {
		return 0, err
	}
	n := 0
	exists, err := TableExists(tx, r.EntityType)
	if err != nil {
		return n, err
	}
	if exists && r.EntityType == "issues" {
		if _, err := tx.Exec(`UPDATE issues SET updated_at=? WHERE id=? AND description IS NOT ?`, time.Now().UTC(), r.EntityID, r.Marker); err != nil {
			return n, err
		}
	}
	for _, f := range r.Fields {
		if _, err := tx.Exec(`INSERT INTO redaction_fields(entity_type,entity_id,field,marker) VALUES(?,?,?,?) ON CONFLICT(entity_type,entity_id,field) DO UPDATE SET marker=excluded.marker`, r.EntityType, r.EntityID, f, r.Marker); err != nil {
			return n, err
		}
		if exists {
			res, err := tx.Exec(`UPDATE `+r.EntityType+` SET `+f+`=? WHERE id=?`, Value(r), r.EntityID)
			if err != nil {
				return n, err
			}
			v, _ := res.RowsAffected()
			n += int(v)
		}
	}
	for _, copy := range []struct {
		table string
		cols  []string
	}{
		{"action_log", []string{"previous_data", "new_data"}},
		{"sync_conflicts", []string{"local_data", "remote_data"}},
		{"sync_skipped_events", []string{"payload"}},
	} {
		exists, err := TableExists(tx, copy.table)
		if err != nil {
			return n, err
		}
		if !exists {
			continue
		}
		for _, col := range copy.cols {
			rows, err := tx.Query(`SELECT rowid, CASE WHEN json_valid(`+col+`,6) THEN json(`+col+`) ELSE COALESCE(CAST(`+col+` AS TEXT),'') END FROM `+copy.table+` WHERE entity_id=?`, r.EntityID)
			if err != nil {
				return n, err
			}
			type item struct {
				id  int64
				raw string
			}
			var items []item
			for rows.Next() {
				var i item
				if err := rows.Scan(&i.id, &i.raw); err != nil {
					_ = rows.Close()
					return n, err
				}
				items = append(items, i)
			}
			err = rows.Err()
			_ = rows.Close()
			if err != nil {
				return n, err
			}
			for _, i := range items {
				clean := RewriteJSON([]byte(i.raw), r)
				if string(clean) == i.raw {
					continue
				}
				if _, err := tx.Exec(`UPDATE `+copy.table+` SET `+col+`=? WHERE rowid=?`, string(clean), i.id); err != nil {
					return n, err
				}
				n++
			}
		}
	}
	return n, nil
}

// Enforce prevents an old create/update from restoring a redacted field.
func Enforce(tx *sql.Tx, table, id string, raw []byte) ([]byte, bool, error) {
	exists, err := TableExists(tx, "redaction_fields")
	if err != nil || !exists {
		return raw, false, err
	}
	rows, err := tx.Query(`SELECT field,marker FROM redaction_fields WHERE entity_type=? AND entity_id=? ORDER BY field`, table, id)
	if err != nil {
		return nil, false, err
	}
	var requests []Request
	for rows.Next() {
		r := Request{EntityType: table, EntityID: id}
		var f string
		if err := rows.Scan(&f, &r.Marker); err != nil {
			_ = rows.Close()
			return nil, false, err
		}
		r.Fields = []string{f}
		requests = append(requests, r)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, false, err
	}
	for _, r := range requests {
		raw = RewriteJSON(raw, r)
	}
	return raw, len(requests) > 0, nil
}

// Compact leaves the journal policy unchanged. With TRUNCATE the checkpoint is
// a no-op. Busy readers get the configured grace period; cleanup can be retried.
func Compact(db *sql.DB) error {
	if _, err := db.Exec(`PRAGMA busy_timeout=30000`); err != nil {
		return err
	}
	var busy, log, done int
	if err := db.QueryRow(`PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &log, &done); err != nil {
		return fmt.Errorf("redaction committed; checkpoint failed; retry cleanup: %w", err)
	}
	if busy != 0 {
		return errors.New("redaction committed; checkpoint busy; retry cleanup when readers finish")
	}
	if _, err := db.Exec(`VACUUM`); err != nil {
		return fmt.Errorf("redaction committed; VACUUM failed; retry cleanup when readers finish: %w", err)
	}
	return nil
}

// VerifySQLiteScanner exercises the same JSONB-to-text path as stored event
// scans, using an in-memory control row. A missed control is a hard failure.
func VerifySQLiteScanner(db *sql.DB) error {
	const control = "ghp_0123456789abcdefghijklmnopqrstuv012345"
	raw, _ := json.Marshal(map[string]string{"message": control, "quoted": `PASSWORD="hunter22"`})
	var rendered string
	if err := db.QueryRow(`WITH control(payload) AS (VALUES(jsonb(?))) SELECT json(payload) FROM control`, string(raw)).Scan(&rendered); err != nil {
		return errors.New("scanner unreliable: JSONB positive control failed")
	}
	if len(FindJSON(rendered)) != 2 {
		return errors.New("scanner unreliable: JSONB positive control not found")
	}
	return SelfTest()
}
