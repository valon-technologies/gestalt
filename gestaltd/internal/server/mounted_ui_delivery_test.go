package server_test

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/valon-technologies/gestalt/server/internal/server"
	"github.com/valon-technologies/gestalt/server/internal/testutil"
	"github.com/valon-technologies/gestalt/server/services/ui"
)

const (
	deliveryMount        = "/delivery-app"
	deliveryAssetPath    = deliveryMount + "/assets/index-abc123.js"
	deliveryMissingAsset = deliveryMount + "/assets/missing-abc123.js"
	deliveryIndexPath    = deliveryMount + "/"
	deliveryImmutable    = "private, max-age=31536000, immutable"
	deliveryNoCache      = "no-cache"
	deliveryGzip         = "gzip"
)

func newDeliveryTestServer(t *testing.T, optimize bool) string {
	t.Helper()
	assets := fstest.MapFS{
		"index.html":             {Data: []byte("<!doctype html><html></html>")},
		"assets/index-abc123.js": {Data: []byte(strings.Repeat("console.log('shipyard');", 200))},
	}
	handler, err := ui.StaticHandler(ui.StaticConfig{FS: assets})
	if err != nil {
		t.Fatalf("StaticHandler: %v", err)
	}
	ts := newTestServer(t, func(cfg *server.Config) {
		cfg.MountedUIs = []server.MountedUI{{
			Path:             deliveryMount,
			Handler:          handler,
			OptimizeDelivery: optimize,
		}}
	})
	testutil.CloseOnCleanup(t, ts)
	return ts.URL
}

type deliveryResponse struct {
	status int
	header http.Header
}

func getAcceptingGzip(t *testing.T, url string) deliveryResponse {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Accept-Encoding", deliveryGzip)
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, resp.Body)
	return deliveryResponse{status: resp.StatusCode, header: resp.Header}
}

func TestMountedUIOptimizeDeliveryCachesAndCompressesAssets(t *testing.T) {
	t.Parallel()
	base := newDeliveryTestServer(t, true)

	resp := getAcceptingGzip(t, base+deliveryAssetPath)
	if resp.status != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.status)
	}
	if got := resp.header.Get("Cache-Control"); got != deliveryImmutable {
		t.Errorf("Cache-Control = %q, want %q", got, deliveryImmutable)
	}
	if got := resp.header.Get("Content-Encoding"); got != deliveryGzip {
		t.Errorf("Content-Encoding = %q, want %q", got, deliveryGzip)
	}
}

func TestMountedUIOptimizeDeliveryKeepsIndexRevalidated(t *testing.T) {
	t.Parallel()
	base := newDeliveryTestServer(t, true)

	resp := getAcceptingGzip(t, base+deliveryIndexPath)
	if got := resp.header.Get("Cache-Control"); got != deliveryNoCache {
		t.Errorf("index Cache-Control = %q, want %q", got, deliveryNoCache)
	}
}

func TestMountedUIOptimizeDeliveryDoesNotCacheIndexFallbackForMissingAssets(t *testing.T) {
	t.Parallel()
	base := newDeliveryTestServer(t, true)

	resp := getAcceptingGzip(t, base+deliveryMissingAsset)
	if got := resp.header.Get("Cache-Control"); strings.Contains(got, "immutable") {
		t.Errorf("missing asset Cache-Control = %q, must not be immutable", got)
	}
}

func TestMountedUIDeliveryUnchangedWithoutOptIn(t *testing.T) {
	t.Parallel()
	base := newDeliveryTestServer(t, false)

	resp := getAcceptingGzip(t, base+deliveryAssetPath)
	if got := resp.header.Get("Cache-Control"); got != deliveryNoCache {
		t.Errorf("Cache-Control = %q, want %q", got, deliveryNoCache)
	}
	if got := resp.header.Get("Content-Encoding"); got != "" {
		t.Errorf("Content-Encoding = %q, want none", got)
	}
}
