package stacks

import (
	"context"
	"errors"
	"regexp"

	"github.com/deranjer/vigara/apps/api/internal/channel"
	"github.com/deranjer/vigara/internal/protocol"
	"github.com/deranjer/vigara/internal/stack"
	"github.com/deranjer/vigara/internal/stackgit"
)

var releaseImagePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*@sha256:[0-9a-f]{64}$`)

func validReleaseImages(images map[string]string, services []string) bool {
	if len(images) == 0 || len(images) > 256 || len(images) != len(services) {
		return false
	}
	seen := map[string]bool{}
	for _, service := range services {
		if service == "" || seen[service] || len(service) > 128 || !releaseImagePattern.MatchString(images[service]) {
			return false
		}
		seen[service] = true
	}
	return true
}

// A reply or journal belongs to this exact operation, configuration and image
// set. Old agents cannot turn an uncorrelated acknowledgement into success.
func correlatedResult(result stack.Result, s stack.Snapshot, id, token string, images map[string]string) stack.Result {
	matches := result.JobID == id && result.Commit == s.Commit && result.ConfigurationRevision == stack.ConfigurationRevision(s) && result.PlanToken == token && stack.Equal(result.Images, images)
	if result.Status != "succeeded" && result.Status != "failed" {
		if result.Status == "unknown" && result.Message != "" && matches {
			return stack.Result{Status: "unknown", Stage: "reconcile", Message: result.Message}
		}
		return stack.Result{Status: "unknown", Stage: "reconcile", Message: "The device has not confirmed a final release result."}
	}
	if !matches {
		return stack.Result{Status: "unknown", Stage: "reconcile", Message: "The device result does not match this release. Inspect the device before another deployment."}
	}
	if result.Status == "succeeded" && (result.Readiness != "compose-wait-passed" || result.Stage != "complete") {
		return stack.Result{Status: "unknown", Stage: "reconcile", Message: "The device has not confirmed release readiness."}
	}
	return result
}

func deploymentChannelFailure(err error) stack.Result {
	var device *protocol.ChannelError
	switch {
	case errors.Is(err, channel.ErrAgentOffline):
		return stack.Result{Status: "failed", Stage: "connect", Message: "The device is offline. No deployment was sent."}
	case errors.Is(err, channel.ErrAgentDisconnected):
		return stack.Result{Status: "unknown", Stage: "reconcile", Message: "The device disconnected before confirming the deployment. Reconcile the job before retrying."}
	case errors.Is(err, context.DeadlineExceeded):
		return stack.Result{Status: "unknown", Stage: "reconcile", Message: "The server timed out waiting for the device. Reconcile the job before retrying."}
	case errors.Is(err, context.Canceled):
		return stack.Result{Status: "unknown", Stage: "reconcile", Message: "The server stopped waiting for the device. Reconcile the job before retrying."}
	case errors.As(err, &device):
		switch device.Code {
		case protocol.ErrCodeUnknownMethod:
			return stack.Result{Status: "failed", Stage: "validate", Message: "The device agent does not support this deployment operation. Update the agent and retry."}
		case protocol.ErrCodeTierInsufficient, protocol.ErrCodeBadRequest, protocol.ErrCodeBusy:
			return stack.Result{Status: "failed", Stage: "validate", Message: device.Message}
		default:
			return stack.Result{Status: "unknown", Stage: "reconcile", Message: device.Message + " Reconcile the job before retrying."}
		}
	default:
		return stack.Result{Status: "unknown", Stage: "reconcile", Message: "The server could not read a final result from the device. Reconcile the job before retrying."}
	}
}

func deploymentGuardMessage(err error) string {
	var git *stackgit.CommandError
	switch {
	case errors.As(err, &git):
		return "Deployment was not sent. " + git.Error()
	case errors.Is(err, stackgit.ErrConflict), errors.Is(err, errPlacementInactive):
		return "Deployment was not sent because the stack configuration or target assignment changed. Review a fresh deployment preview."
	case errors.Is(err, stackgit.ErrNotFound):
		return "Deployment was not sent because the selected stack revision is unavailable. Check the stack repository and review a fresh preview."
	case errors.Is(err, stackgit.ErrGit):
		return "Deployment was not sent because the server could not access the stack repository. Check its Git connection."
	case errors.Is(err, context.DeadlineExceeded):
		return "Deployment was not sent because the server timed out checking the stack revision or assignment. Review and retry."
	default:
		return "Deployment was not sent because the server could not verify the current stack revision and target assignment."
	}
}
