package guesttool

import (
	"fmt"
	"os"
	"strings"

	"github.com/misakano7545/OpenTCI/internal/common"
)

// Desktop operating modes: linked runs under a console server, standalone
// works on its own (local API/Ability only, loopback signal endpoint).
const (
	ModeLinked     = "linked"
	ModeStandalone = "standalone"
)

// normalizeMode maps user/tool input to a mode name.
func normalizeMode(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case ModeLinked, "server", "coupled", "联动":
		return ModeLinked
	case ModeStandalone, "single", "local", "单机":
		return ModeStandalone
	}
	return ""
}

// cmdlineParam returns the value of key=value on a kernel command line.
func cmdlineParam(cmdline, key string) string {
	for _, f := range strings.Fields(cmdline) {
		if strings.HasPrefix(f, key+"=") {
			return strings.TrimPrefix(f, key+"=")
		}
	}
	return ""
}

// resolveMode applies the precedence env > kernel cmdline > data-disk config >
// /etc default. linked needs a console URL; without one it falls back to
// standalone so the desktop stays usable.
func resolveMode(envMode, cmdline, dataMode, etcMode, consoleURL string) string {
	mode := normalizeMode(envMode)
	if mode == "" {
		mode = normalizeMode(cmdlineParam(cmdline, "otci.mode"))
	}
	if mode == "" {
		mode = normalizeMode(dataMode)
	}
	if mode == "" {
		mode = normalizeMode(etcMode)
	}
	if mode == "" {
		mode = ModeLinked
	}
	if mode == ModeLinked && consoleURL == "" {
		return ModeStandalone
	}
	return mode
}

func readTrimmed(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// ResolveConsoleURL finds the console server URL: env, kernel cmdline
// otci.console=, data-disk config, then /etc default.
func ResolveConsoleURL() string {
	if v := strings.TrimSpace(os.Getenv("OTCI_GT_CONSOLE_URL")); v != "" {
		return strings.TrimRight(v, "/")
	}
	cmdline := readTrimmed("/proc/cmdline")
	if v := cmdlineParam(cmdline, "otci.console"); v != "" {
		return strings.TrimRight(v, "/")
	}
	for _, p := range []string{configDir() + "/console.url", "/etc/otci/console.url"} {
		if v := readTrimmed(p); v != "" {
			return strings.TrimRight(v, "/")
		}
	}
	return ""
}

func configDir() string { return common.Env("OTCI_GT_CONFIG_DIR", "/mnt/disk/config") }

// ResolveMode resolves the effective desktop mode from environment, kernel
// cmdline and config files.
func ResolveMode() string {
	cmdline := ""
	if b, err := os.ReadFile("/proc/cmdline"); err == nil {
		cmdline = string(b)
	}
	return resolveMode(os.Getenv("OTCI_GT_MODE"), cmdline,
		readTrimmed(configDir()+"/mode"), readTrimmed("/etc/otci/mode"), ResolveConsoleURL())
}

// WriteMode persists the mode to the data disk config directory.
func WriteMode(mode string) error {
	v := normalizeMode(mode)
	if v == "" {
		return fmt.Errorf("unknown mode %q (use linked or standalone)", mode)
	}
	return common.AtomicWriteFile(configDir()+"/mode", []byte(v+"\n"), 0o644)
}
