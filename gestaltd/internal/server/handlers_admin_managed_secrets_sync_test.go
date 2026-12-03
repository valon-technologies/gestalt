package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/valon-technologies/gestalt/server/core"
	"github.com/valon-technologies/gestalt/server/internal/server"
	"github.com/valon-technologies/gestalt/server/internal/testutil"
)

const (
	syncTestKMSKey = "projects/test/locations/us-east1/keyRings/gestalt-runtime/cryptoKeys/runtime-secrets"
	syncTestName   = "slack-client-id"
)

type recordingSecretWriter struct {
	mu   sync.Mutex
	rows map[string][]byte
	err  error
}

func (w *recordingSecretWriter) PutSecret(_ context.Context, name string, ciphertext []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return w.err
	}
	if w.rows == nil {
		w.rows = map[string][]byte{}
	}
	w.rows[name] = append([]byte(nil), ciphertext...)
	return nil
}

func (w *recordingSecretWriter) setErr(err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.err = err
}

func (w *recordingSecretWriter) row(name string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return string(w.rows[name])
}

func syncTestCipher() server.ManagedSecretCipher {
	return server.NewStaticManagedSecretCipher(syncTestKMSKey, "1", func(_ context.Context, name string, plaintext []byte) ([]byte, error) {
		return []byte(fmt.Sprintf("cipher(%s:%s)", name, plaintext)), nil
	})
}

func createSyncTestSecret(t *testing.T, baseURL, operation, value string) server.ManagedSecretWriteResponseAlias {
	t.Helper()
	return postManagedSecret(t, baseURL, map[string]any{
		"name":      syncTestName,
		"operation": operation,
		"ownerApp":  "slack",
		"reason":    "test",
		"requestId": operation + "-" + value,
		"value":     value,
	})
}

func TestManagedSecretWritesThroughToSecretsProvider(t *testing.T) {
	t.Parallel()
	writer := &recordingSecretWriter{}
	ts := managedSecretTestServer(t, syncTestCipher(), time.Now(), func(cfg *server.Config) { cfg.SecretWriter = writer })
	testutil.CloseOnCleanup(t, ts)

	if got := createSyncTestSecret(t, ts.URL, "create", "one").RuntimeSync; got != "synced" {
		t.Fatalf("create runtimeSync = %q, want synced", got)
	}
	if got := writer.row(syncTestName); got != "cipher(slack-client-id:one)" {
		t.Fatalf("provider row after create = %q", got)
	}
	if got := createSyncTestSecret(t, ts.URL, "rotate", "two").RuntimeSync; got != "synced" {
		t.Fatalf("rotate runtimeSync = %q, want synced", got)
	}
	if got := writer.row(syncTestName); got != "cipher(slack-client-id:two)" {
		t.Fatalf("provider row after rotate = %q", got)
	}
}

func TestManagedSecretSyncRepairsFailedWriteThrough(t *testing.T) {
	t.Parallel()
	writer := &recordingSecretWriter{err: errors.New("database down")}
	ts := managedSecretTestServer(t, syncTestCipher(), time.Now(), func(cfg *server.Config) { cfg.SecretWriter = writer })
	testutil.CloseOnCleanup(t, ts)

	if got := createSyncTestSecret(t, ts.URL, "create", "one").RuntimeSync; got != "failed" {
		t.Fatalf("runtimeSync = %q, want failed (the managed secret is still committed)", got)
	}
	if writer.row(syncTestName) != "" {
		t.Fatal("provider row written despite failure")
	}

	writer.setErr(nil)
	status, raw := postRaw(t, ts.URL+"/admin/api/v1/managed-secrets/sync", map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("sync status = %d body %s", status, raw)
	}
	var resp struct{ Synced, Failed []string }
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Synced) != 1 || resp.Synced[0] != syncTestName || len(resp.Failed) != 0 {
		t.Fatalf("sync response = %+v", resp)
	}
	if got := writer.row(syncTestName); got != "cipher(slack-client-id:one)" {
		t.Fatalf("provider row after sync = %q", got)
	}
}

func TestManagedSecretSyncSkipsRetiredSecrets(t *testing.T) {
	t.Parallel()
	writer := &recordingSecretWriter{}
	ts := managedSecretTestServer(t, syncTestCipher(), time.Now(), func(cfg *server.Config) { cfg.SecretWriter = writer })
	testutil.CloseOnCleanup(t, ts)

	createSyncTestSecret(t, ts.URL, "create", "one")
	postRetireSecret(t, ts.URL, syncTestName, "no longer used")
	writer.rows = nil

	status, raw := postRaw(t, ts.URL+"/admin/api/v1/managed-secrets/sync", map[string]any{})
	if status != http.StatusOK {
		t.Fatalf("sync status = %d body %s", status, raw)
	}
	if got := writer.row(syncTestName); got != "" {
		t.Fatalf("retired secret was pushed: %q", got)
	}
}

func TestManagedSecretWithoutProviderWriteSupport(t *testing.T) {
	t.Parallel()
	ts := managedSecretTestServer(t, syncTestCipher(), time.Now())
	testutil.CloseOnCleanup(t, ts)

	if got := createSyncTestSecret(t, ts.URL, "create", "one").RuntimeSync; got != "unsupported" {
		t.Fatalf("runtimeSync = %q, want unsupported", got)
	}
	if status, raw := postRaw(t, ts.URL+"/admin/api/v1/managed-secrets/sync", map[string]any{}); status != http.StatusConflict {
		t.Fatalf("sync status = %d body %s, want 409", status, raw)
	}
}

func TestManagedSecretProviderUnimplementedIsUnsupported(t *testing.T) {
	t.Parallel()
	writer := &recordingSecretWriter{err: core.ErrSecretWriteUnsupported}
	ts := managedSecretTestServer(t, syncTestCipher(), time.Now(), func(cfg *server.Config) { cfg.SecretWriter = writer })
	testutil.CloseOnCleanup(t, ts)

	if got := createSyncTestSecret(t, ts.URL, "create", "one").RuntimeSync; got != "unsupported" {
		t.Fatalf("runtimeSync = %q, want unsupported", got)
	}
}
