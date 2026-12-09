package sync

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/marcus/td/internal/redact"

	tdevents "github.com/marcus/td/internal/events"
)

// mapActionType converts td's action_log action types to sync event action types
// using the centralized taxonomy.
func mapActionType(tdAction string) string {
	return string(tdevents.NormalizeActionType(tdAction))
}

// normalizeEntityType maps action_log entity types to canonical table names.
// Returns false when the entity type is not supported by the sync engine.
// Uses the centralized taxonomy for normalization.
func normalizeEntityType(entityType string) (string, bool) {
	et, ok := tdevents.NormalizeEntityType(entityType)
	return string(et), ok
}

// GetPendingEvents reads unsynced, non-undone action_log rows and returns them as Events.
// It uses rowid for ordering and as ClientActionID.
// Before querying, it backfills synthetic "create" entries for any entities that
// exist in syncable tables but have no action_log row (e.g. pre-existing data).
func GetPendingEvents(tx *sql.Tx, deviceID, sessionID string) ([]Event, error) {
	if n, err := BackfillOrphanEntities(tx, sessionID); err != nil {
		slog.Warn("backfill orphans", "err", err)
	} else if n > 0 {
		slog.Info("backfilled orphan entities", "count", n)
	}
	if n, err := BackfillStaleIssues(tx, sessionID); err != nil {
		slog.Warn("backfill stale issues", "err", err)
	} else if n > 0 {
		slog.Info("backfilled stale issues", "count", n)
	}

	rows, err := tx.Query(`
		SELECT rowid, id, action_type, entity_type, entity_id, new_data, previous_data, timestamp
		FROM action_log
		WHERE synced_at IS NULL AND undone = 0
		ORDER BY rowid ASC`)
	if err != nil {
		return nil, fmt.Errorf("query pending events: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var events []Event
	for rows.Next() {
		var (
			rowid                                   int64
			id                                      sql.NullString
			actionType, entityType, entityID, tsStr string
			newDataStr, prevDataStr                 sql.NullString
		)
		if err := rows.Scan(&rowid, &id, &actionType, &entityType, &entityID, &newDataStr, &prevDataStr, &tsStr); err != nil {
			return nil, fmt.Errorf("scan action_log row: %w", err)
		}
		if !id.Valid || id.String == "" {
			slog.Warn("sync: skipping action_log with NULL/empty id", "rowid", rowid)
			continue
		}

		clientTS, err := parseTimestamp(tsStr)
		if err != nil {
			return nil, fmt.Errorf("parse timestamp rowid=%d: %w", rowid, err)
		}

		canonicalType, ok := normalizeEntityType(entityType)
		if !ok {
			slog.Warn("sync: skipping unsupported entity type", "entity_type", entityType, "action_id", id.String)
			continue
		}

		// Build payload wrapper with schema_version, new_data, previous_data
		newData := json.RawMessage("{}")
		if newDataStr.Valid && newDataStr.String != "" {
			newData = json.RawMessage(newDataStr.String)
		}
		prevData := json.RawMessage("{}")
		if prevDataStr.Valid && prevDataStr.String != "" {
			prevData = json.RawMessage(prevDataStr.String)
		}
		newData = scrubLocalOnlySyncPayload(canonicalType, newData)
		prevData = scrubLocalOnlySyncPayload(canonicalType, prevData)
		if actionType != "redact" {
			newData, _, err = redact.Enforce(tx, canonicalType, entityID, newData)
			if err != nil {
				return nil, err
			}
			prevData, _, err = redact.Enforce(tx, canonicalType, entityID, prevData)
			if err != nil {
				return nil, err
			}
		}

		payload := map[string]any{
			"schema_version": 1,
			"new_data":       newData,
			"previous_data":  prevData,
		}
		payloadBytes, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("marshal payload rowid=%d: %w", rowid, err)
		}

		events = append(events, Event{
			ClientActionID:  rowid,
			DeviceID:        deviceID,
			SessionID:       sessionID,
			ActionType:      mapActionType(actionType),
			EntityType:      canonicalType,
			EntityID:        entityID,
			Payload:         payloadBytes,
			ClientTimestamp: clientTS,
			ServerSeq:       0,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows iteration: %w", err)
	}
	return events, nil
}

// ApplyRemoteEvents applies a batch of remote events to the local database.
// Events with invalid entity types are logged and added to the Failed list.
// lastSyncAt gates conflict detection: overwrites are only flagged as conflicts
// when the local row was modified after lastSyncAt. Pass nil to skip conflict recording.
func ApplyRemoteEvents(tx *sql.Tx, events []Event, myDeviceID string, validator EntityValidator, lastSyncAt *time.Time) (ApplyResult, error) {
	var result ApplyResult

	for _, ev := range events {
		// Extract new_data and previous_data from the payload wrapper
		var wrapper struct {
			NewData      json.RawMessage `json:"new_data"`
			PreviousData json.RawMessage `json:"previous_data"`
		}
		if err := json.Unmarshal(ev.Payload, &wrapper); err != nil {
			slog.Warn("apply remote: unmarshal payload", "seq", ev.ServerSeq, "err", err)
			result.Failed = append(result.Failed, FailedEvent{
				ServerSeq:  ev.ServerSeq,
				DeviceID:   ev.DeviceID,
				ActionType: ev.ActionType,
				EntityType: ev.EntityType,
				EntityID:   ev.EntityID,
				Payload:    ev.Payload,
				Error:      fmt.Errorf("unmarshal payload: %w", err),
			})
			continue
		}
		wrapper.NewData = scrubLocalOnlySyncPayload(ev.EntityType, wrapper.NewData)
		wrapper.PreviousData = scrubLocalOnlySyncPayload(ev.EntityType, wrapper.PreviousData)

		redacted := ev.ActionType == "redact"
		if !redacted {
			var err error
			wrapper.NewData, redacted, err = redact.Enforce(tx, ev.EntityType, ev.EntityID, wrapper.NewData)
			if err != nil {
				return result, err
			}
			wrapper.PreviousData, _, err = redact.Enforce(tx, ev.EntityType, ev.EntityID, wrapper.PreviousData)
			if err != nil {
				return result, err
			}
			if redacted {
				ev.Payload, _ = json.Marshal(wrapper)
			}
		}
		// Build event with raw new_data as payload for ApplyEvent
		applyEv := Event{
			ClientActionID:  ev.ClientActionID,
			DeviceID:        ev.DeviceID,
			SessionID:       ev.SessionID,
			ActionType:      ev.ActionType,
			EntityType:      ev.EntityType,
			EntityID:        ev.EntityID,
			Payload:         wrapper.NewData,
			ClientTimestamp: ev.ClientTimestamp,
			ServerSeq:       ev.ServerSeq,
		}

		res, err := applyEventWithPrevious(tx, applyEv, validator, wrapper.PreviousData)
		if err != nil {
			// An orphaned create is a deliberate drop, not a failure: its
			// ON DELETE CASCADE parent is gone, so no peer keeps this row.
			// See OrphanedParentError for why skipping converges.
			var orphan *OrphanedParentError
			if errors.As(err, &orphan) {
				slog.Info("apply remote: skipped orphaned create",
					"seq", ev.ServerSeq, "entity", ev.EntityType+"/"+ev.EntityID,
					"missing_parent", orphan.ParentTable+"/"+orphan.ParentID)
				result.Skipped = append(result.Skipped, SkippedEvent{
					ServerSeq:  ev.ServerSeq,
					DeviceID:   ev.DeviceID,
					ActionType: ev.ActionType,
					EntityType: ev.EntityType,
					EntityID:   ev.EntityID,
					Reason:     SkipReasonOrphanedParent,
					Detail:     orphan.Error(),
					Payload:    ev.Payload,
				})
				continue
			}
			slog.Warn("apply remote: apply event", "seq", ev.ServerSeq, "err", err)
			result.Failed = append(result.Failed, FailedEvent{
				ServerSeq:  ev.ServerSeq,
				DeviceID:   ev.DeviceID,
				ActionType: ev.ActionType,
				EntityType: ev.EntityType,
				EntityID:   ev.EntityID,
				Payload:    ev.Payload,
				Error:      err,
			})
			continue
		}
		// Self-authored events are never true conflicts: a sync pulls back the
		// client's own just-pushed events (to keep sequence convergence), and
		// replaying them in server_seq order can transiently overwrite newer
		// local state (e.g. an issue's creation event landing on top of a later
		// local close) before a subsequent event in the same batch restores it.
		// Those overwrites are self-replays, not concurrent edits — the latest
		// event always wins and it's the client's own intent, so no data is
		// lost. Only events authored by another device (ev.DeviceID != myDeviceID)
		// can be a genuine conflict worth warning about. Note: this assumes
		// deviceID is per-install; two distinct users sharing one install would
		// share a deviceID and a real conflict between them would be suppressed,
		// which is an accepted trade-off (conflicts flow cross-device via the
		// server, not within a single install).
		if !redacted && res.Overwritten && ev.DeviceID != myDeviceID && localModifiedSinceSync(res.OldData, lastSyncAt) {
			result.Overwrites++
			result.Conflicts = append(result.Conflicts, ConflictRecord{
				EntityType:    ev.EntityType,
				EntityID:      ev.EntityID,
				ServerSeq:     ev.ServerSeq,
				LocalData:     scrubLocalOnlySyncPayload(ev.EntityType, res.OldData),
				RemoteData:    wrapper.NewData,
				OverwrittenAt: time.Now().UTC(),
			})
		}

		result.Applied++
		result.LastAppliedSeq = ev.ServerSeq
	}

	// A later redact in this batch must also clear copies already accumulated
	// in memory. The caller persists these diagnostics only after we return.
	conflicts := result.Conflicts[:0]
	for _, c := range result.Conflicts {
		_, masked, err := redact.Enforce(tx, c.EntityType, c.EntityID, c.LocalData)
		if err != nil {
			return result, err
		}
		if !masked {
			conflicts = append(conflicts, c)
		}
	}
	result.Conflicts = conflicts
	result.Overwrites = len(conflicts)
	for i := range result.Failed {
		f := &result.Failed[i]
		clean, masked, err := redact.Enforce(tx, f.EntityType, f.EntityID, f.Payload)
		if err != nil {
			return result, err
		}
		if masked {
			f.Payload = clean
			f.Error = fmt.Errorf("event for redacted target failed to apply")
		}
	}
	for i := range result.Skipped {
		s := &result.Skipped[i]
		clean, masked, err := redact.Enforce(tx, s.EntityType, s.EntityID, s.Payload)
		if err != nil {
			return result, err
		}
		if masked {
			s.Payload = clean
			s.Detail = "event for redacted target skipped"
		}
	}

	return result, nil
}

// localModifiedSinceSync checks if the old row data has a timestamp field
// (updated_at, timestamp, or created_at) that is after lastSyncAt.
// Returns true (conflict) when: lastSyncAt is nil, oldData is empty,
// or the local row was modified after last sync.
func localModifiedSinceSync(oldData json.RawMessage, lastSyncAt *time.Time) bool {
	if lastSyncAt == nil {
		return false // first sync / bootstrap — don't flag conflicts
	}
	if len(oldData) == 0 {
		return false
	}

	var fields map[string]any
	if err := json.Unmarshal(oldData, &fields); err != nil {
		return true // can't parse — be safe, record conflict
	}

	// Try timestamp fields in priority order
	for _, key := range []string{"updated_at", "timestamp", "created_at"} {
		if val, ok := fields[key]; ok && val != nil {
			tsStr, ok := val.(string)
			if !ok {
				continue
			}
			ts, err := parseTimestamp(tsStr)
			if err != nil {
				continue
			}
			return ts.After(*lastSyncAt)
		}
	}

	// No timestamp field found — be conservative, record conflict
	return true
}

// GetPendingEventsPreserveSession reads unsynced, non-undone action_log rows
// and returns them as Events whose SessionID is the value stored on each row
// (NOT a caller-supplied session). Use this from the td-sync post-commit
// promotion path so per-actor session_ids stamped by the REST middleware
// (`twu_*` / `twa_*_as_*`) propagate end-to-end into events.db.
//
// Behavioural differences vs GetPendingEvents:
//   - Per-row session_id is taken from action_log.session_id rather than
//     overwritten with the caller's session.
//   - DeviceID is the constant supplied by the caller (typically
//     api.TdWatchServerDeviceID = "td_watch_server" — see plan §10 Q2).
//   - No backfill (BackfillOrphanEntities / BackfillStaleIssues): promotion
//     is for fresh writes from the REST handler that just committed. The
//     backfill helpers exist to repair pre-existing data on the local CLI
//     before the first push and would race / duplicate when run repeatedly
//     on the server side.
//
// Other field semantics (action_type mapping, entity_type normalization,
// {schema_version, new_data, previous_data} payload envelope, timestamp
// parsing, ClientActionID = rowid) match GetPendingEvents exactly so
// downstream consumers (InsertServerEvents, ApplyRemoteEvents) can't tell
// the two paths apart.
func GetPendingEventsPreserveSession(tx *sql.Tx, deviceID string) ([]Event, error) {
	rows, err := tx.Query(`
		SELECT rowid, id, session_id, action_type, entity_type, entity_id, new_data, previous_data, timestamp
		FROM action_log
		WHERE synced_at IS NULL AND undone = 0
		ORDER BY rowid ASC`)
	if err != nil {
		return nil, fmt.Errorf("query pending events: %w", err)
	}
	defer func() { _ = rows.Close() }()

	var events []Event
	for rows.Next() {
		var (
			rowid                                   int64
			id                                      sql.NullString
			rowSessionID                            sql.NullString
			actionType, entityType, entityID, tsStr string
			newDataStr, prevDataStr                 sql.NullString
		)
		if err := rows.Scan(&rowid, &id, &rowSessionID, &actionType, &entityType, &entityID, &newDataStr, &prevDataStr, &tsStr); err != nil {
			return nil, fmt.Errorf("scan action_log row: %w", err)
		}
		if !id.Valid || id.String == "" {
			slog.Warn("sync: skipping action_log with NULL/empty id", "rowid", rowid)
			continue
		}
		if !rowSessionID.Valid || rowSessionID.String == "" {
			// Defensive: action_log.session_id is NOT NULL per schema, so
			// this branch shouldn't fire; skip rather than emit an event
			// with empty session_id (InsertServerEvents would reject anyway).
			slog.Warn("sync: skipping action_log with empty session_id", "rowid", rowid)
			continue
		}

		clientTS, err := parseTimestamp(tsStr)
		if err != nil {
			return nil, fmt.Errorf("parse timestamp rowid=%d: %w", rowid, err)
		}

		canonicalType, ok := normalizeEntityType(entityType)
		if !ok {
			slog.Warn("sync: skipping unsupported entity type", "entity_type", entityType, "action_id", id.String)
			continue
		}

		newData := json.RawMessage("{}")
		if newDataStr.Valid && newDataStr.String != "" {
			newData = json.RawMessage(newDataStr.String)
		}
		prevData := json.RawMessage("{}")
		if prevDataStr.Valid && prevDataStr.String != "" {
			prevData = json.RawMessage(prevDataStr.String)
		}
		newData = scrubLocalOnlySyncPayload(canonicalType, newData)
		prevData = scrubLocalOnlySyncPayload(canonicalType, prevData)
		if actionType != "redact" {
			newData, _, err = redact.Enforce(tx, canonicalType, entityID, newData)
			if err != nil {
				return nil, err
			}
			prevData, _, err = redact.Enforce(tx, canonicalType, entityID, prevData)
			if err != nil {
				return nil, err
			}
		}

		payload := map[string]any{
			"schema_version": 1,
			"new_data":       newData,
			"previous_data":  prevData,
		}
		payloadBytes, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("marshal payload rowid=%d: %w", rowid, err)
		}

		events = append(events, Event{
			ClientActionID:  rowid,
			DeviceID:        deviceID,
			SessionID:       rowSessionID.String,
			ActionType:      mapActionType(actionType),
			EntityType:      canonicalType,
			EntityID:        entityID,
			Payload:         payloadBytes,
			ClientTimestamp: clientTS,
			ServerSeq:       0,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows iteration: %w", err)
	}
	return events, nil
}

// MarkEventsSynced updates action_log rows with their server-assigned sequence numbers.
func MarkEventsSynced(tx *sql.Tx, acks []Ack) error {
	for _, ack := range acks {
		_, err := tx.Exec(
			`UPDATE action_log SET synced_at = CURRENT_TIMESTAMP, server_seq = ? WHERE rowid = ?`,
			ack.ServerSeq, ack.ClientActionID,
		)
		if err != nil {
			return fmt.Errorf("mark synced rowid=%d: %w", ack.ClientActionID, err)
		}
	}
	return nil
}
