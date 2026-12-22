package composedeploy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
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
	output := strings.ToLower(stderr)
	switch {
	case strings.Contains(output, "port is already allocated"), strings.Contains(output, "address already in use"):
		return "Docker could not publish a port because the host address or port is already in use. Check the stack's published ports and the containers or processes using them.", ""
	case strings.Contains(output, "container name") && strings.Contains(output, "is already in use by container"):
		return "Docker refused to create a container because its name is already in use. Check for an existing container with the configured name.", ""
	case strings.Contains(output, "bind source path does not exist"):
		return "Docker refused a bind mount because the source path does not exist on the Docker host. Check the required bind paths below.", ""
	case strings.Contains(output, "invalid mount config for type"):
		return "Docker rejected a mount configuration. Check the stack's mount source, target, and options.", ""
	case strings.Contains(output, "cannot connect to the docker daemon"):
		return "Compose could not connect to the Docker daemon on this device. Check whether Docker is running and the agent can access it.", ""
	}
	return "Compose failed during startup or its readiness check. Inspect this stack's containers and Docker events on the device.", ""
}

func describeRegistryPullFailure(stderr string, images map[string]string) string {
	reason := registryFailure(stderr)
	if reason == "" {
		return ""
	}
	// Compose usually reports failures as '<service> Error ...' or names the
	// image directly. Only include values from the reviewed release, never raw
	// stderr (which can contain credentials and URLs).
	for line := range strings.SplitSeq(stderr, "\n") {
		line = strings.TrimSpace(line)
		if registryFailure(line) == "" {
			continue
		}
		for service, image := range images {
			if strings.HasPrefix(line, service+" Error") || strings.Contains(line, image) {
				return fmt.Sprintf("Image %q (%s): %s", service, image, reason)
			}
		}
	}
	if len(images) == 1 {
		for service, image := range images {
			return fmt.Sprintf("Image %q (%s): %s", service, image, reason)
		}
	}
	return reason
}

func registryFailure(stderr string) string {
	output := strings.ToLower(stderr)
	switch {
	case strings.Contains(output, "toomanyrequests"), strings.Contains(output, "rate limit"), strings.Contains(output, "429 too many requests"):
		return "The registry rate limit was reached. Wait for it to reset or authenticate to the registry on this device."
	case strings.Contains(output, "pull access denied"), strings.Contains(output, "unauthorized"), strings.Contains(output, "authentication required"), strings.Contains(output, "denied: requested access"):
		return "The registry denied access to an image. Check the image name and the agent's registry credentials."
	case strings.Contains(output, "no matching manifest for"), strings.Contains(output, "no match for platform"):
		return "An image has no build for this device's platform. Choose an image tag that supports the target architecture."
	case strings.Contains(output, "manifest unknown"), strings.Contains(output, "manifest not found"):
		return "The registry could not find the requested image tag or digest. Check that the image is still published and review a fresh preview."
	case strings.Contains(output, "no such host"), strings.Contains(output, "i/o timeout"), strings.Contains(output, "tls handshake timeout"), strings.Contains(output, "connection refused"):
		return "The device could not reach the image registry. Check DNS, network access, and registry availability."
	default:
		return ""
	}
}

var missingComposeVariable = regexp.MustCompile(`required variable ([A-Za-z_][A-Za-z0-9_]{0,127}) is missing a value`)

func describeConfigFailure(stderr string, resolvingImages bool) string {
	if match := missingComposeVariable.FindStringSubmatch(stderr); match != nil {
		return fmt.Sprintf("Compose requires the environment variable %s. Set it in the stack's Environment tab.", match[1])
	}
	if resolvingImages {
		if reason := registryFailure(stderr); reason != "" {
			return "Compose could not resolve the image digests. " + reason
		}
		return "Compose could not resolve the image digests. Check the image tags and registry access from this device."
	}
	return "Compose rejected the configuration. Check the Compose files and interpolation inputs in the stack editor."
}

func commandInterruption(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "The Docker command timed out on this device. Inspect the stack before retrying."
	case errors.Is(err, context.Canceled):
		return "The Docker command was canceled. Inspect the stack before retrying."
	case errors.Is(err, errDockerExecutable):
		return errDockerExecutable.Error()
	default:
		return ""
	}
}
