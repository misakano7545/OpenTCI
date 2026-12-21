package guesttool

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func base64Encode(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

func runCommand(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	return cmd.Run()
}

// runSystemCommand maps the unix reboot/poweroff verbs to shutdown.exe.
func runSystemCommand(command string) error {
	if runtime.GOOS == "windows" {
		switch command {
		case "reboot":
			return runCommand("shutdown", "/r", "/t", "0")
		case "poweroff":
			return runCommand("shutdown", "/s", "/t", "0")
		}
	}
	return runCommand(command)
}

func diskTotal(path string) int64 {
	t, _ := diskSpace(path)
	return t
}

func diskFree(path string) int64 {
	_, f := diskSpace(path)
	return f
}

// scanSoftware populates the software catalog from dpkg, apk or /usr/bin.
func (a *Agent) scanSoftware() {
	seen := map[string]bool{}
	insert := func(name, version, path string) {
		name = strings.TrimSpace(name)
		if name == "" || seen[name+"@"+version] {
			return
		}
		seen[name+"@"+version] = true
		_, _ = a.db.Exec(`INSERT OR IGNORE INTO software(name,version,path) VALUES (?,?,?)`, name, version, path)
	}
	if b, err := os.ReadFile("/var/lib/dpkg/status"); err == nil {
		var name, version string
		for _, line := range strings.Split(string(b), "\n") {
			switch {
			case strings.HasPrefix(line, "Package: "):
				name = strings.TrimSpace(strings.TrimPrefix(line, "Package: "))
			case strings.HasPrefix(line, "Version: "):
				version = strings.TrimSpace(strings.TrimPrefix(line, "Version: "))
			case line == "":
				if name != "" {
					insert(name, version, "/usr/bin/"+name)
				}
				name, version = "", ""
			}
		}
	}
	if b, err := os.ReadFile("/lib/apk/db/installed"); err == nil {
		var name, version string
		for _, line := range strings.Split(string(b), "\n") {
			switch {
			case strings.HasPrefix(line, "P:"):
				name = strings.TrimSpace(strings.TrimPrefix(line, "P:"))
			case strings.HasPrefix(line, "V:"):
				version = strings.TrimSpace(strings.TrimPrefix(line, "V:"))
			case line == "":
				if name != "" {
					insert(name, version, "/usr/bin/"+name)
				}
				name, version = "", ""
			}
		}
	}
	if len(seen) == 0 {
		if entries, err := os.ReadDir("/usr/bin"); err == nil {
			for i, e := range entries {
				if i >= 500 {
					break
				}
				if !e.IsDir() {
					insert(e.Name(), "", filepath.Join("/usr/bin", e.Name()))
				}
			}
		}
	}
}
