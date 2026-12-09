package db

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// ChangeToken is a lightweight snapshot of database state used to detect
// whether any writes occurred since the previous check, whether made by
// external processes (PRAGMA data_version + file stat) or through this same
// SQLite connection (total_changes()).
type ChangeToken struct {
	DataVersion  int64
	TotalChanges int64
	FileExists   bool
	FileModUnix  int64
	FileSize     int64
}

// ChangeToken returns a lightweight fingerprint of the database's current
// write state without scanning any application tables.
func (db *DB) ChangeToken() (ChangeToken, error) {
	if db == nil || db.conn == nil {
		return ChangeToken{}, errors.New("database connection is nil")
	}

	var tok ChangeToken
	if err := db.conn.QueryRow(`SELECT (SELECT data_version FROM pragma_data_version), total_changes()`).Scan(
		&tok.DataVersion,
		&tok.TotalChanges,
	); err != nil {
		return ChangeToken{}, fmt.Errorf("query change token: %w", err)
	}

	if db.baseDir != "" {
		dbPath := filepath.Join(db.baseDir, dbFile)
		info, err := os.Stat(dbPath)
		if err == nil {
			tok.FileExists = true
			tok.FileModUnix = info.ModTime().UnixNano()
			tok.FileSize = info.Size()
		} else if !os.IsNotExist(err) {
			return ChangeToken{}, fmt.Errorf("stat database file: %w", err)
		}
	}

	return tok, nil
}
