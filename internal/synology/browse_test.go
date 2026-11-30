package synology

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/gosnmp/gosnmp"
)

type fixtureBulk func([]string, uint8, uint32) (*gosnmp.SnmpPacket, error)

func (fixture fixtureBulk) GetBulk(oids []string, nonRepeaters uint8, repetitions uint32) (*gosnmp.SnmpPacket, error) {
	return fixture(oids, nonRepeaters, repetitions)
}

func TestBrowsePaginatesWithinSubtree(t *testing.T) {
	root, cursor, err := BrowseRoots("1.3.6.1.04.1.6574", "")
	if err != nil || root != DefaultBrowseRoot || cursor != root {
		t.Fatalf("unexpected root %q and cursor %q: %v", root, cursor, err)
	}
	fixture := fixtureBulk(func(oids []string, nonRepeaters uint8, repetitions uint32) (*gosnmp.SnmpPacket, error) {
		var position int
		if len(oids) != 1 || nonRepeaters != 0 || repetitions > 8 {
			t.Fatal("unexpected GETBULK request")
		}
		if oids[0] != root {
			if _, err := fmt.Sscanf(oids[0], root+".%d", &position); err != nil {
				t.Fatal(err)
			}
		}
		var values []gosnmp.SnmpPDU
		for i := 0; i < int(repetitions); i++ {
			position++
			oid := fmt.Sprintf("%s.%d", root, position)
			if position > 33 {
				oid = ".1.3.6.1.4.1.6575.1"
			}
			values = append(values, gosnmp.SnmpPDU{Name: oid, Type: gosnmp.OctetString, Value: []byte("hello")})
		}
		return &gosnmp.SnmpPacket{PDUType: gosnmp.GetResponse, Variables: values}, nil
	})
	first, err := walkPage(context.Background(), fixture, root, cursor)
	if err != nil || len(first.Rows) != 32 || first.Next != root+".32" || first.Rows[0].Value != "hello" {
		t.Fatalf("unexpected first page %+v, %v", first, err)
	}
	second, err := walkPage(context.Background(), fixture, root, first.Next)
	if err != nil || len(second.Rows) != 1 || second.Next != "" || second.Rows[0].OID != root+".33" {
		t.Fatalf("unexpected next page %+v, %v", second, err)
	}
	if _, _, err := BrowseRoots(root, ".1.3.6.1.4.1.6575.1"); err == nil {
		t.Fatal("accepted a cursor belonging to another subtree")
	}
}

func TestBrowseFormatsBinaryAndBoundsValues(t *testing.T) {
	if text, truncated := formatBrowseValue([]byte{0, 255}); text != "0x00ff" || truncated {
		t.Fatalf("unexpected binary value %q, %v", text, truncated)
	}
	if text, truncated := formatBrowseValue([]byte(strings.Repeat("a", 1024))); len(text) != 512 || !truncated {
		t.Fatalf("unexpected long value length %d, %v", len(text), truncated)
	}
}
