package collector

import (
	"testing"
	"time"

	"github.com/deranjer/vigara/internal/protocol"
)

func TestDeviceTreeODROIDC4(t *testing.T) {
	for _, tt := range []struct {
		name, model, compatible string
	}{
		{name: "compatible without model", compatible: "hardkernel,odroid-c4\x00amlogic,sm1\x00"},
		{name: "mainline model", model: "Hardkernel ODROID-C4\x00"},
		{name: "older model", model: "SM1-ODROID-C4\x00"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			properties := map[string]string{
				"model": tt.model, "compatible": tt.compatible, "chosen/u-boot,version": "2025.01\x00",
			}
			h := emptyHardware()
			h.GPUs = []protocol.HardwareComponent{{Name: "PCI display"}}
			applyDeviceTreeHardware(h, func(key string) string { return properties[key] })

			if h.System == nil || h.Motherboard == nil || h.System.Model != "ODROID-C4" || h.Motherboard.Manufacturer != "Hardkernel" || h.BoardStatus != "collected" {
				t.Fatalf("unexpected board identity: system=%+v board=%+v", h.System, h.Motherboard)
			}
			if len(h.GPUs) != 2 || h.GPUs[0].Name != "PCI display" || h.GPUs[1].Name != "Arm Mali-G31 MP2 (board specification)" || h.GPUStatus != "collected" {
				t.Fatalf("unexpected graphics: %+v", h.GPUs)
			}
			if len(h.MemoryModules) != 1 || h.MemoryModules[0].CapacityBytes != 4<<30 || h.MemoryModules[0].Slot != "" || h.MemoryStatus != "collected" {
				t.Fatalf("unexpected onboard memory: %+v", h.MemoryModules)
			}
			if h.Firmware == nil || h.Firmware.Name != "U-Boot" || h.Firmware.Version != "2025.01" || h.FirmwareStatus != "collected" {
				t.Fatalf("unexpected firmware: %+v", h.Firmware)
			}
			if err := h.Validate(time.Now()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDeviceTreeDoesNotInferC4FromSharedSoC(t *testing.T) {
	properties := map[string]string{"model": "Other AMLogic board\x00", "compatible": "example,other\x00amlogic,sm1\x00"}
	h := emptyHardware()
	h.System = &protocol.HardwareComponent{Manufacturer: "SMBIOS Vendor", Model: "SMBIOS System"}
	applyDeviceTreeHardware(h, func(key string) string { return properties[key] })
	if h.System.Model != "SMBIOS System" || h.Motherboard == nil || h.Motherboard.Model != "Other AMLogic board" {
		t.Fatalf("unexpected identity: system=%+v board=%+v", h.System, h.Motherboard)
	}
	if h.Firmware != nil || len(h.GPUs) != 0 || len(h.MemoryModules) != 0 {
		t.Fatalf("unexpected hardware inferred for a different board: %+v", h)
	}
}

func TestDeviceTreePreservesSMBIOSDetails(t *testing.T) {
	h := emptyHardware()
	h.Motherboard = &protocol.HardwareComponent{Model: "Existing board", Version: "Revision 2"}
	h.Firmware = &protocol.HardwareComponent{Manufacturer: "Existing firmware", Version: "1.0"}
	h.MemoryModules = []protocol.HardwareComponent{{Slot: "Bank 0", CapacityBytes: 2 << 30}}
	properties := map[string]string{"compatible": "hardkernel,odroid-c4\x00", "chosen/u-boot,version": "2025.01\x00"}
	applyDeviceTreeHardware(h, func(key string) string { return properties[key] })
	if h.Motherboard.Model != "Existing board" || h.Motherboard.Version != "Revision 2" || h.Firmware.Version != "1.0" ||
		len(h.MemoryModules) != 1 || h.MemoryModules[0].Slot != "Bank 0" {
		t.Fatalf("SMBIOS hardware changed: %+v", h)
	}
}
