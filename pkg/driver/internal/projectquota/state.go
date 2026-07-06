// Package projectquota holds filesystem-agnostic project-quota helpers shared
// by the xfs and ext4 drivers. It owns only the pieces that are identical
// across drivers: the project-ID allocation state tracker, the existing-tree
// project-ID walk, and a couple of small path/error helpers.
//
// It deliberately does NOT own the per-driver project-ID resolution flow. The
// xfs driver is cache-first with optimistic concurrency; the ext4 driver is
// cacheless with a post-write verification step. Those are genuinely different
// state machines and remain in their respective packages.
package projectquota

import "sync"

// StateTracker tracks the next project ID to hand out and the set of home
// directories that have already been scanned for in-use project IDs.
//
// StateTracker performs no internal locking on UpdateMinProjectID: callers own
// the lock. This matches the existing ext4 usage, where UpdateMinProjectID is
// invoked while the tracker mutex is already held.
type StateTracker struct {
	sync.Mutex
	NextProjectID uint32
	ScannedHomes  map[string]struct{}
}

// NewState returns a StateTracker initialized to hand out project IDs starting
// at 1 with an empty scanned-home set.
func NewState() *StateTracker {
	return &StateTracker{
		NextProjectID: 1,
		ScannedHomes:  make(map[string]struct{}),
	}
}

// UpdateMinProjectID raises NextProjectID so that it always exceeds any
// project ID already observed in use. The caller must hold the tracker lock.
func (s *StateTracker) UpdateMinProjectID(projectID uint32) {
	if s.NextProjectID <= projectID {
		s.NextProjectID = projectID + 1
	}
}
