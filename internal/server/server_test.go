package server_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/require"

	"github.com/jlrickert/toolrack/internal/server"
)

func TestHealthz(t *testing.T) {
	h := server.New(server.Options{})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/healthz", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "ok\n", rec.Body.String())
	require.Equal(t, "DENY", rec.Header().Get("X-Frame-Options"))
	require.Contains(t, rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'")
}

func TestMountsAddRoutes(t *testing.T) {
	h := server.New(server.Options{Mounts: []func(chi.Router){
		func(r chi.Router) {
			r.Get("/extra", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("extra")) })
		},
	}})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/extra", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "extra", rec.Body.String())
	// Mounted routes get the same security headers as built-in ones.
	require.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
}

func TestReadyz(t *testing.T) {
	get := func(ready func(context.Context) error) *httptest.ResponseRecorder {
		h := server.New(server.Options{Ready: ready})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/readyz", nil))
		return rec
	}

	rec := get(nil)
	require.Equal(t, http.StatusOK, rec.Code)

	rec = get(func(context.Context) error { return nil })
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "ready\n", rec.Body.String())

	rec = get(func(context.Context) error { return errors.New("dial db.example.internal: refused") })
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
	require.Equal(t, "not ready\n", rec.Body.String(), "the cause is not sent to the client")
}

func TestHeadIsAnsweredLikeGet(t *testing.T) {
	h := server.New(server.Options{Mounts: []func(chi.Router){
		func(r chi.Router) {
			r.Get("/extra", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("extra")) })
		},
	}})
	// Health checkers and proxies often probe with HEAD.
	for _, path := range []string{"/healthz", "/readyz", "/extra"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodHead, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, path)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/healthz", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

// Every request gets a deadline, except one for a route that holds a
// connection open.
func TestOnlyLongLivedRoutesHaveNoDeadline(t *testing.T) {
	deadline := func(w http.ResponseWriter, r *http.Request) {
		if _, limited := r.Context().Deadline(); limited {
			_, _ = w.Write([]byte("limited"))
			return
		}
		_, _ = w.Write([]byte("open"))
	}
	h := server.New(server.Options{
		Mounts: []func(chi.Router){func(r chi.Router) {
			r.Get("/quick", deadline)
			r.Get("/held", deadline)
			r.Get("/held/more", deadline)
		}},
		LongLived: []string{"/held"},
	})
	for path, want := range map[string]string{"/quick": "limited", "/held": "open", "/held/more": "limited"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
		require.Equal(t, want, rec.Body.String(), path)
	}
}
