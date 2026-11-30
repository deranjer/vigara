package synology

import (
	"context"
	"errors"
	"github.com/gosnmp/gosnmp"
	"strings"
	"time"
)

const MaxTrackedOIDs = 16

type Counter struct {
	Value uint64
	Bits  int
}

type NumericValue struct {
	Gauge   float64
	Counter *Counter
}

// ExactOID validates a single numeric OID and normalizes its leading dot.
func ExactOID(value string) (string, bool) {
	return browseOID(strings.TrimSpace(value))
}

// ReadNumeric uses one bounded GET. Unsupported or missing instances are absent.
func (c *Collector) ReadNumeric(ctx context.Context, oids []string) (map[string]NumericValue, error) {
	if len(oids) == 0 || len(oids) > MaxTrackedOIDs {
		return nil, errors.New("invalid SNMP tracking batch size")
	}
	client, ok := c.client.(*goSNMPClient)
	if !ok {
		return nil, errors.New("SNMP client is unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	session, err := client.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer session.Conn.Close()
	stopCancel := context.AfterFunc(ctx, func() { _ = session.Conn.Close() })
	defer stopCancel()
	values := inventoryValues(session, oids)
	if values == nil {
		return nil, errors.New("invalid SNMP tracking response")
	}
	readings := make(map[string]NumericValue, len(values))
	for oid, value := range values {
		if numeric, ok := numericValue(value); ok {
			readings[oid] = numeric
		}
	}
	return readings, nil
}

func numericValue(item gosnmp.SnmpPDU) (NumericValue, bool) {
	switch item.Type {
	case gosnmp.Integer:
		value, ok := item.Value.(int)
		return NumericValue{Gauge: float64(value)}, ok
	case gosnmp.Gauge32, gosnmp.Uinteger32, gosnmp.TimeTicks, gosnmp.Counter32, gosnmp.Counter64:
		var value uint64
		switch raw := item.Value.(type) {
		case uint:
			value = uint64(raw)
		case uint32:
			value = uint64(raw)
		case uint64:
			value = raw
		default:
			return NumericValue{}, false
		}
		switch item.Type {
		case gosnmp.Counter32:
			return NumericValue{Counter: &Counter{Value: value, Bits: 32}}, true
		case gosnmp.Counter64:
			return NumericValue{Counter: &Counter{Value: value, Bits: 64}}, true
		default:
			return NumericValue{Gauge: float64(value)}, true
		}
	default:
		return NumericValue{}, false
	}
}
