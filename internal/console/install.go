package console

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"

	"github.com/misakano7545/OpenTCI/internal/common"
)

// installState tracks the live "install system to local disk" flow that the
// console serves while booted from the ISO (no /etc/otci/installed marker).
type installState struct {
	mu      sync.Mutex
	running bool
	done    bool
	failed  string
	disk    string
	started string
	log     []string
}

func (s *Server) installedMarker() string {
	return common.Env("OTCI_INSTALLED_MARKER", "/etc/otci/installed")
}

func (s *Server) installed() bool {
	// Non-Linux builds (local tests, Windows dev) keep serving the normal UI.
	return runtime.GOOS != "linux" || common.PathExists(s.installedMarker())
}

func (s *Server) serveInstallPage(w http.ResponseWriter, r *http.Request) {
	b, err := webFS.ReadFile("web/install.html")
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write(b)
}

// tryInstall answers the installer page and /install/api/* before the normal
// console routing so a freshly booted live system opens the install wizard at
// "/" without a login. Returns true when the request was handled.
func (s *Server) tryInstall(w http.ResponseWriter, r *http.Request) bool {
	if runtime.GOOS != "linux" {
		return false
	}
	p := r.URL.Path
	installed := s.installed()
	if strings.HasPrefix(p, "/install/api/") {
		if installed {
			common.Fail(w, http.StatusConflict, "409001", errors.New("系统已安装到本地磁盘"))
			return true
		}
		switch {
		case p == "/install/api/disks" && r.Method == http.MethodGet:
			disks := installDisks()
			common.OK(w, map[string]any{"disks": disks, "total": len(disks)})
		case p == "/install/api/status" && r.Method == http.MethodGet:
			common.OK(w, s.installSnapshot())
		case p == "/install/api/start" && r.Method == http.MethodPost:
			var body struct {
				Disk string `json:"disk"`
			}
			_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body)
			if err := s.startInstall(body.Disk); err != nil {
				common.Fail(w, http.StatusBadRequest, "400001", err)
				return true
			}
			common.OK(w, s.installSnapshot())
		case p == "/install/api/reboot" && r.Method == http.MethodPost:
			if err := exec.Command("reboot").Start(); err != nil {
				common.Fail(w, http.StatusInternalServerError, "500000", err)
				return true
			}
			common.OK(w, map[string]any{"success": true})
		default:
			common.Fail(w, http.StatusNotFound, "404000", errors.New("unknown install api"))
		}
		return true
	}
	if installed {
		if p == "/install" || p == "/install/" {
			http.Redirect(w, r, "/", http.StatusFound)
			return true
		}
		return false
	}
	if p == "/" || p == "/index.html" || p == "/install" || p == "/install/" {
		s.serveInstallPage(w, r)
		return true
	}
	return false
}

// installDisks lists whole block devices from /sys/block, skipping virtual and
// read-only devices.
func installDisks() []map[string]any {
	out := []map[string]any{}
	entries, err := os.ReadDir("/sys/block")
	if err != nil {
		return out
	}
	for _, e := range entries {
		name := e.Name()
		switch {
		case strings.HasPrefix(name, "loop"), strings.HasPrefix(name, "ram"),
			strings.HasPrefix(name, "zram"), strings.HasPrefix(name, "dm-"),
			strings.HasPrefix(name, "md"), strings.HasPrefix(name, "nbd"),
			strings.HasPrefix(name, "sr"):
			continue
		}
		base := "/sys/block/" + name
		sectors, _ := readInt(strings.TrimSpace(base + "/size"))
		removable := readSysText(base+"/removable") == "1"
		out = append(out, map[string]any{
			"logicalName": "/dev/" + name,
			"name":        name,
			"size":        sectors * 512,
			"model":       readSysText(base + "/device/model"),
			"vendor":      readSysText(base + "/device/vendor"),
			"isNvme":      strings.HasPrefix(name, "nvme"),
			"removable":   removable,
		})
	}
	return out
}

func readSysText(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func readInt(s string) (int64, bool) {
	var n int64
	if s == "" {
		return 0, false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int64(c-'0')
	}
	return n, true
}

// installLogWriter appends command output lines to the task log while keeping
// the snapshot bounded.
type installLogWriter struct{ s *Server }

func (w installLogWriter) Write(p []byte) (int, error) {
	w.s.install.mu.Lock()
	defer w.s.install.mu.Unlock()
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if line == "" {
			continue
		}
		w.s.install.log = append(w.s.install.log, line)
	}
	if n := len(w.s.install.log); n > 500 {
		w.s.install.log = w.s.install.log[n-500:]
	}
	return len(p), nil
}

func (s *Server) startInstall(disk string) error {
	if disk == "" || !strings.HasPrefix(disk, "/dev/") || strings.ContainsAny(disk, " \t\n;&|\\'\"`$") {
		return errors.New("无效的目标磁盘")
	}
	st, err := os.Stat(disk)
	if err != nil || st.Mode()&os.ModeDevice == 0 {
		return errors.New("目标磁盘不存在")
	}
	s.install.mu.Lock()
	if s.install.running {
		s.install.mu.Unlock()
		return errors.New("安装正在进行中")
	}
	s.install = installState{running: true, disk: disk, started: common.Now()}
	s.install.mu.Unlock()
	go func() {
		cmd := exec.Command("otci-install", "--yes", disk)
		w := installLogWriter{s: s}
		cmd.Stdout = w
		cmd.Stderr = w
		err := cmd.Run()
		s.install.mu.Lock()
		s.install.running = false
		if err != nil {
			s.install.failed = err.Error()
		} else {
			s.install.done = true
		}
		s.install.mu.Unlock()
	}()
	return nil
}

func (s *Server) installSnapshot() map[string]any {
	s.install.mu.Lock()
	defer s.install.mu.Unlock()
	logs := append([]string(nil), s.install.log...)
	return map[string]any{
		"running": s.install.running, "done": s.install.done, "failed": s.install.failed,
		"disk": s.install.disk, "startedAt": s.install.started, "log": logs,
	}
}
