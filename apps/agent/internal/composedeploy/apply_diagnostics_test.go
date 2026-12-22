package composedeploy

import (
	"io"
	"strings"
	"testing"
)

func TestApplyFailureReportsOnlySafeDockerDetails(t *testing.T) {
	short := "qmcgaw/gluetun:latest@sha256:" + strings.Repeat("a", 64)
	image := "docker.io/" + short
	images := map[string]string{"gluetun": image}
	for _, tc := range []struct {
		name, stderr, want, readiness string
	}{
		{"daemon error", "Error response from daemon: No such image: " + image, image, ""},
		{"progress error", " Container gluetun Error response from daemon: No such image: " + short + "\r\n", image, ""},
		{"different registry", "Error response from daemon: No such image: registry.example/" + short, "Docker could not find an image", ""},
		{"unreviewed image", "Error response from daemon: No such image: secret", "Docker could not find an image", ""},
		{"health failure", "dependency failed to start: container secret is unhealthy", "Compose reported an unhealthy container", "compose-wait-failed"},
		{"published port conflict", "failed to bind host port for secret: address already in use", "host address or port is already in use", ""},
		{"container name conflict", "The container name \"secret\" is already in use by container 1", "name is already in use", ""},
		{"missing bind source", "invalid mount config for type \"bind\": bind source path does not exist: secret", "the source path does not exist", ""},
		{"unknown failure", "unexpected error containing a secret", "Compose failed during startup or its readiness check", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			message, readiness := describeApplyFailure(tc.stderr, images)
			if !strings.Contains(message, tc.want) || strings.Contains(message, "secret") || readiness != tc.readiness {
				t.Fatalf("diagnostic = %q, readiness = %q", message, readiness)
			}
		})
	}
}

func TestComposeConfigAndRegistryDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		stderr, want string
		resolve      bool
	}{
		{"required variable OPENVPN_USER is missing a value: secret", "environment variable OPENVPN_USER", false},
		{"unauthorized: secret", "registry denied access", true},
		{"no matching manifest for linux/arm64: secret", "no build for this device", true},
		{"toomanyrequests: secret", "registry rate limit", true},
		{"manifest unknown: secret", "could not find the requested image", true},
		{"lookup secret: no such host", "could not reach the image registry", true},
		{"malformed config: secret", "Compose rejected the configuration", false},
	} {
		message := describeConfigFailure(tc.stderr, tc.resolve)
		if !strings.Contains(message, tc.want) || strings.Contains(message, "secret") {
			t.Errorf("got %q, want diagnostic containing %q without raw output", message, tc.want)
		}
	}
}

func TestApplyDiagnosticsKeepsBoundedTail(t *testing.T) {
	var diagnostics applyDiagnostics
	progress := strings.Repeat("progress\n", 20000)
	if n, err := io.WriteString(&diagnostics, progress); n != len(progress) || err != nil {
		t.Fatalf("writing progress = %d, %v", n, err)
	}
	const final = "Error response from daemon: No such image: missing\n"
	if n, err := io.WriteString(&diagnostics, final); n != len(final) || err != nil {
		t.Fatalf("writing final output = %d, %v", n, err)
	}
	if diagnostics.buf.Len() != 64<<10 || !strings.HasSuffix(diagnostics.buf.String(), final) {
		t.Fatal("diagnostics did not retain the bounded tail")
	}
}

func TestRegistryPullFailureIdentifiesReviewedServiceWithoutRawOutput(t *testing.T) {
	image := "ghcr.io/example/app@sha256:" + strings.Repeat("a", 64)
	message := describeRegistryPullFailure("db Error 429 Too Many Requests: secret", map[string]string{"db": image})
	if !strings.Contains(message, image) || !strings.Contains(message, "rate limit") || strings.Contains(message, "secret") {
		t.Fatal(message)
	}
}
