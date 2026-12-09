# Thin VCS and sync seams

Status: accepted for Proposal 4 (GitHub #56).

## Decision

`internal/vcs.Provider` covers only td's current checkout, history, diff,
status, and root queries. `Detect(dir)` selects built-in jj, Git, or none;
`Current()` is the current-directory convenience. There is no registry,
configuration format, dynamic loading, or provider lifecycle.

A `.jj` workspace takes precedence over a colocated `.git`. A nested Git
checkout remains its own repository. If the jj executable is absent, detection
falls back to Git when available, otherwise none. Command errors in an available
provider remain errors rather than silently returning zero counts.

Git retains the existing commands, diff parsing, summary cancellation budget,
and main-worktree root rules. `internal/git` remains a Git-only compatibility
facade. Workdir keeps td marker and association precedence above repository
root discovery. Database paths, schemas, and SQLite TRUNCATE mode are unchanged.

jj uses the CLI and records both the current commit and stable change ID.
Its session branch is a local bookmark when present, otherwise the change ID.
Dirty means a nonempty working-copy commit relative to its parents; jj tracks
new files automatically, so these count as modified rather than Git-untracked.
History and diffs compare the captured commit to `@`, including the working-copy
commit. Line counts come from the Git-format patch rather than scaled histogram
bars. Additional jj workspaces resolve their shared repository's primary root.
The supported CLI baseline is jj 0.48.0, exercised with real standalone and
colocated repositories. Paths containing tabs or newlines are not supported by
the jj status/stat record parser. Git retains its existing porcelain limitations.

Outside VCS, none returns a clean state, branch `default`, empty commit identity,
zero history/diff counts, the supplied directory as root, and no dirty paths.

`internal/sync.Backend` is the four-method event transport boundary: push, pull,
snapshot, and status. The existing `syncclient.Client` satisfies it directly;
manual sync, serve push/pull, and shared pull consume the interface. Wire types,
authentication, cursors, conflict rules, and error identities are unchanged.
HTTP-specific push retry code retains its concrete client because it adjusts
HTTP timeouts. Streaming and project/account administration are separate concerns.
This is an extraction of the existing protocol, not a universal issue-tracker API.

## External mirror ownership remains open

Before adding GitHub Issues or Linear, decide:

- Which system owns titles, bodies, status, assignments, comments, and deletion?
  Are mirrors read-only exports or permitted to send edits back?
- Where do stable remote IDs and project mappings live, and who owns credentials
  and project selection across devices?
- How are conflicting edits, replay, feedback loops, and remote deletions handled?
- Which td-only concepts (sessions, review provenance, handoffs, dependencies)
  stay local, and how are unsupported remote states represented?
- Does mirroring run on the CLI, a service, or both, and which actor owns retries,
  rate limits, webhook delivery, and audit attribution?

No external mirror is enabled by these seams. Those ownership decisions should
precede a narrow adapter rather than broadening the event protocol speculatively.
