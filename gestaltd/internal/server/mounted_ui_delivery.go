package server

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5/middleware"
)

const (
	mountedUIAssetsPrefix = "/assets/"
	// private keeps shared caches from storing files served behind auth.
	mountedUIImmutableCacheControl = "private, max-age=31536000, immutable"
	mountedUICompressionLevel      = 5
	mountedUIHTMLContentType       = "text/html"
)

var mountedUICompressibleTypes = []string{
	"text/html",
	"text/css",
	"text/javascript",
	"application/javascript",
	"application/json",
	"image/svg+xml",
}

// mountedUIDeliveryHandler lets browsers reuse content-hashed build output and
// compresses text responses. It runs inside the auth wrapper, so every request
// is still authorized. It expects paths relative to the mount.
func mountedUIDeliveryHandler(next http.Handler) http.Handler {
	cached := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasPrefix(r.URL.Path, mountedUIAssetsPrefix) {
			w = &immutableCacheWriter{ResponseWriter: w}
		}
		next.ServeHTTP(w, r)
	})
	return middleware.Compress(mountedUICompressionLevel, mountedUICompressibleTypes...)(cached)
}

// immutableCacheWriter replaces the static handler's no-cache header on
// successful non-HTML responses only. The static handler answers unknown
// paths with the SPA index, which must stay revalidated, and errors must
// never be cached for a year.
type immutableCacheWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (w *immutableCacheWriter) WriteHeader(status int) {
	if !w.wroteHeader {
		w.wroteHeader = true
		if status == http.StatusOK && !strings.HasPrefix(w.Header().Get("Content-Type"), mountedUIHTMLContentType) {
			w.Header().Set("Cache-Control", mountedUIImmutableCacheControl)
		}
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *immutableCacheWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

func (w *immutableCacheWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
