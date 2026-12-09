package serve

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/marcus/td/internal/models"
	"github.com/marcus/td/internal/query"
)

// This file parses and strictly validates the query string of the issue read
// endpoints. An unknown parameter name or an invalid value on a known one is a
// 400 validation_error: a filter is never silently dropped, so a typo or bad
// value cannot widen the result set (GitHub #203).

// listIssuesParams is the validated form of GET /v1/issues query parameters.
type listIssuesParams struct {
	Limit      int
	Offset     int
	Statuses   []models.Status
	Types      []models.Type
	Priorities []models.Priority
	Labels     []string
	EpicID     string
	Search     string
	SearchMode string // "", auto, text, tdq
	// IncludeClosed is nil when the parameter was not given.
	IncludeClosed *bool
	SortCol       string
	SortDesc      bool
	// TDQ is the ?q= expression, evaluated server-side. Validation has
	// already parsed it when it is non-empty.
	TDQ string
}

// listIssuesSortColumns maps API sort names to DB column names.
var listIssuesSortColumns = map[string]string{
	"priority": "priority",
	"created":  "created_at",
	"updated":  "updated_at",
	"id":       "id",
	"title":    "title",
	"status":   "status",
	"type":     "type",
	"points":   "points",
}

// listIssuesParamNames is every query parameter GET /v1/issues understands.
var listIssuesParamNames = map[string]bool{
	"status": true, "type": true, "priority": true,
	"labels": true, "label": true,
	"epic": true, "epic_id": true,
	"search": true, "search_mode": true, "q": true,
	"include_closed": true,
	"sort":           true, "order": true,
	"limit": true, "offset": true,
}

// listIssuesRepeatable are the parameters that may be given more than once
// (and accept comma-separated values). Every other parameter must appear at
// most once, so `limit=10&limit=abc` cannot pass validation on its first value.
var listIssuesRepeatable = map[string]bool{
	"status": true, "type": true, "priority": true, "labels": true, "label": true,
}

// getIssueWithValues are the accepted tokens of GET /v1/issues/{id}?with=.
var getIssueWithValues = map[string]bool{
	"reviews":  true,
	"handoffs": true,
}

// parseListIssuesParams validates GET /v1/issues query parameters. It returns
// field errors for unknown names and invalid values; the caller answers 400.
func parseListIssuesParams(q url.Values) (listIssuesParams, []FieldError) {
	p := listIssuesParams{Limit: 200}
	errs := unknownParamErrors(q, listIssuesParamNames)

	for name, values := range q {
		if listIssuesParamNames[name] && !listIssuesRepeatable[name] && len(values) > 1 {
			errs = append(errs, FieldError{
				Field:   name,
				Rule:    "single",
				Value:   values,
				Message: fmt.Sprintf("parameter %q may be given only once", name),
			})
		}
	}

	if v, ok := singleParam(q, "limit"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			errs = append(errs, FieldError{Field: "limit", Rule: "integer", Value: v, Expected: "1-1000",
				Message: fmt.Sprintf("limit must be an integer, got %q", v)})
		} else {
			p.Limit = n
		}
	}
	if v, ok := singleParam(q, "offset"); ok {
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			errs = append(errs, FieldError{Field: "offset", Rule: "integer", Value: v, Expected: ">= 0",
				Message: fmt.Sprintf("offset must be an integer, got %q", v)})
		} else {
			p.Offset = n
		}
	}
	// Range checks only for values that parsed, so one bad value reports once.
	errs = append(errs, ValidatePagination(p.Limit, p.Offset)...)

	for _, part := range splitParamValues(q["status"]) {
		st := models.NormalizeStatus(part)
		if !models.IsValidStatus(st) {
			errs = append(errs, FieldError{Field: "status", Rule: "enum", Value: part,
				Expected: "open|in_progress|blocked|in_review|closed",
				Message:  fmt.Sprintf("invalid status %q", part)})
			continue
		}
		p.Statuses = append(p.Statuses, st)
	}
	for _, part := range splitParamValues(q["type"]) {
		t := models.NormalizeType(part)
		if !models.IsValidType(t) {
			errs = append(errs, FieldError{Field: "type", Rule: "enum", Value: part,
				Expected: "bug|feature|task|epic|chore",
				Message:  fmt.Sprintf("invalid type %q", part)})
			continue
		}
		p.Types = append(p.Types, t)
	}
	for _, part := range splitParamValues(q["priority"]) {
		pr := models.NormalizePriority(part)
		if !models.IsValidPriority(pr) {
			errs = append(errs, FieldError{Field: "priority", Rule: "enum", Value: part,
				Expected: "P0|P1|P2|P3|P4",
				Message:  fmt.Sprintf("invalid priority %q", part)})
			continue
		}
		p.Priorities = append(p.Priorities, pr)
	}

	p.Labels = splitParamValues(q["labels"])
	if len(p.Labels) == 0 {
		p.Labels = splitParamValues(q["label"])
	}
	p.EpicID = strings.TrimSpace(q.Get("epic"))
	if p.EpicID == "" {
		p.EpicID = strings.TrimSpace(q.Get("epic_id"))
	}
	p.Search = q.Get("search")
	p.TDQ = strings.TrimSpace(q.Get("q"))

	if v, ok := singleParam(q, "search_mode"); ok {
		switch v {
		case "", "auto", "text", "tdq":
			p.SearchMode = v
		default:
			errs = append(errs, FieldError{Field: "search_mode", Rule: "enum", Value: v,
				Expected: "auto|text|tdq", Message: fmt.Sprintf("invalid search_mode %q", v)})
		}
	}
	if v, ok := singleParam(q, "include_closed"); ok && v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, FieldError{Field: "include_closed", Rule: "boolean", Value: v,
				Expected: "true|false", Message: fmt.Sprintf("include_closed must be true or false, got %q", v)})
		} else {
			p.IncludeClosed = &b
		}
	}

	sortBy, _ := singleParam(q, "sort")
	if sortBy != "" {
		if _, ok := listIssuesSortColumns[sortBy]; !ok {
			errs = append(errs, FieldError{Field: "sort", Rule: "enum", Value: sortBy,
				Expected: "priority|created|updated|id|title|status|type|points",
				Message:  fmt.Sprintf("invalid sort %q", sortBy)})
			sortBy = ""
		}
	}
	order, _ := singleParam(q, "order")
	if order != "" && order != "asc" && order != "desc" {
		errs = append(errs, FieldError{Field: "order", Rule: "enum", Value: order,
			Expected: "asc|desc", Message: fmt.Sprintf("invalid order %q", order)})
		order = ""
	}
	p.SortCol, p.SortDesc = resolveSortOptions(sortBy, order)

	if p.TDQ != "" && p.Search != "" {
		errs = append(errs, FieldError{Field: "q", Rule: "conflict",
			Message: "q and search cannot be combined; put the text match in the TDQ expression"})
	}
	if p.TDQ != "" {
		if fe := validateTDQParam(p.TDQ); fe != nil {
			errs = append(errs, *fe)
		}
	}

	return p, errs
}

// validateTDQParam parses and validates a ?q= TDQ expression, returning a
// field error that carries TDQ's own parse or validation message.
func validateTDQParam(expr string) *FieldError {
	parsed, err := query.Parse(expr)
	if err != nil {
		return &FieldError{Field: "q", Rule: "tdq", Value: expr, Message: err.Error()}
	}
	if verrs := parsed.Validate(); len(verrs) > 0 {
		return &FieldError{Field: "q", Rule: "tdq", Value: expr, Message: verrs[0].Error()}
	}
	return nil
}

// parseGetIssueParams validates GET /v1/issues/{id} query parameters and
// returns the set of requested ?with= includes.
func parseGetIssueParams(q url.Values) (map[string]bool, []FieldError) {
	errs := unknownParamErrors(q, map[string]bool{"with": true})
	with := map[string]bool{}
	for _, token := range splitParamValues(q["with"]) {
		if !getIssueWithValues[token] {
			errs = append(errs, FieldError{Field: "with", Rule: "enum", Value: token,
				Expected: "reviews|handoffs", Message: fmt.Sprintf("invalid with value %q", token)})
			continue
		}
		with[token] = true
	}
	return with, errs
}

// unknownParamErrors reports every query parameter name not in known, in a
// stable order.
func unknownParamErrors(q url.Values, known map[string]bool) []FieldError {
	var names []string
	for name := range q {
		if !known[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	errs := make([]FieldError, 0, len(names))
	for _, name := range names {
		errs = append(errs, FieldError{Field: name, Rule: "unknown_parameter",
			Message: fmt.Sprintf("unknown query parameter %q", name)})
	}
	return errs
}

// singleParam returns the first value of name and whether it was present.
func singleParam(q url.Values, name string) (string, bool) {
	values, ok := q[name]
	if !ok || len(values) == 0 {
		return "", false
	}
	return values[0], true
}

// splitParamValues flattens repeated and comma-separated values, trimming
// whitespace and dropping empty tokens (an empty value means "no filter").
func splitParamValues(values []string) []string {
	var out []string
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

// writeQueryValidation writes a 400 validation_error whose message names the
// problems directly, so a client can show it without digging into details.
func writeQueryValidation(w http.ResponseWriter, fields []FieldError) {
	msgs := make([]string, 0, len(fields))
	for _, f := range fields {
		msgs = append(msgs, f.Message)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	if err := json.NewEncoder(w).Encode(Envelope{
		OK: false,
		Error: &ErrorPayload{
			Code:    ErrValidation,
			Message: strings.Join(msgs, "; "),
			Details: ValidationDetails{Fields: fields},
		},
	}); err != nil {
		slog.Error("write query validation response", "err", err)
	}
}
