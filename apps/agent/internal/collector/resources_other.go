//go:build !linux

package collector

import (
	"context"
	"errors"
	"github.com/deranjer/vigara/internal/protocol"
)

type resourceSampler struct{}

func (*resourceSampler) collect(context.Context, *protocol.TelemetrySnapshot) {}
func LiveProcesses(context.Context) (any, error) {
	return nil, errors.New("process monitoring requires Linux")
}
