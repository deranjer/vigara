package synology

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/deranjer/vigara/internal/protocol"
	"github.com/gosnmp/gosnmp"
)

const (
	systemRoot    = ".1.3.6.1.4.1.6574.1"
	diskRoot      = ".1.3.6.1.4.1.6574.2.1.1"
	modelOID      = systemRoot + ".5.1.0"
	serialOID     = systemRoot + ".5.2.0"
	dsmVersionOID = systemRoot + ".5.3.0"
	upgradeOID    = systemRoot + ".5.4.0"
	cpuOID        = systemRoot + ".7.1.0"
	memoryOID     = systemRoot + ".7.2.0"
	diskIDOID     = diskRoot + ".2"
	diskModelOID  = diskRoot + ".3"
	diskTypeOID   = diskRoot + ".4"
	diskNameOID   = diskRoot + ".12"
	diskSerialOID = diskRoot + ".14"
)

type inventoryReader interface {
	bulkReader
	Get([]string) (*gosnmp.SnmpPacket, error)
}

// Details reads optional inventory and utilization OIDs after the primary health poll.
// Missing or unsupported objects leave fields empty and do not affect health.
func (c *Collector) Details(ctx context.Context, metrics []Metric) (*protocol.SynologyInventory, []Metric) {
	client, ok := c.client.(*goSNMPClient)
	if !ok {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	session, err := client.connect(ctx)
	if err != nil {
		return nil, nil
	}
	defer session.Conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = session.Conn.Close() })
	defer stop()
	return readDetails(ctx, session, metrics)
}

func readDetails(ctx context.Context, session inventoryReader, metrics []Metric) (*protocol.SynologyInventory, []Metric) {
	values := inventoryValues(session, []string{modelOID, serialOID, dsmVersionOID, upgradeOID, cpuOID, memoryOID})
	inventory := protocol.SynologyInventory{
		Model: inventoryText(values[modelOID]), Serial: inventoryText(values[serialOID]), DSMVersion: inventoryText(values[dsmVersionOID]),
		UpgradeStatus: inventoryInteger(values[upgradeOID], 1, 5),
	}
	var utilization []Metric
	for _, spec := range []struct{ oid, name string }{
		{cpuOID, "cpu_used_percent"},
		{memoryOID, "memory_used_percent"},
	} {
		if value := inventoryInteger(values[spec.oid], 0, 100); value != nil {
			utilization = append(utilization, Metric{Name: spec.name, Value: float64(*value), Unit: "%"})
		}
	}
	positions := map[string]string{}
	// Disk status/temperature normally identify the rows without walking every column.
	for _, metric := range metrics {
		index := metric.Labels["disk_index"]
		if validDiskIndex(index) {
			positions[index] = ""
		}
	}
	// diskID also identifies drives on firmware that omits status or temperature.
	if page, err := walkPage(ctx, session, diskIDOID, diskIDOID); err == nil {
		for _, row := range page.Rows {
			index := strings.TrimPrefix(row.OID, diskIDOID+".")
			if validDiskIndex(index) && row.Type == gosnmp.OctetString.String() && !row.Truncated {
				positions[index] = printableInventoryText(row.Value)
			}
		}
	}
	indexes := make([]string, 0, len(positions))
	for index := range positions {
		indexes = append(indexes, index)
	}
	sort.Slice(indexes, func(i, j int) bool { return oidLess(diskIDOID+"."+indexes[i], diskIDOID+"."+indexes[j]) })
	indexes = indexes[:min(len(indexes), maxDisks)]

	// At most four drives per GET keeps requests within the collector's 16-OID limit.
	for first := 0; first < len(indexes) && ctx.Err() == nil; first += 4 {
		batch := indexes[first:min(first+4, len(indexes))]
		oids := make([]string, 0, len(batch)*4)
		for _, index := range batch {
			suffix := "." + index
			oids = append(oids, diskModelOID+suffix, diskTypeOID+suffix, diskNameOID+suffix, diskSerialOID+suffix)
		}
		fields := inventoryValues(session, oids)
		for _, index := range batch {
			suffix := "." + index
			row := protocol.SynologyDisk{
				Index: index, ID: positions[index], Model: inventoryText(fields[diskModelOID+suffix]),
				Type: inventoryText(fields[diskTypeOID+suffix]), OSName: inventoryText(fields[diskNameOID+suffix]),
				Serial: inventorySerial(fields[diskSerialOID+suffix]),
			}
			if row.ID != "" || row.Model != "" || row.Type != "" || row.OSName != "" || row.Serial != "" {
				inventory.Disks = append(inventory.Disks, row)
			}
		}
	}
	if inventory.Model == "" && inventory.Serial == "" && inventory.DSMVersion == "" && inventory.UpgradeStatus == nil &&
		len(inventory.Disks) == 0 {
		return nil, utilization
	}
	return &inventory, utilization
}

func validDiskIndex(index string) bool {
	return len(index) <= 16 && decimalIndex(index)
}

func inventoryValues(session inventoryReader, oids []string) map[string]gosnmp.SnmpPDU {
	packet, err := session.Get(oids)
	if err != nil || packet == nil || packet.PDUType != gosnmp.GetResponse || packet.Error != gosnmp.NoError || len(packet.Variables) != len(oids) {
		return nil
	}
	values := make(map[string]gosnmp.SnmpPDU, len(oids))
	for i, item := range packet.Variables {
		if oids[i] != item.Name {
			return nil
		}
		values[item.Name] = item
	}
	return values
}

func inventoryText(item gosnmp.SnmpPDU) string {
	if item.Type == gosnmp.OctetString {
		if value, ok := item.Value.([]byte); ok {
			return printableInventoryText(string(value))
		}
	}
	return ""
}

func printableInventoryText(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 128 || !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) {
		return ""
	}
	return value
}

func inventoryInteger(item gosnmp.SnmpPDU, min, max int) *int {
	if item.Type != gosnmp.Integer {
		return nil
	}
	value, ok := item.Value.(int)
	if !ok || value < min || value > max {
		return nil
	}
	return &value
}

func inventorySerial(item gosnmp.SnmpPDU) string {
	if item.Type == gosnmp.Integer {
		if value, ok := item.Value.(int); ok && value > 0 {
			return fmt.Sprint(value)
		}
	}
	return inventoryText(item)
}
