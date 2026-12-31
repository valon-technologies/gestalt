package server_test

import (
	"bytes"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/valon-technologies/gestalt/server/core"
	"github.com/valon-technologies/gestalt/server/core/catalog"
	"github.com/valon-technologies/gestalt/server/internal/server"
	"github.com/valon-technologies/gestalt/server/internal/testutil"
	"github.com/valon-technologies/gestalt/server/services/apps/declarative"
)

func TestMultipartOperationUpload(t *testing.T) {
	payload := bytes.Repeat([]byte{0, 1, 255, 128}, (2<<20)/4)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/file_uploads/upload-id/send" || r.Header.Get("Notion-Version") != "2026-03-11" {
			t.Errorf("unexpected upload request: %s %v", r.URL.Path, r.Header)
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		part, err := reader.NextPart()
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		data, err := io.ReadAll(part)
		if err != nil || part.FormName() != "file" || part.FileName() != "demo.mp4" || !bytes.Equal(data, payload) {
			t.Errorf("file contents changed: name=%s filename=%s bytes=%d err=%v", part.FormName(), part.FileName(), len(data), err)
		}
		part, err = reader.NextPart()
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		data, _ = io.ReadAll(part)
		if part.FormName() != "part_number" || string(data) != "1" {
			t.Errorf("unexpected form field: %s=%s", part.FormName(), data)
		}
		if _, err := reader.NextPart(); err != io.EOF {
			t.Errorf("path parameter leaked into multipart body: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"uploaded"}`))
	}))
	t.Cleanup(upstream.Close)
	provider := &declarative.Base{
		IntegrationName: "upload",
		BaseURL:         upstream.URL,
		ConnMode:        core.ConnectionModeNone,
		Headers:         map[string]string{"Notion-Version": "2026-03-11"},
		NoRetry:         true,
	}
	provider.SetCatalog(&catalog.Catalog{Name: "upload", Operations: []catalog.CatalogOperation{
		{
			ID: "send", Method: http.MethodPost, Path: "/file_uploads/{file_upload_id}/send",
			RequestContentType: "multipart/form-data",
			Parameters: []catalog.CatalogParameter{
				{Name: "file_upload_id", Type: "string", Location: "path", Required: true},
				{Name: "file", Type: "object", Location: "body", Required: true},
				{Name: "part_number", Type: "string", Location: "body"},
			},
		},
		{ID: "json", Method: http.MethodPost, Path: "/json"},
	}})
	ts := newTestServer(t, func(cfg *server.Config) {
		cfg.Providers = testutil.NewProviderRegistry(t, provider)
		cfg.Services = testutil.NewStubServices(t)
	})
	t.Cleanup(ts.Close)

	for _, operation := range []string{"send", "json"} {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		_ = writer.WriteField("file_upload_id", "upload-id")
		_ = writer.WriteField("part_number", "1")
		file, err := writer.CreateFormFile("file", "demo.mp4")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = file.Write(payload)
		_ = writer.Close()
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/upload/"+operation, &body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		wantStatus := http.StatusOK
		if operation == "json" {
			wantStatus = http.StatusUnsupportedMediaType
		}
		if resp.StatusCode != wantStatus {
			t.Fatalf("%s status=%d body=%s", operation, resp.StatusCode, data)
		}
		if operation == "send" && !strings.Contains(string(data), `"uploaded"`) {
			t.Fatalf("unexpected upload result: %s", data)
		}
	}
}

func TestMultipartOperationRejectsMalformedInput(t *testing.T) {
	provider := &declarative.Base{IntegrationName: "upload", ConnMode: core.ConnectionModeNone}
	provider.SetCatalog(&catalog.Catalog{Name: "upload", Operations: []catalog.CatalogOperation{{
		ID: "send", Method: http.MethodPost, RequestContentType: "multipart/form-data",
	}}})
	ts := newTestServer(t, func(cfg *server.Config) {
		cfg.Providers = testutil.NewProviderRegistry(t, provider)
		cfg.Services = testutil.NewStubServices(t)
	})
	t.Cleanup(ts.Close)
	for _, duplicate := range []bool{false, true} {
		var body bytes.Buffer
		writer := multipart.NewWriter(&body)
		_ = writer.WriteField("field", "first")
		want := http.StatusRequestEntityTooLarge
		if duplicate {
			_ = writer.WriteField("field", "second")
			want = http.StatusBadRequest
		} else {
			_ = writer.WriteField("large", strings.Repeat("x", 64<<10))
		}
		_ = writer.Close()
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/upload/send", &body)
		req.Header.Set("Content-Type", writer.FormDataContentType())
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("status=%d want=%d body=%s", resp.StatusCode, want, data)
		}
	}
}
