package guesttool

// BootFlags models the firmware/disk flags used by the TCI boot chain.
// Values mirror the documented on-disk ABI: 0/1/2/3/4 etc.
type BootFlags struct {
	Bootenv           string `json:"bootenv"`
	BootGuestOSStatus string `json:"BootGuestOSStatus"`
	BootGuestOS       string `json:"BootGuestOS"`
	RestoreGuestOS    string `json:"RestoreGuestOS"`
	BootHostForceOnce string `json:"BootHostForceOnce"`
	CtrlF5Status      string `json:"CtrlF5Status"`
	PendingReset      bool   `json:"pendingReset"`
}

// BootDecision is the resolved boot action for the host.
type BootDecision struct {
	Bootenv string `json:"bootenv"`
	Mode    string `json:"mode"`
	Action  string `json:"action"`
	Target  string `json:"target"`
	Reason  string `json:"reason"`
}

// DecideBootMode resolves the bootenv/EFI flags into a concrete action.
// It is a pure function so the boot scripts and tests share one table.
func DecideBootMode(f BootFlags) BootDecision {
	be := f.Bootenv
	if be == "" {
		be = "1"
	}
	d := BootDecision{Bootenv: be}
	switch be {
	case "7":
		return BootDecision{Bootenv: be, Mode: "restore", Action: "rm-all-delta-and-reboot", Target: "hostos", Reason: "restore bootenv"}
	case "3":
		return BootDecision{Bootenv: be, Mode: "installer", Action: "run-installer", Target: "hostos", Reason: "install bootenv"}
	case "2":
		return BootDecision{Bootenv: be, Mode: "update", Action: "--UpdateOS", Target: "hostos", Reason: "update bootenv"}
	case "6":
		return BootDecision{Bootenv: be, Mode: "backup", Action: "reboot", Target: "hostos", Reason: "backup bootenv"}
	case "1":
		d.Mode, d.Target = "normal", "hostos"
		if f.CtrlF5Status == "1" {
			d.Mode = "restore"
			d.Action, d.Reason = "rm-all-delta-and-reboot", "Ctrl+F5 restore hotkey"
			return d
		}
		if f.PendingReset {
			d.Action, d.Reason = "reset-terminal-boot", "pending reset flag"
			return d
		}
		if f.BootGuestOSStatus == "1" {
			d.Action, d.Reason = "--Fix", "guest OS was running"
			return d
		}
		if f.BootHostForceOnce == "1" {
			d.Action, d.Reason = "--UpdateOS", "force once update"
			return d
		}
		if f.BootGuestOS == "1" {
			d.Mode, d.Action, d.Target, d.Reason = "guestos", "boot-guestos", "guestos", "BootGuestOS=1"
			return d
		}
		d.Action, d.Reason = "--Run", "normal boot"
		return d
	}
	return BootDecision{Bootenv: be, Mode: "normal", Action: "--Run", Target: "hostos", Reason: "default bootenv"}
}

// ChooseBootTarget implements the loader decision table.
func ChooseBootTarget(f BootFlags) string {
	switch f.BootGuestOS {
	case "1":
		return "guestos"
	case "3":
		return "uefi-image-menu"
	default:
		return "hostos"
	}
}
