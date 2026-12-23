// Package guesttool implements the OpenTCI guest agent and its local ability service.
package guesttool

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/misakano7545/OpenTCI/internal/common"
)

// Config holds guest agent settings.
type Config struct {
	DataDir            string
	DiskDir            string
	ConfigDir          string
	CowDir             string
	HTTPAddr           string
	SignalAddr         string
	AbilityAddr        string
	LocalWSAddr        string
	FileAddr           string
	ConsoleURL         string
	Mode               string
	SignKey            string
	AllowSystemActions bool
	Hostname           string
	Version            string
}

// DefaultConfig builds Config from the environment.
func DefaultConfig() Config {
	host, _ := os.Hostname()
	mode := ResolveMode()
	dataDir, diskDir, configDir, cowDir := defaultGuestDirs()
	signalAddr := os.Getenv("OTCI_GT_SIGNAL_ADDR")
	if signalAddr == "" {
		if mode == ModeStandalone {
			signalAddr = "127.0.0.1:12377"
		} else {
			signalAddr = "0.0.0.0:12377"
		}
	}
	return Config{
		DataDir:            common.Env("OTCI_GT_DATA_DIR", dataDir),
		DiskDir:            common.Env("OTCI_GT_DISK_DIR", diskDir),
		ConfigDir:          common.Env("OTCI_GT_CONFIG_DIR", configDir),
		CowDir:             common.Env("OTCI_GT_COW_DIR", cowDir),
		HTTPAddr:           common.Env("OTCI_GT_HTTP_ADDR", "127.0.0.1:39601"),
		SignalAddr:         signalAddr,
		AbilityAddr:        common.Env("OTCI_GT_ABILITY_ADDR", defaultAbilityAddr()),
		LocalWSAddr:        common.Env("OTCI_GT_LOCALWS_ADDR", "127.0.0.1:12376"),
		FileAddr:           common.Env("OTCI_GT_FILE_ADDR", "0.0.0.0:12378"),
		ConsoleURL:         ResolveConsoleURL(),
		Mode:               mode,
		SignKey:            common.Env("OTCI_GT_SIGN_KEY", "opentci-console"),
		AllowSystemActions: os.Getenv("OTCI_GT_ALLOW_SYSTEM_ACTIONS") == "1",
		Hostname:           host,
		Version:            common.Env("OTCI_GT_VERSION", common.BuildVersion),
	}
}

// Agent is the guest-side daemon.
type Agent struct {
	cfg        Config
	db         *sql.DB
	httpServer *http.Server
	signalSrv  *http.Server
	abilitySrv *http.Server
	localWSSrv *http.Server
	fileSrv    *http.Server
	mu         sync.Mutex
	efiCache   map[string]string
	startedAt  time.Time

	syncMu        sync.Mutex
	syncCtxCancel context.CancelFunc
	syncID        string

	instMu      sync.Mutex
	instStage   string
	instDisk    string
	instExit    int
	instStarted time.Time
	vncSecret   string
}

// New creates an Agent and initializes its data directories.
func New(cfg Config) (*Agent, error) {
	dirs := []string{cfg.DataDir, filepath.Join(cfg.DataDir, "state"), cfg.DiskDir, cfg.ConfigDir, cfg.CowDir}
	if runtime.GOOS != "windows" {
		dirs = append(dirs, "/run/otci")
	}
	for _, d := range dirs {
		_ = os.MkdirAll(d, 0o755)
	}
	db, err := common.OpenSQLite(filepath.Join(cfg.DataDir, "software_activity.db"))
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS software(name TEXT, version TEXT, path TEXT, PRIMARY KEY(name,version));
		CREATE TABLE IF NOT EXISTS boot(id INTEGER PRIMARY KEY AUTOINCREMENT, boot_at TEXT, reason TEXT);
		CREATE TABLE IF NOT EXISTS activity(id INTEGER PRIMARY KEY AUTOINCREMENT, software TEXT, version TEXT, boot_id INTEGER, start_at TEXT, end_at TEXT, duration_ms INTEGER);`); err != nil {
		db.Close()
		return nil, err
	}
	a := &Agent{cfg: cfg, db: db, startedAt: time.Now(), efiCache: map[string]string{}}
	a.loadEfiCache()
	a.scanSoftware()
	return a, nil
}

// Close releases resources.
func (a *Agent) Close() error { return a.db.Close() }

// Config returns the effective config.
func (a *Agent) Config() Config { return a.cfg }

func (a *Agent) statePath(name string) string { return filepath.Join(a.cfg.DataDir, "state", name) }

func (a *Agent) readState(name string, out any) bool {
	b, err := os.ReadFile(a.statePath(name))
	if err != nil {
		return false
	}
	return json.Unmarshal(b, out) == nil
}

func (a *Agent) writeState(name string, v any) error {
	b, _ := json.MarshalIndent(v, "", "  ")
	return common.AtomicWriteFile(a.statePath(name), b, 0o644)
}

// ---------- EFI variables ----------

var defaultEFIVars = map[string]string{
	"BootGuestOSStatus":            "0",
	"BootGuestOS":                  "2",
	"RestoreGuestOS":               "2",
	"RestoreGuestData":             "0",
	"AutoRepairGuestOS":            "0",
	"BootGuestOSNotRstWhileReboot": "2",
	"BootHostForce":                "2",
	"BootHostForceOnce":            "2",
	"CtrlF5Status":                 "2",
	"BootGuestOSCount":             "0",
	"ActiveFlag":                   "0",
}

func (a *Agent) efiVars() map[string]string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string]string{}
	for k, v := range defaultEFIVars {
		out[k] = v
	}
	for k, v := range a.efiCache {
		out[k] = v
	}
	seen := map[string]bool{}
	if dir := a.efivarDir(); common.PathExists(dir) {
		for name := range out {
			if v, ok := readEFIVarValue(dir, name); ok {
				out[name] = v
				seen[name] = true
			}
		}
	}
	if dev := diskVarDevice(); dev != "" {
		for name, v := range diskVars(dev) {
			if !seen[name] { // efivarfs wins where it has the variable
				out[name] = v
			}
		}
	}
	return out
}

func (a *Agent) loadEfiCache() {
	var m map[string]string
	if a.readState("efivars.json", &m) && m != nil {
		a.efiCache = m
	}
}

func (a *Agent) setEfiVar(name, value string) error {
	a.mu.Lock()
	a.efiCache[name] = value
	blob := mustJSON(a.efiCache)
	a.mu.Unlock()
	err := common.AtomicWriteFile(a.statePath("efivars.json"), blob, 0o644)
	if dir := a.efivarDir(); common.PathExists(dir) {
		if werr := writeEFIVarValue(dir, name, value); werr == nil {
			_ = os.Remove(a.statePath("efivar-last-error"))
			return err
		} else {
			_ = os.WriteFile(a.statePath("efivar-last-error"), []byte(werr.Error()), 0o644)
			// Firmware may reject variables it has no template for (OVMF EINVAL);
			// fall through to the disk variable block when one is configured.
			if diskVarDevice() == "" {
				return werr
			}
		}
	}
	if dev := diskVarDevice(); dev != "" {
		if werr := setDiskVar(dev, name, value); werr != nil {
			_ = os.WriteFile(a.statePath("efivar-last-error"), []byte(werr.Error()), 0o600)
			return werr
		}
	}
	return err
}

func mustJSON(v any) []byte {
	b, _ := json.MarshalIndent(v, "", "  ")
	return b
}

// mode returns the effective mode, defaulting to standalone when unset.
func (a *Agent) mode() string {
	if a.cfg.Mode == ModeLinked {
		return ModeLinked
	}
	return ModeStandalone
}

// linked reports whether the agent should register with a console server.
func (a *Agent) linked() bool { return a.mode() == ModeLinked }

// ---------- device info ----------

func (a *Agent) deviceInfo() map[string]any {
	ips := common.LocalIPs()
	ip := ""
	if len(ips) > 0 {
		ip = ips[0]
	}
	macs := common.LocalMACs()
	mac := ""
	if len(macs) > 0 {
		mac = macs[0]
	}
	hn := a.cfg.Hostname
	if v := a.readNameFile(); v != "" {
		hn = v
	}
	return map[string]any{
		"deviceId": mac, "mac": mac, "ip": ip, "name": hn, "hostname": hn,
		"sn": readTrim("/sys/class/dmi/id/product_serial"), "model": readTrim("/sys/class/dmi/id/product_name"),
		"boardModel": readTrim("/sys/class/dmi/id/board_name"), "cpuModel": cpuModel(),
		"memorySize": memoryBytes(), "diskSize": diskTotal(a.cfg.DiskDir), "version": a.cfg.Version,
		"gtVersion": a.cfg.Version, "desktoptype": "opentci", "iptype": "lan", "os": "linux",
		"mode": a.mode(), "consoleUrl": a.cfg.ConsoleURL, "activeSlot": ActiveSlot(),
		"slots": SlotInfo(),
		"macs":  macs, "ips": ips, "uptimeSeconds": int64(time.Since(a.startedAt).Seconds()),
	}
}

func readTrim(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimRight(string(b), "\x00"))
}

func (a *Agent) readNameFile() string {
	b, err := os.ReadFile(a.statePath("hostname"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// ---------- HTTP handlers ----------

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// Dispatch runs a method.* call. It returns a result map or an error.
func (a *Agent) Dispatch(method string, params map[string]any) (map[string]any, error) {
	if method == "" {
		return nil, errors.New("method required")
	}
	if params == nil {
		params = map[string]any{}
	}
	info := a.deviceInfo()
	switch method {
	case "method.baseInfo", "method.device.baseInfo", "baseInfo":
		return info, nil
	case "method.diskSpace", "diskSpace":
		return map[string]any{"path": a.cfg.DiskDir, "total": diskTotal(a.cfg.DiskDir), "free": diskFree(a.cfg.DiskDir)}, nil
	case "method.device.hardware.info":
		return map[string]any{"cpuModel": cpuModel(), "memorySize": memoryBytes(), "disks": []any{map[string]any{"mount": a.cfg.DiskDir, "total": diskTotal(a.cfg.DiskDir), "free": diskFree(a.cfg.DiskDir)}}, "hostname": info["hostname"]}, nil
	case "method.device.property.get", "method.device.policy.get":
		return map[string]any{"device": info, "policy": a.readPolicy()}, nil
	case "method.device.policy.config":
		_ = a.writeState("policy.json", params)
		return map[string]any{"success": true, "policy": params}, nil
	case "method.device.reboot":
		return a.systemAction("reboot", "reboot")
	case "method.device.shutdown":
		return a.systemAction("shutdown", "poweroff")
	case "method.device.reboot.withHttpService", "method.device.reboot.withHttpService.and.shutdown":
		return a.systemAction(method, "reboot")
	case "method.device.restore":
		return a.doRestore(params)
	case "method.device.restore.defaultSetting":
		_ = a.writeState("default-setting.json", map[string]any{"appliedAt": common.Now(), "params": params})
		_ = a.setEfiVar("BootHostForceOnce", "1")
		return map[string]any{"success": true, "accepted": true, "defaultSetting": true}, nil
	case "method.device.rename":
		name := common.FirstNonEmpty(common.Str(params, "name"), common.Str(params, "hostname"), common.Str(params, "deviceName"))
		if name == "" {
			return nil, errors.New("name required")
		}
		_ = common.AtomicWriteFile(a.statePath("hostname"), []byte(name), 0o644)
		if a.cfg.AllowSystemActions {
			_ = os.WriteFile("/etc/hostname", []byte(name+"\n"), 0o644)
		}
		return map[string]any{"success": true, "hostname": name}, nil
	case "method.device.get.slots", "method.device.slots":
		return SlotInfo(), nil
	case "method.device.switchSlot", "method.device.switch.slot":
		slot := common.FirstNonEmpty(common.Str(params, "slot"), common.Str(params, "name"))
		if err := SetActiveSlot(slot); err != nil {
			return nil, err
		}
		return map[string]any{"success": true, "active": ActiveSlot()}, nil
	case "method.device.synctime":
		now := time.Now()
		return map[string]any{"timestamp": now.Unix(), "time": now.Format(time.RFC3339)}, nil
	case "method.device.set.restore.mode":
		_ = a.writeState("restore-mode.json", params)
		return map[string]any{"success": true, "mode": params}, nil
	case "method.device.clear.tci.recyclebin":
		cleared := 0
		for _, p := range []string{filepath.Join(a.cfg.DiskDir, "recycle"), filepath.Join(a.cfg.DiskDir, ".recycle")} {
			if entries, err := os.ReadDir(p); err == nil {
				cleared += len(entries)
				_ = os.RemoveAll(p)
			}
		}
		return map[string]any{"success": true, "cleared": cleared}, nil
	case "method.device.switch.image", "method.device.switch.image.auth":
		return a.switchImage(params)
	case "method.device.openUrl":
		return a.openURL(params), nil
	case "method.device.status.monitor":
		return a.statusMonitor(params), nil
	case "method.device.set.hide.drive":
		_ = a.writeState("hide-drive.json", map[string]any{"markId": common.Str(params, "markId"), "versionId": common.Str(params, "versionId"), "driveLetter": common.Str(params, "driveLetter"), "at": common.Now()})
		return map[string]any{"success": true, "accepted": true, "simulated": true}, nil
	case "method.device.save.admin.pwd":
		pw := common.FirstNonEmpty(common.Str(params, "newAdminPassword"), common.Str(params, "password"), common.Str(params, "adminPassword"))
		if pw == "" {
			return map[string]any{"success": true, "saved": false}, nil
		}
		_ = a.writeState("admin-pwd.json", map[string]any{"hash": common.HashPassword(pw), "at": common.Now()})
		return map[string]any{"success": true, "saved": true}, nil
	case "method.device.set.screen.resolution", "method.device.set.screen.sign",
		"method.device.handup",
		"method.device.save.device.code", "method.feature.lockDevice",
		"method.device.revertHostOS", "method.device.net.refresh", "method.device.net.refresh.current",
		"method.system.switchOS":
		_ = a.writeState("last-action.json", map[string]any{"method": method, "params": params, "at": common.Now()})
		return map[string]any{"success": true, "accepted": true, "simulated": !a.cfg.AllowSystemActions}, nil
	case "method.system.reboot":
		return a.systemAction("system.reboot", "reboot")
	case "method.system.rebootToModifyImage":
		_ = a.writeState("reboot-to-modify-image.json", map[string]any{"at": common.Now()})
		return map[string]any{"success": true, "accepted": true, "simulated": true}, nil
	case "method.imageImport.listUDiskImages":
		imgs := []map[string]any{}
		for _, it := range a.listImages() {
			name, _ := it["name"].(string)
			imgs = append(imgs, map[string]any{"name": name, "path": it["file"], "size": it["size"], "exist": true, "transferId": common.RandomID(16), "transferType": 4})
		}
		return map[string]any{"success": true, "images": imgs, "list": imgs}, nil
	case "method.imageImport.import":
		return a.importImages(params)
	case "method.image.downloadStatus":
		return a.downloadStatus(params), nil
	case "method.image.rollback":
		return a.rollbackImage()
	case "method.image.get.imageList":
		return map[string]any{"images": a.listImages()}, nil
	case "method.image.downloadImage":
		return a.downloadImage(params)
	case "method.image.defrag":
		return a.defragImage(params)
	case "method.image.delete.image.diff", "method.image.ignore":
		_ = a.writeState("last-image-action.json", map[string]any{"method": method, "params": params, "at": common.Now()})
		return map[string]any{"success": true, "accepted": true, "simulated": true}, nil
	case "method.image.RestoreImageWhiteList":
		_ = a.writeState("restore-image-whitelist.json", params)
		return map[string]any{"success": true, "whitelist": params}, nil
	case "method.filetransfer.pushFile.install", "method.filetransfer.pushFile.feedback", "method.filetransfer.pushFile.break", "method.software.install", "method.install.software":
		_ = a.writeState("filetransfer.json", map[string]any{"method": method, "params": params, "at": common.Now()})
		return map[string]any{"success": true, "accepted": true, "simulated": true, "taskId": common.RandomID(8)}, nil
	case "method.deviceCode.edit":
		return a.deviceCodeEdit(params), nil
	case "method.deviceCode.prepare":
		return a.deviceCodePrepare(params), nil
	case "method.deviceCode.start", "method.deviceCode.save", "method.deviceCode.finish", "method.deviceCode.clear":
		_ = a.writeState("device-code.json", map[string]any{"method": method, "params": params, "at": common.Now()})
		return map[string]any{"success": true, "accepted": true, "simulated": true, "code": common.Str(params, "code")}, nil
	case "method.software_activity.v2.activity.get":
		return a.softwareActivity(params), nil
	case "method.software_activity.v3.icon.get_by_software":
		return a.softwareIcon(params), nil
	case "method.shareDataDisk.get":
		return a.shareDataDisk(), nil
	case "method.log.collectLog", "method.log.colletool":
		// RE round 15: the registered name is method.log.collectLog.
		return a.collectLog(params), nil
	case "method.log.collectLog.result":
		_ = a.writeState("last-method.json", map[string]any{"method": method, "params": params, "at": common.Now()})
		_ = a.writeState("collect-log-result.json", params)
		return map[string]any{"success": true, "state": 0, "code": "0", "message": "ok"}, nil
	case "method.common.onWebReady", "method.common.toast.push", "method.common.uninstallguesttool",
		"method.bindInfo.get", "method.command.istci", "method.common.softversion", "method.device.status.monitor.report":
		return map[string]any{"success": true, "isTci": true, "version": a.cfg.Version, "bindInfo": map[string]any{}}, nil
	case "PCActive.GetIsActive":
		// OpenTCI is free: every feature is open, permanently active.
		return map[string]any{"IsActive": true, "activeStyle": 2, "curTimestamp": time.Now().Unix(), "expireTime": 0}, nil
	case "method.sysInfo":
		return a.sysInfo(), nil
	case "method.restoreMode.get":
		return a.restoreMode(), nil
	case "method.device.get.bootMode":
		return a.bootModeConfig(), nil
	case "method.system.getNetworkConfig":
		return map[string]any{"androidNetcard": "", "default": 0, "nics": a.nics()}, nil
	case "method.system.networkState":
		return a.networkState(), nil
	case "method.property.config.get":
		return a.propertyConfig(common.Str(params, "key"), common.Str(params, "type")), nil
	case "method.property.config.set", "method.property.config.batch.set":
		return a.setPropertyConfig(params), nil
	case "method.property.config.clear":
		return a.clearPropertyConfig(params), nil
	case "method.image.load":
		res, err := a.switchImage(params)
		if err != nil {
			return nil, err
		}
		// Next boot switches into the selected guest image.
		_ = a.setEfiVar("BootGuestOS", "1")
		return res, nil
	case "method.imageImport.diskSpace":
		total := diskTotal(a.cfg.DiskDir)
		return map[string]any{"size": total, "usedSize": total - diskFree(a.cfg.DiskDir)}, nil
	}
	if h, ok := extraMethods[method]; ok {
		return h(a, params)
	}
	return nil, fmt.Errorf("unknown method: %s", method)
}

func (a *Agent) readPolicy() any {
	var m any
	if a.readState("policy.json", &m) {
		return m
	}
	return map[string]any{}
}

func (a *Agent) systemAction(name, command string) (map[string]any, error) {
	_ = a.writeState("last-system-action.json", map[string]any{"action": name, "at": common.Now(), "executed": a.cfg.AllowSystemActions})
	if !a.cfg.AllowSystemActions {
		return map[string]any{"success": true, "accepted": true, "executed": false, "dryRun": true}, nil
	}
	if err := runSystemCommand(command); err != nil {
		return nil, err
	}
	return map[string]any{"success": true, "executed": true}, nil
}

// defaultAbilityAddr matches the original Windows guest agent, whose
// SeewoGuestAbility listens on 0.0.0.0:12390 (RE DYNAMIC_NOTES §14).
func defaultAbilityAddr() string {
	if runtime.GOOS == "windows" {
		return "0.0.0.0:12390"
	}
	return "127.0.0.1:39602"
}

// defaultGuestDirs uses ProgramData on a Windows guest and the FHS paths on
// the Linux desktop host.
func defaultGuestDirs() (data, disk, cfg, cow string) {
	if runtime.GOOS == "windows" {
		base := os.Getenv("ProgramData")
		if base == "" {
			base = `C:\ProgramData`
		}
		data = filepath.Join(base, "OpenTCI", "guesttool")
		disk = filepath.Join(data, "disk")
		return data, disk, filepath.Join(disk, "config"), filepath.Join(data, "cow")
	}
	return "/var/lib/otci-guesttool", "/mnt/disk", "/mnt/disk/config", "/cow"
}

func (a *Agent) doRestore(params map[string]any) (map[string]any, error) {
	_ = os.MkdirAll(a.cfg.CowDir, 0o755)
	if err := os.WriteFile(filepath.Join(a.cfg.CowDir, ".tci_pending_reset"), []byte(common.Now()), 0o644); err != nil {
		return nil, err
	}
	_ = a.setEfiVar("BootHostForceOnce", "1")
	_ = a.writeState("restore-request.json", map[string]any{"params": params, "at": common.Now()})
	res := map[string]any{"success": true, "accepted": true, "pendingReset": true, "simulated": true}
	if a.cfg.AllowSystemActions {
		removed, err := a.removeDiffFiles()
		if err != nil {
			return nil, err
		}
		res["simulated"] = false
		res["deletedDiffs"] = removed
	}
	return res, nil
}

func (a *Agent) switchImage(params map[string]any) (map[string]any, error) {
	sel := map[string]any{
		"versionId":      common.FirstNonEmpty(common.Str(params, "versionId"), common.Str(params, "imageId"), common.Str(params, "markId")),
		"imageAliasName": common.FirstNonEmpty(common.Str(params, "imageAliasName"), common.Str(params, "name")),
		"markId":         common.Str(params, "markId"), "userId": common.Str(params, "userId"), "userName": common.Str(params, "userName"),
		"serverPrefix": common.FirstNonEmpty(common.Str(params, "imageServerPrefix"), common.Str(params, "serverPrefix")),
		"switchedAt":   common.Now(),
	}
	var prev map[string]any
	if a.readState("current-image.json", &prev) && prev != nil && prev["imageAliasName"] != sel["imageAliasName"] {
		_ = a.writeState("previous-image.json", prev)
	}
	if err := a.writeState("current-image.json", sel); err != nil {
		return nil, err
	}
	return map[string]any{"success": true, "accepted": true, "image": sel}, nil
}

// rollbackImage restores the previously selected image (kept in
// previous-image.json) so the next boot follows it.
func (a *Agent) rollbackImage() (map[string]any, error) {
	var prev, cur map[string]any
	if !a.readState("previous-image.json", &prev) || prev == nil {
		return nil, errors.New("没有可回滚的上一版镜像")
	}
	_ = a.readState("current-image.json", &cur)
	if err := a.writeState("current-image.json", prev); err != nil {
		return nil, err
	}
	if cur != nil {
		_ = a.writeState("previous-image.json", cur)
	}
	return map[string]any{"success": true, "image": prev, "previous": cur}, nil
}

func (a *Agent) listImages() []map[string]any {
	out := []map[string]any{}
	entries, err := os.ReadDir(a.cfg.DiskDir)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		n := e.Name()
		if strings.HasSuffix(n, ".qcow2") || strings.HasSuffix(n, ".qcow2.yaml") || strings.HasSuffix(n, ".dataqcow2") {
			info, _ := e.Info()
			size := int64(0)
			if info != nil {
				size = info.Size()
			}
			out = append(out, map[string]any{"name": n, "file": filepath.Join(a.cfg.DiskDir, n), "size": size})
		}
	}
	return out
}

// ---------- HTTP API ----------

var upgrader = websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}

func (a *Agent) localMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		common.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok", "version": a.cfg.Version})
	})
	mux.HandleFunc("/api/v1/device", func(w http.ResponseWriter, r *http.Request) {
		common.WriteJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "ok", "data": a.deviceInfo()})
	})
	mux.HandleFunc("/api/v1/disk", func(w http.ResponseWriter, r *http.Request) {
		common.WriteJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "ok", "data": map[string]any{"path": a.cfg.DiskDir, "total": diskTotal(a.cfg.DiskDir), "free": diskFree(a.cfg.DiskDir), "images": a.listImages()}})
	})
	mux.HandleFunc("/api/v1/platform", func(w http.ResponseWriter, r *http.Request) {
		common.WriteJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "ok", "data": map[string]any{"platform": "opentci", "version": a.cfg.Version, "mode": a.mode(), "consoleUrl": a.cfg.ConsoleURL, "efivars": a.efiVars()}})
	})
	mux.HandleFunc("/rpc", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		var req struct {
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			common.WriteJSON(w, http.StatusBadRequest, map[string]any{"code": 400, "message": "invalid json"})
			return
		}
		res, err := a.Dispatch(req.Method, req.Params)
		if err != nil {
			common.WriteJSON(w, http.StatusBadRequest, map[string]any{"code": 404, "message": err.Error()})
			return
		}
		common.WriteJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "ok", "data": res})
	})
	mux.HandleFunc("/shell", a.shellHandler)
	mux.HandleFunc("/shell/", a.shellHandler)
	mux.HandleFunc("/vnc", a.vncHandler)
	mux.HandleFunc("/vnc/", a.vncHandler)
	mux.HandleFunc("/install", a.installHandler)
	mux.HandleFunc("/install/", a.installHandler)
	mux.Handle("/", guestWebHandler())
	return mux
}

// signalHandler handles the console -> device WebSocket channel.
func (a *Agent) signalHandler(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Time{})
	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var req struct {
			ID        any            `json:"id"`
			Method    string         `json:"method"`
			Params    map[string]any `json:"params"`
			Timestamp int64          `json:"timestamp"`
			Sign      string         `json:"sign"`
		}
		if err := json.Unmarshal(data, &req); err != nil {
			_ = conn.WriteJSON(map[string]any{"code": 400, "message": "invalid json"})
			continue
		}
		if req.Method == "" {
			_ = conn.WriteJSON(map[string]any{"code": 400, "message": "method required"})
			continue
		}
		res, derr := a.Dispatch(req.Method, req.Params)
		if derr != nil {
			_ = conn.WriteJSON(map[string]any{"id": req.ID, "method": req.Method, "code": 404, "message": derr.Error()})
			continue
		}
		_ = conn.WriteJSON(map[string]any{"id": req.ID, "method": req.Method, "code": 0, "message": "ok", "result": res, "data": res})
	}
}

func (a *Agent) abilityMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/software_activity/api/v3/ping", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("pong"))
	})
	mux.HandleFunc("/software_activity/api/v3/software/info", a.hSoftwareInfo)
	mux.HandleFunc("/software_activity/api/v3/icon/get_by_software", a.hSoftwareIcon)
	mux.HandleFunc("/software_activity/api/v3/activity/fetch/boot_software", a.hBootSoftware)
	mux.HandleFunc("/software_activity/api/v3/boot/fetch", a.hBootFetch)
	mux.HandleFunc("/software_activity/api/v2/activity", a.hActivity)
	mux.HandleFunc("/software_activity/api/v3/activity", a.hActivity)
	return mux
}

func (a *Agent) hSoftwareInfo(w http.ResponseWriter, r *http.Request) {
	name := common.FirstNonEmpty(r.URL.Query().Get("software"), r.URL.Query().Get("softwareName"))
	common.WriteJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "ok", "data": a.softwareRows(name, r.URL.Query().Get("version"))})
}

func (a *Agent) hSoftwareIcon(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("software")
	if name == "" {
		name = r.URL.Query().Get("softwareName")
	}
	common.WriteJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "ok", "data": map[string]any{"software": name, "icon": a.softwareIconDataURL(name)}})
}

func firstRune(s string) string {
	for _, r := range s {
		return string(r)
	}
	return "?"
}

func svgEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
	return r.Replace(s)
}

func (a *Agent) hBootSoftware(w http.ResponseWriter, r *http.Request) {
	common.WriteJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "ok", "data": a.bootSoftwareData()})
}

func (a *Agent) querySoftware() []map[string]any {
	rows, err := a.db.Query(`SELECT name,version,COALESCE(path,'') FROM software ORDER BY name LIMIT 2000`)
	if err != nil {
		return []map[string]any{}
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var n, v, p string
		if rows.Scan(&n, &v, &p) == nil {
			out = append(out, map[string]any{"software": n, "softwareName": n, "version": v, "path": p})
		}
	}
	return out
}

func (a *Agent) currentBootID() int64 {
	var id int64
	if err := a.db.QueryRow(`SELECT COALESCE(max(id),0) FROM boot`).Scan(&id); err != nil {
		return 0
	}
	return id
}

func (a *Agent) hBootFetch(w http.ResponseWriter, r *http.Request) {
	common.WriteJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "ok", "data": a.bootRows()})
}

func (a *Agent) hActivity(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.Query(`SELECT COALESCE(software,''),COALESCE(version,''),COALESCE(boot_id,0),COALESCE(start_at,''),COALESCE(end_at,''),COALESCE(duration_ms,0) FROM activity ORDER BY id DESC LIMIT 500`)
	items := []map[string]any{}
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var sw, ver, start, end string
			var boot, dur int64
			if rows.Scan(&sw, &ver, &boot, &start, &end, &dur) == nil {
				items = append(items, map[string]any{"software": sw, "version": ver, "bootId": boot, "startAt": start, "endAt": end, "duration": dur})
			}
		}
	}
	common.WriteJSON(w, http.StatusOK, map[string]any{"code": 0, "message": "ok", "data": map[string]any{"items": items, "software": items, "total": len(items)}})
}

// ---------- servers ----------

// Start runs the local API, signal WebSocket and ability servers.
func (a *Agent) Start(ctx context.Context) error {
	// Record a boot row and set up initial software list.
	_, _ = a.db.Exec(`INSERT INTO boot(boot_at, reason) VALUES (?,?)`, common.Now(), "start")
	if a.linked() {
		a.registerWithConsole()
		go a.heartbeat(ctx)
	}

	httpLn, err := net.Listen("tcp", a.cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("local api listen: %w", err)
	}
	sigLn, err := net.Listen("tcp", a.cfg.SignalAddr)
	if err != nil {
		httpLn.Close()
		return fmt.Errorf("signal listen: %w", err)
	}
	abilityLn, err := net.Listen("tcp", a.cfg.AbilityAddr)
	if err != nil {
		httpLn.Close()
		sigLn.Close()
		return fmt.Errorf("ability listen: %w", err)
	}
	localLn, err := net.Listen("tcp", a.cfg.LocalWSAddr)
	if err != nil {
		httpLn.Close()
		sigLn.Close()
		abilityLn.Close()
		return fmt.Errorf("local ws listen: %w", err)
	}
	fileLn, err := net.Listen("tcp", a.cfg.FileAddr)
	if err != nil {
		httpLn.Close()
		sigLn.Close()
		abilityLn.Close()
		localLn.Close()
		return fmt.Errorf("file server listen: %w", err)
	}
	sigMux := http.NewServeMux()
	sigMux.HandleFunc("/signal", a.signalHandler)
	sigMux.HandleFunc("/super_connect", a.superConnectHandler)
	localMux := http.NewServeMux()
	localMux.HandleFunc("/signal", a.localWSHandler)
	a.httpServer = &http.Server{Handler: a.localMux()}
	a.signalSrv = &http.Server{Handler: sigMux}
	a.abilitySrv = &http.Server{Handler: a.abilityMux()}
	a.localWSSrv = &http.Server{Handler: localMux}
	// Image file HTTP directory on 12378, matching the installed desktop's observed port map.
	a.fileSrv = &http.Server{Handler: http.FileServer(http.Dir(a.cfg.DiskDir))}
	_ = os.WriteFile("/run/otci/ability.port", []byte(strings.TrimPrefix(a.cfg.AbilityAddr, "127.0.0.1:")), 0o644)
	// Publish a small discovery file for local UI clients.
	_ = common.AtomicWriteFile(filepath.Join(a.cfg.DataDir, "ability.json"), mustJSON(map[string]any{"addr": a.cfg.AbilityAddr, "http": a.cfg.HTTPAddr, "signal": a.cfg.SignalAddr}), 0o644)

	errCh := make(chan error, 3)
	go func() {
		if err := a.httpServer.Serve(httpLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	go func() {
		if err := a.signalSrv.Serve(sigLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	go func() {
		if err := a.abilitySrv.Serve(abilityLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	go func() {
		if err := a.localWSSrv.Serve(localLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	go func() {
		if err := a.fileSrv.Serve(fileLn); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()
	log.Printf("OpenTCI guest agent %s (%s): http=%s signal=%s localws=%s ability=%s files=%s console=%q data=%s", a.cfg.Version, a.mode(), a.cfg.HTTPAddr, a.cfg.SignalAddr, a.cfg.LocalWSAddr, a.cfg.AbilityAddr, a.cfg.FileAddr, a.cfg.ConsoleURL, a.cfg.DataDir)
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = a.httpServer.Shutdown(shutdownCtx)
		_ = a.signalSrv.Shutdown(shutdownCtx)
		_ = a.abilitySrv.Shutdown(shutdownCtx)
		_ = a.localWSSrv.Shutdown(shutdownCtx)
		_ = a.fileSrv.Shutdown(shutdownCtx)
		return nil
	case err := <-errCh:
		return err
	}
}

func (a *Agent) heartbeat(ctx context.Context) {
	if !a.linked() || a.cfg.ConsoleURL == "" {
		return
	}
	t := time.NewTicker(60 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			a.registerWithConsole()
		}
	}
}

func (a *Agent) registerWithConsole() {
	if !a.linked() || a.cfg.ConsoleURL == "" {
		return
	}
	info := a.deviceInfo()
	b, _ := json.Marshal(info)
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Post(a.cfg.ConsoleURL+"/device/register", "application/json", strings.NewReader(string(b)))
	if err == nil {
		_ = resp.Body.Close()
	}
}

// ---------- CLI helpers ----------

// RunRestore performs the reset flag operations used by the CLI.
func (a *Agent) RunRestore() (map[string]any, error) {
	return a.doRestore(map[string]any{"source": "cli"})
}

// RunSwitchImage persists an image selection.
func (a *Agent) RunSwitchImage(versionID, alias string) (map[string]any, error) {
	return a.switchImage(map[string]any{"versionId": versionID, "imageAliasName": alias})
}

// RunReset writes the pending-reset flag.
func (a *Agent) RunReset() error {
	_ = os.MkdirAll(a.cfg.CowDir, 0o755)
	return os.WriteFile(filepath.Join(a.cfg.CowDir, ".tci_pending_reset"), []byte(common.Now()), 0o644)
}

var _ = sql.ErrNoRows
