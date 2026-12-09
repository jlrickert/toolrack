package gateway

import "context"

// PruneCalls removes old call records now, as the sweeper does each hour.
func (s *Service) PruneCalls(ctx context.Context) (int64, error) { return s.pruneCalls(ctx) }
