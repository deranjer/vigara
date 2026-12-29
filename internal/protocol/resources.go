package protocol

import "time"

const MethodProcesses = "host.processes"

func init() { channelMethodTiers[MethodProcesses] = "" }

// CPU is percent of one logical CPU, unlike the host capacity metrics.
// Missing CPU means there was no previous observation for this process.
type Process struct {
	PID       int      `json:"pid"`
	Name      string   `json:"name"`
	User      string   `json:"user"`
	Started   int64    `json:"started"`
	CPU       *float64 `json:"cpu,omitempty"`
	RSS       uint64   `json:"rss"`
	Container string   `json:"container,omitempty"`
}

type ProcessSample struct {
	ObservedAt time.Time `json:"observedAt"`
	Rows       []Process `json:"rows"`
	Partial    bool      `json:"partial,omitempty"`
	Spike      bool      `json:"spike,omitempty"`
}
