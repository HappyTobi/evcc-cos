// Package middleware provides reusable http.Handler wrappers.
package middleware

import (
	"log/slog"
	"net/http"
	"time"
)

// statusRecorder captures the response status code so RequestLogger can log it.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

// RequestLogger logs every request at debug level on entry, and at debug
// (or warn for 5xx) on completion with method, path, status, duration and
// remote address. Query parameters are included so charger/user routing
// decisions are visible in -debug mode.
func RequestLogger(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		slog.Debug("http request",
			"method", r.Method,
			"path", r.URL.Path,
			"query", r.URL.RawQuery,
			"remote", r.RemoteAddr,
			"ua", r.UserAgent(),
		)

		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		dur := time.Since(start)
		attrs := []any{
			"method", r.Method,
			"path", r.URL.Path,
			"query", r.URL.RawQuery,
			"status", rec.status,
			"duration", dur,
			"remote", r.RemoteAddr,
		}
		switch {
		case rec.status >= 500:
			slog.Warn("http response", attrs...)
		default:
			slog.Debug("http response", attrs...)
		}
	})
}
