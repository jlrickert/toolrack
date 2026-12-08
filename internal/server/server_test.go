package server_test

import (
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
