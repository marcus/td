# Redacting exposed credentials

Rotate the credential first. Removing a copy cannot revoke a credential that has already been read.

`td log`, `td handoff`, `td comment`, `td comments add`, and the work-session log/handoff commands scrub high-confidence credential shapes before storage, output, undo history, and sync. A warning on stderr reports the count; replacements look like `[REDACTED:github-token]`. `--allow-secrets` preserves intentional fixtures in the primary record. Diagnostic files are still scrubbed. Detection is heuristic: prose, short examples, and variable references are preserved, so a clean scan is not proof that no sensitive information exists.

## Recover an existing entry

Run these commands from the affected project. Use the log (`lg-`), handoff (`ho-`), comment (`cm-`), or issue (`td-`) ID returned by the scan.

```sh
td redact scan --json
td redact scan --since 24h --session ses_example --json
td redact lg-01234567 --reason 'credential rotated' --dry-run --json
td redact lg-01234567 --reason 'credential rotated' --manifest ./rotation.json --json
td sync
td redact status lg-01234567 --json
td redact scan --json
```

Scanning includes materialized text and action-log copies. `--all-projects` scans project directories beneath `--work-dir` (for example `td --work-dir ~/code redact scan --all-projects --json`); td has no global local-project registry. JSON findings identify their decoded JSON leaf path, with byte offsets relative to that leaf. A JSONB positive control must pass on every scan before results are returned.

Redaction replaces the whole selected field with `[redacted <date>: <reason>]`. Defaults: a log's message, a comment's text, all four handoff text lists, or an issue's description. `--field` selects one of those fields. The operation also clears previous/new action data, conflict copies, and skipped-event payloads for the entity. It appends a `redact` event; updated peers apply it without creating a conflict. A persistent field mask prevents old events, undo, and stale local issue writers from restoring that field. A redacted field remains masked for that entity; create a new entry for subsequent text.

`--dry-run` reports field names, lengths, and copy counts and writes no redaction, manifest, or sync event. No mode prints the removed text. Use a reason that describes the incident without including the credential. A missing target exits 2.

The optional manifest must use a new filename. It is created with mode 0600 and contains credential names/kinds, lengths, four-character prefixes, and short SHA-256 fingerprints, never full values. Dry runs do not create it. The local audit stores actor, time, entity, fields, and reason; it is not synced.

The local command also atomically replaces credential-bearing values in `.todos/command_usage.jsonl` and `agent_errors.jsonl`. If a malformed or unwritable sidecar blocks cleanup, the database transaction rolls back: repair that file and rerun. The command waits up to 30 seconds for live database readers/writers. Checkpoint and VACUUM preserve TRUNCATE journal mode. If compaction is blocked after the redaction commits, the error says so; rerun the redaction after the reader completes. No session needs to be killed.

## Purge server event history

A convergent event clears peer state, but the original server event remains until a host operator purges it. Upgrade clients and server to a version supporting `redact` events before recovery. First run local redaction and sync peers; then run the host-only admin command on the sync server. There is no HTTP history-purge endpoint.

```sh
td-sync admin redact-scan --project p_example --data-dir /srv/td/projects --json
td-sync admin redact --project p_example --entity lg-01234567 \
  --reason 'credential rotated' --data-dir /srv/td/projects --db /srv/td/server.db \
  --dry-run --json
td-sync admin redact --project p_example --entity lg-01234567 \
  --reason 'credential rotated' --data-dir /srv/td/projects --db /srv/td/server.db \
  --confirm --json
td-sync admin redact-scan --project p_example --data-dir /srv/td/projects --json
```

`--data-dir` defaults to `SYNC_PROJECT_DATA_DIR` (otherwise `./data/projects`); `--db` defaults to `SYNC_SERVER_DB_PATH` (otherwise `./data/server.db`). Server scanning accepts `--all-projects` instead of `--project`. JSONB payloads are rendered with `json()` and decoded before scanning; the positive control covers both a prefixed token and a quoted environment value.

Purge requires `--confirm` unless `--dry-run` is set; `--json` never implies consent. `--seq` limits history to one exact event; omit it to purge every revision of the entity. `--field` limits the replaced field. The command preserves sequence IDs, event counts, and envelope metadata and clears both previous/new snapshots of the selected fields. It rewrites live `project.db` and cached snapshots, records a host audit, then compacts each file. Event history and live materialized state commit together. Snapshots are cleaned separately, so errors after commit explicitly instruct a rerun. A process lock serializes purge with snapshot build, publication, and serving; the server can stay running.

The JSON report lists recorded peers whose `sync_cursors` have reached the first affected event, refreshed after purge. Local td cannot know those cursors and reports exposure as unknown. Every exposed peer needs to pull the convergent event. A peer that is offline still holds its old copy until it syncs. Backups, exported files, external transcripts, and copies outside td's managed database/cache/diagnostic paths require separate cleanup.
