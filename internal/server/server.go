// Package server builds toolrackd's HTTP handler.
//
// It serves liveness (/healthz) and readiness (/readyz) itself. Everything
// else (the web interface in internal/ui, the API in internal/api, and an
// extension's routes) arrives through Options.Mounts, behind the middleware
// in Options.Middleware. The handler recovers from a panic, sends the
// security headers, refuses a request from another site that would change
// state, and gives a request at most RequestTimeout, unless its route is one
// that holds a connection open (Options.LongLived).
package server

import (
	"context"
	"log/slog"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// RequestTimeout is how long any one request may take. What a request waits
// for has to give up sooner, and what waits for a request, later: a test in
// pkg/daemon holds a tool call and the CLI to that.
const RequestTimeout = 60 * time.Second

// readyTimeout bounds one readiness check.
const readyTimeout = 2 * time.Second

// Options configures the handler.
type Options struct {
	Logger *slog.Logger
	// Ready reports whether toolrackd can serve requests, which today means
	// its database answers. Nil means always ready.
	Ready func(ctx context.Context) error
	// Middleware wraps every route, built-in ones included, in order.
	Middleware []func(http.Handler) http.Handler
	// Mounts run after the built-in routes are registered, in order. Each one
	// adds routes to the root router.
	Mounts []func(chi.Router)
	// LongLived lists the paths of routes that hold a connection open, which
	// RequestTimeout must not cut. Such a route bounds its own work.
	LongLived []string
}

// New returns toolrackd's root handler.
func New(opts Options) http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// A HEAD request is answered by the matching GET route, without a body.
	r.Use(middleware.GetHead)
	r.Use(middleware.Recoverer)
	r.Use(timeout(opts.LongLived))
	r.Use(securityHeaders)
	// A browser on another site cannot make a request that changes state.
	// Requests that no browser sent, such as the CLI's, carry neither header
	// this looks at and pass.
	r.Use(http.NewCrossOriginProtection().Handler)
	for _, mw := range opts.Middleware {
		r.Use(mw)
	}

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})

	r.Get("/readyz", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if opts.Ready != nil {
			ctx, cancel := context.WithTimeout(req.Context(), readyTimeout)
			defer cancel()
			if err := opts.Ready(ctx); err != nil {
				// The cause stays in the log; the response says only that
				// toolrackd is not ready.
				if opts.Logger != nil {
					opts.Logger.Warn("readiness check failed", "error", err)
				}
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("not ready\n"))
				return
			}
		}
		_, _ = w.Write([]byte("ready\n"))
	})

	for _, mount := range opts.Mounts {
		mount(r)
	}
	return r
}

// timeout gives every request RequestTimeout, except one for a path in
// longLived.
func timeout(longLived []string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		limited := middleware.Timeout(RequestTimeout)(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if slices.Contains(longLived, r.URL.Path) {
				next.ServeHTTP(w, r)
				return
			}
			limited.ServeHTTP(w, r)
		})
	}
}

// securityHeaders sets headers every toolrackd response carries.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}
