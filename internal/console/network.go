package console

import (
	"bufio"
	"context"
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
	"strconv"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/misakano7545/OpenTCI/internal/common"
	"github.com/misakano7545/OpenTCI/internal/pxe"
	"github.com/misakano7545/OpenTCI/internal/transfer"
	"github.com/misakano7545/OpenTCI/internal/tunnel"
)

type networkServices struct {
	dhcp        *pxe.DHCPServer
	tftp        *pxe.TFTPServer
	http        *http.Server
	startedDHCP bool
}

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
	path := common.Str(c.JSON, "path")
	sliceStr := func(key string) []string {
		var out []string
		if arr, ok := c.JSON[key].([]any); ok {
			for _, v := range arr {
				if str, ok := v.(string); ok {
					out = append(out, str)
				}
			}
		}
		return out
	}
	targets := sliceStr("targets")
	group := common.Str(c.JSON, "group")
	port := common.Int(c.JSON, "port", 0)
	name := common.Str(c.JSON, "name")
	s.celinkMu.Lock()
	oldSnd, oldCancel := s.celinkSnd, s.celinkCancel
	s.celinkMu.Unlock()
	if path != "" {
		snd, err := transfer.NewSender(group, port, targets)
		if err != nil {
			common.Fail(w, http.StatusBadRequest, "400001", err)
			return
		}
		if v := common.Int(c.JSON, "chunkSize", 0); v > 0 {
			snd.ChunkSize = v
		}
		if v := common.Int(c.JSON, "repeats", 0); v > 0 {
			snd.Repeats = v
		}
		if oldCancel != nil {
			oldCancel()
		}
		if oldSnd != nil {
			_ = oldSnd.Close()
		}
		ctx, cancel := context.WithCancel(context.Background())
		s.celinkMu.Lock()
		s.celinkSnd = snd
		s.celinkCancel = cancel
		s.celinkStart = time.Now()
		s.celink.Running = true
		s.celink.Paused = false
		if arr, ok := c.JSON["targets"]; ok {
			if list, ok := arr.([]any); ok {
				s.celink.Targets = list
			}
		}
		s.celink.Task = c.JSON
		s.celinkMu.Unlock()
		go func() {
			err := snd.SendFile(ctx, path, name)
			s.celinkMu.Lock()
			if s.celinkSnd == snd {
				s.celink.Running = false
				if err != nil {
					s.celink.Task = map[string]any{"error": err.Error()}
				}
			}
			s.celinkMu.Unlock()
		}()
		s.writeAudit(c, "network", "celink-start", "启动同传 "+filepath.Base(path), "success")
		common.OK(w, map[string]any{"success": true, "running": true, "path": path, "group": group, "targets": targets})
		return
	}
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
	cancel, snd := s.celinkCancel, s.celinkSnd
	s.celinkCancel, s.celinkSnd = nil, nil
	s.celink.Running = false
	s.celink.Paused = false
	s.celinkMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if snd != nil {
		_ = snd.Close()
	}
	common.OK(w, map[string]any{"success": true, "running": false})
}

func (s *Server) hCelinkSpeed(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.celinkMu.Lock()
	snd := s.celinkSnd
	start := s.celinkStart
	speed := s.celink.Speed
	if speed == nil {
		speed = map[string]any{"up": 0, "down": 0}
	}
	running := s.celink.Running
	s.celinkMu.Unlock()
	if snd != nil {
		sent, total, done := snd.Stats()
		elapsed := time.Since(start).Seconds()
		if elapsed <= 0 {
			elapsed = 0.001
		}
		bps := float64(sent) / elapsed
		speed = map[string]any{"up": int64(bps), "down": 0, "bytesPerSecond": int64(bps), "sent": sent, "total": total, "done": done}
	}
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
	cancel, snd := s.celinkCancel, s.celinkSnd
	s.celinkCancel, s.celinkSnd = nil, nil
	s.celink = celinkState{Speed: map[string]any{}, Task: map[string]any{}}
	s.celinkMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if snd != nil {
		_ = snd.Close()
	}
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
		ctx["ip"] = firstLocalIP()
	}
	now := common.Now()
	ctx["startedAt"] = now
	work := filepath.Join(s.cfg.DataDir, "pxe")
	tftpRoot := filepath.Join(work, "tftp-root")
	httpRoot := filepath.Join(work, "http-root")
	for _, d := range []string{tftpRoot, httpRoot, filepath.Join(work, "logs")} {
		_ = os.MkdirAll(d, 0o755)
	}
	tftpListen := common.FirstNonEmpty(common.Str(ctx, "tftpListen"), os.Getenv("OTCI_TFTP_LISTEN"), "0.0.0.0:69")
	httpListen := common.FirstNonEmpty(common.Str(ctx, "httpListen"), os.Getenv("OTCI_PXE_HTTP_LISTEN"), "0.0.0.0:18923")

	s.stopPXEServices()
	tftp, err := pxe.StartTFTP(tftpListen, tftpRoot)
	if err != nil {
		common.Fail(w, http.StatusConflict, "409001", fmt.Errorf("启动 TFTP 失败: %w", err))
		return
	}
	httpLn, err := net.Listen("tcp", httpListen)
	if err != nil {
		_ = tftp.Close()
		common.Fail(w, http.StatusConflict, "409001", fmt.Errorf("启动 HTTP 文件服务失败: %w", err))
		return
	}
	mux := http.NewServeMux()
	mux.Handle("/tftp/", http.StripPrefix("/tftp/", http.FileServer(http.Dir(tftpRoot))))
	mux.Handle("/", http.FileServer(http.Dir(httpRoot)))
	httpSrv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go httpSrv.Serve(httpLn)

	// Bring up DHCP for the PXE boot unless one is already serving.
	var dhcpAddr string
	startedDHCP := false
	s.services.tftp = tftp
	s.services.http = httpSrv
	if !s.dhcpOn {
		cfg := pxe.DHCPConfig{
			Listen:       common.FirstNonEmpty(os.Getenv("OTCI_DHCP_LISTEN"), "0.0.0.0:67"),
			IPStart:      parseIP(common.Str(ctx, "ipStart")),
			IPEnd:        parseIP(common.Str(ctx, "ipEnd")),
			Gateway:      parseIP(common.FirstNonEmpty(common.Str(ctx, "gateway"), common.Str(ctx, "ip"))),
			SubnetMask:   parseIP(common.FirstNonEmpty(common.Str(ctx, "subnetMask"), "255.255.255.0")),
			ServerIP:     parseIP(common.Str(ctx, "ip")),
			NextServer:   parseIP(common.Str(ctx, "ip")),
			BootFile:     common.FirstNonEmpty(common.Str(ctx, "bootFile"), "grubx64.efi"),
			TFTPServer:   common.Str(ctx, "ip"),
			LeaseSeconds: 86400,
		}
		if common.Str(ctx, "listen") != "" {
			cfg.Listen = common.Str(ctx, "listen")
		}
		if cfg.IPStart == nil || cfg.IPEnd == nil {
			base := cfg.ServerIP.To4()
			if base == nil || base[3] == 0 {
				base = net.IPv4(192, 168, 10, 1).To4()
			}
			cfg.IPStart = net.IP{base[0], base[1], base[2], 100}
			cfg.IPEnd = net.IP{base[0], base[1], base[2], 200}
		}
		for _, d := range nonEmpty(common.Str(ctx, "firstDns"), common.Str(ctx, "secondDns")) {
			if ip := parseIP(d); ip != nil {
				cfg.DNS = append(cfg.DNS, ip)
			}
		}
		if srv, err := pxe.StartDHCP(cfg); err == nil {
			s.dhcpMu.Lock()
			s.dhcpSrv = srv
			s.dhcpOn = true
			s.dhcpMu.Unlock()
			startedDHCP = true
			dhcpAddr = srv.Addr()
		}
	}
	s.services.startedDHCP = startedDHCP
	ctx["tftpListen"] = tftp.Addr()
	ctx["httpListen"] = httpLn.Addr().String()
	ctx["dhcpListen"] = dhcpAddr
	b, _ := json.MarshalIndent(ctx, "", "  ")
	_ = common.AtomicWriteFile(filepath.Join(work, "runtime-context.json"), b, 0o644)
	s.pxeMu.Lock()
	s.pxeState = map[string]any{"running": true, "context": ctx, "startedAt": now, "workDir": work, "tftpListen": tftp.Addr(), "httpListen": httpLn.Addr().String(), "dhcpListen": dhcpAddr}
	s.pxeMu.Unlock()
	s.writeAudit(c, "network", "pxe-start", "启动 PXE 引导服务", "success")
	common.OK(w, map[string]any{"success": true, "running": true, "workDir": work, "context": ctx, "tftpListen": tftp.Addr(), "httpListen": httpLn.Addr().String(), "dhcpListen": dhcpAddr})
}

func parseIP(s string) net.IP {
	if s == "" {
		return nil
	}
	return net.ParseIP(s).To4()
}

func (s *Server) stopPXEServices() {
	if s.services.tftp != nil {
		_ = s.services.tftp.Close()
		s.services.tftp = nil
	}
	if s.services.http != nil {
		_ = s.services.http.Close()
		s.services.http = nil
	}
	if s.services.startedDHCP {
		s.dhcpMu.Lock()
		if s.dhcpSrv != nil {
			_ = s.dhcpSrv.Close()
			s.dhcpSrv = nil
		}
		s.dhcpOn = false
		s.dhcpMu.Unlock()
		s.services.startedDHCP = false
	}
}

func (s *Server) hPXEStop(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.stopPXEServices()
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
	cfg, err := pxe.ParseDHCPConfig(c.JSON, firstLocalIP())
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400001", err)
		return
	}
	if len(cfg.DNS) == 0 {
		for _, d := range nonEmpty(common.Str(c.JSON, "firstDns"), common.Str(c.JSON, "secondDns")) {
			if ip := parseIP(d); ip != nil {
				cfg.DNS = append(cfg.DNS, ip)
			}
		}
	}
	if cfg.Listen == "" {
		cfg.Listen = common.FirstNonEmpty(os.Getenv("OTCI_DHCP_LISTEN"), "0.0.0.0:67")
	}
	if cfg.IPStart == nil || cfg.IPEnd == nil {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("ipRange 必填"))
		return
	}
	srv, err := pxe.StartDHCP(cfg)
	if err != nil {
		common.Fail(w, http.StatusConflict, "409002", fmt.Errorf("启动 DHCP 失败: %w", err))
		return
	}
	cfgJSON := map[string]any{
		"ip_range":        map[string]any{"start": cfg.IPStart.String(), "end": cfg.IPEnd.String()},
		"excluded_ips":    []any{},
		"subnet_mask":     cfg.SubnetMask.String(),
		"gateway":         ipOrEmpty(cfg.Gateway),
		"dns_servers":     ipList(cfg.DNS),
		"ping_timeout_ms": 500,
		"local_ip":        ipOrEmpty(cfg.ServerIP),
		"listen":          srv.Addr(),
	}
	b, _ := json.MarshalIndent(cfgJSON, "", "  ")
	_ = common.AtomicWriteFile(filepath.Join(s.cfg.DataDir, "dhcp-config.json"), b, 0o644)
	s.dhcpSrv = srv
	s.dhcpOn = true
	s.writeAudit(c, "network", "dhcp-start", "启动 DHCP 服务 "+srv.Addr(), "success")
	common.OK(w, map[string]any{"success": true, "running": true, "listen": srv.Addr(), "config": cfgJSON})
}

func ipOrEmpty(ip net.IP) string {
	if ip == nil {
		return ""
	}
	return ip.String()
}

func ipList(ips []net.IP) []string {
	out := []string{}
	for _, ip := range ips {
		out = append(out, ip.String())
	}
	return out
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
	if s.dhcpSrv != nil {
		_ = s.dhcpSrv.Close()
		s.dhcpSrv = nil
	}
	s.dhcpMu.Unlock()
	common.OK(w, map[string]any{"success": true, "running": false})
}

func (s *Server) tunnelClient() *tunnel.Client {
	s.frpMu.Lock()
	defer s.frpMu.Unlock()
	return s.tunnelW
}

func (s *Server) startTunnelFromMap(m map[string]any) (*tunnel.Client, []string, error) {
	rawURL := common.FirstNonEmpty(common.Str(m, "server"), common.Str(m, "url"), os.Getenv("OTCI_CLOUD_URL"))
	if rawURL == "" {
		return nil, nil, errors.New("未配置云端地址（server/url 或 OTCI_CLOUD_URL）")
	}
	switch {
	case strings.HasPrefix(rawURL, "http://"):
		rawURL = "ws://" + strings.TrimPrefix(rawURL, "http://")
	case strings.HasPrefix(rawURL, "https://"):
		rawURL = "wss://" + strings.TrimPrefix(rawURL, "https://")
	}
	if i := strings.Index(rawURL, "/tunnel"); i > 0 {
		rawURL = rawURL[:i]
	}
	rawURL = strings.TrimRight(rawURL, "/") + "/tunnel"
	if err := tunnel.ValidateURL(rawURL); err != nil {
		return nil, nil, err
	}
	tunnels := map[string]string{"console": "127.0.0.1:" + strconv.Itoa(s.cfg.Port)}
	switch t := m["tunnels"].(type) {
	case map[string]any:
		tunnels = map[string]string{}
		for k, v := range t {
			tunnels[k] = fmt.Sprintf("%v", v)
		}
	case string:
		if parsed := tunnel.ParseTunnels(t); len(parsed) > 0 {
			tunnels = parsed
		}
	default:
		if env := os.Getenv("OTCI_CLOUD_TUNNELS"); env != "" {
			if parsed := tunnel.ParseTunnels(env); len(parsed) > 0 {
				tunnels = parsed
			}
		}
	}
	token := common.FirstNonEmpty(common.Str(m, "token"), os.Getenv("OTCI_CLOUD_TOKEN"))
	id := common.FirstNonEmpty(common.Str(m, "clientId"), os.Getenv("OTCI_CLOUD_ID"), hostname())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cl, err := tunnel.Dial(ctx, tunnel.ClientConfig{URL: rawURL, Token: token, ClientID: id, Tunnels: tunnels})
	if err != nil {
		return nil, nil, err
	}
	return cl, cl.TunnelNames(), nil
}

func (s *Server) hFRPStart(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if cur := s.tunnelClient(); cur != nil && cur.Connected() {
		common.OK(w, map[string]any{"success": true, "running": true, "clientId": cur.ClientID(), "tunnels": cur.TunnelNames()})
		return
	}
	cl, names, err := s.startTunnelFromMap(c.JSON)
	if err != nil {
		common.Fail(w, http.StatusBadGateway, "502001", err)
		return
	}
	s.frpMu.Lock()
	old := s.tunnelW
	s.tunnelW = cl
	s.frpOn = true
	s.frpMu.Unlock()
	if old != nil {
		old.Close()
	}
	s.writeAudit(c, "network", "frpc-start", "建立反向隧道 clientId="+cl.ClientID(), "success")
	common.OK(w, map[string]any{"success": true, "running": true, "clientId": cl.ClientID(), "tunnels": names})
}

func (s *Server) hFRPStop(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.frpMu.Lock()
	cl := s.tunnelW
	s.tunnelW = nil
	s.frpOn = false
	s.frpMu.Unlock()
	if cl != nil {
		cl.Close()
	}
	s.cloudMu.Lock()
	if s.cloudCn != nil {
		s.cloudCn()
		s.cloudCn = nil
	}
	s.cloudMu.Unlock()
	common.OK(w, map[string]any{"success": true, "running": false})
}

func (s *Server) hCloudSSEStatus(w http.ResponseWriter, r *http.Request, c *Ctx) {
	cl := s.tunnelClient()
	connected := cl != nil && cl.Connected()
	resp := map[string]any{"connected": connected, "frpcRunning": connected, "cloudClientId": s.loadConfigRow().CloudClientID}
	if cl != nil {
		resp["clientId"] = cl.ClientID()
		resp["tunnels"] = cl.TunnelNames()
	}
	common.OK(w, resp)
}

func (s *Server) hCloudSSESync(w http.ResponseWriter, r *http.Request, c *Ctx) {
	target := os.Getenv("OTCI_CLOUD_SYNC_URL")
	if target == "" {
		cl := s.tunnelClient()
		common.Fail(w, http.StatusBadRequest, "400010", fmt.Errorf("未配置 OTCI_CLOUD_SYNC_URL，隧道连接=%v", cl != nil && cl.Connected()))
		return
	}
	body, _ := json.Marshal(map[string]any{"clientId": s.loadConfigRow().CloudClientID, "data": c.JSON})
	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost, target, strings.NewReader(string(body)))
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400001", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	if tok := os.Getenv("OTCI_CLOUD_TOKEN"); tok != "" {
		req.Header.Set("token", tok)
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		common.Fail(w, http.StatusBadGateway, "502000", err)
		return
	}
	defer resp.Body.Close()
	common.OK(w, map[string]any{"success": resp.StatusCode < 400, "synced": resp.StatusCode < 400, "status": resp.StatusCode})
}

func (s *Server) hCloudSSEConnect(w http.ResponseWriter, r *http.Request, c *Ctx) {
	cl := s.tunnelClient()
	if cl == nil || !cl.Connected() {
		var err error
		cl, _, err = s.startTunnelFromMap(c.JSON)
		if err != nil {
			common.Fail(w, http.StatusBadGateway, "502001", err)
			return
		}
		s.frpMu.Lock()
		old := s.tunnelW
		s.tunnelW = cl
		s.frpOn = true
		s.frpMu.Unlock()
		if old != nil {
			old.Close()
		}
	}
	eventURL := os.Getenv("OTCI_CLOUD_EVENT_URL")
	if eventURL != "" {
		s.cloudMu.Lock()
		if s.cloudCn != nil {
			s.cloudCn()
		}
		ctx, cancel := context.WithCancel(context.Background())
		s.cloudCn = cancel
		s.cloudMu.Unlock()
		go s.consumeCloudEvents(ctx, eventURL, os.Getenv("OTCI_CLOUD_TOKEN"))
	}
	common.OK(w, map[string]any{"success": true, "connected": cl.Connected(), "clientId": cl.ClientID(), "tunnels": cl.TunnelNames(), "eventStream": eventURL != ""})
}

// consumeCloudEvents forwards a cloud SSE stream into the console event bus.
func (s *Server) consumeCloudEvents(ctx context.Context, url, token string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return
	}
	if token != "" {
		req.Header.Set("token", token)
	}
	req.Header.Set("Accept", "text/event-stream")
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "data:") {
			s.broadcast("cloud-sse", strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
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
