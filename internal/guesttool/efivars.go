package guesttool

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/misakano7545/OpenTCI/internal/common"
)

// Opaque variables are stored under the EFI global variable GUID with the
// non-volatile / boot-service / runtime attribute bits set.
const (
	efiVarGUID = "8be4df61-93ca-11d2-aa0d-00e098032b8c"
	efiVarAttr = 0x07
)

// efivarDir returns the efivarfs mount point (tests point it at a temp dir).
func (a *Agent) efivarDir() string {
	return common.Env("OTCI_GT_EFIVARS_DIR", "/sys/firmware/efi/efivars")
}

func efiVarPath(dir, name string) string {
	return filepath.Join(dir, name+"-"+efiVarGUID)
}

func readEFIVarValue(dir, name string) (string, bool) {
	b, err := os.ReadFile(efiVarPath(dir, name))
	if err != nil || len(b) < 4 {
		return "", false
	}
	return strings.TrimRight(string(b[4:]), "\x00"), true
}

func writeEFIVarValue(dir, name, value string) error {
	path := efiVarPath(dir, name)
	data := append([]byte{efiVarAttr, 0, 0, 0}, []byte(value)...)
	// efivarfs entries are commonly immutable until removed and recreated.
	_ = os.Remove(path)
	return os.WriteFile(path, data, 0o644)
}

// removeDiffFiles deletes delta/overlay files written above the base image.
func (a *Agent) removeDiffFiles() (int, error) {
	entries, err := os.ReadDir(a.cfg.DiskDir)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	removed := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		n := strings.ToLower(e.Name())
		if strings.HasSuffix(n, ".diff") || strings.HasSuffix(n, ".diff.qcow2") || strings.HasSuffix(n, ".delta") || strings.HasPrefix(n, "diff_") {
			if err := os.Remove(filepath.Join(a.cfg.DiskDir, e.Name())); err == nil {
				removed++
			}
		}
	}
	return removed, nil
}

// RunRestoreApply finishes a pending reset: diff files are removed and the
// pending flag is cleared. Used by the boot script and the CLI.
func (a *Agent) RunRestoreApply() (map[string]any, error) {
	removed, err := a.removeDiffFiles()
	if err != nil {
		return nil, err
	}
	flag := filepath.Join(a.cfg.CowDir, ".tci_pending_reset")
	had := common.PathExists(flag)
	_ = os.Remove(flag)
	return map[string]any{"success": true, "deletedDiffs": removed, "hadPendingReset": had, "efivars": a.efiVars()}, nil
}

// EFIVars returns the effective variable map (firmware + JSON mirror).
func (a *Agent) EFIVars() map[string]string { return a.efiVars() }

// EFIVar reads a single variable.
func (a *Agent) EFIVar(name string) (string, bool) {
	v, ok := a.efiVars()[name]
	return v, ok
}

// SetEFIVar writes a variable to efivarfs (when mounted) and the JSON mirror.
func (a *Agent) SetEFIVar(name, value string) error { return a.setEfiVar(name, value) }
