package synology

import (
	"context"
	"testing"

	"github.com/gosnmp/gosnmp"
)

type inventoryFixture map[string]gosnmp.SnmpPDU

func (fixture inventoryFixture) Get(oids []string) (*gosnmp.SnmpPacket, error) {
	result := &gosnmp.SnmpPacket{PDUType: gosnmp.GetResponse}
	for _, oid := range oids {
		object, ok := fixture[oid]
		if !ok {
			object.Type = gosnmp.NoSuchObject
		}
		object.Name = oid
		result.Variables = append(result.Variables, object)
	}
	return result, nil
}

func (fixture inventoryFixture) GetBulk(_ []string, _ uint8, _ uint32) (*gosnmp.SnmpPacket, error) {
	return fixture.Get([]string{diskIDOID + ".0", diskIDOID + ".4", ".1.3.6.1.4.1.6574.2.1.1.3.0"})
}

func TestInventoryJoinsColumnsByOIDIndex(t *testing.T) {
	fixture := inventoryFixture{
		modelOID:             {Type: gosnmp.OctetString, Value: []byte("DS-fixture")},
		serialOID:            {Type: gosnmp.OctetString, Value: []byte("NAS-FIXTURE")},
		dsmVersionOID:        {Type: gosnmp.OctetString, Value: []byte("DSM 7.4")},
		cpuOID:               {Type: gosnmp.Integer, Value: 0},
		memoryOID:            {Type: gosnmp.Integer, Value: 25},
		upgradeOID:           {Type: gosnmp.Integer, Value: 2},
		diskIDOID + ".0":     {Type: gosnmp.OctetString, Value: []byte("Disk 1")},
		diskIDOID + ".4":     {Type: gosnmp.OctetString, Value: []byte("M.2 Drive 1")},
		diskModelOID + ".0":  {Type: gosnmp.OctetString, Value: []byte("Matching model")},
		diskModelOID + ".4":  {Type: gosnmp.OctetString, Value: []byte("Matching model")},
		diskTypeOID + ".0":   {Type: gosnmp.OctetString, Value: []byte("SATA")},
		diskTypeOID + ".4":   {Type: gosnmp.OctetString, Value: []byte("SSD")},
		diskSerialOID + ".4": {Type: gosnmp.Integer, Value: 12345},
		diskTypeOID + ".10":  {Type: gosnmp.OctetString, Value: []byte("HDD")},
	}
	inv, utilization := readDetails(context.Background(), fixture, []Metric{
		{Labels: map[string]string{"disk_index": "10"}},
		{Labels: map[string]string{"disk_index": "4"}},
	})
	if inv == nil || inv.Model != "DS-fixture" || inv.Serial != "NAS-FIXTURE" || inv.DSMVersion != "DSM 7.4" ||
		inv.UpgradeStatus == nil || *inv.UpgradeStatus != 2 {
		t.Fatalf("unexpected system inventory: %+v", inv)
	}
	if len(utilization) != 2 || utilization[0].Name != "cpu_used_percent" || utilization[0].Value != 0 ||
		utilization[1].Name != "memory_used_percent" || utilization[1].Value != 25 ||
		utilization[0].Unit != "%" || utilization[1].Unit != "%" {
		t.Fatalf("unexpected utilization metrics: %+v", utilization)
	}
	if len(inv.Disks) != 3 || inv.Disks[0].Index != "0" || inv.Disks[0].Type != "SATA" || inv.Disks[0].Serial != "" ||
		inv.Disks[1].Index != "4" || inv.Disks[1].ID != "M.2 Drive 1" || inv.Disks[1].Type != "SSD" || inv.Disks[1].Serial != "12345" ||
		inv.Disks[2].Index != "10" || inv.Disks[2].Type != "HDD" {
		t.Fatalf("unexpected disk inventory: %+v", inv.Disks)
	}
	for _, absent := range []inventoryFixture{
		{},
		{cpuOID: {Type: gosnmp.Integer, Value: -1}, memoryOID: {Type: gosnmp.Integer, Value: 101}},
	} {
		if got, metrics := readDetails(context.Background(), absent, nil); got != nil || len(metrics) != 0 {
			t.Fatalf("unsupported fields produced inventory=%+v metrics=%+v", got, metrics)
		}
	}
}
