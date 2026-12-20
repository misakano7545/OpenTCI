package guesttool

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/misakano7545/OpenTCI/internal/common"
)

// TCI client keeps two OS slots; the active slot is the image booted next.
const (
	Slot1 = "os1"
	Slot2 = "os2"
)

func normalizeSlot(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case Slot1, "1":
		return Slot1
	case Slot2, "2":
		return Slot2
	}
	return ""
}

func diskDir() string { return common.Env("OTCI_GT_DISK_DIR", "/mnt/disk") }

// SlotImage returns the QCOW2 path of a slot.
func SlotImage(slot string) string { return filepath.Join(diskDir(), slot+".qcow2") }

func slotPresent(slot string) bool { return common.PathExists(SlotImage(slot)) }

// ActiveSlot returns the configured slot, falling back to the other slot when
// only it has an image, and to os1 when neither exists.
func ActiveSlot() string {
	s := normalizeSlot(readTrimmed(filepath.Join(configDir(), "active-slot")))
	if s == "" {
		s = Slot1
	}
	if !slotPresent(s) {
		other := Slot2
		if s == Slot2 {
			other = Slot1
		}
		if slotPresent(other) {
			return other
		}
	}
	return s
}

// SetActiveSlot persists the slot to boot on the next start.
func SetActiveSlot(slot string) error {
	s := normalizeSlot(slot)
	if s == "" {
		return fmt.Errorf("unknown slot %q (use os1 or os2)", slot)
	}
	return common.AtomicWriteFile(filepath.Join(configDir(), "active-slot"), []byte(s+"\n"), 0o644)
}

// SlotInfo lists both slots and the active one.
func SlotInfo() map[string]any {
	return map[string]any{"active": ActiveSlot(), "os1": slotPresent(Slot1), "os2": slotPresent(Slot2)}
}
