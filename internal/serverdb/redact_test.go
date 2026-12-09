package serverdb

import "testing"

func TestRedactionExposureCursorBoundary(t *testing.T) {
	db := newTestDB(t)
	u, err := db.CreateUser("redaction@example.com")
	if err != nil {
		t.Fatal(err)
	}
	p, err := db.CreateProject("redaction", "", u.ID)
	if err != nil {
		t.Fatal(err)
	}
	for client, cursor := range map[string]int64{"before": 4, "at": 5, "after": 9} {
		if err := db.UpsertSyncCursor(p.ID, client, cursor); err != nil {
			t.Fatal(err)
		}
	}
	peers, err := db.RedactionExposure(p.ID, 5)
	if err != nil || len(peers) != 2 {
		t.Fatalf("exposure: %+v %v", peers, err)
	}
	if peers[0].ClientID != "after" || peers[1].ClientID != "at" {
		t.Fatalf("wrong peers: %+v", peers)
	}
	peers, err = db.RedactionExposure(p.ID, 0)
	if err != nil || len(peers) != 0 {
		t.Fatalf("zero seq exposure: %+v %v", peers, err)
	}
}
