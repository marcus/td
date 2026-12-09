package serverdb

import (
	"fmt"
	tddb "github.com/marcus/td/internal/db"
	"time"
)

// RedactionExposure reports recorded peers which pulled at least one targeted
// event. Cursors describe known pulls, not backups or unrecorded exports.
type RedactionExposure struct {
	ClientID    string `json:"client_id"`
	LastEventID int64  `json:"last_event_id"`
}

func (db *ServerDB) RedactionExposure(projectID string, firstSeq int64) ([]RedactionExposure, error) {
	out := []RedactionExposure{}
	if firstSeq <= 0 {
		return out, nil
	}
	rows, err := db.conn.Query(`SELECT client_id, last_event_id FROM sync_cursors WHERE project_id = ? AND last_event_id >= ? ORDER BY client_id`, projectID, firstSeq)
	if err != nil {
		return nil, fmt.Errorf("query redaction exposure: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var e RedactionExposure
		if err := rows.Scan(&e.ClientID, &e.LastEventID); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// OpenRedactionCursorDB reads existing cursor evidence without migrations or
// creating a replacement file, including during --dry-run.
func OpenRedactionCursorDB(path string) (*ServerDB, error) {
	conn, err := tddb.OpenSQLite(path, tddb.OpenOptions{ReadOnly: true, BusyTimeout: 30 * time.Second})
	if err != nil {
		return nil, err
	}
	return &ServerDB{conn: conn, path: path}, nil
}
