package api

// Host-only history operations. These are deliberately not HTTP handlers.
import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	tddb "github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/redact"
)

// HistoryFinding contains location and shape only, never matched content.
type HistoryFinding struct {
	ServerSeq  int64            `json:"server_seq"`
	EntityType string           `json:"entity_type"`
	EntityID   string           `json:"entity_id"`
	Matches    []redact.Finding `json:"matches"`
}

type historyQuerier interface {
	Query(string, ...any) (*sql.Rows, error)
}

func scanHistory(q historyQuerier) ([]HistoryFinding, error) {
	rows, err := q.Query(`SELECT server_seq, entity_type, entity_id, json(payload) FROM events ORDER BY server_seq`)
	if err != nil {
		return nil, fmt.Errorf("read JSON event payloads: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := []HistoryFinding{}
	for rows.Next() {
		var f HistoryFinding
		var payload string
		if err := rows.Scan(&f.ServerSeq, &f.EntityType, &f.EntityID, &payload); err != nil {
			return nil, fmt.Errorf("read event: %w", err)
		}
		f.Matches = redact.FindJSON(payload)
		if len(f.Matches) != 0 {
			out = append(out, f)
		}
	}
	return out, rows.Err()
}

// ScanRedactionHistory proves the exact JSONB scan path against a synthetic
// in-memory row before returning findings, including a negative result.
func ScanRedactionHistory(events *sql.DB) ([]HistoryFinding, error) {
	if err := redact.SelfTest(); err != nil {
		return nil, err
	}
	control, err := tddb.OpenSQLite(":memory:", tddb.OpenOptions{})
	if err != nil {
		return nil, fmt.Errorf("scanner unreliable: control database: %w", err)
	}
	defer func() { _ = control.Close() }()
	_, err = control.Exec(`CREATE TABLE events(server_seq INTEGER, entity_type TEXT, entity_id TEXT, payload BLOB); INSERT INTO events VALUES(1, 'logs', 'control', jsonb(?))`, `{"new_data":{"message":"ghp_abcdefghijklmnopqrstuvwxyz0123456789AB", "quoted":"PASSWORD=\"hunter22\""}}`)
	if err != nil {
		return nil, fmt.Errorf("scanner unreliable: JSONB control: %w", err)
	}
	found, err := scanHistory(control)
	if err != nil || len(found) != 1 || len(found[0].Matches) != 2 {
		return nil, errors.New("scanner unreliable: JSONB positive control missed")
	}
	return scanHistory(events)
}

// HistoryRedactOptions scopes one explicit entity. Seq optionally narrows the
// history rewrite; materialized copies always redact the selected fields.
type HistoryRedactOptions struct {
	ProjectID string
	EntityID  string
	Fields    []string
	Seq       int64
	Reason    string
	Actor     string
	DryRun    bool
}

type HistoryRedactReport struct {
	ProjectID    string   `json:"project_id"`
	EntityID     string   `json:"entity_id"`
	EntityType   string   `json:"entity_type"`
	Fields       []string `json:"fields"`
	Events       int      `json:"events"`
	FirstSeq     int64    `json:"first_seq"`
	LastSeq      int64    `json:"last_seq"`
	Snapshots    int      `json:"snapshots"`
	Materialized bool     `json:"materialized"`
	DryRun       bool     `json:"dry_run"`
}

var redactionPathID = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func RedactionEntityType(id string) (string, error) {
	for prefix, table := range map[string]string{"lg-": "logs", "ho-": "handoffs", "cm-": "comments", "td-": "issues"} {
		if strings.HasPrefix(id, prefix) && redactionPathID.MatchString(id) {
			return table, nil
		}
	}
	return "", errors.New("unsupported entity ID (expected lg-, ho-, cm-, or td-)")
}

func historyEventWhere(table string, seq int64) (string, []any) {
	// Old clients used singular names; both forms belong to the same entity.
	where := `entity_id = ? AND entity_type IN (?, ?)`
	args := []any{strings.TrimSuffix(table, "s"), table}
	if table == "handoffs" {
		args[0] = "handoff"
	}
	if seq > 0 {
		where += ` AND server_seq = ?`
		args = append(args, seq)
	}
	return where, args
}

// RedactServerHistory opens existing files only. The authoritative event log
// and live materialized DB commit together via ATTACH. Snapshot files then
// receive the same irreversible field mask and are compacted independently.
// Re-running after a lock/compaction failure is safe.
func RedactServerHistory(dataDir string, opts HistoryRedactOptions) (HistoryRedactReport, error) {
	report := HistoryRedactReport{ProjectID: opts.ProjectID, EntityID: opts.EntityID, DryRun: opts.DryRun}
	if !redactionPathID.MatchString(opts.ProjectID) || opts.Seq < 0 {
		return report, errors.New("invalid project or sequence")
	}
	table, err := RedactionEntityType(opts.EntityID)
	if err != nil {
		return report, err
	}
	report.EntityType = table
	fields := opts.Fields
	if len(fields) == 0 {
		fields = redact.DefaultFields(table)
	}
	reason, _ := redact.Scrub(strings.TrimSpace(opts.Reason))
	if reason == "" {
		return report, errors.New("reason is required")
	}
	marker := fmt.Sprintf("[redacted %s: %s]", time.Now().UTC().Format("2006-01-02"), reason)
	req := redact.Request{EntityType: table, EntityID: opts.EntityID, Fields: fields, Marker: marker}
	if err := redact.Validate(req); err != nil {
		return report, err
	}
	report.Fields = fields
	eventsPath := filepath.Join(dataDir, opts.ProjectID, "events.db")
	livePath := filepath.Join(dataDir, opts.ProjectID, "project.db")
	if _, err := os.Stat(eventsPath); err != nil {
		return report, errors.New("project event database not found")
	}
	_, statErr := os.Stat(livePath)
	if statErr != nil && !os.IsNotExist(statErr) {
		return report, errors.New("cannot inspect materialized database")
	}
	report.Materialized = statErr == nil
	if !opts.DryRun {
		release, err := acquireSnapshotRedactionLock(dataDir, opts.ProjectID)
		if err != nil {
			return report, fmt.Errorf("wait for snapshot/redaction lock: %w", err)
		}
		defer release()
	}
	mainPath, schema := eventsPath, "main"
	if report.Materialized {
		mainPath, schema = livePath, "redact_events"
	}
	conn, err := tddb.OpenSQLite(mainPath+"?_txlock=immediate", tddb.OpenOptions{ReadOnly: opts.DryRun, BusyTimeout: 30 * time.Second})
	if err != nil {
		return report, fmt.Errorf("open redaction database: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if report.Materialized {
		if _, err := conn.Exec(`ATTACH DATABASE ? AS redact_events`, eventsPath); err != nil {
			return report, fmt.Errorf("attach event history: %w", err)
		}
	}
	where, restArgs := historyEventWhere(table, opts.Seq)
	args := append([]any{opts.EntityID}, restArgs...)
	var first, last sql.NullInt64
	if err := conn.QueryRow(`SELECT count(*), min(server_seq), max(server_seq) FROM `+schema+`.events WHERE `+where, args...).Scan(&report.Events, &first, &last); err != nil {
		return report, fmt.Errorf("resolve history: %w", err)
	}
	if report.Events == 0 {
		return report, errors.New("no matching history entry")
	}
	report.FirstSeq, report.LastSeq = first.Int64, last.Int64
	snapshots, err := filepath.Glob(filepath.Join(dataDir, "snapshots", opts.ProjectID, "*.db"))
	if err != nil {
		return report, errors.New("inspect snapshot cache")
	}
	report.Snapshots = len(snapshots)
	if opts.DryRun {
		return report, nil
	}
	tx, err := conn.Begin()
	if err != nil {
		return report, fmt.Errorf("lock history for redaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// Resolve again under the immediate writer lock: a normal sync push may
	// have added a revision between the preview and acquiring this transaction.
	if err := tx.QueryRow(`SELECT count(*), min(server_seq), max(server_seq) FROM `+schema+`.events WHERE `+where, args...).Scan(&report.Events, &first, &last); err != nil {
		return report, fmt.Errorf("resolve locked history: %w", err)
	}
	if report.Events == 0 {
		return report, errors.New("no matching history entry")
	}
	report.FirstSeq, report.LastSeq = first.Int64, last.Int64
	if err := rewriteHistory(tx, schema, where, args, req); err != nil {
		return report, err
	}
	if report.Materialized {
		if _, err := redact.Apply(tx, req); err != nil {
			return report, fmt.Errorf("redact materialized state: %w", err)
		}
	}
	if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS ` + schema + `.redaction_audit (timestamp TEXT NOT NULL, actor TEXT NOT NULL, entity_type TEXT NOT NULL, entity_id TEXT NOT NULL, first_seq INTEGER NOT NULL, last_seq INTEGER NOT NULL, fields TEXT NOT NULL, reason TEXT NOT NULL)`); err != nil {
		return report, fmt.Errorf("create host audit: %w", err)
	}
	encodedFields, _ := json.Marshal(fields)
	actor, _ := redact.Scrub(opts.Actor)
	if _, err := tx.Exec(`INSERT INTO `+schema+`.redaction_audit VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, time.Now().UTC().Format(time.RFC3339), actor, table, opts.EntityID, first.Int64, last.Int64, string(encodedFields), reason); err != nil {
		return report, fmt.Errorf("record host audit: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return report, fmt.Errorf("commit redaction: %w", err)
	}
	// Detach before compaction so the canonical file can be vacuumed alone.
	if report.Materialized {
		if _, err := conn.Exec(`DETACH DATABASE redact_events`); err != nil {
			return report, fmt.Errorf("redaction committed; detach history failed; rerun command: %w", err)
		}
	}
	if err := redact.Compact(conn); err != nil {
		return report, fmt.Errorf("redaction committed; rerun command to finish compaction: %w", err)
	}
	if report.Materialized {
		events, err := tddb.OpenSQLite(eventsPath, tddb.OpenOptions{BusyTimeout: 30 * time.Second})
		if err != nil {
			return report, fmt.Errorf("redaction committed; reopen history for compaction: %w", err)
		}
		err = redact.Compact(events)
		_ = events.Close()
		if err != nil {
			return report, fmt.Errorf("redaction committed; rerun command to compact history: %w", err)
		}
	}
	for _, path := range snapshots {
		if err := redactSnapshot(path, req); err != nil {
			return report, fmt.Errorf("history committed; rerun command to finish snapshot cleanup: %w", err)
		}
	}
	return report, nil
}

func rewriteHistory(tx *sql.Tx, schema, where string, args []any, req redact.Request) error {
	// json_set changes only selected paths; all envelope metadata, row IDs,
	// timestamps, counts and sequence positions survive. Keep JSONB as JSONB.
	for _, field := range req.Fields {
		value := any(req.Marker)
		if req.EntityType == "handoffs" {
			value = []string{req.Marker}
		}
		encoded, _ := json.Marshal(value)
		for _, prefix := range []string{"$.new_data.", "$.previous_data.", "$.new_data.issue.", "$.previous_data.issue.", "$."} {
			path := prefix + field
			query := `UPDATE ` + schema + `.events SET payload = CASE WHEN typeof(payload) = 'blob' THEN jsonb(json_set(payload, ?, json(?))) ELSE json_set(payload, ?, json(?)) END WHERE ` + where + ` AND json_type(payload, ?) IS NOT NULL`
			params := []any{path, string(encoded), path, string(encoded)}
			params = append(params, args...)
			params = append(params, path)
			if _, err := tx.Exec(query, params...); err != nil {
				return fmt.Errorf("rewrite event field: %w", err)
			}
		}
	}
	return nil
}

func redactSnapshot(path string, req redact.Request) error {
	conn, err := tddb.OpenSQLite(path+"?_txlock=immediate", tddb.OpenOptions{BusyTimeout: 30 * time.Second})
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	tx, err := conn.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := redact.Apply(tx, req); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return redact.Compact(conn)
}

// OpenRedactionHistory opens an existing event file without schema writes.
func OpenRedactionHistory(dataDir, projectID string) (*sql.DB, error) {
	if !redactionPathID.MatchString(projectID) {
		return nil, errors.New("invalid project ID")
	}
	path := filepath.Join(dataDir, projectID, "events.db")
	if _, err := os.Stat(path); err != nil {
		return nil, errors.New("project event database not found")
	}
	return tddb.OpenSQLite(path, tddb.OpenOptions{ReadOnly: true, BusyTimeout: 30 * time.Second})
}

// RedactionProjectIDs lists project directories which actually contain history.
func RedactionProjectIDs(dataDir string) ([]string, error) {
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, entry := range entries {
		if !entry.IsDir() || !redactionPathID.MatchString(entry.Name()) {
			continue
		}
		if _, err := os.Stat(filepath.Join(dataDir, entry.Name(), "events.db")); err == nil {
			out = append(out, entry.Name())
		}
	}
	return out, nil
}

// Snapshot builders and host redaction share this OS lock across processes.
// Holding it through publication/serving prevents a pre-purge snapshot build
// from installing an old copy after the purge sweeps the cache.
func acquireSnapshotRedactionLock(dataDir, projectID string) (func(), error) {
	if !redactionPathID.MatchString(projectID) {
		return nil, errors.New("invalid project ID")
	}
	return tddb.AcquireFileLock(filepath.Join(dataDir, projectID, ".redaction.lock"), 30*time.Second)
}
