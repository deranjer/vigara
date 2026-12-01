package tplink

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
)

type Firmware struct {
	Model    string `json:"model,omitempty"`
	Hardware string `json:"hardware,omitempty"`
	Version  string `json:"version,omitempty"`
}

type PortForward struct {
	Name         string `json:"name"`
	Destination  string `json:"destination"`
	ExternalPort string `json:"externalPort"`
	InternalPort string `json:"internalPort"`
	Protocol     string `json:"protocol"`
	State        string `json:"state"`
}

type LogEntry struct {
	Time     string `json:"time,omitempty"`
	Level    string `json:"level,omitempty"`
	Category string `json:"category,omitempty"`
	Message  string `json:"message,omitempty"`
}

func (c *Client) readDetails(ctx context.Context, session *routerSession, snapshot *Snapshot, nodes []meshNodeResponse) error {
	var issues []error
	read := func(section, path, operation string, result any) bool {
		if err := c.encrypted(ctx, session, path, "operation="+operation, result); err != nil {
			issues = append(issues, fmt.Errorf("%s: %w", section, err))
			return false
		}
		return true
	}
	var firmware struct {
		Model    string `json:"model"`
		Hardware string `json:"hardware_version"`
		Version  string `json:"firmware_version"`
	}
	if snapshot.Router != nil && snapshot.Router.WANIPv4 == "" {
		var wan struct {
			IP string `json:"wan_ipv4_ipaddr"`
		}
		if read("WAN IPv4", "/admin/network?form=status_ipv4", "read", &wan) {
			snapshot.Router.WANIPv4 = observedIP(wan.IP)
		}
	}
	if read("Router firmware", "/admin/firmware?form=upgrade", "read", &firmware) {
		snapshot.Firmware = &Firmware{Model: firmware.Model, Hardware: firmware.Hardware, Version: firmware.Version}
	}
	if len(nodes) != 0 {
		var versions []struct {
			MAC     string `json:"mac"`
			Version string `json:"version"`
		}
		if read("EasyMesh firmware", "/admin/firmware?form=slave_cmd", "slave_get_info", &versions) {
			byMAC := make(map[string]string, len(versions))
			for _, node := range versions {
				if mac, err := net.ParseMAC(node.MAC); err == nil {
					byMAC[mac.String()] = node.Version
				}
			}
			for i, node := range nodes {
				if mac, err := net.ParseMAC(node.MAC); err == nil {
					snapshot.Mesh[i].Firmware = byMAC[mac.String()]
				}
			}
		}
	}
	var forwards routerRows[struct {
		Name     string          `json:"name"`
		IP       string          `json:"ipaddr"`
		External json.RawMessage `json:"external_port"`
		Internal json.RawMessage `json:"internal_port"`
		Protocol string          `json:"protocol"`
		State    json.RawMessage `json:"enable"`
	}]
	if read("Port forwards", "/admin/nat?form=vs", "load", &forwards) {
		snapshot.PortForwards = make([]PortForward, 0, min(len(forwards), 128))
		for _, item := range forwards[:min(len(forwards), 128)] {
			snapshot.PortForwards = append(snapshot.PortForwards, PortForward{
				Name: limited(item.Name, 128), Destination: observedIP(item.IP),
				ExternalPort: scalar(item.External), InternalPort: scalar(item.Internal),
				Protocol: strings.ToUpper(item.Protocol), State: scalar(item.State),
			})
		}
	}
	var logs routerRows[struct {
		Time    json.RawMessage `json:"time"`
		Level   json.RawMessage `json:"level"`
		Type    json.RawMessage `json:"type"`
		Content string          `json:"content"`
		Message string          `json:"message"`
		Log     string          `json:"log"`
	}]
	if read("System log", "/admin/syslog?form=log", "load", &logs) {
		snapshot.SystemLog = make([]LogEntry, 0, min(len(logs), 50))
		for _, item := range logs[:min(len(logs), 50)] {
			message := item.Content
			if message == "" {
				message = item.Message
			}
			if message == "" {
				message = item.Log
			}
			snapshot.SystemLog = append(snapshot.SystemLog, LogEntry{
				Time: limited(scalar(item.Time), 64), Level: limited(scalar(item.Level), 32),
				Category: limited(scalar(item.Type), 64), Message: limited(message, 512),
			})
		}
	}
	return errors.Join(issues...)
}

// The router may wrap tables or return an empty object for an empty table.
type routerRows[T any] []T

func (r *routerRows[T]) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) != 0 && data[0] == '{' {
		var wrapped map[string]json.RawMessage
		if err := json.Unmarshal(data, &wrapped); err != nil {
			return err
		}
		if len(wrapped) == 0 {
			*r = []T{}
			return nil
		}
		for _, key := range []string{"list", "data", "logs", "log"} {
			if value := bytes.TrimSpace(wrapped[key]); len(value) != 0 && value[0] == '[' {
				return json.Unmarshal(value, (*[]T)(r))
			}
		}
		return errors.New("router response did not contain a table")
	}
	return json.Unmarshal(data, (*[]T)(r))
}

func observedIP(value string) string {
	host, _, _ := strings.Cut(value, "/")
	ip, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil || ip.IsUnspecified() || ip.Zone() != "" {
		return ""
	}
	return ip.String()
}

func limited(value string, size int) string {
	if len(value) <= size {
		return value
	}
	return strings.ToValidUTF8(value[:size], "")
}
