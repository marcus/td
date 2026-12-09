package db

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/internal/redact"
)

var ErrRedactNotFound = errors.New("redaction target not found")

type RedactReport struct {
	EntityID   string   `json:"entity_id"`
	EntityType string   `json:"entity_type"`
	Fields     []string `json:"fields"`
	Bytes      int      `json:"bytes"`
	Copies     int      `json:"copies"`
	DryRun     bool     `json:"dry_run"`
	// Client databases have no server cursor registry. Exposure must be checked on
	// the host, where all device cursors are authoritative.
	PeerExposure string `json:"peer_exposure"`
}

type RotationItem struct {
	Kind        string `json:"kind"`
	Name        string `json:"name,omitempty"`
	Length      int    `json:"length"`
	Prefix      string `json:"prefix"`
	Fingerprint string `json:"sha256"`
}

func RedactRequest(id, field, reason string) (redact.Request, error) {
	table := ""
	for prefix, t := range map[string]string{"lg-": "logs", "ho-": "handoffs", "cm-": "comments", "td-": "issues"} {
		if strings.HasPrefix(id, prefix) {
			table = t
		}
	}
	reason, _ = redact.Scrub(reason)
	r := redact.Request{EntityType: table, EntityID: id, Fields: redact.DefaultFields(table), Marker: "[redacted " + time.Now().UTC().Format("2006-01-02") + ": " + reason + "]", Reason: reason}
	if field != "" {
		r.Fields = []string{field}
	}
	if strings.TrimSpace(reason) == "" {
		return r, errors.New("--reason is required")
	}
	return r, redact.Validate(r)
}

// Redact replaces content, undo copies, and the outgoing event atomically.
// Sidecar files and physical compaction follow under the same CLI write lock.
func (db *DB) Redact(r redact.Request, actor string, dry bool, manifest string) (RedactReport, error) {
	report := RedactReport{EntityID: r.EntityID, EntityType: r.EntityType, Fields: r.Fields, DryRun: dry, PeerExposure: "unknown locally; run td-sync admin redact --dry-run on the server"}
	if err := redact.Validate(r); err != nil {
		return report, err
	}
	locker := newWriteLocker(db.baseDir)
	if err := locker.acquire(30 * time.Second); err != nil {
		return report, err
	}
	defer func() { _ = locker.release() }()
	if _, err := db.conn.Exec(`PRAGMA busy_timeout=30000`); err != nil {
		return report, err
	}
	tx, err := db.conn.Begin()
	if err != nil {
		return report, err
	}
	defer func() { _ = tx.Rollback() }()
	var found int
	if err := tx.QueryRow(`SELECT count(*) FROM `+r.EntityType+` WHERE id=?`, r.EntityID).Scan(&found); err != nil {
		return report, err
	}
	if found == 0 {
		return report, ErrRedactNotFound
	}
	var originals []string
	for _, field := range r.Fields {
		var raw string
		if err := tx.QueryRow(`SELECT COALESCE(CAST(`+field+` AS TEXT),'') FROM `+r.EntityType+` WHERE id=?`, r.EntityID).Scan(&raw); err != nil {
			return report, err
		}
		report.Bytes += len(raw)
		originals = append(originals, raw)
		if r.EntityType == "handoffs" {
			var parts []string
			if json.Unmarshal([]byte(raw), &parts) == nil {
				originals = append(originals, parts...)
			}
		}
		if raw != redact.Value(r) {
			report.Copies++
		}
	}
	// Include historical variants in every managed copy, so sidecar cleanup
	// can remove an older credential even if the current row was already edited.
	for _, copy := range []struct {
		table string
		cols  []string
	}{
		{"action_log", []string{"previous_data", "new_data"}},
		{"sync_conflicts", []string{"local_data", "remote_data"}},
		{"sync_skipped_events", []string{"payload"}},
	} {
		exists, err := redact.TableExists(tx, copy.table)
		if err != nil {
			return report, err
		}
		if !exists {
			continue
		}
		for _, col := range copy.cols {
			rows, err := tx.Query(`SELECT CASE WHEN json_valid(`+col+`,6) THEN json(`+col+`) ELSE COALESCE(CAST(`+col+` AS TEXT),'') END FROM `+copy.table+` WHERE entity_id=?`, r.EntityID)
			if err != nil {
				return report, err
			}
			for rows.Next() {
				var raw string
				if err := rows.Scan(&raw); err != nil {
					_ = rows.Close()
					return report, err
				}
				originals = append(originals, redactionValues(raw, r)...)
				if string(redact.RewriteJSON([]byte(raw), r)) != raw {
					report.Copies++
				}
			}
			err = rows.Err()
			_ = rows.Close()
			if err != nil {
				return report, err
			}
		}
	}
	if dry {
		return report, nil
	}
	if manifest != "" {
		var items []RotationItem
		for _, raw := range originals {
			for _, f := range redact.Find(raw) {
				v := raw[f.Start:f.End]
				sum := sha256.Sum256([]byte(v))
				prefix := v
				if len(prefix) > 4 {
					prefix = prefix[:4]
				}
				items = append(items, RotationItem{Kind: f.Kind, Name: f.Name, Length: len(v), Prefix: prefix, Fingerprint: hex.EncodeToString(sum[:4])})
			}
		}
		b, _ := json.MarshalIndent(items, "", "  ")
		f, err := os.OpenFile(manifest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return report, fmt.Errorf("create manifest (choose a new path): %w", err)
		}
		_, err = f.Write(append(b, '\n'))
		closeErr := f.Close()
		if err != nil {
			return report, err
		}
		if closeErr != nil {
			return report, closeErr
		}
	}
	if _, err := redact.Apply(tx, r); err != nil {
		return report, err
	}
	payload, _ := json.Marshal(r)
	id, err := generateActionID()
	if err != nil {
		return report, err
	}
	if _, err := tx.Exec(`INSERT INTO action_log(id,session_id,action_type,entity_type,entity_id,previous_data,new_data,timestamp,undone) VALUES(?,?,'redact',?,?,'',?,?,0)`, id, actor, r.EntityType, r.EntityID, string(payload), actionLogTimestampNow()); err != nil {
		return report, err
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS redaction_audit (id INTEGER PRIMARY KEY, actor TEXT NOT NULL, timestamp TEXT NOT NULL, entity_id TEXT NOT NULL, fields TEXT NOT NULL, reason TEXT NOT NULL)`); err != nil {
		return report, err
	}
	fields, _ := json.Marshal(r.Fields)
	if _, err := tx.Exec(`INSERT INTO redaction_audit(actor,timestamp,entity_id,fields,reason) VALUES(?,?,?,?,?)`, actor, time.Now().UTC().Format(time.RFC3339), r.EntityID, string(fields), r.Reason); err != nil {
		return report, err
	}
	// Scrub sidecars while the transaction still retains original needles. If
	// cleanup fails, rollback leaves a complete source for the next attempt.
	if err := sweepRedactionFiles(db.baseDir, originals, r.Marker); err != nil {
		return report, fmt.Errorf("sidecar cleanup failed; database unchanged; fix file and rerun: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return report, err
	}
	return report, redact.Compact(db.conn)
}

func redactionValues(raw string, r redact.Request) []string {
	var obj map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &obj) != nil {
		return nil
	}
	var values []string
	for _, key := range []string{"issue", "new_data", "previous_data"} {
		if v, ok := obj[key]; ok {
			values = append(values, redactionValues(string(v), r)...)
		}
	}
	for _, f := range r.Fields {
		v, ok := obj[f]
		if !ok {
			continue
		}
		var s string
		if json.Unmarshal(v, &s) == nil {
			values = append(values, s)
			var parts []string
			if json.Unmarshal([]byte(s), &parts) == nil {
				values = append(values, parts...)
			}
		} else {
			var parts []string
			if json.Unmarshal(v, &parts) == nil {
				values = append(values, parts...)
			}
		}
	}
	return values
}

func sweepRedactionFiles(base string, originals []string, marker string) error {
	// Also replace single credential matches inside a larger invocation string.
	var needles []string
	for _, raw := range originals {
		for _, f := range redact.Find(raw) {
			needles = append(needles, raw[f.Start:f.End])
		}
	}
	for _, name := range []string{"command_usage.jsonl", "agent_errors.jsonl"} {
		path := filepath.Join(base, ".todos", name)
		data, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		lines := strings.Split(string(data), "\n")
		for i, line := range lines {
			if line == "" {
				continue
			}
			var v any
			if json.Unmarshal([]byte(line), &v) != nil {
				return errors.New("invalid sidecar JSONL; repair file and rerun cleanup")
			}
			var walk func(any) any
			walk = func(v any) any {
				switch x := v.(type) {
				case string:
					for _, original := range originals {
						if x == original && original != "" {
							return marker
						}
					}
					for _, needle := range needles {
						x = strings.ReplaceAll(x, needle, marker)
					}
					x, _ = redact.ScrubText(x)
					return x
				case []any:
					for i := range x {
						x[i] = walk(x[i])
					}
				case map[string]any:
					for k, v := range x {
						x[k] = walk(v)
					}
				}
				return v
			}
			if obj, ok := v.(map[string]any); ok {
				for _, key := range []string{"flags", "args", "err", "error"} {
					if value, exists := obj[key]; exists {
						obj[key] = walk(value)
					}
				}
			}
			b, _ := json.Marshal(v)
			lines[i] = string(b)
		}
		tmp, err := os.CreateTemp(filepath.Dir(path), ".redact-*")
		if err != nil {
			return err
		}
		tempPath := tmp.Name()
		err = tmp.Chmod(0600)
		if err == nil {
			_, err = tmp.WriteString(strings.Join(lines, "\n"))
		}
		if err == nil {
			err = tmp.Sync()
		}
		closeErr := tmp.Close()
		if err == nil {
			err = closeErr
		}
		if err == nil {
			err = os.Rename(tempPath, path)
		}
		if err != nil {
			_ = os.Remove(tempPath)
			return err
		}
	}
	return nil
}

// RedactionStatus reports only the target and tombstoned fields.
func (db *DB) RedactionStatus(id string) (map[string]string, error) {
	tx, err := db.conn.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	exists, err := redact.TableExists(tx, "redaction_fields")
	if err != nil {
		return nil, err
	}
	fields := map[string]string{}
	if !exists {
		return fields, nil
	}
	rows, err := tx.Query(`SELECT field,marker FROM redaction_fields WHERE entity_id=?`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var f, m string
		if err := rows.Scan(&f, &m); err != nil {
			return nil, err
		}
		fields[f] = m
	}
	return fields, rows.Err()
}

// ScanRedactions is read-only and reports shapes and positions, never values.
type RedactFinding struct {
	EntityID   string           `json:"entity_id"`
	EntityType string           `json:"entity_type"`
	Field      string           `json:"field"`
	Findings   []redact.Finding `json:"findings"`
}

func (db *DB) ScanRedactions(since time.Time, session string) ([]RedactFinding, error) {
	if err := redact.VerifySQLiteScanner(db.conn); err != nil {
		return nil, err
	}
	results := []RedactFinding{}
	for _, table := range []string{"logs", "handoffs", "comments", "issues"} {
		for _, field := range redact.DefaultFields(table) {
			query := `SELECT id,COALESCE(CAST(` + field + ` AS TEXT),'') FROM ` + table + ` WHERE 1=1`
			var args []any
			if !since.IsZero() {
				col := "timestamp"
				if table == "comments" {
					col = "created_at"
				}
				if table == "issues" {
					col = "updated_at"
				}
				query += ` AND julianday(` + col + `)>=julianday(?)`
				args = append(args, since.UTC().Format(time.RFC3339Nano))
			}
			if session != "" {
				col := "session_id"
				if table == "issues" {
					col = "creator_session"
				}
				query += ` AND ` + col + `=?`
				args = append(args, session)
			}
			rows, err := db.conn.Query(query, args...)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var id, raw string
				if err := rows.Scan(&id, &raw); err != nil {
					_ = rows.Close()
					return nil, err
				}
				findings := redact.FindJSON(raw)
				if len(findings) > 0 {
					results = append(results, RedactFinding{EntityID: id, EntityType: table, Field: field, Findings: findings})
				}
			}
			err = rows.Err()
			_ = rows.Close()
			if err != nil {
				return nil, err
			}
		}
	}

	for _, field := range []string{"previous_data", "new_data"} {
		query := `SELECT entity_id,COALESCE(CAST(` + field + ` AS TEXT),'') FROM action_log WHERE action_type != 'redact'`
		var args []any
		if !since.IsZero() {
			query += ` AND julianday(timestamp)>=julianday(?)`
			args = append(args, since.UTC().Format(time.RFC3339Nano))
		}
		if session != "" {
			query += ` AND session_id=?`
			args = append(args, session)
		}
		rows, err := db.conn.Query(query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, raw string
			if err := rows.Scan(&id, &raw); err != nil {
				_ = rows.Close()
				return nil, err
			}
			findings := redact.FindJSON(raw)
			if len(findings) > 0 {
				results = append(results, RedactFinding{EntityID: id, EntityType: "action_log", Field: field, Findings: findings})
			}
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return results, nil
}

// preserveRedactedIssue guards local full-row writes from stale live callers,
// including unconditional undo. It runs under the caller's existing write lock.
func preserveRedactedIssue(store reviewSyncStore, issue *models.Issue) error {
	var n int
	if err := store.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='table' AND name='redaction_fields'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return nil
	}
	var marker string
	err := store.QueryRow(`SELECT marker FROM redaction_fields WHERE entity_type='issues' AND entity_id=? AND field='description'`, issue.ID).Scan(&marker)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	issue.Description = marker
	return nil
}
