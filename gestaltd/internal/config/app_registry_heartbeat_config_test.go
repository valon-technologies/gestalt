package config

import (
	"strings"
	"testing"
	"time"
)

func TestAppRegistryHeartbeatConfigDefaults(t *testing.T) {
	t.Parallel()

	path := mustWriteConfigFile(t, `server: {}`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	assertAppRegistryDuration(t, "catalog poll interval", cfg.Server.AppRegistry.CatalogPollIntervalDuration, time.Minute)
	assertAppRegistryDuration(t, "heartbeat interval", cfg.Server.AppRegistry.HeartbeatIntervalDuration, 15*time.Second)
	assertAppRegistryDuration(t, "heartbeat TTL", cfg.Server.AppRegistry.HeartbeatTTLDuration, 45*time.Second)
	assertAppRegistryDuration(t, "healthy stability window", cfg.Server.AppRegistry.HealthyStabilityWindowDuration, 60*time.Second)
	assertAppRegistryDuration(t, "heartbeat retention", cfg.Server.AppRegistry.HeartbeatRetentionDuration, 24*time.Hour)
	if cfg.Server.AppRegistry.RolloutMode != AppRegistryRolloutModeEnrollment {
		t.Fatalf("rollout mode = %q, want %q", cfg.Server.AppRegistry.RolloutMode, AppRegistryRolloutModeEnrollment)
	}
}

func TestAppRegistryHeartbeatConfigAcceptsExplicitValues(t *testing.T) {
	t.Parallel()

	path := mustWriteConfigFile(t, `
server:
  appRegistry:
    catalogPollInterval: 5s
    heartbeatInterval: 10s
    heartbeatTtl: 35s
    healthyStabilityWindow: 50s
    heartbeatRetention: 12h
    rolloutMode: heartbeat
`)
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	assertAppRegistryDuration(t, "catalog poll interval", cfg.Server.AppRegistry.CatalogPollIntervalDuration, 5*time.Second)
	assertAppRegistryDuration(t, "heartbeat interval", cfg.Server.AppRegistry.HeartbeatIntervalDuration, 10*time.Second)
	assertAppRegistryDuration(t, "heartbeat TTL", cfg.Server.AppRegistry.HeartbeatTTLDuration, 35*time.Second)
	assertAppRegistryDuration(t, "healthy stability window", cfg.Server.AppRegistry.HealthyStabilityWindowDuration, 50*time.Second)
	assertAppRegistryDuration(t, "heartbeat retention", cfg.Server.AppRegistry.HeartbeatRetentionDuration, 12*time.Hour)
	if cfg.Server.AppRegistry.RolloutMode != AppRegistryRolloutModeHeartbeat {
		t.Fatalf("rollout mode = %q, want heartbeat", cfg.Server.AppRegistry.RolloutMode)
	}
}

func TestAppRegistryHeartbeatConfigValidation(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		config  string
		wantErr string
	}{
		{name: "catalog interval positive", config: "catalogPollInterval: 0s", wantErr: "catalogPollInterval"},
		{name: "interval positive", config: "heartbeatInterval: 0s", wantErr: "heartbeatInterval"},
		{name: "ttl positive", config: "heartbeatTtl: -1s", wantErr: "heartbeatTtl"},
		{name: "ttl exceeds interval", config: "heartbeatInterval: 15s\n    heartbeatTtl: 15s", wantErr: "must be greater than heartbeatInterval"},
		{name: "stability positive", config: "healthyStabilityWindow: 0s", wantErr: "healthyStabilityWindow"},
		{name: "stability equals ttl", config: "heartbeatTtl: 45s\n    healthyStabilityWindow: 45s", wantErr: "must be greater than heartbeatTtl"},
		{name: "stability shorter than ttl", config: "heartbeatTtl: 45s\n    healthyStabilityWindow: 30s", wantErr: "must be greater than heartbeatTtl"},
		{name: "retention positive", config: "heartbeatRetention: invalid", wantErr: "heartbeatRetention"},
		{name: "rollout mode", config: "rolloutMode: other", wantErr: "rolloutMode"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := mustWriteConfigFile(t, "server:\n  appRegistry:\n    "+tc.config+"\n")
			_, err := Load(path)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Load error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func assertAppRegistryDuration(t *testing.T, name string, load func() (time.Duration, error), want time.Duration) {
	t.Helper()
	got, err := load()
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if got != want {
		t.Fatalf("%s = %v, want %v", name, got, want)
	}
}

func TestServerAppStatsConfigDefaultsAndValidation(t *testing.T) {
	t.Parallel()

	cfg, err := Load(mustWriteConfigFile(t, "server:\n  appStats:\n    flushInterval: 30s\n    retention: 48h\n"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	assertAppRegistryDuration(t, "flush interval", cfg.Server.AppStats.FlushIntervalDuration, 30*time.Second)
	assertAppRegistryDuration(t, "retention", cfg.Server.AppStats.RetentionDuration, 48*time.Hour)

	cfg, err = Load(mustWriteConfigFile(t, "server:\n  appStats: {}\n"))
	if err != nil {
		t.Fatalf("Load defaults: %v", err)
	}
	assertAppRegistryDuration(t, "default flush interval", cfg.Server.AppStats.FlushIntervalDuration, DefaultAppStatsFlushInterval)
	assertAppRegistryDuration(t, "default retention", cfg.Server.AppStats.RetentionDuration, DefaultAppStatsRetention)

	for _, tc := range []struct{ name, config, wantErr string }{
		{"interval positive", "flushInterval: 0s", "flushInterval"},
		{"interval invalid", "flushInterval: soon", "flushInterval"},
		{"retention covers the window", "retention: 12h", "retention must be at least"},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := Load(mustWriteConfigFile(t, "server:\n  appStats:\n    "+tc.config+"\n"))
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Load error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}
