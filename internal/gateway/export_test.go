package gateway

import "context"

// PruneCalls removes old call records now, as the sweeper does each hour.
func (s *Service) PruneCalls(ctx context.Context) (int64, error) { return s.pruneCalls(ctx) }

// PruneDrafts removes old closed drafts now, as the sweeper does each hour.
func (s *Service) PruneDrafts(ctx context.Context) (int64, error) { return s.pruneDrafts(ctx) }

// PruneRaises removes ended raises now, as the sweeper does each hour.
func (s *Service) PruneRaises(ctx context.Context) (int64, error) { return s.pruneRaises(ctx) }

// FinishDrafts closes the drafts left applying, as a service does at start.
func (s *Service) FinishDrafts() { s.finishDrafts() }
