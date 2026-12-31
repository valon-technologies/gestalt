package declarative

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/valon-technologies/gestalt/server/core/catalog"
	"github.com/valon-technologies/gestalt/server/services/apps/apiexec"
)

func TestMultipartExecute(t *testing.T) {
	data := []byte{0, 255, 128, 13, 10}
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/uploads/id/send" || r.Header.Get("Authorization") != "Bearer selected-token" {
			t.Errorf("unexpected path or credential: %s", r.URL.Path)
		}
		reader, err := r.MultipartReader()
		if err != nil {
			t.Error(err)
			return
		}
		part, err := reader.NextPart()
		if err != nil {
			t.Error(err)
			return
		}
		got, _ := io.ReadAll(part)
		if string(got) != string(data) || part.FileName() != "demo.mp4" || part.Header.Get("Content-Type") != "video/mp4" {
			t.Error("multipart file or MIME type changed")
		}
		if _, err := reader.NextPart(); err != io.EOF {
			t.Error("path parameter was sent in the form")
		}
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"validation_error"}`))
	}))
	t.Cleanup(upstream.Close)
	provider := &Base{BaseURL: upstream.URL, NoRetry: true}
	provider.SetCatalog(&catalog.Catalog{Operations: []catalog.CatalogOperation{{
		ID: "send", Method: http.MethodPost, Path: "/uploads/{id}/send",
		RequestContentType: "multipart/form-data",
		Parameters: []catalog.CatalogParameter{{Name: "id", Location: "path"}, {Name: "file", Location: "body"}},
	}}})
	params := map[string]any{"id": "id", "file": map[string]any{
		"filename": "demo.mp4", "content_type": "video/mp4", "content_base64": base64.StdEncoding.EncodeToString(data),
	}}
	_, err := provider.Execute(context.Background(), "send", params, "selected-token")
	var upstreamError *apiexec.UpstreamHTTPError
	if !errors.As(err, &upstreamError) || upstreamError.Status != http.StatusBadRequest || calls.Load() != 1 {
		t.Fatalf("upstream failure was not preserved: error=%v calls=%d", err, calls.Load())
	}
	params["file"].(map[string]any)["content_base64"] = "not base64"
	_, err = provider.Execute(context.Background(), "send", params, "selected-token")
	if !errors.Is(err, apiexec.ErrInvalidMultipart) || calls.Load() != 1 {
		t.Fatalf("invalid file reached upstream: error=%v calls=%d", err, calls.Load())
	}
}
