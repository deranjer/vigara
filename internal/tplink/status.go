package tplink

import (
	"encoding/json"
	"strconv"
)

// Snapshot contains only the fields used for monitoring. A nil field means
// the corresponding response or measurement was unavailable.
type Snapshot struct {
	Router       *RouterStatus `json:"router,omitempty"`
	Mesh         []MeshNode    `json:"mesh"`
	Firmware     *Firmware     `json:"firmware,omitempty"`
	PortForwards []PortForward `json:"portForwards"`
	SystemLog    []LogEntry    `json:"systemLog"`
}

type RouterStatus struct {
	WANConnection    string `json:"wanConnection,omitempty"`
	WANIPv4          string `json:"wanIPv4,omitempty"`
	WANIPv6          string `json:"wanIPv6,omitempty"`
	WANUptimeSeconds *int   `json:"wanUptimeSeconds,omitempty"`
	WiredClients     *int   `json:"wiredClients,omitempty"`
	WiFiClients      *int   `json:"wifiClients,omitempty"`
	GuestClients     *int   `json:"guestClients,omitempty"`
}

type MeshNode struct {
	Name        string `json:"name,omitempty"`
	Model       string `json:"model,omitempty"`
	Role        string `json:"role,omitempty"`
	Status      string `json:"status,omitempty"`
	Backhaul    string `json:"backhaul,omitempty"`
	Clients     *int   `json:"clients,omitempty"`
	SignalLevel *int   `json:"signalLevel,omitempty"`
	Firmware    string `json:"firmware,omitempty"`
}

type statusResponse struct {
	Connection string          `json:"conn_type"`
	WANIPv4    string          `json:"wan_ipv4_ipaddr"`
	WANIPv6    string          `json:"wan_ipv6_ip6addr"`
	Uptime     json.RawMessage `json:"wan_ipv4_uptime"`
	Wired      json.RawMessage `json:"access_devices_wired"`
	Wireless   json.RawMessage `json:"access_devices_wireless_host"`
	Guest      json.RawMessage `json:"access_devices_wireless_guest"`
}

type meshNodeResponse struct {
	Name     string          `json:"name"`
	MAC      string          `json:"mac"`
	Model    string          `json:"model"`
	Role     string          `json:"role"`
	Status   json.RawMessage `json:"status"`
	Backhaul json.RawMessage `json:"connect_type"`
	Clients  json.RawMessage `json:"client_num"`
	Signal   json.RawMessage `json:"signal_strength"`
}

func (r statusResponse) summary() *RouterStatus {
	return &RouterStatus{
		WANConnection: r.Connection, WANIPv4: observedIP(r.WANIPv4), WANIPv6: observedIP(r.WANIPv6), WANUptimeSeconds: optionalInt(r.Uptime),
		WiredClients: countClients(r.Wired), WiFiClients: countClients(r.Wireless), GuestClients: countClients(r.Guest),
	}
}

func (n meshNodeResponse) summary() MeshNode {
	return MeshNode{
		Name: n.Name, Model: n.Model, Role: n.Role, Status: scalar(n.Status), Backhaul: scalar(n.Backhaul),
		Clients: optionalInt(n.Clients), SignalLevel: optionalInt(n.Signal),
	}
}

func scalar(raw json.RawMessage) string {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	switch v := value.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(v)
	}
	return ""
}

func optionalInt(raw json.RawMessage) *int {
	value, err := strconv.Atoi(scalar(raw))
	if err != nil || value < 0 {
		return nil
	}
	return &value
}

func countClients(raw json.RawMessage) *int {
	var clients []json.RawMessage
	if json.Unmarshal(raw, &clients) != nil || clients == nil {
		return nil
	}
	count := len(clients)
	return &count
}
