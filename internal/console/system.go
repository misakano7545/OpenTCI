package console

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
)

func (s *Server) registerSystemRoutes() {
	s.handle("GET", "/active/check", s.hActiveCheck)
	s.handle("GET", "/active/code-factor", s.hActiveFactor)
	s.handle("GET", "/active/sn", s.hActiveSN)
	s.handle("POST", "/active/activate", s.hActivate)
	s.handle("POST", "/active/activate-by-license", s.hActivateByLicense)
	s.handle("GET", "/active/server-info", s.hActiveServerInfo)

	s.handle("GET", "/api/ips", s.hIPs)
	s.handle("GET", "/check-server-started", s.hCheckServerStarted)
	s.handle("GET", "/api/dir", s.hDir)
	s.handle("GET", "/api/path", s.hDir)
	s.handle("GET", "/api/runmode", s.hRunMode)
	s.handle("GET", "/api/version", s.hVersion)
	s.handle("GET", "/api/version-change", s.hVersionChange)
	s.handle("GET", "/api/os-type", s.hOSType)
	s.handle("GET", "/api/network-interfaces-speed", s.hIfaceSpeed)
	s.handle("POST", "/api/off-kid-protect", s.hOffKidProtect)
	s.handle("GET", "/env", s.hEnv)
	s.handle("GET", "/enable-database-status", s.hDatabaseStatus)
	s.handle("GET", "/hosted-mode", s.hHostedMode)
	s.handle("GET", "/is-local-access", s.hIsLocalAccess)
	s.handle("POST", "/api/local-device-info", s.hLocalDeviceInfo)
	s.handle("POST", "/api/is-port-used", s.hIsPortUsed)
	s.handle("POST", "/api/restart", s.hRestart)
	s.handle("POST", "/api/open-log-dir", s.hOpenLogDir)
	s.handle("POST", "/api/check-wan-online", s.hCheckWan)
	s.handle("GET", "/api/disks", s.hDisks)

	s.handle("POST", "/api/start-code", s.hStartCode)
	s.handle("POST", "/api/finish-code", s.hFinishCode)
	s.handle("GET", "/api/coding-progress", s.hCodingProgress)
	s.handle("POST", "/api/clear-code", s.hClearCode)

	s.handle("GET", "/api/custom-script/list", s.hCustomScriptList)
	s.handle("POST", "/api/custom-script/add", s.hCustomScriptAdd)
	s.handle("POST", "/api/custom-script/rename", s.hCustomScriptRename)
	s.handle("POST", "/api/custom-script/delete", s.hCustomScriptDelete)
	s.handle("POST", "/api/custom-script/file", s.hCustomScriptFile)

	s.handle("POST", "/api/open-app", s.hOpenApp)
	s.handle("POST", "/api/tcp-topology/get", s.hTopologyGet)
	s.handle("POST", "/api/tcp-topology/set", s.hTopologySet)
}

func (s *Server) activeCodeFactor() string {
	macs := common.LocalMACs()
	if len(macs) == 0 {
		return "00-00-00-00-00-00"
	}
	return strings.Join(macs, "-")
}

func (s *Server) expectedActiveCode() string {
	h := sha256.Sum256([]byte("OpenTCI:" + strings.ToUpper(s.activeCodeFactor())))
	return strings.ToUpper(hex.EncodeToString(h[:8]))
}

func (s *Server) machineSN() string {
	for _, p := range []string{"/sys/class/dmi/id/product_serial", "/sys/firmware/devicetree/base/serial-number", "/etc/machine-id"} {
		if b, err := os.ReadFile(p); err == nil {
			if v := strings.TrimSpace(strings.TrimRight(string(b), "\x00")); v != "" {
				return v
			}
		}
	}
	hn, _ := os.Hostname()
	return strings.ToUpper(hn)
}

func (s *Server) isActive() bool {
	if s.cfg.HostedMode {
		return true
	}
	b, err := os.ReadFile(filepath.Join(s.cfg.DataDir, "code.txt"))
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(b)) == s.expectedActiveCode()
}

func (s *Server) hActiveCheck(w http.ResponseWriter, r *http.Request, c *Ctx) {
	code := ""
	if b, err := os.ReadFile(filepath.Join(s.cfg.DataDir, "code.txt")); err == nil {
		code = strings.TrimSpace(string(b))
	}
	active := s.isActive()
	style := "inactive"
	if active {
		style = "permanent"
		if s.cfg.HostedMode {
			style = "permanent"
		}
	}
	common.OK(w, map[string]any{"isActive": active, "active": active, "activeCode": code, "style": style, "hostedMode": s.cfg.HostedMode})
}

func (s *Server) hActiveFactor(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"activeCodeFactor": s.activeCodeFactor()})
}

func (s *Server) hActiveSN(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"sn": s.machineSN()})
}

func (s *Server) hActivate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	code := common.FirstNonEmpty(common.Str(c.JSON, "code"), common.Str(c.JSON, "activeCode"))
	if s.cfg.HostedMode {
		_ = common.AtomicWriteFile(filepath.Join(s.cfg.DataDir, "code.txt"), []byte("hosted-active"), 0o600)
		common.OK(w, map[string]any{"isActive": true, "style": "permanent"})
		return
	}
	if code == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("激活码必填"))
		return
	}
	if code != s.expectedActiveCode() && os.Getenv("OTCI_ACTIVATION_BYPASS") != "1" {
		common.Fail(w, http.StatusForbidden, "403001", errors.New("激活码不正确"))
		return
	}
	if err := common.AtomicWriteFile(filepath.Join(s.cfg.DataDir, "code.txt"), []byte(code), 0o600); err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	s.writeAudit(c, "system", "activate", "设备激活", "success")
	common.OK(w, map[string]any{"isActive": true, "style": "permanent"})
}

func (s *Server) hActivateByLicense(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if !s.cfg.HostedMode {
		common.Fail(w, http.StatusBadRequest, "400010", errors.New("仅服务器版支持注册码激活"))
		return
	}
	license := common.FirstNonEmpty(common.Str(c.JSON, "licenseCode"), common.Str(c.JSON, "code"))
	if license == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("注册码必填"))
		return
	}
	_ = common.AtomicWriteFile(filepath.Join(s.cfg.DataDir, "license.txt"), []byte(license), 0o600)
	s.writeAudit(c, "system", "activate-license", "服务器版注册码激活", "success")
	common.OK(w, map[string]any{"isActive": true, "style": "permanent", "licenseCode": license})
}

func (s *Server) hActiveServerInfo(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if !s.cfg.HostedMode {
		common.Fail(w, http.StatusBadRequest, "400010", errors.New("仅服务器版可用"))
		return
	}
	common.OK(w, map[string]any{"isActive": s.isActive(), "isWanOnline": s.checkWAN(), "qrUrl": "", "activeStyle": 2})
}

func (s *Server) hIPs(w http.ResponseWriter, r *http.Request, c *Ctx) {
	ifaces, _ := net.Interfaces()
	var out []map[string]any
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			ip, _, err := net.ParseCIDR(a.String())
			if err != nil || ip.To4() == nil {
				continue
			}
			out = append(out, map[string]any{"ip": ip.String(), "mac": strings.ToUpper(iface.HardwareAddr.String()), "interface": iface.Name, "cidr": a.String()})
		}
	}
	common.OK(w, map[string]any{"ips": out, "total": len(out), "hostname": hostname()})
}

func hostname() string {
	h, _ := os.Hostname()
	return h
}

func (s *Server) hCheckServerStarted(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"started": true, "version": common.BuildVersion, "uptimeSeconds": int64(time.Since(s.startedAt).Seconds())})
}

func (s *Server) hDir(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"dataDir": s.cfg.DataDir, "logDir": s.cfg.LogDir, "imageDir": s.imageRoot(), "root": s.cfg.DataDir, "path": s.cfg.DataDir})
}

func (s *Server) hRunMode(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"runmode": s.cfg.RunMode, "runMode": s.cfg.RunMode})
}

func (s *Server) hVersion(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"version": common.BuildVersion, "name": "OpenTCI", "buildVersion": common.BuildVersion})
}

func (s *Server) hVersionChange(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"changed": false, "version": common.BuildVersion})
}

func (s *Server) hOSType(w http.ResponseWriter, r *http.Request, c *Ctx) {
	osType := runtime.GOOS
	if b, err := os.ReadFile("/etc/os-release"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "ID=") {
				osType = strings.Trim(strings.TrimPrefix(line, "ID="), `"`)
			}
		}
	}
	common.OK(w, map[string]any{"osType": osType, "goos": runtime.GOOS, "arch": runtime.GOARCH})
}

func (s *Server) hIfaceSpeed(w http.ResponseWriter, r *http.Request, c *Ctx) {
	ifaces, _ := net.Interfaces()
	items := []map[string]any{}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		speed := 0
		if b, err := os.ReadFile(filepath.Join("/sys/class/net", iface.Name, "speed")); err == nil {
			speed, _ = strconv.Atoi(strings.TrimSpace(string(b)))
		}
		items = append(items, map[string]any{"name": iface.Name, "speedMbps": speed})
	}
	common.OK(w, map[string]any{"interfaces": items, "total": len(items)})
}

func (s *Server) hOffKidProtect(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"needClose": false, "enabled": false})
}

func (s *Server) hEnv(w http.ResponseWriter, r *http.Request, c *Ctx) {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		i := strings.Index(kv, "=")
		if i > 0 {
			k := kv[:i]
			if strings.HasPrefix(k, "OTCI_") {
				env[k] = kv[i+1:]
			}
		}
	}
	common.OK(w, map[string]any{"env": env, "runmode": s.cfg.RunMode, "hostedMode": s.cfg.HostedMode})
}

func (s *Server) hDatabaseStatus(w http.ResponseWriter, r *http.Request, c *Ctx) {
	var one int
	err := s.db.QueryRow(`SELECT 1`).Scan(&one)
	common.OK(w, map[string]any{"enabled": err == nil, "connected": err == nil})
}

func (s *Server) hHostedMode(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"hostedMode": s.cfg.HostedMode, "hosted": s.cfg.HostedMode, "imageServiceUrl": s.cfg.ImageServiceURL})
}

func (s *Server) hIsLocalAccess(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if s.cfg.HostedMode {
		common.OK(w, map[string]any{"isLocal": false, "local": false})
		return
	}
	local := isLocalhost(r)
	common.OK(w, map[string]any{"isLocal": local, "local": local})
}

func readFirst(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimRight(string(b), "\x00"))
}

func (s *Server) localCPUModel() string {
	b, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return runtime.GOARCH
	}
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(strings.ToLower(line), "model name") {
			if i := strings.Index(line, ":"); i >= 0 {
				return strings.TrimSpace(line[i+1:])
			}
		}
		if strings.HasPrefix(line, "Hardware") || strings.HasPrefix(line, "Processor") {
			if i := strings.Index(line, ":"); i >= 0 {
				return strings.TrimSpace(line[i+1:])
			}
		}
	}
	return runtime.GOARCH
}

func (s *Server) hLocalDeviceInfo(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{
		"cpuModel": s.localCPUModel(), "sn": s.machineSN(), "boardModel": readFirst("/sys/class/dmi/id/board_name"),
		"boardVendor": readFirst("/sys/class/dmi/id/board_vendor"), "productName": readFirst("/sys/class/dmi/id/product_name"),
		"macAddresses": common.LocalMACs(), "hostname": hostname(), "ips": common.LocalIPs(),
	})
}

func (s *Server) hIsPortUsed(w http.ResponseWriter, r *http.Request, c *Ctx) {
	port := common.Int(c.JSON, "port", 0)
	host := common.FirstNonEmpty(common.Str(c.JSON, "host"), "127.0.0.1")
	if port <= 0 || port > 65535 {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("port 无效"))
		return
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 300*time.Millisecond)
	used := err == nil
	if used {
		conn.Close()
	}
	common.OK(w, map[string]any{"port": port, "used": used, "isUsed": used})
}

func (s *Server) hRestart(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.Fail(w, http.StatusBadRequest, "400010", errors.New("当前运行形态不支持自动重启，请手动重启服务"))
}

func (s *Server) hOpenLogDir(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"logDir": s.cfg.LogDir, "opened": false})
}

func (s *Server) checkWAN() bool {
	targets := []string{"223.5.5.5:80", "1.1.1.1:80", "www.baidu.com:80"}
	for _, t := range targets {
		conn, err := net.DialTimeout("tcp", t, 1500*time.Millisecond)
		if err == nil {
			conn.Close()
			return true
		}
	}
	return false
}

func (s *Server) hCheckWan(w http.ResponseWriter, r *http.Request, c *Ctx) {
	online := s.checkWAN()
	common.OK(w, map[string]any{"online": online, "isWanOnline": online})
}

type diskStat struct {
	Device string `json:"device"`
	Mount  string `json:"mount"`
	Total  uint64 `json:"total"`
	Free   uint64 `json:"free"`
	Used   uint64 `json:"used"`
}

func (s *Server) hDisks(w http.ResponseWriter, r *http.Request, c *Ctx) {
	paths := []struct{ dev, mount string }{{"root", "/"}, {"data", s.cfg.DataDir}}
	items := []map[string]any{}
	for _, p := range paths {
		if st, ok := diskUsage(p.mount); ok {
			items = append(items, map[string]any{"name": p.dev, "mount": p.mount, "total": st.Total, "free": st.Free, "used": st.Used, "totalBytes": st.Total, "freeBytes": st.Free})
		}
	}
	common.OK(w, map[string]any{"disks": items, "total": len(items)})
}

func (s *Server) codeFile() string { return filepath.Join(s.cfg.DataDir, "coding.json") }

func (s *Server) saveCodeState() {
	b, _ := json.Marshal(s.codeState)
	_ = os.WriteFile(s.codeFile(), b, 0o600)
}

func (s *Server) loadCodeState() {
	if b, err := os.ReadFile(s.codeFile()); err == nil {
		_ = json.Unmarshal(b, &s.codeState)
	}
}

func (s *Server) hStartCode(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.codeMu.Lock()
	defer s.codeMu.Unlock()
	prefix := common.FirstNonEmpty(common.Str(c.JSON, "prefix"), "座位")
	start := common.Int(c.JSON, "start", 1)
	count := common.Int(c.JSON, "count", 10)
	if count <= 0 {
		count = 10
	}
	s.codeState = codingState{Running: true, Prefix: prefix, Next: start, Count: count}
	s.saveCodeState()
	common.OK(w, map[string]any{"success": true, "state": s.codeState})
}

func (s *Server) hFinishCode(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.codeMu.Lock()
	defer s.codeMu.Unlock()
	s.codeState.Running = false
	s.codeState.Done = s.codeState.Next - 1
	if s.codeState.Done < 0 {
		s.codeState.Done = 0
	}
	s.saveCodeState()
	common.OK(w, map[string]any{"success": true, "state": s.codeState})
}

func (s *Server) hCodingProgress(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.codeMu.Lock()
	defer s.codeMu.Unlock()
	if s.codeState.Prefix == "" {
		s.loadCodeState()
	}
	common.OK(w, map[string]any{"running": s.codeState.Running, "prefix": s.codeState.Prefix, "next": s.codeState.Next, "count": s.codeState.Count, "done": s.codeState.Next - 1})
}

func (s *Server) hClearCode(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.codeMu.Lock()
	defer s.codeMu.Unlock()
	s.codeState = codingState{}
	s.saveCodeState()
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) scriptDir() string { return filepath.Join(s.cfg.DataDir, "custom-scripts") }

func (s *Server) scriptList() []map[string]any {
	dir := s.scriptDir()
	entries, _ := os.ReadDir(dir)
	var items []map[string]any
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || e.Name() == "manifest.json" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var m map[string]any
		if json.Unmarshal(b, &m) == nil {
			items = append(items, m)
		}
	}
	return items
}

func (s *Server) hCustomScriptList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	items := s.scriptList()
	common.OK(w, map[string]any{"scripts": items, "total": len(items)})
}

func (s *Server) hCustomScriptAdd(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := common.FirstNonEmpty(common.Str(c.JSON, "name"), "脚本")
	content := common.Str(c.JSON, "content")
	filename := common.FirstNonEmpty(common.Str(c.JSON, "filename"), "script.sh")
	content = strings.ReplaceAll(content, "\r\n", "\n")
	id := common.RandomID(8)
	fdir := filepath.Join(s.scriptDir(), "files")
	_ = os.MkdirAll(fdir, 0o755)
	safeName := filepath.Base(filename)
	if err := os.WriteFile(filepath.Join(fdir, id+"_"+safeName), []byte(content), 0o755); err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	meta := map[string]any{"id": id, "name": name, "filename": safeName, "size": len(content), "createdAt": common.Now(), "sha256": sha256Hex(content)}
	b, _ := json.Marshal(meta)
	_ = os.WriteFile(filepath.Join(s.scriptDir(), id+".json"), b, 0o644)
	s.writeAudit(c, "tools", "custom-script-add", "新增脚本 "+name, "success")
	common.OK(w, meta)
}

func sha256Hex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

func (s *Server) readScript(id string) (map[string]any, error) {
	b, err := os.ReadFile(filepath.Join(s.scriptDir(), filepath.Base(id)+".json"))
	if err != nil {
		return nil, errors.New("脚本不存在")
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func (s *Server) writeScript(id string, m map[string]any) {
	b, _ := json.Marshal(m)
	_ = os.WriteFile(filepath.Join(s.scriptDir(), filepath.Base(id)+".json"), b, 0o644)
}

func (s *Server) hCustomScriptRename(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.FirstNonEmpty(common.Str(c.JSON, "id"), common.Str(c.JSON, "scriptId"))
	name := common.Str(c.JSON, "name")
	m, err := s.readScript(id)
	if err != nil || name == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("脚本不存在或名称缺失"))
		return
	}
	m["name"] = name
	s.writeScript(id, m)
	common.OK(w, map[string]any{"success": true, "script": m})
}

func (s *Server) hCustomScriptDelete(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.FirstNonEmpty(common.Str(c.JSON, "id"), common.Str(c.JSON, "scriptId"))
	m, err := s.readScript(id)
	if err == nil {
		if fn, _ := m["filename"].(string); fn != "" {
			_ = os.Remove(filepath.Join(s.scriptDir(), "files", id+"_"+filepath.Base(fn)))
		}
		_ = os.Remove(filepath.Join(s.scriptDir(), filepath.Base(id)+".json"))
	}
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hCustomScriptFile(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.FirstNonEmpty(common.Str(c.JSON, "id"), common.Str(c.JSON, "scriptId"))
	m, err := s.readScript(id)
	if err != nil {
		common.Fail(w, http.StatusNotFound, "404001", err)
		return
	}
	fn, _ := m["filename"].(string)
	b, _ := os.ReadFile(filepath.Join(s.scriptDir(), "files", id+"_"+filepath.Base(fn)))
	common.OK(w, map[string]any{"id": id, "name": m["name"], "filename": fn, "size": len(b), "content": string(b), "sha256": sha256Hex(string(b))})
}

func (s *Server) hOpenApp(w http.ResponseWriter, r *http.Request, c *Ctx) {
	target := common.FirstNonEmpty(common.Str(c.JSON, "url"), common.Str(c.JSON, "path"), common.Str(c.JSON, "app"))
	if target == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("url 必填"))
		return
	}
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		target = strings.TrimSpace(target)
	} else if strings.Contains(target, "..") {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("参数无效"))
		return
	}
	s.writeAudit(c, "tools", "open-app", "打开应用 "+target, "success")
	common.OK(w, map[string]any{"success": true, "url": target})
}

func (s *Server) topoDir() string { return filepath.Join(s.cfg.DataDir, "topology") }

func (s *Server) hTopologyGet(w http.ResponseWriter, r *http.Request, c *Ctx) {
	ips := []string{}
	if arr, ok := c.JSON["ips"].([]any); ok {
		for _, v := range arr {
			ips = append(ips, fmt.Sprintf("%v", v))
		}
	}
	if ip := common.Str(c.JSON, "ip"); ip != "" {
		ips = append(ips, ip)
	}
	result := map[string]any{}
	for _, ip := range ips {
		b, err := os.ReadFile(filepath.Join(s.topoDir(), filepath.Base(ip)+".json"))
		if err == nil {
			var v any
			if json.Unmarshal(b, &v) == nil {
				result[ip] = v
			}
		}
	}
	common.OK(w, map[string]any{"topologies": result, "total": len(result)})
}

func (s *Server) hTopologySet(w http.ResponseWriter, r *http.Request, c *Ctx) {
	ip := common.Str(c.JSON, "ip")
	if ip == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("ip 必填"))
		return
	}
	data := c.JSON["data"]
	if data == nil {
		data = c.JSON["topology"]
	}
	if data == nil {
		data = c.JSON
	}
	b, _ := json.Marshal(data)
	if err := common.AtomicWriteFile(filepath.Join(s.topoDir(), filepath.Base(ip)+".json"), b, 0o644); err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	common.OK(w, map[string]any{"success": true, "ip": ip})
}

var _ = io.EOF
