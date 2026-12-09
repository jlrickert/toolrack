package gateway

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jlrickert/cli-toolkit/clock"

	"github.com/jlrickert/toolrack/internal/netguard"
	"github.com/jlrickert/toolrack/internal/secretbox"
)

// Options configures a Service.
type Options struct {
	// Box seals credentials. Nil, or a box without a key, means none can be
	// stored.
	Box *secretbox.Box
	// Guard decides which addresses a connection may reach.
	Guard  netguard.Guard
	Logger *slog.Logger
	Clock  clock.Clock
	// ListTimeout and CallTimeout bound one listing and one call. Zero
	// means DefaultListTimeout and DefaultCallTimeout.
	ListTimeout, CallTimeout time.Duration
	// Version is toolrackd's version, which it tells upstream servers.
	Version string
}

// Service holds connections, the catalog, and the calls.
type Service struct {
	pool  *pgxpool.Pool
	box   *secretbox.Box
	guard netguard.Guard
	log   *slog.Logger
	clock clock.Clock

	listTimeout, callTimeout time.Duration
	// noticeGap is the least time between two listings a server asked for.
	noticeGap time.Duration
	version   string

	// dial opens a session to a connection's server. Tests replace it.
	dial func(ctx context.Context, connectionID int64) (connector, error)

	// ctx ends when the service closes. Work nobody is waiting for runs
	// under it, and wg counts that work so Close can wait for it.
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	// mu guards the fields below.
	mu sync.Mutex
	// upstreams is the open session to each connection's server.
	upstreams map[int64]*upstream
	// relisting has an entry for each connection being listed again because
	// its server said its tools changed. True means it said so once more
	// meanwhile.
	relisting map[int64]bool
	// relays is each person's connected relays, by name.
	relays map[int64]map[string]*attached
	closed bool
}

// New returns a Service on pool. Close it when done.
func New(pool *pgxpool.Pool, opts Options) *Service {
	s := &Service{
		pool: pool, box: opts.Box, guard: opts.Guard, log: opts.Logger, clock: clock.OrDefault(opts.Clock),
		listTimeout: opts.ListTimeout, callTimeout: opts.CallTimeout, version: opts.Version,
		upstreams: map[int64]*upstream{}, relisting: map[int64]bool{}, relays: map[int64]map[string]*attached{},
	}
	s.dial, s.noticeGap = s.dialConnection, noticeGap
	s.ctx, s.cancel = context.WithCancel(context.Background())
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.listTimeout <= 0 {
		s.listTimeout = DefaultListTimeout
	}
	if s.callTimeout <= 0 {
		s.callTimeout = DefaultCallTimeout
	}
	s.spawn(s.sweep)
	return s
}

// spawn runs work nobody is waiting for, which Close waits for. It reports
// false, and runs nothing, once the service is closed.
func (s *Service) spawn(work func()) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false
	}
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		work()
	}()
	return true
}

// Close stops the service's own work, waits for it, and ends every open
// session to an upstream server and every relay's connection. Nothing uses the database after it
// returns.
func (s *Service) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	open, relays := s.upstreams, s.relays
	s.upstreams, s.relays = map[int64]*upstream{}, map[int64]map[string]*attached{}
	s.mu.Unlock()

	s.cancel()
	closeRelays(relays)
	s.wg.Wait()
	closeAll(open)
}

// sweep closes idle sessions and forgets old calls, until Close.
func (s *Service) sweep() {
	tick := time.NewTicker(sweepEvery)
	defer tick.Stop()
	var lastPrune time.Time
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-tick.C:
		}
		s.closeIdle()
		if now := s.clock.Now(); now.Sub(lastPrune) >= pruneEvery {
			lastPrune = now
			if _, err := s.pruneCalls(s.ctx); err != nil && s.ctx.Err() == nil {
				s.log.Warn("gateway: removing old call records failed", "error", err)
			}
		}
	}
}

// pruneCalls removes the records of calls older than callRetention, and
// returns how many it removed.
func (s *Service) pruneCalls(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, pruneTimeout)
	defer cancel()
	tag, err := s.pool.Exec(ctx, `DELETE FROM toolrack.calls WHERE called_at < $1`, s.clock.Now().Add(-callRetention))
	if err != nil {
		return 0, fmt.Errorf("gateway: remove old call records: %w", err)
	}
	return tag.RowsAffected(), nil
}

// Counts are totals for the whole service. They name no user and no tool.
type Counts struct {
	Connections, Tools int
	// Calls is the number of calls in the last day.
	Calls int
}

// Counts returns totals for the status page.
func (s *Service) Counts(ctx context.Context) (Counts, error) {
	var c Counts
	err := s.pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM toolrack.connections),
		(SELECT count(*) FROM toolrack.tools WHERE missing_at IS NULL),
		(SELECT count(*) FROM toolrack.calls WHERE called_at > $1)`,
		s.clock.Now().Add(-countedCalls)).Scan(&c.Connections, &c.Tools, &c.Calls)
	if err != nil {
		return Counts{}, fmt.Errorf("gateway: count: %w", err)
	}
	return c, nil
}
