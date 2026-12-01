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
