package monitor

import (
	"os"
	"path/filepath"
	"time"

	"github.com/marcus/td/internal/db"
	"github.com/marcus/td/internal/models"
)

const (
	// defaultFallbackRefreshInterval caps how long idle ticks may skip refreshes
	// so relative timestamps ("5m ago") and the 5-minute active-sessions window
	// stay fresh even when no writes occur.
	defaultFallbackRefreshInterval = 30 * time.Second

	monitorConfigRelPath = ".todos/config.json"
)

type configFileStat struct {
	exists  bool
	modUnix int64
	size    int64
}

type sourceFingerprint struct {
	db     db.ChangeToken
	config configFileStat
}

type viewFingerprint struct {
	sessionID       string
	searchQuery     string
	includeClosed   bool
	sortMode        SortMode
	typeFilterMode  TypeFilterMode
	taskListMode    TaskListMode
	activeBoardID   string
	boardStatusMask uint8
	modalIssueID    string
}

type refreshFingerprint struct {
	source sourceFingerprint
	view   viewFingerprint
}

func boardStatusFilterMask(filter map[models.Status]bool) uint8 {
	var mask uint8
	if filter[models.StatusOpen] {
		mask |= 1 << 0
	}
	if filter[models.StatusInProgress] {
		mask |= 1 << 1
	}
	if filter[models.StatusBlocked] {
		mask |= 1 << 2
	}
	if filter[models.StatusInReview] {
		mask |= 1 << 3
	}
	if filter[models.StatusClosed] {
		mask |= 1 << 4
	}
	return mask
}

func configBaseDir(database *db.DB, fallbackBaseDir string) string {
	if database != nil && database.BaseDir() != "" {
		return database.BaseDir()
	}
	return fallbackBaseDir
}

func statConfigFile(baseDir string) (configFileStat, error) {
	if baseDir == "" {
		return configFileStat{}, nil
	}
	info, err := os.Stat(filepath.Join(baseDir, monitorConfigRelPath))
	if err != nil {
		if os.IsNotExist(err) {
			return configFileStat{exists: false}, nil
		}
		return configFileStat{}, err
	}
	return configFileStat{
		exists:  true,
		modUnix: info.ModTime().UnixNano(),
		size:    info.Size(),
	}, nil
}

func captureSourceFingerprint(database *db.DB, baseDir string) (sourceFingerprint, error) {
	tok, err := database.ChangeToken()
	if err != nil {
		return sourceFingerprint{}, err
	}
	cfg, err := statConfigFile(configBaseDir(database, baseDir))
	if err != nil {
		return sourceFingerprint{}, err
	}
	return sourceFingerprint{
		db:     tok,
		config: cfg,
	}, nil
}

func (m Model) currentViewFingerprint() viewFingerprint {
	var activeBoardID string
	var boardMask uint8
	if m.TaskListMode == TaskListModeBoard && m.BoardMode.Board != nil {
		activeBoardID = m.BoardMode.Board.ID
		boardMask = boardStatusFilterMask(m.BoardMode.StatusFilter)
	}
	var modalIssueID string
	if modal := m.CurrentModal(); modal != nil && !modal.Loading {
		modalIssueID = modal.IssueID
	}
	return viewFingerprint{
		sessionID:       m.SessionID,
		searchQuery:     m.SearchQuery,
		includeClosed:   m.IncludeClosed,
		sortMode:        m.SortMode,
		typeFilterMode:  m.TypeFilterMode,
		taskListMode:    m.TaskListMode,
		activeBoardID:   activeBoardID,
		boardStatusMask: boardMask,
		modalIssueID:    modalIssueID,
	}
}

func (m Model) effectiveFallbackRefreshInterval() time.Duration {
	if m.fallbackRefreshInterval > 0 {
		return m.fallbackRefreshInterval
	}
	return defaultFallbackRefreshInterval
}

// shouldRefreshOnTick reports whether a periodic TickMsg should run the full
// DB fetch pipeline. It returns false only when a previous fingerprinted
// refresh has completed, the periodic fallback interval has not elapsed, and
// neither the database, local config file, nor relevant UI filter/board/modal
// state has changed. Any error falls back to returning true.
func (m Model) shouldRefreshOnTick(tickTime time.Time) bool {
	if m.DB == nil || !m.hasRefreshFingerprint || m.lastFullRefreshAt.IsZero() {
		return true
	}

	if tickTime.IsZero() {
		tickTime = time.Now()
	}

	if tickTime.Sub(m.lastFullRefreshAt) >= m.effectiveFallbackRefreshInterval() {
		return true
	}

	source, err := captureSourceFingerprint(m.DB, m.BaseDir)
	if err != nil {
		return true
	}

	current := refreshFingerprint{
		source: source,
		view:   m.currentViewFingerprint(),
	}
	return current != m.lastRefreshFingerprint
}
