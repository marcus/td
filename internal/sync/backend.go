package sync

import "github.com/marcus/td/internal/syncclient"

// Backend is the event transport used by td sync. It deliberately retains the
// existing td-sync wire types and semantics. Authentication, project management,
// streaming, and HTTP retry budgets remain the client's responsibility.
// External issue mirrors need an ownership policy before implementing this API.
type Backend interface {
	Push(projectID string, req *syncclient.PushRequest) (*syncclient.PushResponse, error)
	Pull(projectID string, afterSeq int64, limit int, excludeDeviceID string) (*syncclient.PullResponse, error)
	GetSnapshot(projectID string) (*syncclient.SnapshotResponse, error)
	SyncStatus(projectID string) (*syncclient.SyncStatusResponse, error)
}

// The existing client is the built-in backend; no extra configuration or wrapper
// allocation is necessary.
var _ Backend = (*syncclient.Client)(nil)
