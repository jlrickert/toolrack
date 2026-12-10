package ui

import (
	"context"
	"net/http"
	"runtime"
	"time"

	"github.com/jlrickert/toolrack/internal/core"
	"github.com/jlrickert/toolrack/internal/migrations"
)

// The status page at /admin, and the fragment at /admin/status that
// refreshes it.

const statusPath = adminPath + "/status"

// checkTimeout bounds the database checks behind one status render.
const checkTimeout = 2 * time.Second

// checkLifetime is how long a status check's result is reused. The status
// page is polled by every open tab, so requests share one check instead of
// each reaching the database.
const checkLifetime = 2 * time.Second

// extension is one row of the status page's extension table.
type extension struct {
	Name  string
	Pages []Page
}

// status is the status page's data.
type status struct {
	Version   string
	GoVersion string
	Started   string
	Uptime    string
	Checked   string
	DBReady   bool
	// SetsKnown is false when the migration state could not be read.
	SetsKnown  bool
	Sets       []migrations.SetStatus
	Pending    int
	Extensions []extension
	// Capabilities names what the server offers the CLI, sorted.
	Capabilities []string
	// Gateway is totals for the whole service, or nil when they are not
	// known. They name no person, connection, or tool.
	Gateway *core.Counts
}

// checks is the outcome of one round of database checks.
type checks struct {
	at        time.Time
	dbReady   bool
	setsKnown bool
	sets      []migrations.SetStatus
	pending   int
}

func (h *handler) serveAdmin(w http.ResponseWriter, r *http.Request) {
	show(h, w, h.t.status, h.adminView(r, "Status", adminPath), h.status(r.Context(), actor(r)))
}

func (h *handler) serveStatus(w http.ResponseWriter, r *http.Request) {
	h.render(w, h.t.status, "status", h.status(r.Context(), actor(r)), http.StatusOK)
}

// status gathers the status page's data. A failed check is logged and shown
// as a state; its cause is never sent to the browser.
func (h *handler) status(ctx context.Context, who core.Actor) status {
	c := h.check(ctx)
	var totals *core.Counts
	if h.hasTools() && c.dbReady {
		if counts, err := h.core.Totals(ctx, who); err != nil {
			h.log.Error("counting connections failed", "error", err)
		} else {
			totals = &counts
		}
	}
	return status{
		Gateway:      totals,
		Version:      h.opts.Version,
		GoVersion:    runtime.Version(),
		Started:      h.started.UTC().Format(timeLayout),
		Uptime:       c.at.Sub(h.started).Truncate(time.Second).String(),
		Checked:      c.at.UTC().Format(timeLayout),
		DBReady:      c.dbReady,
		SetsKnown:    c.setsKnown,
		Sets:         c.sets,
		Pending:      c.pending,
		Extensions:   h.exts,
		Capabilities: h.caps,
	}
}

// check returns the database checks' result, running them only when the
// last result is older than checkLifetime.
func (h *handler) check(ctx context.Context) checks {
	h.mu.Lock()
	defer h.mu.Unlock()

	now := h.clock.Now()
	if h.last != nil && now.Sub(h.last.at) < checkLifetime {
		return *h.last
	}

	// Other requests reuse this result, so it must not fail just because
	// the request that started it went away.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkTimeout)
	defer cancel()

	c := checks{at: now, dbReady: true}
	if h.opts.Ready != nil {
		if err := h.opts.Ready(ctx); err != nil {
			h.log.Warn("status: readiness check failed", "error", err)
			c.dbReady = false
		}
	}
	if h.opts.Migrations != nil && c.dbReady {
		sets, err := h.opts.Migrations(ctx)
		if err != nil {
			h.log.Warn("status: reading the migration state failed", "error", err)
		} else {
			c.setsKnown, c.sets = true, sets
			for _, s := range sets {
				c.pending += s.Pending
			}
		}
	}
	h.last = &c
	return c
}
