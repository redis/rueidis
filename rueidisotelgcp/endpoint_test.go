package rueidisotelgcp

import (
	"strings"
	"testing"
)

func TestGoogleEndpoint(t *testing.T) {
	for in, want := range map[string]string{
		"":                             TelemetryEndpoint,
		"  ":                           TelemetryEndpoint,
		"telemetry.googleapis.com:443": "telemetry.googleapis.com:443",
		" telemetry.googleapis.com ":   "telemetry.googleapis.com",
		"Telemetry.GoogleAPIs.com:443": "Telemetry.GoogleAPIs.com:443",
		"telemetry-myendpoint.p.googleapis.com:443": "telemetry-myendpoint.p.googleapis.com:443",
		"telemetry.us-east1.rep.googleapis.com:443": "telemetry.us-east1.rep.googleapis.com:443",
	} {
		if got, err := googleEndpoint(in); err != nil || got != want {
			t.Errorf("googleEndpoint(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"localhost:4317",
		"127.0.0.1:4317",
		"telemetry.internal.example.com:443", // Private Service Connect behind a custom DNS name
		"googleapis.com:443",
		"evilgoogleapis.com:443",
		"telemetry.googleapis.com.example.com:443",
		"https://telemetry.googleapis.com:443", // no scheme
		"http://telemetry.googleapis.com:443",
		"telemetry.googleapis.com:443/v1", // no path or query
		"telemetry.googleapis.com:443?x=1",
		"user:secret@telemetry.googleapis.com:443",
		"telemetry.googleapis.com:https",
		"telemetry.googleapis.com:", // an empty port
		"exa mple.googleapis.com:443",
	} {
		_, err := googleEndpoint(in)
		if err == nil || !strings.Contains(err.Error(), "Options.Endpoint") || strings.Contains(err.Error(), "secret") {
			t.Errorf("googleEndpoint(%q): got %v, want an error naming Options.Endpoint, without the value", in, err)
		}
	}
}
