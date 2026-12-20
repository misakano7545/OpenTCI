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
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/misakano7545/OpenTCI/internal/common"
)

func (s *Server) registerNetworkRoutes() {
	s.handle("POST", "/api/celink/start", s.hCelinkStart)
	s.handle("POST", "/api/celink/transfer-type", s.hCelinkTransferType)
	s.handle("POST", "/api/celink/end", s.hCelinkEnd)
	s.handle("POST", "/api/celink/speed", s.hCelinkSpeed)
	s.handle("GET", "/api/celink/running", s.hCelinkRunning)
	s.handle("POST", "/api/celink/kill-residual", s.hCelinkKillResidual)
	s.handle("GET", "/api/celink/pausing", s.hCelinkPausing)
	s.handle("POST", "/api/celink/resume", s.hCelinkResume)

	s.handle("POST", "/api/pxe/start", s.hPXEStart)
	s.handle("POST", "/api/pxe/stop", s.hPXEStop)
	s.handle("POST", "/api/dhcp/start", s.hDHCPStart)
	s.handle("POST", "/api/dhcp/end", s.hDHCPEnd)

	s.handle("POST", "/api/frpc/start", s.hFRPStart)
	s.handle("POST", "/api/frpc/stop", s.hFRPStop)
	s.handle("GET", "/api/cloud-sse/status", s.hCloudSSEStatus)
	s.handle("POST", "/api/cloud-sse/sync", s.hCloudSSESync)
	s.handle("POST", "/api/cloud-sse/connect", s.hCloudSSEConnect)

	s.handle("POST", "/api/websockify/start", s.hWebsockifyStart)
	s.handle("POST", "/api/websockify/stop", s.hWebsockifyStop)
	s.handle("POST", "/api/vnc/password", s.hVncPassword)
	s.handle("POST", "/api/vnc/hint", s.hVncHint)

	s.handle("GET", "/api/yunpan/status", s.hYunpanStatus)
	s.handle("GET", "/api/yunpan/auto-login-token", s.hYunpanAutoLoginToken)
	s.handle("POST", "/api/yunpan/start", s.hYunpanStart)
	s.handle("POST", "/api/yunpan/auto-boot", s.hYunpanAutoBoot)
	s.handle("POST", "/api/yunpan/shortcut", s.hYunpanShortcut)
}

func (s *Server) hCelinkStart(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.celinkMu.Lock()
	s.celink.Running = true
	s.celink.Paused = false
	if v, ok := c.JSON["targets"]; ok {
		if arr, ok := v.([]any); ok {
			s.celink.Targets = arr
		}
	}
	s.celink.Task = c.JSON
	s.celinkMu.Unlock()
	s.writeAudit(c, "network", "celink-start", "启动同传/分发会话", "success")
	common.OK(w, map[string]any{"success": true, "running": true})
}

func (s *Server) hCelinkTransferType(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"transferType": s.confStr("transferType", s.defaultTransfer()), "imageTransferType": s.confStr("imageTransferType", s.defaultTransfer())})
}

func (s *Server) hCelinkEnd(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.celinkMu.Lock()
	s.celink.Running = false
	s.celink.Paused = false
	s.celinkMu.Unlock()
	common.OK(w, map[string]any{"success": true, "running": false})
}

func (s *Server) hCelinkSpeed(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.celinkMu.Lock()
	speed := s.celink.Speed
	if speed == nil {
		speed = map[string]any{"up": 0, "down": 0}
	}
	running := s.celink.Running
	s.celinkMu.Unlock()
	common.OK(w, map[string]any{"speed": speed, "running": running, "bytesPerSecond": speed})
}

func (s *Server) hCelinkRunning(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.celinkMu.Lock()
	state := map[string]any{"running": s.celink.Running, "paused": s.celink.Paused, "targets": s.celink.Targets, "task": s.celink.Task, "speed": s.celink.Speed}
	s.celinkMu.Unlock()
	common.OK(w, state)
}

func (s *Server) hCelinkKillResidual(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.celinkMu.Lock()
	s.celink = celinkState{Speed: map[string]any{}, Task: map[string]any{}}
	s.celinkMu.Unlock()
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hCelinkPausing(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.celinkMu.Lock()
	paused := s.celink.Paused
	s.celinkMu.Unlock()
	common.OK(w, map[string]any{"pausing": false, "paused": paused})
}

func (s *Server) hCelinkResume(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.celinkMu.Lock()
	s.celink.Paused = false
	s.celinkMu.Unlock()
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hPXEStart(w http.ResponseWriter, r *http.Request, c *Ctx) {
	ctx := c.JSON
	if common.Str(ctx, "ip") == "" {
		ips := common.LocalIPs()
		if len(ips) > 0 {
			ctx["ip"] = ips[0]
		}
	}
	if common.Str(ctx, "gateway") == "" {
		ctx["gateway"] = ""
	}
	now := common.Now()
	ctx["startedAt"] = now
	work := filepath.Join(s.cfg.DataDir, "pxe")
	for _, d := range []string{"tftp-root", "http-root", "logs"} {
		_ = os.MkdirAll(filepath.Join(work, d), 0o755)
	}
	b, _ := json.MarshalIndent(ctx, "", "  ")
	_ = common.AtomicWriteFile(filepath.Join(work, "runtime-context.json"), b, 0o644)
	s.pxeMu.Lock()
	s.pxeState = map[string]any{"running": true, "context": ctx, "startedAt": now, "workDir": work}
	s.pxeMu.Unlock()
	s.writeAudit(c, "network", "pxe-start", "启动 PXE 引导服务", "success")
	common.OK(w, map[string]any{"success": true, "running": true, "workDir": work, "context": ctx})
}

func (s *Server) hPXEStop(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.pxeMu.Lock()
	s.pxeState = map[string]any{"running": false}
	s.pxeMu.Unlock()
	s.writeAudit(c, "network", "pxe-stop", "停止 PXE 引导服务", "success")
	common.OK(w, map[string]any{"success": true, "running": false})
}

func (s *Server) hDHCPStart(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.dhcpMu.Lock()
	defer s.dhcpMu.Unlock()
	if s.dhcpOn {
		common.Fail(w, http.StatusConflict, "409001", errors.New("DHCP 服务已在运行中"))
		return
	}
	ipRange := common.Slice(c.JSON, "ipRange")
	cfg := map[string]any{
		"ip_range":        map[string]any{"start": firstSlice(ipRange, 0), "end": firstSlice(ipRange, 1)},
		"excluded_ips":    []any{},
		"subnet_mask":     common.FirstNonEmpty(common.Str(c.JSON, "subnetMask"), "255.255.255.0"),
		"gateway":         common.Str(c.JSON, "gateway"),
		"dns_servers":     nonEmpty(common.Str(c.JSON, "firstDns"), common.Str(c.JSON, "secondDns")),
		"ping_timeout_ms": 500,
		"local_ip":        common.FirstNonEmpty(common.Str(c.JSON, "localIp"), firstLocalIP()),
	}
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if err := common.AtomicWriteFile(filepath.Join(s.cfg.DataDir, "dhcp-config.json"), b, 0o644); err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	s.dhcpOn = true
	s.writeAudit(c, "network", "dhcp-start", "启动 DHCP 服务", "success")
	common.OK(w, map[string]any{"success": true, "running": true, "config": cfg})
}

func firstSlice(v []any, i int) any {
	if i < len(v) {
		return v[i]
	}
	return ""
}

func firstLocalIP() string {
	if ips := common.LocalIPs(); len(ips) > 0 {
		return ips[0]
	}
	return "127.0.0.1"
}

func nonEmpty(vals ...string) []string {
	out := []string{}
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	return out
}

func (s *Server) hDHCPEnd(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.dhcpMu.Lock()
	s.dhcpOn = false
	s.dhcpMu.Unlock()
	common.OK(w, map[string]any{"success": true, "running": false})
}

func (s *Server) hFRPStart(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.frpMu.Lock()
	s.frpOn = true
	s.frpMu.Unlock()
	s.writeAudit(c, "network", "frpc-start", "启动内网穿透", "success")
	common.OK(w, map[string]any{"success": true, "running": true})
}

func (s *Server) hFRPStop(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.frpMu.Lock()
	s.frpOn = false
	s.frpMu.Unlock()
	common.OK(w, map[string]any{"success": true, "running": false})
}

func (s *Server) hCloudSSEStatus(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.frpMu.Lock()
	on := s.frpOn
	s.frpMu.Unlock()
	common.OK(w, map[string]any{"connected": on, "frpcRunning": on, "cloudClientId": s.loadConfigRow().CloudClientID})
}

func (s *Server) hCloudSSESync(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"success": true, "synced": true, "connected": false})
}

func (s *Server) hCloudSSEConnect(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"success": true, "connected": true, "message": "已请求建立云端连接"})
}

var wsUpgrader = websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}

func (s *Server) hWebsockifyStart(w http.ResponseWriter, r *http.Request, c *Ctx) {
	target := common.FirstNonEmpty(common.Str(c.JSON, "target"), common.Str(c.JSON, "url"))
	set := decodeTarget(target)
	if set == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("target 格式应为 host:port"))
		return
	}
	listen := common.FirstNonEmpty(os.Getenv("OTCI_WEBSOCKIFY_LISTEN"), "127.0.0.1:5903")
	s.wsMu.Lock()
	defer s.wsMu.Unlock()
	s.wsTarget = set
	if s.wsRunning {
		common.OK(w, map[string]any{"success": true, "target": set, "running": true})
		return
	}
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		common.Fail(w, http.StatusConflict, "409001", fmt.Errorf("无法监听 %s: %w", listen, err))
		return
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		s.wsMu.Lock()
		t := s.wsTarget
		s.wsMu.Unlock()
		s.proxyWS(w, r, t)
	})
	srv := &http.Server{Handler: mux}
	s.wsServer = srv
	s.wsRunning = true
	go srv.Serve(ln)
	s.writeAudit(c, "remote", "websockify-start", "启动 websockify -> "+set, "success")
	common.OK(w, map[string]any{"success": true, "target": set, "listen": listen, "running": true})
}

func decodeTarget(t string) string {
	if t == "" {
		return ""
	}
	t = strings.TrimPrefix(t, "ws://")
	t = strings.TrimPrefix(t, "tcp://")
	if i := strings.Index(t, "/"); i >= 0 {
		t = t[:i]
	}
	host, port, err := net.SplitHostPort(t)
	if err != nil || host == "" || port == "" {
		return ""
	}
	return net.JoinHostPort(host, port)
}

func (s *Server) hWebsockifyStop(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.wsMu.Lock()
	defer s.wsMu.Unlock()
	if s.wsServer != nil {
		_ = s.wsServer.Close()
		s.wsServer = nil
	}
	s.wsRunning = false
	common.OK(w, map[string]any{"success": true, "running": false})
}

func (s *Server) tryWebsockify(w http.ResponseWriter, r *http.Request) bool {
	s.wsMu.Lock()
	running, target := s.wsRunning, s.wsTarget
	s.wsMu.Unlock()
	if !running || target == "" {
		return false
	}
	s.proxyWS(w, r, target)
	return true
}

func (s *Server) proxyWS(w http.ResponseWriter, r *http.Request, target string) {
	conn, err := wsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	backend, err := net.DialTimeout("tcp", target, 3*time.Second)
	if err != nil {
		_ = conn.WriteMessage(websocket.TextMessage, []byte("backend connect failed: "+err.Error()))
		return
	}
	defer backend.Close()
	done := make(chan struct{}, 2)
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := backend.Read(buf)
			if n > 0 {
				if werr := conn.WriteMessage(websocket.BinaryMessage, buf[:n]); werr != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		done <- struct{}{}
	}()
	go func() {
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				break
			}
			if _, err := backend.Write(data); err != nil {
				break
			}
		}
		done <- struct{}{}
	}()
	<-done
}

func vncPasswordFor(key, mac string) string {
	h := sha256.Sum256([]byte(key + ":" + mac))
	return hex.EncodeToString(h[:4])
}

func (s *Server) hVncPassword(w http.ResponseWriter, r *http.Request, c *Ctx) {
	mac := common.Str(c.JSON, "mac")
	if mac == "" {
		ip := common.FirstNonEmpty(common.Str(c.JSON, "ip"), r.URL.Query().Get("ip"))
		if ip != "" {
			_ = s.db.QueryRow(`SELECT mac FROM devices WHERE ip=? AND deleted_at IS NULL`, ip).Scan(&mac)
		}
		if mac == "" && ip != "" {
			mac = ip
		}
	}
	if mac == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("ip 或 mac 必填"))
		return
	}
	common.OK(w, map[string]any{"password": vncPasswordFor(s.cfg.SignKey, normalizeMAC(mac)), "mac": normalizeMAC(mac)})
}

func (s *Server) hVncHint(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) yunpanRunning() bool {
	bin := os.Getenv("OTCI_YUNPAN_BIN")
	if bin == "" {
		return false
	}
	resp, err := s.httpClient.Get("http://127.0.0.1:" + common.Env("OTCI_YAS_PORT", "33644") + "/admin-api/system/version")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode < 500
}

func (s *Server) hYunpanStatus(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"autoBoot": false, "open": false, "execPath": os.Getenv("OTCI_YUNPAN_BIN"), "port": common.Env("OTCI_YAS_PORT", "33644"), "isServer": s.cfg.HostedMode, "running": s.yunpanRunning()})
}

func (s *Server) hYunpanAutoLoginToken(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"token": common.RandomID(16), "running": s.yunpanRunning()})
}

func (s *Server) hYunpanStart(w http.ResponseWriter, r *http.Request, c *Ctx) {
	bin := os.Getenv("OTCI_YUNPAN_BIN")
	if bin == "" {
		common.OK(w, map[string]any{"success": false, "running": false, "message": "未配置 OTCI_YUNPAN_BIN"})
		return
	}
	cmd := exec.Command(bin, "--no-browser")
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	_ = cmd.Process.Release()
	common.OK(w, map[string]any{"success": true, "running": true})
}

func (s *Server) hYunpanAutoBoot(w http.ResponseWriter, r *http.Request, c *Ctx) {
	enabled := common.Bool(c.JSON, "enabled", common.Bool(c.JSON, "autoBoot", false))
	marker := filepath.Join(s.cfg.DataDir, "yunpan-autoboot")
	if enabled {
		_ = os.WriteFile(marker, []byte("1"), 0o644)
	} else {
		_ = os.Remove(marker)
	}
	common.OK(w, map[string]any{"success": true, "autoBoot": enabled})
}

func (s *Server) hYunpanShortcut(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"success": true, "path": filepath.Join(s.cfg.DataDir, "yunpan.desktop")})
}
