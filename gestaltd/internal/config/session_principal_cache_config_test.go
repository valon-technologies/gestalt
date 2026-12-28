package config

import (
	"strings"
	"testing"
	"time"
)

func TestSessionPrincipalCacheTTLDefaultsToDisabled(t *testing.T) {
	t.Parallel()

	cfg, err := Load(mustWriteConfigFile(t, `server: {}`))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	ttl, err := cfg.Server.SessionPrincipalCacheTTLDuration()
	if err != nil || ttl != 0 {
		t.Fatalf("SessionPrincipalCacheTTLDuration() = %v, %v; want 0, nil", ttl, err)
	}
}

func TestSessionPrincipalCacheTTLAcceptsDuration(t *testing.T) {
	t.Parallel()

	cfg, err := Load(mustWriteConfigFile(t, "server:\n  sessionPrincipalCacheTtl: 30s\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	ttl, err := cfg.Server.SessionPrincipalCacheTTLDuration()
	if err != nil || ttl != 30*time.Second {
		t.Fatalf("SessionPrincipalCacheTTLDuration() = %v, %v; want 30s, nil", ttl, err)
	}
}

func TestSessionPrincipalCacheTTLRejectsInvalidValues(t *testing.T) {
	t.Parallel()

	for _, raw := range []string{"soon", "-5s"} {
		_, err := Load(mustWriteConfigFile(t, "server:\n  sessionPrincipalCacheTtl: "+raw+"\n"))
		if err == nil || !strings.Contains(err.Error(), "sessionPrincipalCacheTtl") {
			t.Fatalf("Load with sessionPrincipalCacheTtl %q error = %v, want it rejected", raw, err)
		}
	}
}
