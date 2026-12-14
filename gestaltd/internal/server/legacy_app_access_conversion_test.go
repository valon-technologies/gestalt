package server

import (
	"testing"

	"github.com/valon-technologies/gestalt/server/internal/config"
)

// The conversion turns on operations an app made default-on after a user's
// allow-list was saved, which is what overloaded an upstream provider on
// valon.tools. It stays off unless an operator asks for it.
func TestLegacyAppAccessConversionIsOffUnlessRequested(t *testing.T) {
	for name, tc := range map[string]struct {
		value string
		want  bool
	}{
		"unset":   {value: "", want: false},
		"enabled": {value: "1", want: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(legacyAppAccessConversionEnv, tc.value)
			if got := legacyAppAccessConversionEnabled(); got != tc.want {
				t.Fatalf("legacyAppAccessConversionEnabled() = %v, want %v", got, tc.want)
			}
		})
	}
}

// An app can opt in alone, so one app whose operations are safe to switch on
// does not turn the conversion on for the rest.
func TestAppsConvertingLegacyAccessReturnsOnlyOptedInApps(t *testing.T) {
	t.Parallel()

	apps := map[string]*config.ProviderEntry{
		"front-porch": {LegacyAccessConversion: true},
		"slack":       {},
		"missing":     nil,
	}
	got := appsConvertingLegacyAccess(apps)
	if _, ok := got["front-porch"]; !ok || len(got) != 1 {
		t.Fatalf("appsConvertingLegacyAccess() = %v, want only front-porch", got)
	}
}
