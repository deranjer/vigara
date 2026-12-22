package composedeploy

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/deranjer/vigara/internal/protocol"
	"github.com/deranjer/vigara/internal/stack"
)

func TestValidationFailureExposesOnlyKnownMessages(t *testing.T) {
	for _, known := range []error{
		errTarget, errCompose, errJournal, errExternalNetwork, errExternalVolume, errBindMount,
		errUnsupportedStack, errUnsupportedService, errDecryptEnvironment, errDecryptServiceEnvironment,
		errUndeclaredServiceEnvironment, stack.ErrInvalid,
	} {
		err := validationFailure(fmt.Errorf("secret environment value: %w", known))
		var channelErr *protocol.ChannelError
		if !errors.As(err, &channelErr) || channelErr.Message != known.Error() || strings.Contains(err.Error(), "secret") {
			t.Fatalf("unsafe or missing validation diagnostic: %v", err)
		}
	}
	if validationFailure(nil) != nil {
		t.Fatal("success became an error")
	}
	if validationFailure(context.Canceled) != context.Canceled {
		t.Fatal("lost cancellation")
	}
	unknown := errors.New("secret host details")
	if validationFailure(unknown) != unknown {
		t.Fatal("unknown errors must remain subject to channel sanitization")
	}
}

func TestPlanReportsManagedComposeDirectoryWhenTargetLookupFails(t *testing.T) {
	runner := &Runner{ManagedRoot: t.TempDir()}
	_, err := runner.Plan(context.Background(), testSnapshot())
	if !errors.Is(err, errTarget) {
		t.Fatalf("expected a stack target error, got %v", err)
	}
	var channelErr *protocol.ChannelError
	err = validationFailure(fmt.Errorf("secret host details: %w", err))
	if !errors.As(err, &channelErr) || channelErr.Code != protocol.ErrCodeBadRequest {
		t.Fatalf("expected a bad request diagnostic, got %v", err)
	}
	for _, detail := range []string{`stack "demo"`, fmt.Sprintf("%q", runner.ManagedRoot), "original directory containing the import records"} {
		if !strings.Contains(channelErr.Message, detail) {
			t.Errorf("diagnostic omits %q: %s", detail, channelErr.Message)
		}
	}
	if strings.Contains(channelErr.Message, "secret host details") {
		t.Fatalf("diagnostic includes wrapped error text: %s", channelErr.Message)
	}
}

func TestComposeValidationReportsInvalidBindSource(t *testing.T) {
	r := testRunner(t)
	r.runCommand = func(context.Context, string, ...string) ([]byte, error) {
		t.Fatal("bind sources must be checked before invoking Docker")
		return nil, nil
	}
	s := testSnapshot()
	s.Files["compose.yaml"] += "    volumes:\n      - type: bind\n        source: ${DATA_DIR:-/private/default}\n        target: /data\n"
	m, err := stack.Validate(s)
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.composeModel(context.Background(), s, r.Targets[s.ID], m, nil, true, nil)
	var channelErr *protocol.ChannelError
	if !errors.As(validationFailure(err), &channelErr) || channelErr.Code != protocol.ErrCodeBadRequest {
		t.Fatalf("expected a public validation error, got %v", err)
	}
	if !strings.Contains(channelErr.Message, "bind sources must use explicit absolute paths") || strings.Contains(channelErr.Message, "/private/default") {
		t.Fatalf("unsafe or missing bind diagnostic: %q", channelErr.Message)
	}
}
