package collector

import (
	"slices"
	"strings"

	"github.com/deranjer/vigara/internal/protocol"
)

func deviceTreeText(raw string) string {
	value, _, _ := strings.Cut(raw, "\x00")
	return hardwareText(value)
}

func applyDeviceTreeHardware(inventory *protocol.HardwareInventory, readProperty func(string) string) {
	model := deviceTreeText(readProperty("model"))
	compatible := strings.Split(readProperty("compatible"), "\x00")
	odroidC4 := slices.Contains(compatible, "hardkernel,odroid-c4") ||
		strings.EqualFold(model, "Hardkernel ODROID-C4") || strings.EqualFold(model, "SM1-ODROID-C4")
	board := protocol.HardwareComponent{Model: model}
	if odroidC4 {
		board.Manufacturer = "Hardkernel"
		board.Model = "ODROID-C4"
	}

	if board.Model != "" {
		fillMissingBoardIdentity(&inventory.System, board)
		fillMissingBoardIdentity(&inventory.Motherboard, board)
		inventory.BoardStatus = "collected"
	}
	if inventory.Firmware == nil {
		if version := deviceTreeText(readProperty("chosen/u-boot,version")); version != "" {
			inventory.Firmware = &protocol.HardwareComponent{Name: "U-Boot", Version: version}
			inventory.FirmwareStatus = "collected"
		}
	}

	// The exact board ID identifies fixed onboard hardware even if the GPU
	// driver is absent or the firmware exposes no SMBIOS memory records.
	if odroidC4 && inventory.Environment == nil {
		if len(inventory.GPUs) < 16 {
			inventory.GPUs = append(inventory.GPUs, protocol.HardwareComponent{Name: "Arm Mali-G31 MP2 (board specification)"})
			inventory.GPUStatus = "collected"
		}
		if len(inventory.MemoryModules) == 0 {
			inventory.MemoryModules = []protocol.HardwareComponent{{Name: "Onboard DDR4 (board specification)", CapacityBytes: 4 << 30}}
			inventory.MemoryStatus = "collected"
		}
	}
}

func fillMissingBoardIdentity(component **protocol.HardwareComponent, board protocol.HardwareComponent) {
	if *component == nil {
		*component = &board
		return
	}
	if (*component).Model == "" {
		(*component).Model = board.Model
		if (*component).Manufacturer == "" {
			(*component).Manufacturer = board.Manufacturer
		}
	}
}
