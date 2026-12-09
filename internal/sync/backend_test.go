package sync

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/marcus/td/internal/syncclient"
)

func TestBackendExistingTransport(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Error("missing authentication")
		}
		switch r.URL.Path {
		case "/v1/projects/p/sync/push":
			if r.Method != http.MethodPost {
				t.Error("push method")
			}
			_, _ = w.Write([]byte(`{"accepted":1}`))
		case "/v1/projects/p/sync/pull":
			if r.URL.Query().Get("after_server_seq") != "7" {
				t.Errorf("pull cursor: %s", r.URL.RawQuery)
			}
			_, _ = w.Write([]byte(`{"events":[],"last_server_seq":7}`))
		case "/v1/projects/p/sync/snapshot":
			w.Header().Set("X-Snapshot-Seq", "7")
			_, _ = w.Write([]byte("snapshot"))
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer server.Close()
	var backend Backend = syncclient.New(server.URL, "test-key", "device")
	push, err := backend.Push("p", &syncclient.PushRequest{})
	if err != nil || push.Accepted != 1 {
		t.Fatalf("push: %+v %v", push, err)
	}
	if _, err := backend.Pull("p", 7, 100, ""); err != nil {
		t.Fatal(err)
	}
	snapshot, err := backend.GetSnapshot("p")
	if err != nil || string(snapshot.Data) != "snapshot" {
		t.Fatalf("snapshot: %+v %v", snapshot, err)
	}
	if _, err := backend.SyncStatus("p"); !errors.Is(err, syncclient.ErrUnauthorized) {
		t.Fatalf("error identity: %v", err)
	}
}
