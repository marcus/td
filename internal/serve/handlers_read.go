package serve

import (
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/internal/query"
	"github.com/marcus/td/internal/session"
	"github.com/marcus/td/pkg/monitor"
)

// This file contains the read-side HTTP handlers (GET endpoints). Each handler
// is exported as a pure function that takes a HandlerContext, so the same code
// can be mounted from td-serve (`*Server`) and from td-sync (per-project
// HandlerContext built per request). The `(s *Server) handleXxx` methods are
// thin wrappers retained so the route registrations and any external callers
// continue to work unchanged.

// ============================================================================
// GET /health
// ============================================================================

// HandleHealth returns server status, the active session id, and the current
// change_token. Pure-function form of (s *Server).handleHealth.
func HandleHealth(ctx HandlerContext, w http.ResponseWriter, r *http.Request) {
	changeToken, _ := ctx.DB.GetChangeToken()

	WriteSuccess(w, map[string]interface{}{
		"status":       "ok",
		"session_id":   ctx.SessionID,
		"change_token": changeToken,
	}, http.StatusOK)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	HandleHealth(s.handlerContext(), w, r)
}

// ============================================================================
// GET /v1/monitor
// ============================================================================

// HandleMonitor returns the consolidated monitor view (boards, focus, recent
// activity). Pure-function form of (s *Server).handleMonitor.
func HandleMonitor(ctx HandlerContext, w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	includeClosed := q.Get("include_closed") == "true"
	sortMode := monitor.SortModeFromString(q.Get("sort"))
	search := q.Get("search")
	searchMode := q.Get("search_mode") // auto, text, tdq

	// For search_mode=tdq, validate the query first
	if searchMode == "tdq" && search != "" {
		_, err := query.Parse(search)
		if err != nil {
			WriteError(w, ErrValidation, "invalid TDQ query: "+err.Error(), http.StatusBadRequest)
			return
		}
	}

	msg := monitor.FetchDataWithSearchMode(ctx.DB, ctx.SessionID, time.Now().Add(-24*time.Hour), search, searchMode, includeClosed, sortMode)
	applyScopedFocus(ctx, &msg)
	dto := MonitorDataToDTO(&msg)

	changeToken, _ := ctx.DB.GetChangeToken()

	WriteSuccess(w, map[string]interface{}{
		"monitor":      dto,
		"session_id":   ctx.SessionID,
		"change_token": changeToken,
	}, http.StatusOK)
}

func (s *Server) handleMonitor(w http.ResponseWriter, r *http.Request) {
	HandleMonitor(s.handlerContext(), w, r)
}

func applyScopedFocus(ctx HandlerContext, msg *monitor.RefreshDataMsg) {
	if ctx.BaseDir == "" {
		return
	}
	focusedID, err := ctx.DB.GetFocus(sessionStateScopeFor(ctx))
	if err != nil || focusedID == "" {
		msg.FocusedIssue = nil
		return
	}
	issue, err := ctx.DB.GetIssue(focusedID)
	if err != nil {
		msg.FocusedIssue = nil
		return
	}
	msg.FocusedIssue = issue
}

// ============================================================================
// GET /v1/issues
// ============================================================================

// HandleListIssues returns a paginated list of issues with optional filtering
// (status, type, priority, labels, epic, search). Pure-function form of
// (s *Server).handleListIssues.
func HandleListIssues(ctx HandlerContext, w http.ResponseWriter, r *http.Request) {
	p, errs := parseListIssuesParams(r.URL.Query())
	if len(errs) > 0 {
		writeQueryValidation(w, errs)
		return
	}

	priorities := make([]string, 0, len(p.Priorities))
	for _, pr := range p.Priorities {
		priorities = append(priorities, string(pr))
	}

	// ?q=<tdq>: the expression decides the result set, like `td query`, so the
	// default open-only filter does not apply. Explicit status/type/priority/
	// label/epic params and include_closed=false narrow it further.
	if p.TDQ != "" {
		issues, err := query.Execute(ctx.DB, p.TDQ, ctx.SessionID, query.ExecuteOptions{
			SortBy:   p.SortCol,
			SortDesc: p.SortDesc,
		})
		if err != nil {
			WriteError(w, ErrInternal, "failed to run TDQ query: "+err.Error(), http.StatusInternalServerError)
			return
		}
		statuses := p.Statuses
		if len(statuses) == 0 && p.IncludeClosed != nil && !*p.IncludeClosed {
			statuses = boardOpenStatuses
		}
		writeNarrowedIssueList(ctx, w, filterByStatuses(issues, statuses), p, priorities)
		return
	}

	statuses := p.Statuses
	// If not include_closed and no explicit status filter, exclude closed
	if (p.IncludeClosed == nil || !*p.IncludeClosed) && len(statuses) == 0 {
		statuses = boardOpenStatuses
	}

	// Build priority filter string (single value for ListIssuesOptions)
	priorityFilter := ""
	if len(priorities) == 1 {
		priorityFilter = priorities[0]
	}

	// Handle TDQ search
	search, searchMode := p.Search, p.SearchMode
	if search != "" && (searchMode == "tdq" || searchMode == "auto" || searchMode == "") {
		issues, err := tryTDQSearch(ctx, search, searchMode, statuses)
		if err == nil {
			writeNarrowedIssueList(ctx, w, issues, p, priorities)
			return
		}
		// TDQ failed
		if searchMode == "tdq" {
			// Explicit TDQ mode - return error
			WriteError(w, ErrValidation, "invalid TDQ query: "+err.Error(), http.StatusBadRequest)
			return
		}
		// Auto mode - fall through to text search
	}

	// Text search or no search
	opts := db.ListIssuesOptions{
		Status:   statuses,
		Type:     p.Types,
		Priority: priorityFilter,
		Labels:   p.Labels,
		EpicID:   p.EpicID,
		Search:   search,
		SortBy:   p.SortCol,
		SortDesc: p.SortDesc,
	}

	// Get all matching issues (we need total count)
	allIssues, err := ctx.DB.ListIssues(opts)
	if err != nil {
		WriteError(w, ErrInternal, "failed to list issues: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Apply multi-priority filter if more than one priority specified
	if len(priorities) > 1 {
		allIssues = filterByPriorities(allIssues, priorities)
	}

	writeIssueListPage(ctx, w, allIssues, p.Limit, p.Offset)
}

// writeNarrowedIssueList applies the type, priority, label and epic filters to
// TDQ-evaluated issues, then writes the paginated list response.
func writeNarrowedIssueList(ctx HandlerContext, w http.ResponseWriter, issues []models.Issue, p listIssuesParams, priorities []string) {
	filtered := filterIssues(issues, p.Types, priorities)
	filtered = filterByLabels(filtered, p.Labels)
	if p.EpicID != "" {
		epicIssues, err := ctx.DB.ListIssues(db.ListIssuesOptions{EpicID: p.EpicID})
		if err != nil {
			WriteError(w, ErrInternal, "failed to list epic issues: "+err.Error(), http.StatusInternalServerError)
			return
		}
		allowed := make(map[string]bool, len(epicIssues))
		for _, issue := range epicIssues {
			allowed[issue.ID] = true
		}
		filtered = filterByIssueIDs(filtered, allowed)
	}
	writeIssueListPage(ctx, w, filtered, p.Limit, p.Offset)
}

// writeIssueListPage writes one page of the canonical /v1/issues response.
func writeIssueListPage(ctx HandlerContext, w http.ResponseWriter, issues []models.Issue, limit, offset int) {
	total := len(issues)
	paged := applyPagination(issues, offset, limit)
	WriteSuccess(w, map[string]interface{}{
		"issues":   listIssuesToDTOs(ctx, paged),
		"total":    total,
		"limit":    limit,
		"offset":   offset,
		"has_more": offset+limit < total,
	}, http.StatusOK)
}

func (s *Server) handleListIssues(w http.ResponseWriter, r *http.Request) {
	HandleListIssues(s.handlerContext(), w, r)
}

// ============================================================================
// GET /v1/issues/{id}
// ============================================================================

// HandleGetIssue returns a single issue with its logs, comments, latest
// handoff, and dependency graph. Pure-function form of
// (s *Server).handleGetIssue.
func HandleGetIssue(ctx HandlerContext, w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		WriteError(w, ErrValidation, "issue ID is required", http.StatusBadRequest)
		return
	}
	with, errs := parseGetIssueParams(r.URL.Query())
	if len(errs) > 0 {
		writeQueryValidation(w, errs)
		return
	}

	issue, err := ctx.DB.GetIssue(id)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			WriteError(w, ErrNotFound, "issue not found: "+id, http.StatusNotFound)
		} else {
			WriteError(w, ErrInternal, "failed to get issue: "+err.Error(), http.StatusInternalServerError)
		}
		return
	}

	// Fetch logs
	logs, err := ctx.DB.GetLogs(issue.ID, 0)
	if err != nil {
		logs = nil
	}

	// Fetch comments
	comments, err := ctx.DB.GetComments(issue.ID)
	if err != nil {
		comments = nil
	}

	// Fetch latest handoff
	handoff, _ := ctx.DB.GetLatestHandoff(issue.ID)
	children, err := ctx.DB.ListIssues(db.ListIssuesOptions{ParentID: issue.ID})
	if err != nil {
		WriteError(w, ErrInternal, "failed to load child tasks", http.StatusInternalServerError)
		return
	}
	childDTOs := make([]IssueDTO, 0, len(children))
	for _, child := range children {
		childDTOs = append(childDTOs, IssueToDTO(&child))
	}

	// Fetch dependencies (outgoing: what this issue depends on)
	depIDs, _ := ctx.DB.GetDependencies(issue.ID)
	dependencies := make([]DependencyDTO, 0, len(depIDs))
	for _, depID := range depIDs {
		dependencies = append(dependencies, DependencyDTO{
			DepID:        db.DependencyID(issue.ID, depID, "depends_on"),
			IssueID:      issue.ID,
			DependsOnID:  depID,
			RelationType: "depends_on",
		})
	}

	// Fetch blocked_by (incoming: issues that depend on this one)
	blockedByIDs, _ := ctx.DB.GetBlockedBy(issue.ID)
	blockedBy := make([]DependencyDTO, 0, len(blockedByIDs))
	for _, blockerID := range blockedByIDs {
		blockedBy = append(blockedBy, DependencyDTO{
			DepID:        db.DependencyID(blockerID, issue.ID, "depends_on"),
			IssueID:      blockerID,
			DependsOnID:  issue.ID,
			RelationType: "depends_on",
		})
	}

	// Build response
	var handoffDTO *HandoffDTO
	if handoff != nil {
		h := HandoffToDTO(handoff)
		handoffDTO = &h
	}

	issueDTO := IssueToDTO(issue)
	// Always populate active_review on the single-issue read so clients can
	// immediately tell "reviewed, awaiting close" from "not yet reviewed".
	if summary := activeReviewSummary(ctx, issue.ID); summary != nil {
		issueDTO.ActiveReview = summary
	}
	// Expose the transitions this session can perform so clients render exactly
	// the allowed actions (rather than a status-based guess that can include
	// actions the endpoints would reject — e.g. close on a non-minor in_review
	// issue, or approve under a strict review policy).
	issueDTO.AvailableTransitions = availableTransitionsFor(ctx, issue)
	// Opt-in full review history via ?with=reviews.
	if with["reviews"] {
		if reviews, err := ctx.DB.ListIssueReviews(issue.ID); err == nil {
			dtos := make([]IssueReviewDTO, 0, len(reviews))
			for _, r := range reviews {
				dtos = append(dtos, IssueReviewToDTO(r))
			}
			issueDTO.Reviews = dtos
		}
	}

	data := map[string]interface{}{
		"issue":          issueDTO,
		"logs":           logsToDTOsNonNil(logs),
		"comments":       commentsToDTOsNonNil(comments),
		"latest_handoff": handoffDTO,
		"children":       childDTOs,
		"dependencies":   dependencies,
		"blocked_by":     blockedBy,
	}
	// Opt-in full handoff history via ?with=handoffs: every handoff, newest
	// first, in the same shape as latest_handoff.
	if with["handoffs"] {
		handoffs, err := ctx.DB.GetHandoffs(issue.ID)
		if err != nil {
			WriteError(w, ErrInternal, "failed to load handoffs: "+err.Error(), http.StatusInternalServerError)
			return
		}
		dtos := make([]HandoffDTO, 0, len(handoffs))
		for i := range handoffs {
			dtos = append(dtos, HandoffToDTO(&handoffs[i]))
		}
		data["handoffs"] = dtos
	}

	WriteSuccess(w, data, http.StatusOK)
}

func (s *Server) handleGetIssue(w http.ResponseWriter, r *http.Request) {
	HandleGetIssue(s.handlerContext(), w, r)
}

// ============================================================================
// GET /v1/sessions
// ============================================================================

// HandleListSessions returns the list of known sessions and the caller's
// current session id. Pure-function form of (s *Server).handleListSessions.
func HandleListSessions(ctx HandlerContext, w http.ResponseWriter, r *http.Request) {
	sessions, err := session.ListSessions(ctx.DB)
	if err != nil {
		WriteError(w, ErrInternal, "failed to list sessions: "+err.Error(), http.StatusInternalServerError)
		return
	}

	WriteSuccess(w, map[string]interface{}{
		"sessions":           SessionsToDTOs(sessions),
		"current_session_id": ctx.SessionID,
	}, http.StatusOK)
}

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	HandleListSessions(s.handlerContext(), w, r)
}

// ============================================================================
// GET /v1/stats
// ============================================================================

// HandleStats returns aggregate counts and progress metrics. Pure-function
// form of (s *Server).handleStats.
func HandleStats(ctx HandlerContext, w http.ResponseWriter, r *http.Request) {
	stats, err := ctx.DB.GetExtendedStats()
	if err != nil {
		WriteError(w, ErrInternal, "failed to get stats: "+err.Error(), http.StatusInternalServerError)
		return
	}

	WriteSuccess(w, StatsToDTO(stats), http.StatusOK)
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	HandleStats(s.handlerContext(), w, r)
}

// ============================================================================
// GET /v1/labels
// ============================================================================

// HandleListLabels returns the distinct label catalog for the project. Pure-
// function form of (s *Server).handleListLabels.
func HandleListLabels(ctx HandlerContext, w http.ResponseWriter, r *http.Request) {
	labels, err := ctx.DB.ListDistinctLabels()
	if err != nil {
		WriteError(w, ErrInternal, "failed to list labels: "+err.Error(), http.StatusInternalServerError)
		return
	}

	WriteSuccess(w, map[string]interface{}{
		"labels":           labels,
		"workflows":        []interface{}{},
		"default_workflow": "standard",
	}, http.StatusOK)
}

func (s *Server) handleListLabels(w http.ResponseWriter, r *http.Request) {
	HandleListLabels(s.handlerContext(), w, r)
}

// ============================================================================
// GET /v1/boards
// ============================================================================

// HandleListBoards returns all boards. Pure-function form of
// (s *Server).handleListBoards.
func HandleListBoards(ctx HandlerContext, w http.ResponseWriter, r *http.Request) {
	boards, err := ctx.DB.ListBoards()
	if err != nil {
		WriteError(w, ErrInternal, "failed to list boards: "+err.Error(), http.StatusInternalServerError)
		return
	}

	WriteSuccess(w, map[string]interface{}{
		"boards": boardsToDTOsNonNil(boards),
	}, http.StatusOK)
}

func (s *Server) handleListBoards(w http.ResponseWriter, r *http.Request) {
	HandleListBoards(s.handlerContext(), w, r)
}

// ============================================================================
// GET /v1/boards/{id}
// ============================================================================

// HandleGetBoard returns a board and its issue list (resolved either via the
// board's TDQ query or via stored positions). Pure-function form of
// (s *Server).handleGetBoard.
func HandleGetBoard(ctx HandlerContext, w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		WriteError(w, ErrValidation, "board ID is required", http.StatusBadRequest)
		return
	}

	board, err := ctx.DB.ResolveBoardRef(id)
	if err != nil {
		if strings.Contains(err.Error(), "not found") {
			WriteError(w, ErrNotFound, "board not found: "+id, http.StatusNotFound)
		} else {
			WriteError(w, ErrInternal, "failed to get board: "+err.Error(), http.StatusInternalServerError)
		}
		return
	}

	candidates, err := boardCandidates(ctx, board, r.URL.Query().Get("include_closed") == "true")
	if err != nil {
		WriteError(w, ErrInternal, "board query error: "+err.Error(), http.StatusInternalServerError)
		return
	}
	boardIssues, err := ctx.DB.ApplyBoardPositions(board.ID, candidates)
	if err != nil {
		WriteError(w, ErrInternal, "failed to apply board positions: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Compute unresolved-blocker summaries for all cards in O(1) extra queries.
	cardIDs := make([]string, 0, len(boardIssues))
	for _, biv := range boardIssues {
		cardIDs = append(cardIDs, biv.Issue.ID)
	}
	summaries := buildDependencySummaries(ctx, cardIDs)

	// Convert board issues to DTOs
	issueDTOs := make([]map[string]interface{}, 0, len(boardIssues))
	for _, biv := range boardIssues {
		// Board cards never render description/acceptance; slim them out to keep
		// the board payload small. The detail panel refetches the full issue.
		issueDTO := IssueToDTO(&biv.Issue).slimForBoard()
		if summary := summaries[biv.Issue.ID]; summary != nil {
			issueDTO.DependencySummary = summary
		}
		issueDTOs = append(issueDTOs, map[string]interface{}{
			"issue":        issueDTO,
			"board_id":     biv.BoardID,
			"position":     biv.Position,
			"has_position": biv.HasPosition,
			"category":     biv.Category,
		})
	}

	WriteSuccess(w, map[string]interface{}{
		"board":  BoardToDTO(board),
		"issues": issueDTOs,
	}, http.StatusOK)
}

func (s *Server) handleGetBoard(w http.ResponseWriter, r *http.Request) {
	HandleGetBoard(s.handlerContext(), w, r)
}

// ============================================================================
// Helpers
// ============================================================================

// listIssuesToDTOs converts paged list issues to DTOs and attaches
// available_transitions and the dependency_summary (unresolved blockers) on the
// list path. The summary adds O(1) queries; transitions consult review policy
// only for in_review issues.
func listIssuesToDTOs(ctx HandlerContext, issues []models.Issue) []IssueDTO {
	dtos := issuesToDTOsNonNil(issues)
	// The list view never renders description/acceptance; slim them out to keep
	// the list payload small. The detail panel refetches the full issue.
	for i := range dtos {
		dtos[i] = dtos[i].slimForBoard()
		// Same per-session transitions as the detail read, so a list row and
		// GET /v1/issues/{id} describe one issue identically.
		dtos[i].AvailableTransitions = availableTransitionsFor(ctx, &issues[i])
	}
	if len(issues) == 0 {
		return dtos
	}
	cardIDs := make([]string, 0, len(issues))
	for i := range issues {
		cardIDs = append(cardIDs, issues[i].ID)
	}
	summaries := buildDependencySummaries(ctx, cardIDs)
	if len(summaries) == 0 {
		return dtos
	}
	for i := range dtos {
		if summary := summaries[dtos[i].ID]; summary != nil {
			dtos[i].DependencySummary = summary
		}
	}
	return dtos
}

// buildDependencySummaries computes, for each given card issue ID, the compact
// summary of its UNRESOLVED blockers (issues it depends on whose status is not
// closed). The result is keyed by card issue ID; entries are present only for
// cards that have at least one unresolved blocker. Adds O(1) DB queries (one to
// fetch blocker edges, one to fetch blocker title+status), never O(n).
func buildDependencySummaries(ctx HandlerContext, cardIDs []string) map[string]*DependencySummaryDTO {
	out := make(map[string]*DependencySummaryDTO)
	if len(cardIDs) == 0 {
		return out
	}

	// One query: card -> []blockerID (depends_on direction).
	blockersByCard, err := ctx.DB.GetBlockersForIssues(cardIDs)
	if err != nil {
		// Degrade gracefully: cards lose their blocked dot rather than failing
		// the whole board/list response, but log so the failure is observable.
		slog.Warn("buildDependencySummaries: GetBlockersForIssues failed", "err", err)
		return out
	}
	if len(blockersByCard) == 0 {
		return out
	}

	// Collect the distinct blocker target IDs.
	targetSet := make(map[string]bool)
	for _, blockerIDs := range blockersByCard {
		for _, bID := range blockerIDs {
			targetSet[bID] = true
		}
	}
	if len(targetSet) == 0 {
		return out
	}
	targetIDs := make([]string, 0, len(targetSet))
	for id := range targetSet {
		targetIDs = append(targetIDs, id)
	}

	// One query: blockerID -> {title, status}.
	meta, err := ctx.DB.GetIssueTitlesAndStatuses(targetIDs)
	if err != nil {
		slog.Warn("buildDependencySummaries: GetIssueTitlesAndStatuses failed", "err", err)
		return out
	}

	for cardID, blockerIDs := range blockersByCard {
		refs := make([]BlockerRefDTO, 0, len(blockerIDs))
		for _, bID := range blockerIDs {
			info, ok := meta[bID]
			if !ok {
				continue // blocker missing/deleted — skip
			}
			if info.Status == models.StatusClosed {
				continue // resolved blocker — excluded
			}
			refs = append(refs, BlockerRefDTO{
				DepID:        db.DependencyID(cardID, bID, "depends_on"),
				IssueID:      bID,
				Title:        info.Title,
				Status:       string(info.Status),
				RelationType: "depends_on",
			})
		}
		if len(refs) > 0 {
			out[cardID] = &DependencySummaryDTO{Blockers: refs}
		}
	}

	return out
}

// resolveSortOptions converts sort/order query params to DB options.
func resolveSortOptions(sortBy, order string) (string, bool) {
	col := "priority" // default
	if mapped, ok := listIssuesSortColumns[sortBy]; ok {
		col = mapped
	}

	// Default direction depends on sort column
	desc := false
	switch col {
	case "created_at", "updated_at":
		desc = true // newest first by default
	}

	// Explicit order overrides default
	switch order {
	case "asc":
		desc = false
	case "desc":
		desc = true
	}

	return col, desc
}

// tryTDQSearch attempts a TDQ search and returns issues or an error. Reads
// from ctx.DB and uses ctx.SessionID for @me resolution.
func tryTDQSearch(ctx HandlerContext, search, searchMode string, statuses []models.Status) ([]models.Issue, error) {
	issues, err := query.Execute(ctx.DB, search, ctx.SessionID, query.ExecuteOptions{})
	if err != nil {
		return nil, err
	}

	return filterByStatuses(issues, statuses), nil
}

// filterByStatuses keeps issues whose status is in statuses; an empty list
// keeps everything.
func filterByStatuses(issues []models.Issue, statuses []models.Status) []models.Issue {
	if len(statuses) == 0 {
		return issues
	}
	var filtered []models.Issue
	for _, issue := range issues {
		if slices.Contains(statuses, issue.Status) {
			filtered = append(filtered, issue)
		}
	}
	return filtered
}

// filterIssues applies type and priority filters to a slice of issues.
func filterIssues(issues []models.Issue, types []models.Type, priorities []string) []models.Issue {
	if len(types) == 0 && len(priorities) == 0 {
		return issues
	}

	var typeSet map[models.Type]bool
	if len(types) > 0 {
		typeSet = make(map[models.Type]bool)
		for _, t := range types {
			typeSet[t] = true
		}
	}

	var prioSet map[string]bool
	if len(priorities) > 0 {
		prioSet = make(map[string]bool)
		for _, p := range priorities {
			prioSet[p] = true
		}
	}

	var result []models.Issue
	for _, issue := range issues {
		if typeSet != nil && !typeSet[issue.Type] {
			continue
		}
		if prioSet != nil && !prioSet[string(issue.Priority)] {
			continue
		}
		result = append(result, issue)
	}
	return result
}

// filterByLabels filters issues that contain all requested labels.
func filterByLabels(issues []models.Issue, labels []string) []models.Issue {
	if len(labels) == 0 {
		return issues
	}

	var result []models.Issue
	for _, issue := range issues {
		if issueHasAllLabels(issue.Labels, labels) {
			result = append(result, issue)
		}
	}
	return result
}

// filterByIssueIDs keeps only issues whose IDs appear in the allowed set.
func filterByIssueIDs(issues []models.Issue, allowed map[string]bool) []models.Issue {
	if len(allowed) == 0 {
		return []models.Issue{}
	}

	var result []models.Issue
	for _, issue := range issues {
		if allowed[issue.ID] {
			result = append(result, issue)
		}
	}
	return result
}

// issueHasAllLabels checks whether issueLabels contains every label in requiredLabels.
func issueHasAllLabels(issueLabels, requiredLabels []string) bool {
	if len(requiredLabels) == 0 {
		return true
	}

	labelSet := make(map[string]bool, len(issueLabels))
	for _, label := range issueLabels {
		labelSet[label] = true
	}
	for _, required := range requiredLabels {
		if !labelSet[required] {
			return false
		}
	}
	return true
}

// filterByPriorities filters issues by multiple priority values.
func filterByPriorities(issues []models.Issue, priorities []string) []models.Issue {
	prioSet := make(map[string]bool)
	for _, p := range priorities {
		prioSet[p] = true
	}

	var result []models.Issue
	for _, issue := range issues {
		if prioSet[string(issue.Priority)] {
			result = append(result, issue)
		}
	}
	return result
}

// applyPagination applies offset and limit to a slice of issues.
func applyPagination(issues []models.Issue, offset, limit int) []models.Issue {
	if offset >= len(issues) {
		return nil
	}
	end := offset + limit
	if end > len(issues) {
		end = len(issues)
	}
	return issues[offset:end]
}

// logsToDTOsNonNil converts logs to DTOs, returning empty slice instead of nil.
func logsToDTOsNonNil(logs []models.Log) []LogDTO {
	if len(logs) == 0 {
		return []LogDTO{}
	}
	return LogsToDTOs(logs)
}

// commentsToDTOsNonNil converts comments to DTOs, returning empty slice instead of nil.
func commentsToDTOsNonNil(comments []models.Comment) []CommentDTO {
	if len(comments) == 0 {
		return []CommentDTO{}
	}
	return CommentsToDTOs(comments)
}

// boardsToDTOsNonNil converts boards to DTOs, returning empty slice instead of nil.
func boardsToDTOsNonNil(boards []models.Board) []BoardDTO {
	if len(boards) == 0 {
		return []BoardDTO{}
	}
	return BoardsToDTOs(boards)
}

// boardOpenStatuses are the statuses a board shows unless closed tasks are included.
var boardOpenStatuses = []models.Status{
	models.StatusOpen,
	models.StatusInProgress,
	models.StatusBlocked,
	models.StatusInReview,
}

// boardCandidates returns a board's tasks in query order, before explicit
// positions are applied. Board reads and moves share it so a move sees the
// same list the client displayed. IDs in keep are included even when their
// status is filtered out.
func boardCandidates(ctx HandlerContext, board *models.Board, includeClosed bool, keep ...string) ([]models.Issue, error) {
	var statuses []models.Status
	if !includeClosed {
		statuses = boardOpenStatuses
	}
	if board.Query == "" {
		// Same listing as db.GetBoardIssues, so the API, CLI, and monitor
		// order equal-priority tasks the same way.
		issues, err := ctx.DB.ListIssues(db.ListIssuesOptions{Status: statuses, SortBy: "priority"})
		if err != nil {
			return nil, err
		}
		for _, id := range keep {
			if id == "" || slices.ContainsFunc(issues, func(i models.Issue) bool { return i.ID == id }) {
				continue
			}
			if issue, err := ctx.DB.GetIssue(id); err == nil && issue.DeletedAt == nil {
				issues = append(issues, *issue)
			}
		}
		return issues, nil
	}
	// Pass an empty session ID to neutralize @me clauses.
	issues, err := query.Execute(ctx.DB, board.Query, "", query.ExecuteOptions{})
	if err != nil || includeClosed {
		return issues, err
	}
	filtered := issues[:0]
	for _, issue := range issues {
		if slices.Contains(statuses, issue.Status) || slices.Contains(keep, issue.ID) {
			filtered = append(filtered, issue)
		}
	}
	return filtered, nil
}
