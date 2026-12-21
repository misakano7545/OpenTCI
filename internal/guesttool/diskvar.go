package guesttool

import (
	"errors"
	"os"
	"strings"

	"github.com/misakano7545/OpenTCI/internal/common"
)

// Controller variable block kept on the raw disk (independent of efivarfs).
// Layout: LBA 999 (offset 999*512), 512 bytes, first 64 bytes = magic
// repeated 4 times, fields at fixed offsets relative to the block start.
// 0x100..0x200 holds an extension table so variables the firmware rejects can
// still be stored (shortcut: names/values may not contain =, NUL or newline).
const (
	diskVarSector   = 999
	diskVarSize     = 512
	diskVarMagic    = "OpenTCIVarBlock!"
	diskVarExtraOff = 0x100
	diskVarExtraTag = "EXV1\n"
)

var diskVarOffsets = map[string]int{
	"BootGuestOS":                  0x40,
	"BootGuestOSStatus":            0x41,
	"BootGuestOSCount":             0x42,
	"BootGuestOSNotRstWhileReboot": 0x43,
	"BootHostForce":                0x44,
	"BootHostForceOnce":            0x45,
	"RestoreGuestOS":               0x50,
	"RestoreGuestData":             0x51,
	"CtrlF5Status":                 0x60,
	"ActiveFlag":                   0x90,
}

func diskVarMagicBlock() []byte { return []byte(strings.Repeat(diskVarMagic, 4)) }

func diskVarDevice() string { return common.Env("OTCI_GT_DISKVAR_DEV", "") }

func readDiskVarBlock(dev string) ([]byte, bool) {
	f, err := os.Open(dev)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	buf := make([]byte, diskVarSize)
	if _, err := f.ReadAt(buf, diskVarSector*512); err != nil {
		return nil, false
	}
	if string(buf[:64]) != string(diskVarMagicBlock()) {
		return nil, false
	}
	return buf, true
}

func writeDiskVarBlock(dev string, block []byte) error {
	f, err := os.OpenFile(dev, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.WriteAt(block, diskVarSector*512)
	return err
}

func newDiskVarBlock() []byte {
	block := make([]byte, diskVarSize)
	copy(block[:64], diskVarMagicBlock())
	for n, o := range diskVarOffsets {
		if n == "ActiveFlag" {
			continue
		}
		block[o] = defaultEFIVars[n][0]
	}
	return block
}

// readDiskVarExtras decodes the "name=value\n" table stored at diskVarExtraOff.
func readDiskVarExtras(block []byte) map[string]string {
	out := map[string]string{}
	if len(block) < diskVarExtraOff+len(diskVarExtraTag) || !strings.HasPrefix(string(block[diskVarExtraOff:]), diskVarExtraTag) {
		return out
	}
	region := block[diskVarExtraOff+len(diskVarExtraTag):]
	end := 0
	for end < len(region) && region[end] != 0 {
		end++
	}
	for _, line := range strings.Split(string(region[:end]), "\n") {
		if k, v, ok := strings.Cut(line, "="); ok && k != "" {
			out[k] = v
		}
	}
	return out
}

func writeDiskVarExtras(block []byte, extras map[string]string) error {
	var b strings.Builder
	b.WriteString(diskVarExtraTag)
	for k, v := range extras {
		b.WriteString(k + "=" + v + "\n")
	}
	region := block[diskVarExtraOff:]
	if b.Len() > len(region) {
		return errors.New("diskvar block full")
	}
	clear(region)
	copy(region, b.String())
	return nil
}

// diskVars returns the variable values stored in the disk block.
func diskVars(dev string) map[string]string {
	out := map[string]string{}
	block, ok := readDiskVarBlock(dev)
	if !ok {
		return out
	}
	for name, off := range diskVarOffsets {
		if name == "ActiveFlag" {
			out[name] = "-"
			continue
		}
		out[name] = string(block[off : off+1])
	}
	for name, v := range readDiskVarExtras(block) {
		if _, fixed := diskVarOffsets[name]; !fixed {
			out[name] = v
		}
	}
	return out
}

// setDiskVar writes one variable into the disk block, initialising a blank
// block with defaults when none exists yet. Names outside the fixed controller
// layout go into the extension table so firmware-rejected variables persist.
func setDiskVar(dev, name, value string) error {
	if name == "" || value == "" || strings.ContainsAny(name, "=\x00\n") || strings.ContainsAny(value, "\x00\n") {
		return os.ErrInvalid
	}
	off, fixed := diskVarOffsets[name]
	if name == "ActiveFlag" {
		return os.ErrInvalid
	}
	block, ok := readDiskVarBlock(dev)
	if !ok {
		block = newDiskVarBlock()
	}
	if fixed {
		block[off] = value[0]
	} else {
		extras := readDiskVarExtras(block)
		extras[name] = value
		if err := writeDiskVarExtras(block, extras); err != nil {
			return err
		}
	}
	return writeDiskVarBlock(dev, block)
}

// DiskVars exposes the disk variable block for the CLI.
func DiskVars(dev string) map[string]string { return diskVars(dev) }

// SetDiskVar exposes the disk variable writer for the CLI.
func SetDiskVar(dev, name, value string) error { return setDiskVar(dev, name, value) }
