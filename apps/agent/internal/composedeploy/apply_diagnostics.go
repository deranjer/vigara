package composedeploy

import (
	"bytes"
	"fmt"
	"strings"
)

type applyDiagnostics struct {
	buf bytes.Buffer
}

func (d *applyDiagnostics) Write(p []byte) (int, error) {
	const limit = 64 << 10
	n := len(p)
	if n >= limit {
		d.buf.Reset()
		p = p[n-limit:]
	} else if overflow := d.buf.Len() + n - limit; overflow > 0 {
		d.buf.Next(overflow)
	}
	_, _ = d.buf.Write(p)
	return n, nil
}

// Report fixed descriptions. Include a reference only when it matches the reviewed release.
func describeApplyFailure(stderr string, images map[string]string) (message, readiness string) {
	const missing = "Error response from daemon: No such image: "
	missingImage, unhealthy := false, false
	for line := range strings.SplitSeq(stderr, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Container ") {
			_, rest, _ := strings.Cut(line[len("Container "):], " ")
			line = rest
		}
		if ref, found := strings.CutPrefix(line, missing); found {
			missingImage = true
			for _, image := range images {
				short := image
				if dockerHub, ok := strings.CutPrefix(image, "docker.io/"); ok {
					short = strings.TrimPrefix(dockerHub, "library/")
				}
				if ref == image || ref == short {
					return fmt.Sprintf("Docker could not find the reviewed image %q on this device. Retry with image pulling enabled.", image), ""
				}
			}
		}
		if (strings.HasPrefix(line, "container ") || strings.HasPrefix(line, "dependency failed to start: container ")) && strings.HasSuffix(line, " is unhealthy") {
			unhealthy = true
		}
	}
	if missingImage {
		return "Docker could not find an image on this device. Retry with image pulling enabled.", ""
	}
	if unhealthy {
		return "Compose reported an unhealthy container. Check this stack's container health and logs.", "compose-wait-failed"
	}
	return "Compose failed during startup or its readiness check. Inspect this stack's containers and Docker events on the device.", ""
}
