package protocol

import "time"

const MaxTelemetryRequestBytes = 1 << 20

// TelemetrySnapshot is a point-in-time host report. Its ID is generated once
// and retained in the agent's bounded offline queue until the server accepts it.
type TelemetrySnapshot struct {
	Processes        *ProcessSample     `json:"processes,omitempty"`
	Cores            []int              `json:"cores,omitempty"`
	ProtocolVersion  string             `json:"protocolVersion"`
	ID               string             `json:"id"`
	AgentID          string             `json:"agentId"`
	ObservedAt       time.Time          `json:"observedAt"`
	Synology         *SynologyInventory `json:"synology,omitempty"`
	Host             HostSummary        `json:"host"`
	Metrics          []TelemetryMetric  `json:"metrics"`
	DockerContainers []DockerContainer  `json:"dockerContainers,omitempty"`
	Capabilities     []string           `json:"capabilities"`
	Errors           []CollectionError  `json:"errors,omitempty"`
}

// DockerContainer is bounded inventory metadata from an explicitly enabled
// read-only Docker collector. Environment variables and container config are
// deliberately excluded.
type DockerContainer struct {
	Project string `json:"project,omitempty"`
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Image   string `json:"image,omitempty"`
	State   string `json:"state"`
}

type TelemetrySnapshotBatch struct {
	ProtocolVersion string              `json:"protocolVersion"`
	AgentID         string              `json:"agentId"`
	Snapshots       []TelemetrySnapshot `json:"snapshots"`
}

type HostSummary struct {
	HardwareInventory *HardwareInventory `json:"hardwareInventory,omitempty"`
	OS                string             `json:"os"`
	OSVersion         string             `json:"osVersion,omitempty"`
	Architecture      string             `json:"architecture"`
	AgentVersion      string             `json:"agentVersion"`
	CPUModel          string             `json:"cpuModel,omitempty"`
	LogicalCPUs       int                `json:"logicalCpus,omitempty"`
	TotalMemoryByte   uint64             `json:"totalMemoryBytes,omitempty"`
	UptimeSeconds     uint64             `json:"uptimeSeconds,omitempty"`
}

type TelemetryMetric struct {
	Name   string            `json:"name"`
	Value  float64           `json:"value"`
	Unit   string            `json:"unit"`
	Labels map[string]string `json:"labels,omitempty"`
}

type CollectionError struct {
	Capability string `json:"capability"`
	Message    string `json:"message"`
}

// SynologyInventory holds optional fields from a server-polled NAS.
type SynologyInventory struct {
	Model         string         `json:"model,omitempty"`
	Serial        string         `json:"serial,omitempty"`
	DSMVersion    string         `json:"dsmVersion,omitempty"`
	UpgradeStatus *int           `json:"upgradeStatus,omitempty"`
	Disks         []SynologyDisk `json:"disks,omitempty"`
}

type SynologyDisk struct {
	Index  string `json:"index"`
	ID     string `json:"id,omitempty"`
	Model  string `json:"model,omitempty"`
	Type   string `json:"type,omitempty"`
	Serial string `json:"serial,omitempty"`
	OSName string `json:"osName,omitempty"`
}
