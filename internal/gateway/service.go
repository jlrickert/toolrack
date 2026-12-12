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
	"github.com/jlrickert/toolrack/internal/shape"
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
	// Connectors are the connector services hosted connections use.
	Connectors []ConnectorConfig
	// Access answers what a person may do with a connector. Nil means
	// every configured connector, and all of it, is for everyone.
	Access AccessFunc
	// SetupPoll is how often an account that is being set up is asked
	// whether it has come to work. Zero means DefaultSetupPoll.
	SetupPoll time.Duration
}

// Service holds connections, the catalog, and the calls.
type Service struct {
	pool  *pgxpool.Pool
	box   *secretbox.Box
	guard netguard.Guard
	log   *slog.Logger
	clock clock.Clock
	// rules evaluates the rules of custom tools.
	rules *shape.Rules

	listTimeout, callTimeout time.Duration
	// noticeGap is the least time between two listings a server asked for.
	noticeGap time.Duration
	version   string

	// connectors is the configured connector services, by name. It is
	// written once, in New.
	connectors map[string]*connectorService
	access     AccessFunc
	setupPoll  time.Duration
	// awaiting holds the hosted connections whose setup is being watched.
	// It is guarded by mu.
	awaiting map[int64]struct{}

	// dial opens a session to a connection's server. Tests replace it.
	dial func(ctx context.Context, connectionID int64) (serverSession, error)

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
	// projects is each person's projects whose servers are being
	// forwarded now, by the project's key.
	projects map[int64]map[string]*attached
	closed   bool
}

// New returns a Service on pool. Close it when done.
func New(pool *pgxpool.Pool, opts Options) *Service {
	s := &Service{
		pool: pool, box: opts.Box, guard: opts.Guard, log: opts.Logger, clock: clock.OrDefault(opts.Clock),
		listTimeout: opts.ListTimeout, callTimeout: opts.CallTimeout, version: opts.Version,
		upstreams: map[int64]*upstream{}, relisting: map[int64]bool{}, relays: map[int64]map[string]*attached{},
		projects:   map[int64]map[string]*attached{},
		connectors: map[string]*connectorService{}, access: opts.Access,
		setupPoll: opts.SetupPoll, awaiting: map[int64]struct{}{},
		rules: shape.New(),
	}
	if s.setupPoll <= 0 {
		s.setupPoll = DefaultSetupPoll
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
	s.newConnectors(opts.Connectors)
	s.spawn(s.sweep)
	if pool != nil {
		s.spawn(s.finishDrafts)
	}
	if pool != nil && len(s.connectors) > 0 {
		s.spawn(s.resume)
	}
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
	open, relays, projects := s.upstreams, s.relays, s.projects
	s.upstreams, s.relays, s.projects = map[int64]*upstream{}, map[int64]map[string]*attached{}, map[int64]map[string]*attached{}
	s.mu.Unlock()

	s.cancel()
	closeRelays(relays, projects)
	s.wg.Wait()
	closeAll(open)
}

// sweep closes idle sessions and forgets old calls and old drafts, until
// Close.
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
			if _, err := s.pruneDrafts(s.ctx); err != nil && s.ctx.Err() == nil {
				s.log.Warn("gateway: removing old drafts failed", "error", err)
			}
			if _, err := s.pruneRaises(s.ctx); err != nil && s.ctx.Err() == nil {
				s.log.Warn("gateway: removing ended raises failed", "error", err)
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
