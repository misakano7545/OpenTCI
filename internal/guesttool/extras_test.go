package guesttool

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
	"github.com/misakano7545/OpenTCI/internal/transfer"
)

// waitTransferStatus polls downloadStatus until the transfer leaves queued/running.
func waitTransferStatus(t *testing.T, a *Agent, id string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		st := a.downloadStatus(map[string]any{"taskId": id})
		s, _ := st["status"].(string)
		if s != "queued" && s != "running" {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("transfer %s did not settle: %v", id, st)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestSyncReceiveFromSeedAndConfirm drives the synchronousTransfer flow over a
// real HTTP chunk seed and promotes the received image.
func TestSyncReceiveFromSeedAndConfirm(t *testing.T) {
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "peer.qcow2")
	data := bytes.Repeat([]byte("sync-image-"), 6000)
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := transfer.BuildManifest(src, 8<<10)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(transfer.Handler(m, src))
	defer srv.Close()

	a := newTestAgent(t)
	res, err := a.Dispatch("method.image.synchronousTransfer.receive", map[string]any{"seeds": []any{srv.URL}})
	if err != nil || res["taskId"] == nil {
		t.Fatalf("receive: %v %v", res, err)
	}
	deadline := time.Now().Add(15 * time.Second)
	var st map[string]any
	for {
		st, _ = a.Dispatch("method.image.synchronousTransfer.progress", nil)
		if s, _ := st["status"].(string); s == "received" || s == "failed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("receive did not settle: %v", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st["status"] != "received" {
		t.Fatalf("receive failed: %v", st)
	}
	got, err := os.ReadFile(filepath.Join(a.cfg.DiskDir, "peer.qcow2"))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("received file mismatch: %v len=%d", err, len(got))
	}
	if _, err := a.Dispatch("method.image.synchronousTransfer.confirmReceive", nil); err != nil {
		t.Fatalf("confirmReceive: %v", err)
	}
	var cur map[string]any
	if !a.readState("current-image.json", &cur) || cur["imageAliasName"] != "peer.qcow2" {
		t.Fatalf("current-image = %v", cur)
	}
	if a.efiVars()["BootGuestOS"] != "1" {
		t.Fatalf("BootGuestOS = %q", a.efiVars()["BootGuestOS"])
	}
	if _, err := a.Dispatch("method.image.synchronousTransfer.confirmReceive", nil); err == nil {
		t.Fatal("second confirmReceive should error (already completed)")
	}
}

// TestImageDownloadCancel interrupts a throttled download mid-flight.
func TestImageDownloadCancel(t *testing.T) {
	payload := bytes.Repeat([]byte("slow"), 512<<10) // 2 MiB
	var first atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", jsonNumber(len(payload)))
		if r.Header.Get("Range") == "" && !first.Swap(true) { // throttle the real stream so cancel lands mid-stream
			for off := 0; off < len(payload); off += 32 << 10 {
				end := off + 32<<10
				if end > len(payload) {
					end = len(payload)
				}
				if _, err := w.Write(payload[off:end]); err != nil {
					return
				}
				w.(http.Flusher).Flush()
				time.Sleep(20 * time.Millisecond)
			}
			return
		}
		http.ServeContent(w, r, "slow.qcow2", time.Now(), bytes.NewReader(payload))
	}))
	defer srv.Close()
	a := newTestAgent(t)
	res, err := a.Dispatch("method.image.downloadImage", map[string]any{"url": srv.URL + "/slow.qcow2", "name": "slow.qcow2"})
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res["taskId"].(string)
	if _, err := a.Dispatch("method.image.interruptTransfer", map[string]any{"transferId": id}); err != nil {
		t.Fatal(err)
	}
	st := waitTransferStatus(t, a, id)
	if st["status"] != "cancelled" {
		t.Fatalf("expected cancelled, got %v", st)
	}
	if _, err := os.Stat(filepath.Join(a.cfg.DiskDir, "slow.qcow2")); err == nil {
		t.Fatal("cancelled download must not land on disk")
	}
	// A fresh download of the same object still works after a cancel.
	res, _ = a.Dispatch("method.image.downloadImage", map[string]any{"url": srv.URL + "/slow.qcow2", "name": "slow.qcow2"})
	id2, _ := res["taskId"].(string)
	if st := waitTransferStatus(t, a, id2); st["status"] != "completed" {
		t.Fatalf("re-download after cancel: %v", st)
	}
}

func jsonNumber(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// TestExtraMethodTable exercises the per-method behaviours added beyond the
// original dispatcher: watermark, USB policy, admin password auth, export/UDisk
// listing, data disk fs type and property batch access.
func TestExtraMethodTable(t *testing.T) {
	a := newTestAgent(t)
	// watermark state round trip
	if _, err := a.Dispatch("method.screenWatermark.setSwitch", map[string]any{"enable": true, "width": 320, "opacity": 30}); err != nil {
		t.Fatal(err)
	}
	res, _ := a.Dispatch("method.screenWatermark.getInfos", nil)
	if wm, _ := res["watermark"].(map[string]any); wm["enabled"] != true || wm["width"].(float64) != 320 {
		t.Fatalf("watermark = %v", res)
	}
	// USB disable policy
	_, _ = a.Dispatch("method.usb.disableUSB", map[string]any{"disableUSB": true})
	res, _ = a.Dispatch("method.usb.status.info", nil)
	if res["disableUSB"] != true || res["state"] != "disabled" {
		t.Fatalf("usb status = %v", res)
	}
	// admin password: none saved -> any passes; saved -> verified
	res, _ = a.Dispatch("method.system.passwdAuth", map[string]any{"password": "x"})
	if res["auth"] != true {
		t.Fatalf("passwdAuth default = %v", res)
	}
	_, _ = a.Dispatch("method.device.save.admin.pwd", map[string]any{"newAdminPassword": "s3cret"})
	if res, _ = a.Dispatch("method.system.passwdAuth", map[string]any{"password": "s3cret"}); res["auth"] != true {
		t.Fatalf("passwdAuth good = %v", res)
	}
	if res, _ = a.Dispatch("method.system.passwdAuth", map[string]any{"password": "bad"}); res["auth"] != false {
		t.Fatalf("passwdAuth bad = %v", res)
	}
	// export the current image into a target folder
	img := filepath.Join(a.cfg.DiskDir, "exp.qcow2")
	_ = os.WriteFile(img, []byte("export-me"), 0o644)
	_, _ = a.Dispatch("method.image.switchImage", map[string]any{"imageAliasName": "exp.qcow2"})
	out := t.TempDir()
	res, err := a.Dispatch("method.imageExport.export", map[string]any{"target": out})
	if err != nil {
		t.Fatal(err)
	}
	if files, _ := res["files"].([]map[string]any); len(files) != 1 {
		t.Fatalf("export = %v", res)
	}
	if b, err := os.ReadFile(filepath.Join(out, "exp.qcow2")); err != nil || string(b) != "export-me" {
		t.Fatalf("exported file = %q %v", b, err)
	}
	// USB disk listing via the override root
	usb := t.TempDir()
	_ = os.WriteFile(filepath.Join(usb, "usb.qcow2"), []byte("usb"), 0o644)
	t.Setenv("OTCI_GT_UDISK_DIR", usb)
	res, _ = a.Dispatch("method.imageExport.listUDisk", nil)
	if l, _ := res["list"].([]map[string]any); len(l) != 1 || l[0]["name"] != "usb.qcow2" {
		t.Fatalf("listUDisk = %v", res)
	}
	// data disk fs type and property batch
	res, _ = a.Dispatch("method.shareDatafsType", nil)
	if res["fsType"] == "" {
		t.Fatalf("shareDatafsType = %v", res)
	}
	_, _ = a.Dispatch("method.property.config.set", map[string]any{"key": "device_role", "value": "student"})
	res, _ = a.Dispatch("method.property.config.batch.get", nil)
	if res["count"] != 1 {
		t.Fatalf("property batch = %v", res)
	}
	res, _ = a.Dispatch("method.property.get", map[string]any{"data": map[string]any{"key": "device_role", "type": "role"}})
	if res["value"] != "student" {
		t.Fatalf("property.get data envelope = %v", res)
	}
	// system hints / handup / unitserver record state
	for _, m := range []string{"method.deploy.showHandupWindow", "method.system.notice.switchOs", "method.upper.sync.service", "method.unitserver.addr.get"} {
		if res, err := a.Dispatch(m, map[string]any{"x": 1}); err != nil || res["success"] != true {
			t.Fatalf("%s: %v %v", m, res, err)
		}
	}
}

// TestGuestWebUIAndRPC checks the embedded GuestTool page and the /rpc bridge.
func TestGuestWebUIAndRPC(t *testing.T) {
	a := newTestAgent(t)
	mux := a.localMux()
	srv := httptest.NewServer(mux)
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !bytes.Contains(body, []byte("OpenTCI GuestTool")) || !bytes.Contains(body, []byte("method.image.synchronousTransfer.receive")) {
		t.Fatalf("web ui: %d %d bytes", resp.StatusCode, len(body))
	}
	post := func(payload string) (int, map[string]any) {
		r, err := http.Post(srv.URL+"/rpc", "application/json", bytes.NewBufferString(payload))
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		var j map[string]any
		_ = json.NewDecoder(r.Body).Decode(&j)
		return r.StatusCode, j
	}
	if code, j := post(`{"method":"method.sysInfo"}`); code != 200 || j["code"] != float64(0) || j["data"].(map[string]any)["deviceName"] == nil {
		t.Fatalf("rpc sysInfo: %d %v", code, j)
	}
	if code, _ := post(`{"method":"method.not.real"}`); code != 400 {
		t.Fatalf("unknown method over rpc should be 400, got %d", code)
	}
}

// TestShellHomeScreen covers the kiosk home page (OpenTCI 云桌面系统): brand,
// device info panel, empty state, image cards and the start action.
func TestShellHomeScreen(t *testing.T) {
	a := newTestAgent(t)
	srv := httptest.NewServer(a.localMux())
	defer srv.Close()
	get := func(path string) (int, string) {
		r, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, _ := io.ReadAll(r.Body)
		return r.StatusCode, string(b)
	}
	if code, body := get("/shell"); code != 200 || !strings.Contains(body, "OpenTCI 云桌面系统 V"+common.BuildVersion) || !strings.Contains(body, "暂无镜像") || strings.Contains(body, "%%") {
		t.Fatalf("empty shell: %d %.200s", code, body)
	}
	_ = os.WriteFile(filepath.Join(a.cfg.DiskDir, "demo-win10.qcow2"), make([]byte, 4096), 0o644)
	if _, body := get("/shell"); !strings.Contains(body, "共 1 个镜像") || !strings.Contains(body, "demo-win10.qcow2") || !strings.Contains(body, ">启动<") {
		t.Fatalf("image card missing: %.300s", body)
	}
	if code, body := get("/shell/op?op=start&name=demo-win10.qcow2"); code != 200 || !strings.Contains(body, "正在启动镜像") {
		t.Fatalf("start op: %d %.200s", code, body)
	}
	var cur map[string]any
	if !a.readState("current-image.json", &cur) || cur["imageAliasName"] != "demo-win10.qcow2" {
		t.Fatalf("current image not set: %v", cur)
	}
	if a.efiVars()["BootGuestOS"] != "1" {
		t.Fatalf("BootGuestOS = %q", a.efiVars()["BootGuestOS"])
	}
	if code, body := get("/shell?view=about"); code != 200 || !strings.Contains(body, "关于 OpenTCI 云桌面系统") {
		t.Fatalf("about view: %d", code)
	}
	if code, _ := get("/shell/op?op=start&name=../etc"); code != 400 {
		t.Fatalf("bad image name should be 400, got %d", code)
	}
}

// The Windows guest agent (SeewoGuestAgent.exe) registers 15 method names that
// the Linux host side does not; every one must dispatch without "unknown method".
func TestWindowsOnlyMethods(t *testing.T) {
	a := newTestAgent(t)
	names := []string{
		"method.app.runmode", "method.common.lower.sync", "method.common.upper.sync",
		"method.device.set.bootMode", "method.device.set.user.name", "method.image.copy",
		"method.net.topo.clear", "method.net.topo.get", "method.net.topo.set",
		"method.network.config.set", "method.network.set.netConfig", "method.network.switch.mode",
		"method.reboot", "method.shutdown", "method.system.networkConfig",
	}
	for _, n := range names {
		res, err := a.Dispatch(n, map[string]any{"mode": 1, "bootMode": 1, "userName": "u"})
		if err != nil || res["success"] != true {
			t.Fatalf("%s = %v, %v", n, res, err)
		}
	}
	// net.topo round trip
	if _, err := a.Dispatch("method.net.topo.set", map[string]any{"topo": "x"}); err != nil {
		t.Fatal(err)
	}
	if res, _ := a.Dispatch("method.net.topo.get", nil); res["topo"] != "x" {
		t.Fatalf("net.topo.get = %v", res)
	}
	if res, _ := a.Dispatch("method.net.topo.clear", nil); len(res) != 1 || res["success"] != true {
		t.Fatalf("net.topo.clear = %v", res)
	}
	// system actions stay dry-run unless OTCI_GT_ALLOW_SYSTEM_ACTIONS=1
	if res, _ := a.Dispatch("method.reboot", nil); res["dryRun"] != true {
		t.Fatalf("method.reboot = %v", res)
	}
}

// The shell sub views: settings landing, editable sub pages, seat number,
// import, sync and the noVNC page.
func TestShellViews(t *testing.T) {
	a := newTestAgent(t)
	srv := httptest.NewServer(a.localMux())
	defer srv.Close()

	code, body := getBody(t, srv.URL+"/shell?view=settings")
	if code != 200 || !strings.Contains(body, "座位号 / 设备编码") || !strings.Contains(body, "还原配置") || !strings.Contains(body, "远程协助") {
		t.Fatalf("settings landing = %d, %s", code, body[:200])
	}
	_, body = getBody(t, srv.URL+"/shell?view=seat")
	if !strings.Contains(body, `name="value"`) || !strings.Contains(body, "save-seat") {
		t.Fatalf("seat form missing: %s", body[:300])
	}
	// save the seat and see it back
	_, body = getBody(t, srv.URL+"/shell/op?op=save-seat&value=A-12")
	if !strings.Contains(body, "座位号已保存") {
		t.Fatalf("seat save: %s", body[:300])
	}
	_, body = getBody(t, srv.URL+"/shell?view=settings-restore")
	if !strings.Contains(body, "restorePeriod") || !strings.Contains(body, "save-restore") {
		t.Fatalf("restore form missing: %s", body[:300])
	}
	_, body = getBody(t, srv.URL+"/shell?view=settings-device")
	if !strings.Contains(body, "设备信息") {
		t.Fatalf("device info page: %s", body[:300])
	}
	_, body = getBody(t, srv.URL+"/shell?view=import")
	if !strings.Contains(body, "镜像导入") {
		t.Fatalf("import view: %s", body[:300])
	}
	_, body = getBody(t, srv.URL+"/shell?view=sync")
	if !strings.Contains(body, "镜像同传") || !strings.Contains(body, "空闲") {
		t.Fatalf("sync view: %s", body[:300])
	}
	// noVNC page + embedded assets (page is token-gated; use the token link)
	tokv := a.vncToken()
	_, body = getBody(t, srv.URL+"/vnc?t="+tokv)
	if !strings.Contains(body, "/vnc/novnc/core/rfb.js") {
		t.Fatalf("vnc page missing script: %s", body[:200])
	}
	r, err := http.Get(srv.URL + "/vnc/novnc/core/rfb.js")
	if err != nil || r.StatusCode != 200 {
		t.Fatalf("rfb.js = %v, %v", r, err)
	}
	r.Body.Close()
	r, err = http.Get(srv.URL + "/vnc/novnc/core/util/int.js")
	if err != nil || r.StatusCode != 200 {
		t.Fatalf("int.js = %v, %v", r, err)
	}
	r.Body.Close()
	// ws proxy to a closed port: should still upgrade or fail cleanly, not panic
	r, err = http.Get(srv.URL + "/vnc/ws")
	if err != nil {
		t.Fatalf("ws probe: %v", err)
	}
	r.Body.Close()
}
