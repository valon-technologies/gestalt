package server

import (
	"bytes"
	"compress/gzip"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/valon-technologies/gestalt/server/services/observability"
)

type captureResponseWriter struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func (w *captureResponseWriter) Header() http.Header {
	if w.header == nil {
		w.header = make(http.Header)
	}
	return w.header
}

func (w *captureResponseWriter) Write(p []byte) (int, error) {
	if w.code == 0 {
		w.code = http.StatusOK
	}
	return w.body.Write(p)
}

func (w *captureResponseWriter) WriteHeader(statusCode int) {
	w.code = statusCode
}

func (s *Server) scrapePrometheus(r *http.Request) (body []byte, status int, contentType string, ok bool) {
	if s.prometheusMetrics == nil {
		return nil, http.StatusServiceUnavailable, "", false
	}
	capture := &captureResponseWriter{}
	req := r.Clone(r.Context())
	// Parsing needs plaintext. Do not ask the scrape handler to gzip, and
	// decompress if it still does.
	req.Header.Del("Accept-Encoding")
	s.prometheusMetrics.ServeHTTP(capture, req)
	status = capture.code
	if status == 0 {
		status = http.StatusOK
	}
	contentType = capture.Header().Get("Content-Type")
	if contentType == "" {
		contentType = "text/plain; version=0.0.4; charset=utf-8"
	}
	body = capture.body.Bytes()
	if strings.EqualFold(capture.Header().Get("Content-Encoding"), "gzip") {
		reader, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return nil, http.StatusServiceUnavailable, contentType, true
		}
		decoded, err := io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			return nil, http.StatusServiceUnavailable, contentType, true
		}
		body = decoded
	}
	return body, status, contentType, true
}

func (s *Server) mountAdminMetricsRoutes(r chi.Router) {
	r.Get("/metrics", s.serveAdminPrometheusMetrics)
}

func (s *Server) serveAdminPrometheusMetrics(w http.ResponseWriter, r *http.Request) {
	if s.prometheusMetrics == nil {
		writeError(w, http.StatusServiceUnavailable, "prometheus metrics are unavailable because telemetry metrics are disabled")
		return
	}
	s.prometheusMetrics.ServeHTTP(w, r)
}

func (s *Server) mountAppAdminMetricsRoutes(r chi.Router) {
	r.With(s.pluginRouteAuthMiddleware("app"), s.appAdminAuthorizationMiddleware).
		Get("/apps/{app}/admin/metrics", s.getAppAdminMetrics)
}

func (s *Server) getAppAdminMetrics(w http.ResponseWriter, r *http.Request) {
	appName := strings.TrimSpace(chi.URLParam(r, "app"))
	if appName == "" {
		writeError(w, http.StatusBadRequest, "app is required")
		return
	}
	if response, ok := s.fleetAppMetrics(r, appName); ok {
		writeJSON(w, http.StatusOK, response)
		return
	}
	response, status, message := s.instanceAppMetrics(r, appName)
	if message != "" {
		writeError(w, status, message)
		return
	}
	writeJSON(w, http.StatusOK, response)
}

// fleetAppMetrics answers from the shared store, so the numbers cover every
// server instead of only the one handling this request. It reports false when
// there is no shared store or it cannot be read, and the caller then serves
// this server's own numbers, labelled with instance scope.
func (s *Server) fleetAppMetrics(r *http.Request, appName string) (appAdminMetricsResponse, bool) {
	if s.appInvocationStats == nil {
		return appAdminMetricsResponse{}, false
	}
	now := time.Now()
	summary, err := s.appInvocationStats.AppInvocationStats(
		r.Context(), appName, now.Add(-observability.DefaultAppInvocationWindow), observability.DefaultAppInvocationRecentLimit,
	)
	if err != nil {
		slog.Warn("app invocation stats read failed; serving this server's statistics", "app", appName, "error", err)
		return appAdminMetricsResponse{}, false
	}
	return fleetAppMetricsResponse(appName, summary, now), true
}

// instanceAppMetrics builds the per-process view from the Prometheus registry
// and the in-memory recent-request list. A non-empty message is a failure.
func (s *Server) instanceAppMetrics(r *http.Request, appName string) (response appAdminMetricsResponse, status int, message string) {
	body, scrapeStatus, _, ok := s.scrapePrometheus(r)
	if !ok {
		return response, http.StatusServiceUnavailable, "prometheus metrics are unavailable because telemetry metrics are disabled"
	}
	if scrapeStatus != http.StatusOK {
		return response, http.StatusServiceUnavailable, "prometheus metrics are unavailable because the metrics scrape failed"
	}
	parsed, err := parsePrometheus(string(body))
	if err != nil {
		return response, http.StatusServiceUnavailable, "prometheus metrics are unavailable because the metrics scrape could not be parsed"
	}
	response = summarizeAppMetrics(appName, samplesForProvider(parsed, appName))
	if s.invocationRecords != nil {
		for _, record := range s.invocationRecords.RecentInvocations(appName, observability.DefaultAppInvocationRecentLimit) {
			response.RecentRequests = append(response.RecentRequests, newAppAdminRequestSample(
				record.ID, record.Operation, record.Outcome == observability.InvocationFailed,
				record.Status, record.Duration, record.Timestamp,
			))
		}
	}
	return response, http.StatusOK, ""
}
