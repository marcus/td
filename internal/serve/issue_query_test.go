package serve

import (
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/marcus/td/internal/models"
)

// GitHub #203: an unknown name or invalid value answers 400 rather than being
// dropped, so a bad filter can never widen the result set.
func TestIntegration_ListIssues_StrictParams(t *testing.T) {
	baseURL, _, cleanup := setupIntegrationServer(t)
	defer cleanup()
	iCreateIssue(t, baseURL, "Strict params fixture")

	bad := []struct {
		query string
		field string
	}{
		{"staus=open", "staus"},
		{"nonsense=1", "nonsense"},
		{"status=bogus", "status"},
		{"status=open,bogus", "status"},
		{"priority=P9", "priority"},
		{"type=bogus", "type"},
		{"limit=abc", "limit"},
		{"limit=10&limit=abc", "limit"},
		{"offset=-1", "offset"},
		{"offset=x", "offset"},
		{"sort=bogus", "sort"},
		{"order=sideways", "order"},
		{"include_closed=maybe", "include_closed"},
		{"search_mode=fuzzy", "search_mode"},
	}
	for _, tc := range bad {
		t.Run(tc.query, func(t *testing.T) {
			resp := iDoJSON(t, "GET", baseURL+"/v1/issues?"+tc.query, nil)
			ok, _, errP := iParseEnvelope(t, resp)
			if ok || resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("ok=%v status=%d, want 400", ok, resp.StatusCode)
			}
			if errP["code"] != ErrValidation {
				t.Fatalf("code = %v, want %s", errP["code"], ErrValidation)
			}
			if !hasFieldError(errP, tc.field) {
				t.Fatalf("details missing field %q: %v", tc.field, errP["details"])
			}
		})
	}

	good := []string{
		"status=open", "status=in-progress,review", "status=",
		"priority=1", "priority=P1,P2", "type=story",
		"include_closed=true", "sort=created&order=asc", "search_mode=text&search=x",
		"limit=5&offset=0", "labels=a,b", "epic=td-none",
	}
	for _, q := range good {
		t.Run("ok:"+q, func(t *testing.T) {
			resp := iDoJSON(t, "GET", baseURL+"/v1/issues?"+q, nil)
			ok, _, errP := iParseEnvelope(t, resp)
			if !ok || resp.StatusCode != http.StatusOK {
				t.Fatalf("status=%d error=%v, want 200", resp.StatusCode, errP)
			}
		})
	}
}

// Priority aliases filter the same as canonical values.
func TestIntegration_ListIssues_PriorityAlias(t *testing.T) {
	baseURL, _, cleanup := setupIntegrationServer(t)
	defer cleanup()
	id := iCreateIssueWithFields(t, baseURL, map[string]interface{}{"title": "Priority alias issue one", "priority": "P1"})
	iCreateIssueWithFields(t, baseURL, map[string]interface{}{"title": "Priority alias issue three", "priority": "P3"})

	if ids := listIDs(t, baseURL+"/v1/issues?priority=1"); !reflect.DeepEqual(ids, []string{id}) {
		t.Fatalf("priority=1 ids = %v, want [%s]", ids, id)
	}
}

// GitHub #202: ?q=<tdq> runs TDQ server-side and returns the canonical
// /v1/issues shape.
func TestIntegration_ListIssues_TDQ(t *testing.T) {
	baseURL, database, cleanup := setupIntegrationServer(t)
	defer cleanup()

	bugP1 := iCreateIssueWithFields(t, baseURL, map[string]interface{}{"title": "TDQ fixture bug P1", "type": "bug", "priority": "P1"})
	iCreateIssueWithFields(t, baseURL, map[string]interface{}{"title": "TDQ fixture bug P3", "type": "bug", "priority": "P3"})
	iCreateIssueWithFields(t, baseURL, map[string]interface{}{"title": "TDQ fixture feature P1", "type": "feature", "priority": "P1"})
	closedBug := iCreateIssueWithFields(t, baseURL, map[string]interface{}{"title": "TDQ fixture closed bug P0", "type": "bug", "priority": "P0"})
	closed, err := database.GetIssue(closedBug)
	if err != nil {
		t.Fatal(err)
	}
	closed.Status = models.StatusClosed
	if err := database.UpdateIssue(closed); err != nil {
		t.Fatal(err)
	}

	q := url.QueryEscape("type = bug AND priority <= P1")

	// Like `td query`, the expression decides: closed matches are included.
	ids := listIDs(t, baseURL+"/v1/issues?sort=id&q="+q)
	if !sameSet(ids, []string{bugP1, closedBug}) {
		t.Fatalf("q ids = %v, want %s and %s", ids, bugP1, closedBug)
	}
	// Explicit params narrow the TDQ result.
	if ids := listIDs(t, baseURL+"/v1/issues?include_closed=false&q="+q); !reflect.DeepEqual(ids, []string{bugP1}) {
		t.Fatalf("include_closed=false ids = %v, want [%s]", ids, bugP1)
	}
	if ids := listIDs(t, baseURL+"/v1/issues?status=closed&q="+q); !reflect.DeepEqual(ids, []string{closedBug}) {
		t.Fatalf("status=closed ids = %v, want [%s]", ids, closedBug)
	}

	// Same issue object as the plain list, including available_transitions.
	tdqIssue := listIssueByID(t, baseURL+"/v1/issues?q="+q, bugP1)
	listIssue := listIssueByID(t, baseURL+"/v1/issues", bugP1)
	if !reflect.DeepEqual(tdqIssue, listIssue) {
		t.Fatalf("q issue differs from list issue:\n q:    %v\n list: %v", tdqIssue, listIssue)
	}
	if tr, _ := tdqIssue["available_transitions"].([]interface{}); len(tr) == 0 {
		t.Fatalf("available_transitions missing: %v", tdqIssue)
	}
	if v, present := tdqIssue["parent_id"]; !present || v != nil {
		t.Fatalf("parent_id should be present and null, got %v (present=%v)", v, present)
	}
	// And the same transitions the detail read reports.
	resp := iDoJSON(t, "GET", baseURL+"/v1/issues/"+bugP1, nil)
	_, data, _ := iParseEnvelope(t, resp)
	detail, _ := data["issue"].(map[string]interface{})
	if !reflect.DeepEqual(detail["available_transitions"], tdqIssue["available_transitions"]) {
		t.Fatalf("transitions: detail %v, list %v", detail["available_transitions"], tdqIssue["available_transitions"])
	}

	// Malformed TDQ: 400 carrying TDQ's own parse error.
	resp = iDoJSON(t, "GET", baseURL+"/v1/issues?q="+url.QueryEscape("type = "), nil)
	ok, _, errP := iParseEnvelope(t, resp)
	if ok || resp.StatusCode != http.StatusBadRequest || errP["code"] != ErrValidation {
		t.Fatalf("malformed q: ok=%v status=%d err=%v", ok, resp.StatusCode, errP)
	}
	if msg, _ := errP["message"].(string); !strings.HasPrefix(msg, "parse error at line 1, column ") {
		t.Fatalf("message = %q, want TDQ parse error", msg)
	}

	// q and search together is ambiguous.
	resp = iDoJSON(t, "GET", baseURL+"/v1/issues?search=x&q="+q, nil)
	if ok, _, _ := iParseEnvelope(t, resp); ok || resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("q+search: ok=%v status=%d, want 400", ok, resp.StatusCode)
	}
}

// GitHub #222: ?with=handoffs lists every handoff, newest first, in the
// latest_handoff shape.
func TestIntegration_GetIssue_WithHandoffs(t *testing.T) {
	baseURL, database, cleanup := setupIntegrationServer(t)
	defer cleanup()
	id := iCreateIssue(t, baseURL, "Handoff history issue")

	for _, done := range []string{"First pass", "Second pass"} {
		if err := database.AddHandoff(&models.Handoff{IssueID: id, SessionID: "ses_x", Done: []string{done}}); err != nil {
			t.Fatal(err)
		}
	}

	resp := iDoJSON(t, "GET", baseURL+"/v1/issues/"+id, nil)
	_, data, _ := iParseEnvelope(t, resp)
	if _, present := data["handoffs"]; present {
		t.Fatal("handoffs must be opt-in")
	}

	for _, with := range []string{"handoffs", "reviews,handoffs", "reviews,%20handoffs"} {
		resp := iDoJSON(t, "GET", baseURL+"/v1/issues/"+id+"?with="+with, nil)
		ok, data, errP := iParseEnvelope(t, resp)
		if !ok {
			t.Fatalf("with=%s: %v", with, errP)
		}
		handoffs, _ := data["handoffs"].([]interface{})
		if len(handoffs) != 2 {
			t.Fatalf("with=%s: %d handoffs, want 2", with, len(handoffs))
		}
		first, _ := handoffs[0].(map[string]interface{})
		second, _ := handoffs[1].(map[string]interface{})
		if !reflect.DeepEqual(first, data["latest_handoff"]) {
			t.Fatalf("handoffs[0] %v != latest_handoff %v", first, data["latest_handoff"])
		}
		if d, _ := second["done"].([]interface{}); len(d) != 1 || d[0] != "First pass" {
			t.Fatalf("handoffs[1].done = %v, want [First pass]", second["done"])
		}
	}

	// An issue with no handoffs gets an empty list, not null.
	other := iCreateIssue(t, baseURL, "No handoffs here")
	resp = iDoJSON(t, "GET", baseURL+"/v1/issues/"+other+"?with=handoffs", nil)
	_, data, _ = iParseEnvelope(t, resp)
	if h, ok := data["handoffs"].([]interface{}); !ok || len(h) != 0 {
		t.Fatalf("handoffs = %#v, want []", data["handoffs"])
	}

	for _, q := range []string{"with=handoffs,bogus", "with=handof", "include_closed=true"} {
		resp := iDoJSON(t, "GET", baseURL+"/v1/issues/"+id+"?"+q, nil)
		ok, _, errP := iParseEnvelope(t, resp)
		if ok || resp.StatusCode != http.StatusBadRequest || errP["code"] != ErrValidation {
			t.Fatalf("%s: ok=%v status=%d err=%v, want 400 validation_error", q, ok, resp.StatusCode, errP)
		}
	}
}

func hasFieldError(errP map[string]interface{}, field string) bool {
	details, _ := errP["details"].(map[string]interface{})
	fields, _ := details["fields"].([]interface{})
	for _, f := range fields {
		if m, _ := f.(map[string]interface{}); m["field"] == field {
			return true
		}
	}
	return false
}

func listIssues(t *testing.T, u string) []interface{} {
	t.Helper()
	resp := iDoJSON(t, "GET", u, nil)
	ok, data, errP := iParseEnvelope(t, resp)
	if !ok {
		t.Fatalf("GET %s: status=%d err=%v", u, resp.StatusCode, errP)
	}
	issues, _ := data["issues"].([]interface{})
	return issues
}

func listIDs(t *testing.T, u string) []string {
	t.Helper()
	ids := []string{}
	for _, it := range listIssues(t, u) {
		m, _ := it.(map[string]interface{})
		id, _ := m["id"].(string)
		ids = append(ids, id)
	}
	return ids
}

func listIssueByID(t *testing.T, u, id string) map[string]interface{} {
	t.Helper()
	for _, it := range listIssues(t, u) {
		if m, _ := it.(map[string]interface{}); m["id"] == id {
			return m
		}
	}
	t.Fatalf("%s not in %s", id, u)
	return nil
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	seen := map[string]int{}
	for _, s := range a {
		seen[s]++
	}
	for _, s := range b {
		seen[s]--
	}
	for _, n := range seen {
		if n != 0 {
			return false
		}
	}
	return true
}
