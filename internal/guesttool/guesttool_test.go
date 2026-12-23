package guesttool

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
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

	"github.com/gorilla/websocket"
	"github.com/misakano7545/OpenTCI/internal/common"
)

func TestDecideBootMode(t *testing.T) {
	cases := []struct {
		name string
		in   BootFlags
		mode string
		act  string
	}{
		{"normal", BootFlags{Bootenv: "1", BootGuestOS: "2"}, "normal", "--Run"},
		{"ctrl-f5", BootFlags{Bootenv: "1", CtrlF5Status: "1"}, "restore", "rm-all-delta-and-reboot"},
		{"pending-reset", BootFlags{Bootenv: "1", PendingReset: true}, "normal", "reset-terminal-boot"},
		{"guest-running", BootFlags{Bootenv: "1", BootGuestOSStatus: "1"}, "normal", "--Fix"},
		{"force-once", BootFlags{Bootenv: "1", BootHostForceOnce: "1"}, "normal", "--UpdateOS"},
		{"guest-os", BootFlags{Bootenv: "1", BootGuestOS: "1"}, "guestos", "boot-guestos"},
		{"bootenv-restore", BootFlags{Bootenv: "7"}, "restore", "rm-all-delta-and-reboot"},
		{"bootenv-installer", BootFlags{Bootenv: "3"}, "installer", "run-installer"},
		{"bootenv-update", BootFlags{Bootenv: "2"}, "update", "--UpdateOS"},
		{"bootenv-backup", BootFlags{Bootenv: "6"}, "backup", "reboot"},
	}
	for _, tc := range cases {
		d := DecideBootMode(tc.in)
		if d.Mode != tc.mode || d.Action != tc.act {
			t.Errorf("%s: got mode=%s action=%s, want %s/%s", tc.name, d.Mode, d.Action, tc.mode, tc.act)
		}
	}
	if got := ChooseBootTarget(BootFlags{BootGuestOS: "1"}); got != "guestos" {
		t.Errorf("ChooseBootTarget guestos = %s", got)
	}
	if got := ChooseBootTarget(BootFlags{BootGuestOS: "3"}); got != "uefi-image-menu" {
		t.Errorf("ChooseBootTarget menu = %s", got)
	}
}

func newTestAgent(t *testing.T) *Agent {
	t.Helper()
	return newTestAgentCfg(t, nil)
}

func newTestAgentCfg(t *testing.T, mutate func(*Config)) *Agent {
	t.Helper()
	dir := t.TempDir()
	cfg := DefaultConfig()
	cfg.DataDir = filepath.Join(dir, "data")
	cfg.DiskDir = filepath.Join(dir, "disk")
	cfg.ConfigDir = filepath.Join(dir, "disk", "config")
	cfg.CowDir = filepath.Join(dir, "cow")
	cfg.HTTPAddr = "127.0.0.1:0"
	cfg.SignalAddr = "127.0.0.1:0"
	cfg.AbilityAddr = "127.0.0.1:0"
	cfg.LocalWSAddr = "127.0.0.1:0"
	if mutate != nil {
		mutate(&cfg)
	}
	a, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

func TestAgentDispatch(t *testing.T) {
	a := newTestAgent(t)
	res, err := a.Dispatch("method.baseInfo", nil)
	if err != nil || res["version"] == nil || res["name"] == nil {
		t.Fatalf("baseInfo: %v %v", res, err)
	}
	// Restore sets the pending-reset flag and the force-once EFI variable.
	res, err = a.Dispatch("method.device.restore", map[string]any{"deleteDataDisk": true})
	if err != nil || res["pendingReset"] != true {
		t.Fatalf("restore: %v %v", res, err)
	}
	if !fileExists(filepath.Join(a.cfg.CowDir, ".tci_pending_reset")) {
		t.Fatal("pending reset file not created")
	}
	if a.efiVars()["BootHostForceOnce"] != "1" {
		t.Fatalf("BootHostForceOnce=%s", a.efiVars()["BootHostForceOnce"])
	}
	// Rename.
	if _, err := a.Dispatch("method.device.rename", map[string]any{"name": "教室-01"}); err != nil {
		t.Fatalf("rename: %v", err)
	}
	info, _ := a.Dispatch("method.baseInfo", nil)
	if info["hostname"] != "教室-01" {
		t.Fatalf("hostname not updated: %v", info["hostname"])
	}
	// Switch image.
	if _, err := a.Dispatch("method.device.switch.image", map[string]any{"versionId": "v-1", "imageAliasName": "win11"}); err != nil {
		t.Fatalf("switch image: %v", err)
	}
	var sel map[string]any
	if !a.readState("current-image.json", &sel) || sel["versionId"] != "v-1" {
		t.Fatalf("current image state: %v", sel)
	}
	// Image list sees a qcow2 file in the disk dir.
	if err := os.WriteFile(filepath.Join(a.cfg.DiskDir, "base.qcow2"), []byte("img"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, _ = a.Dispatch("method.image.get.imageList", nil)
	if len(res["images"].([]map[string]any)) != 1 {
		t.Fatalf("image list: %v", res)
	}
	// Reboot is dry-run unless explicitly enabled.
	res, err = a.Dispatch("method.device.reboot", nil)
	if err != nil || res["executed"] != false || res["accepted"] != true {
		t.Fatalf("reboot dry-run: %v %v", res, err)
	}
	// Integrate image download task id.
	res, err = a.Dispatch("method.image.downloadImage", map[string]any{"url": "http://127.0.0.1:1/img"})
	if err != nil || res["taskId"] == nil {
		t.Fatalf("downloadImage: %v %v", res, err)
	}
	// Wait for the background transfer to settle so it cannot race TempDir cleanup.
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, _ := a.Dispatch("method.image.downloadStatus", map[string]any{"taskId": res["taskId"]})
		if st["status"] == "failed" || st["status"] == "completed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("download did not settle: %v", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Unimplemented method.* names are errors (no generic acceptance fallback).
	if _, err := a.Dispatch("method.some.future.action", map[string]any{"x": 1}); err == nil {
		t.Fatal("expected an error for an unknown method.* name")
	}
	if _, err := a.Dispatch("bogus", nil); err == nil {
		t.Fatal("expected error for non-method")
	}
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func TestAgentHTTPAndAbility(t *testing.T) {
	a := newTestAgent(t)
	web := httptest.NewServer(a.localMux())
	defer web.Close()
	resp, err := http.Get(web.URL + "/api/v1/device")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(b), `"code":0`) {
		t.Fatalf("device endpoint: %d %s", resp.StatusCode, string(b))
	}
	// RPC endpoint.
	rpc := map[string]any{"method": "method.baseInfo", "params": map[string]any{}}
	pb, _ := json.Marshal(rpc)
	resp, err = http.Post(web.URL+"/rpc", "application/json", bytes.NewReader(pb))
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), `"code":0`) {
		t.Fatalf("rpc: %d %s", resp.StatusCode, string(b))
	}

	ability := httptest.NewServer(a.abilityMux())
	defer ability.Close()
	resp, err = http.Get(ability.URL + "/software_activity/api/v3/ping")
	if err != nil {
		t.Fatal(err)
	}
	pong, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(pong) != "pong" {
		t.Fatalf("ping: %q", string(pong))
	}
	resp, err = http.Get(ability.URL + "/software_activity/api/v3/software/info?software=busybox")
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), `"code":0`) {
		t.Fatalf("software info: %s", string(b))
	}
	resp, err = http.Get(ability.URL + "/software_activity/api/v3/icon/get_by_software?software=busybox")
	if err != nil {
		t.Fatal(err)
	}
	b, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(b), "data:image/svg+xml;base64,") {
		t.Fatalf("icon: %s", string(b))
	}
	resp, err = http.Get(ability.URL + "/software_activity/api/v2/activity")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("activity status: %d", resp.StatusCode)
	}
}

func TestAgentSignalWebSocket(t *testing.T) {
	a := newTestAgent(t)
	srv := httptest.NewServer(http.HandlerFunc(a.signalHandler))
	defer srv.Close()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/signal"
	dialer := websocket.Dialer{HandshakeTimeout: 3 * time.Second}
	conn, _, err := dialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if err := conn.WriteJSON(map[string]any{"id": 1, "method": "method.baseInfo", "params": map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var resp map[string]any
	if err := conn.ReadJSON(&resp); err != nil {
		t.Fatalf("read: %v", err)
	}
	if resp["code"].(float64) != 0 || resp["result"] == nil {
		t.Fatalf("unexpected ws response: %v", resp)
	}
	if err := conn.WriteJSON(map[string]any{"id": 2, "method": "method.device.restore", "params": map[string]any{}}); err != nil {
		t.Fatal(err)
	}
	if err := conn.ReadJSON(&resp); err != nil || resp["code"].(float64) != 0 {
		t.Fatalf("restore ws: %v %v", resp, err)
	}
	if !fileExists(filepath.Join(a.cfg.CowDir, ".tci_pending_reset")) {
		t.Fatal("restore via ws did not set pending reset")
	}
}

func TestEFIVarfsAndDiskRestore(t *testing.T) {
	efiDir := t.TempDir()
	t.Setenv("OTCI_GT_EFIVARS_DIR", efiDir)
	a := newTestAgentCfg(t, func(c *Config) { c.AllowSystemActions = true })
	base := filepath.Join(a.cfg.DiskDir, "base.qcow2")
	diff := filepath.Join(a.cfg.DiskDir, "overlay.diff")
	if err := os.WriteFile(base, []byte("base"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(diff, []byte("delta"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := a.Dispatch("method.device.restore", map[string]any{})
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if res["simulated"] != false || res["deletedDiffs"].(int) != 1 {
		t.Fatalf("restore result = %v", res)
	}
	if fileExists(diff) {
		t.Fatal("diff file was not removed")
	}
	if !fileExists(base) {
		t.Fatal("base image must be kept")
	}
	// The real efivarfs entry carries the attribute header and the value bytes.
	raw, err := os.ReadFile(filepath.Join(efiDir, "BootHostForceOnce-"+efiVarGUID))
	if err != nil {
		t.Fatalf("efivar not written: %v", err)
	}
	if len(raw) != 5 || raw[0] != 0x07 || raw[1] != 0 || raw[2] != 0 || raw[3] != 0 || string(raw[4:]) != "1" {
		t.Fatalf("efivar payload = %v", raw)
	}
	// Firmware-side variable values override the JSON cache.
	guest := append([]byte{0x07, 0, 0, 0}, []byte("1")...)
	if err := os.WriteFile(filepath.Join(efiDir, "BootGuestOS-"+efiVarGUID), guest, 0o644); err != nil {
		t.Fatal(err)
	}
	if v, ok := a.EFIVar("BootGuestOS"); !ok || v != "1" {
		t.Fatalf("EFIVar = %q %v", v, ok)
	}
	if got, ok := a.Dispatch("method.baseInfo", nil); ok != nil {
		t.Fatalf("baseInfo: %v", got)
	}

	// Boot-time restore apply clears the pending flag and remaining diffs.
	if err := os.WriteFile(filepath.Join(a.cfg.DiskDir, "x.delta"), []byte("d"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := a.RunRestoreApply()
	if err != nil || out["deletedDiffs"].(int) != 1 || out["hadPendingReset"] != true {
		t.Fatalf("restore apply = %v %v", out, err)
	}
	if fileExists(filepath.Join(a.cfg.CowDir, ".tci_pending_reset")) {
		t.Fatal("pending flag not cleared")
	}

	// Dry-run mode keeps files intact.
	a2 := newTestAgentCfg(t, nil)
	diff2 := filepath.Join(a2.cfg.DiskDir, "keep.diff")
	if err := os.WriteFile(diff2, []byte("d"), 0o644); err != nil {
		t.Fatal(err)
	}
	res2, err := a2.Dispatch("method.device.restore", map[string]any{})
	if err != nil || res2["simulated"] != true {
		t.Fatalf("dry-run restore = %v %v", res2, err)
	}
	if !fileExists(diff2) {
		t.Fatal("dry-run restore removed diff file")
	}
}

func TestResolveModeTable(t *testing.T) {
	cases := []struct {
		name, env, cmdline, data, etc, url, want string
	}{
		{"default no url", "", "", "", "", "", ModeStandalone},
		{"default with url", "", "", "", "", "http://console:33633", ModeLinked},
		{"env standalone wins", "standalone", "otci.mode=linked", "linked", "linked", "http://c", ModeStandalone},
		{"cmdline beats config", "", "otci.mode=linked", "standalone", "standalone", "http://c", ModeLinked},
		{"cmdline standalone", "", "otci.mode=standalone", "linked", "linked", "http://c", ModeStandalone},
		{"cmdline linked without url falls back", "", "otci.mode=linked", "", "", "", ModeStandalone},
		{"data config beats etc", "", "", "standalone", "linked", "http://c", ModeStandalone},
		{"etc default", "", "", "", "linked", "http://c", ModeLinked},
		{"chinese alias", "单机", "", "", "", "http://c", ModeStandalone},
		{"chinese alias linked", "联动", "", "", "", "http://c", ModeLinked},
		{"unknown ignored", "bogus", "", "", "", "http://c", ModeLinked},
	}
	for _, tc := range cases {
		if got := resolveMode(tc.env, tc.cmdline, tc.data, tc.etc, tc.url); got != tc.want {
			t.Errorf("%s: got %q want %q", tc.name, got, tc.want)
		}
	}
}

func TestWriteModeAndResolve(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("OTCI_GT_CONFIG_DIR", dir)
	t.Setenv("OTCI_GT_MODE", "")
	t.Setenv("OTCI_GT_CONSOLE_URL", "")

	if err := WriteMode("standalone"); err != nil {
		t.Fatalf("WriteMode: %v", err)
	}
	if got := ResolveMode(); got != ModeStandalone {
		t.Fatalf("ResolveMode after standalone = %q", got)
	}
	if err := WriteMode("bogus"); err == nil {
		t.Fatal("expected error for unknown mode")
	}
	// linked only takes effect once a console URL is present.
	if err := WriteMode("linked"); err != nil {
		t.Fatal(err)
	}
	if got := ResolveMode(); got != ModeStandalone {
		t.Fatalf("linked without console URL = %q, want standalone", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "console.url"), []byte("http://console.local:33633\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ResolveMode(); got != ModeLinked {
		t.Fatalf("linked with console URL = %q", got)
	}
	if got := ResolveConsoleURL(); got != "http://console.local:33633" {
		t.Fatalf("ResolveConsoleURL = %q", got)
	}
}

func TestDefaultConfigModeAndSignalBind(t *testing.T) {
	for _, k := range []string{"OTCI_GT_MODE", "OTCI_GT_CONSOLE_URL", "OTCI_GT_SIGNAL_ADDR"} {
		t.Setenv(k, "")
	}
	cfg := DefaultConfig()
	if cfg.Mode != ModeStandalone || cfg.SignalAddr != "127.0.0.1:12377" {
		t.Fatalf("standalone default: mode=%q signal=%q", cfg.Mode, cfg.SignalAddr)
	}
	t.Setenv("OTCI_GT_CONSOLE_URL", "http://console:33633")
	cfg = DefaultConfig()
	if cfg.Mode != ModeLinked || cfg.SignalAddr != "0.0.0.0:12377" {
		t.Fatalf("linked default: mode=%q signal=%q", cfg.Mode, cfg.SignalAddr)
	}
	t.Setenv("OTCI_GT_MODE", "standalone")
	t.Setenv("OTCI_GT_SIGNAL_ADDR", "0.0.0.0:23456")
	cfg = DefaultConfig()
	if cfg.Mode != ModeStandalone || cfg.SignalAddr != "0.0.0.0:23456" {
		t.Fatalf("explicit signal addr: mode=%q signal=%q", cfg.Mode, cfg.SignalAddr)
	}
}

func TestRegisterOnlyWhenLinked(t *testing.T) {
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/device/register" {
			atomic.AddInt32(&hits, 1)
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"code":"000000"}`))
	}))
	defer srv.Close()

	standalone := newTestAgentCfg(t, func(c *Config) { c.Mode = ModeStandalone; c.ConsoleURL = srv.URL })
	standalone.registerWithConsole()
	if atomic.LoadInt32(&hits) != 0 {
		t.Fatalf("standalone registered with console")
	}
	if info, _ := standalone.Dispatch("method.baseInfo", nil); info["mode"] != ModeStandalone {
		t.Fatalf("baseInfo mode = %v", info["mode"])
	}

	linked := newTestAgentCfg(t, func(c *Config) { c.Mode = ModeLinked; c.ConsoleURL = srv.URL })
	linked.registerWithConsole()
	if atomic.LoadInt32(&hits) != 1 {
		t.Fatalf("linked mode did not register: hits=%d", hits)
	}
	if info, _ := linked.Dispatch("method.baseInfo", nil); info["mode"] != ModeLinked || info["consoleUrl"] != srv.URL {
		t.Fatalf("linked baseInfo = %v %v", info["mode"], info["consoleUrl"])
	}
}

func TestDualSlotSelection(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("OTCI_GT_DISK_DIR", filepath.Join(dir, "disk"))
	t.Setenv("OTCI_GT_CONFIG_DIR", filepath.Join(dir, "config"))
	if err := os.MkdirAll(filepath.Join(dir, "disk"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	// No images: default os1.
	if got := ActiveSlot(); got != Slot1 {
		t.Fatalf("empty disk active = %q", got)
	}
	// Only os2 present: fall back to os2.
	if err := os.WriteFile(SlotImage(Slot2), []byte("img"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := ActiveSlot(); got != Slot2 {
		t.Fatalf("only os2 present active = %q", got)
	}
	if err := os.WriteFile(SlotImage(Slot1), []byte("img"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Both present: explicit switch wins.
	if err := SetActiveSlot("os2"); err != nil {
		t.Fatal(err)
	}
	if got := ActiveSlot(); got != Slot2 {
		t.Fatalf("after switch active = %q", got)
	}
	if err := SetActiveSlot("bogus"); err == nil {
		t.Fatal("expected error for unknown slot")
	}
	a := newTestAgentCfg(t, func(c *Config) {
		c.Mode = ModeStandalone
		c.DiskDir = filepath.Join(dir, "disk")
		c.ConfigDir = filepath.Join(dir, "config")
	})
	res, err := a.Dispatch("method.device.switchSlot", map[string]any{"slot": "os1"})
	if err != nil || res["active"] != Slot1 {
		t.Fatalf("switchSlot: %v %v", res, err)
	}
	info, err := a.Dispatch("method.device.get.slots", nil)
	if err != nil || info["active"] != Slot1 || info["os2"] != true {
		t.Fatalf("get.slots: %v %v", info, err)
	}
}

func TestDiskVarBlock(t *testing.T) {
	dev := filepath.Join(t.TempDir(), "disk.img")
	if err := os.WriteFile(dev, make([]byte, 512*1100), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := diskVars(dev); len(got) != 0 {
		t.Fatalf("blank disk should have no vars: %v", got)
	}
	if err := setDiskVar(dev, "BootGuestOS", "1"); err != nil {
		t.Fatalf("setDiskVar: %v", err)
	}
	raw, _ := os.ReadFile(dev)
	if string(raw[999*512:999*512+16]) != "OpenTCIVarBlock!" {
		t.Fatalf("magic not at LBA 999: %q", raw[999*512:999*512+16])
	}
	got := diskVars(dev)
	if got["BootGuestOS"] != "1" || got["BootHostForceOnce"] != "2" {
		t.Fatalf("vars = %v", got)
	}
	// Unknown names land in the extension table so firmware-rejected EFI
	// variables persist too.
	if err := setDiskVar(dev, "NoSuchVar", "hello"); err != nil {
		t.Fatalf("setDiskVar unknown: %v", err)
	}
	if got := diskVars(dev)["NoSuchVar"]; got != "hello" {
		t.Fatalf("extra var = %q", got)
	}
	if err := setDiskVar(dev, "ActiveFlag", "1"); err == nil {
		t.Fatal("expected error for ActiveFlag")
	}
	// GuestTool uses the block when efivarfs is absent.
	efiDir := filepath.Join(t.TempDir(), "no-efivars")
	t.Setenv("OTCI_GT_EFIVARS_DIR", efiDir)
	t.Setenv("OTCI_GT_DISKVAR_DEV", dev)
	a := newTestAgent(t)
	if err := a.SetEFIVar("BootGuestOSStatus", "1"); err != nil {
		t.Fatalf("SetEFIVar: %v", err)
	}
	if v, _ := a.EFIVar("BootGuestOSStatus"); v != "1" {
		t.Fatalf("EFIVar = %q", v)
	}
	if got := diskVars(dev)["BootGuestOSStatus"]; got != "1" {
		t.Fatalf("disk var not written: %q", got)
	}
}

func TestLocalWSEnvelopeAndImport(t *testing.T) {
	a := newTestAgent(t)
	srv := httptest.NewServer(http.HandlerFunc(a.localWSHandler))
	defer srv.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = os.WriteFile(filepath.Join(a.cfg.DiskDir, "demo.qcow2"), []byte("img"), 0o644)

	// Local UI envelope: messageId + param + sign (empty like the real UI).
	if err := conn.WriteJSON(map[string]any{"messageId": "m1", "traceId": "t1", "method": "/method.imageImport.listUDiskImages", "param": map[string]any{}, "timestamp": time.Now().Unix(), "sign": ""}); err != nil {
		t.Fatal(err)
	}
	var resp map[string]any
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err := conn.ReadJSON(&resp); err != nil {
		t.Fatal(err)
	}
	if resp["messageId"] != "m1" || resp["code"] != "000000" {
		t.Fatalf("list reply = %v", resp)
	}
	imgs := resp["data"].(map[string]any)["images"].([]any)
	if len(imgs) != 1 || imgs[0].(map[string]any)["name"] != "demo.qcow2" {
		t.Fatalf("images = %v", imgs)
	}

	// Import copies the source file into the disk dir and pushes real progress.
	src := filepath.Join(t.TempDir(), "imported.qcow2")
	if err := os.WriteFile(src, []byte("imported-image-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteJSON(map[string]any{"messageId": "m2", "traceId": "t2", "method": "method.imageImport.import", "param": map[string]any{"transferId": "tr1", "path": src}, "timestamp": time.Now().Unix()}); err != nil {
		t.Fatal(err)
	}
	if err := conn.ReadJSON(&resp); err != nil || resp["code"] != "000000" {
		t.Fatalf("import reply = %v %v", resp, err)
	}
	last, st := 0, 0
	for {
		if err := conn.ReadJSON(&resp); err != nil {
			t.Fatalf("progress: %v", err)
		}
		if resp["method"] != "method.imageImport.progress" {
			t.Fatalf("unexpected push: %v", resp)
		}
		tr := resp["param"].(map[string]any)["transfer"].(map[string]any)
		if tr["transferId"] != "tr1" {
			t.Fatalf("transfer id = %v", tr)
		}
		last = int(tr["progress"].(float64))
		st = int(tr["state"].(float64))
		if st == 2 {
			break
		}
	}
	if last != 100 {
		t.Fatalf("final progress = %d", last)
	}
	if got, err := os.ReadFile(filepath.Join(a.cfg.DiskDir, "imported.qcow2")); err != nil || string(got) != "imported-image-bytes" {
		t.Fatalf("imported file = %q %v", got, err)
	}
	if a.efiVars()["BootGuestOS"] != "1" {
		t.Fatalf("import did not arm BootGuestOS: %v", a.efiVars())
	}
	// Missing source is rejected instead of reporting a fake success.
	if _, err := a.Dispatch("method.imageImport.import", map[string]any{"transferId": "tr2"}); err == nil {
		t.Fatal("expected error when images lack a path")
	}
}

func TestImageDownloadHTTP(t *testing.T) {
	payload := bytes.Repeat([]byte("qcow2-block-"), 4096)
	sum := sha256.Sum256(payload)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/download" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(payload)
	}))
	defer srv.Close()
	a := newTestAgent(t)

	// Good download: lands in disk dir, arms BootGuestOS=1.
	res, err := a.Dispatch("method.image.downloadImage", map[string]any{
		"url": srv.URL + "/download", "name": "win10.qcow2", "sha256": hex.EncodeToString(sum[:]), "size": len(payload),
	})
	if err != nil || res["accepted"] != true {
		t.Fatalf("downloadImage: %v %v", res, err)
	}
	id := res["taskId"].(string)
	deadline := time.Now().Add(3 * time.Second)
	for {
		st, _ := a.Dispatch("method.image.downloadStatus", map[string]any{"taskId": id})
		if st["status"] == "completed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("download did not complete: %v", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got, _ := os.ReadFile(filepath.Join(a.cfg.DiskDir, "win10.qcow2")); len(got) != len(payload) {
		t.Fatalf("downloaded size = %d", len(got))
	}
	if a.efiVars()["BootGuestOS"] != "1" {
		t.Fatal("download did not arm BootGuestOS")
	}
	var cur map[string]any
	if !a.readState("current-image.json", &cur) || cur["imageAliasName"] != "win10.qcow2" {
		t.Fatalf("current image = %v", cur)
	}

	// sha256 mismatch: rejected and no image left behind.
	bad, err := a.Dispatch("method.image.downloadImage", map[string]any{
		"url": srv.URL + "/download", "name": "bad.qcow2", "sha256": strings.Repeat("0", 64),
	})
	if err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for {
		st, _ := a.Dispatch("method.image.downloadStatus", map[string]any{"taskId": bad["taskId"]})
		if st["status"] == "failed" {
			if st["error"] != "sha256 mismatch" {
				t.Fatalf("failed state = %v", st)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("bad download did not fail: %v", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := os.Stat(filepath.Join(a.cfg.DiskDir, "bad.qcow2")); !os.IsNotExist(err) {
		t.Fatal("bad image should not exist")
	}
}

func TestSuperConnectEncryptedFrames(t *testing.T) {
	a := newTestAgent(t)
	srv := httptest.NewServer(http.HandlerFunc(a.superConnectHandler))
	defer srv.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	req := `{"messageId":"s1","method":"method.baseInfo","param":{},"timestamp":1700000000,"sign":""}`
	enc, err := common.EncryptPayload(common.SuperConnectKey, req)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.WriteJSON(map[string]any{"data": enc}); err != nil {
		t.Fatal(err)
	}
	var reply map[string]any
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err := conn.ReadJSON(&reply); err != nil {
		t.Fatal(err)
	}
	plain, err := common.DecryptPayload(common.SuperConnectKey, reply["data"].(string))
	if err != nil {
		t.Fatalf("decrypt reply: %v", err)
	}
	var inner map[string]any
	if err := json.Unmarshal([]byte(plain), &inner); err != nil {
		t.Fatal(err)
	}
	if inner["messageId"] != "s1" || inner["code"].(float64) != 0 || inner["sign"] == "" {
		t.Fatalf("reply = %v", inner)
	}
	if want := common.Sign("", "method.baseInfo", map[string]any{}, 1700000000); inner["sign"] != want {
		t.Fatalf("sign = %v want %s", inner["sign"], want)
	}
}

func TestEFIVarWriteFailureFallsBackToDiskVar(t *testing.T) {
	dir := t.TempDir()
	efiDir := filepath.Join(dir, "efivars")
	if err := os.MkdirAll(efiDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A non-empty directory at the variable path makes the efivarfs write fail.
	blocker := filepath.Join(efiDir, "BootGuestOS-"+efiVarGUID)
	if err := os.MkdirAll(blocker, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(blocker, "x"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dev := filepath.Join(dir, "disk.img")
	if err := os.WriteFile(dev, make([]byte, 512*1100), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OTCI_GT_EFIVARS_DIR", efiDir)
	t.Setenv("OTCI_GT_DISKVAR_DEV", dev)
	a := newTestAgent(t)
	if err := a.SetEFIVar("BootGuestOS", "1"); err != nil {
		t.Fatalf("SetEFIVar should fall back to diskvar: %v", err)
	}
	if got := diskVars(dev)["BootGuestOS"]; got != "1" {
		t.Fatalf("diskvar BootGuestOS = %q", got)
	}
	if v, _ := a.EFIVar("BootGuestOS"); v != "1" {
		t.Fatalf("EFIVar read back = %q", v)
	}
}

func TestObservedLocalWSMethods(t *testing.T) {
	a := newTestAgent(t)
	res, err := a.Dispatch("PCActive.GetIsActive", nil)
	if err != nil || res["IsActive"] != true || res["activeStyle"] != 2 {
		t.Fatalf("PCActive.GetIsActive: %v %v", res, err)
	}
	info, err := a.Dispatch("method.sysInfo", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"deviceName", "bootMode", "lanIP", "diskCapacity", "versionInfo"} {
		if _, ok := info[k]; !ok {
			t.Fatalf("sysInfo missing %s: %v", k, info)
		}
	}
	net, err := a.Dispatch("method.system.getNetworkConfig", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := net["nics"]; !ok {
		t.Fatalf("getNetworkConfig: %v", net)
	}
	if _, err := a.Dispatch("method.property.config.set", map[string]any{"key": "bootMode", "value": "1"}); err != nil {
		t.Fatal(err)
	}
	prop, _ := a.Dispatch("method.property.config.get", map[string]any{"key": "bootMode"})
	if prop["value"] != "1" {
		t.Fatalf("property get: %v", prop)
	}
	if err := os.WriteFile(filepath.Join(a.cfg.DiskDir, "win.qcow2"), []byte("img"), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := a.Dispatch("method.image.load", map[string]any{"markId": "m1", "versionId": "v1"})
	if err != nil || loaded["success"] != true {
		t.Fatalf("image.load: %v %v", loaded, err)
	}
	if a.efiVars()["BootGuestOS"] != "1" {
		t.Fatalf("image.load did not arm BootGuestOS: %v", a.efiVars())
	}
}

func TestImageSwitchAndRollback(t *testing.T) {
	a := newTestAgent(t)
	if _, err := a.Dispatch("method.image.rollback", nil); err == nil {
		t.Fatal("rollback without a previous image should fail")
	}
	if _, err := a.Dispatch("method.device.switch.image", map[string]any{"versionId": "v1", "imageAliasName": "os1.qcow2"}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Dispatch("method.device.switch.image", map[string]any{"versionId": "v2", "imageAliasName": "os2.qcow2"}); err != nil {
		t.Fatal(err)
	}
	res, err := a.Dispatch("method.image.rollback", nil)
	if err != nil {
		t.Fatal(err)
	}
	img := res["image"].(map[string]any)
	if img["imageAliasName"] != "os1.qcow2" {
		t.Fatalf("rollback image = %v", img)
	}
	var cur map[string]any
	if !a.readState("current-image.json", &cur) || cur["imageAliasName"] != "os1.qcow2" {
		t.Fatalf("current after rollback = %v", cur)
	}
}

func waitTransfer(t *testing.T, a *Agent, id string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		st, _ := a.Dispatch("method.image.downloadStatus", map[string]any{"taskId": id})
		if st["status"] == "completed" || st["status"] == "failed" {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("transfer %s did not settle: %v", id, st)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func rangeServer(t *testing.T, payload []byte, seen *atomic.Int32, fail bool) *httptest.Server {
	t.Helper()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Add(1)
		if fail {
			http.Error(w, "nope", http.StatusInternalServerError)
			return
		}
		http.ServeContent(w, r, "image.qcow2", time.Unix(0, 0), bytes.NewReader(payload))
	})
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func TestImageDownloadMultiSourceParallelAndResume(t *testing.T) {
	payload := bytes.Repeat([]byte("parallel-chunk-"), (9<<20)/15+1)[:9<<20] // > 2 chunks
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	var goodSeen, badSeen atomic.Int32
	good := rangeServer(t, payload, &goodSeen, false)
	bad := rangeServer(t, payload, &badSeen, true)

	a := newTestAgent(t)
	// Resume: chunk 0 is already on disk, so the server must not be asked for it.
	name := "multi.qcow2"
	part := filepath.Join(a.cfg.DiskDir, "."+name+".part")
	if err := os.WriteFile(chunkPath(part, 0), payload[:dlChunkSize], 0o644); err != nil {
		t.Fatal(err)
	}
	// Multi-source: a failing source plus a working one.
	res, err := a.Dispatch("method.image.downloadImage", map[string]any{
		"url": bad.URL + "/download", "urls": []any{good.URL + "/download"}, "name": name, "sha256": hexSum,
	})
	if err != nil {
		t.Fatal(err)
	}
	st := waitTransfer(t, a, res["taskId"].(string))
	if st["status"] != "completed" {
		t.Fatalf("state = %v", st)
	}
	if badSeen.Load() == 0 || goodSeen.Load() == 0 {
		t.Fatalf("expected both sources contacted: bad=%d good=%d", badSeen.Load(), goodSeen.Load())
	}
	got, err := os.ReadFile(filepath.Join(a.cfg.DiskDir, name))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch: %v len=%d", err, len(got))
	}
	if a.efiVars()["BootGuestOS"] != "1" {
		t.Fatal("BootGuestOS not armed")
	}
}

func TestImageDownloadSingleStreamResume(t *testing.T) {
	payload := bytes.Repeat([]byte("resume-"), 128<<10) // 896 KiB < one chunk
	sum := sha256.Sum256(payload)
	var ranges atomic.Int32
	srv := rangeServer(t, payload, &ranges, false)
	a := newTestAgent(t)
	name := "resume.qcow2"
	part := filepath.Join(a.cfg.DiskDir, "."+name+".part")
	if err := os.WriteFile(part, payload[:256<<10], 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := a.Dispatch("method.image.downloadImage", map[string]any{
		"url": srv.URL + "/download", "name": name, "sha256": hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	st := waitTransfer(t, a, res["taskId"].(string))
	if st["status"] != "completed" {
		t.Fatalf("state = %v", st)
	}
	if ranges.Load() == 0 {
		t.Fatal("resume did not use a Range request")
	}
	got, _ := os.ReadFile(filepath.Join(a.cfg.DiskDir, name))
	if !bytes.Equal(got, payload) {
		t.Fatalf("resumed payload mismatch (%d bytes)", len(got))
	}
}

func TestImageDownloadFallsBackWithoutRange(t *testing.T) {
	payload := bytes.Repeat([]byte("no-range-"), (5<<20)/9+1)[:5<<20] // > one chunk
	sum := sha256.Sum256(payload)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(payload) // ignores Range entirely
	}))
	defer srv.Close()
	a := newTestAgent(t)
	res, err := a.Dispatch("method.image.downloadImage", map[string]any{
		"url": srv.URL + "/download", "name": "norange.qcow2", "sha256": hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatal(err)
	}
	st := waitTransfer(t, a, res["taskId"].(string))
	if st["status"] != "completed" {
		t.Fatalf("state = %v", st)
	}
	got, _ := os.ReadFile(filepath.Join(a.cfg.DiskDir, "norange.qcow2"))
	if !bytes.Equal(got, payload) {
		t.Fatalf("fallback payload mismatch (%d bytes)", len(got))
	}
	if matches, _ := filepath.Glob(filepath.Join(a.cfg.DiskDir, ".norange.qcow2.part.*")); len(matches) != 0 {
		t.Fatalf("chunk leftovers: %v", matches)
	}
}

// TestREMethodConformance replays the method names and observed wire fields
// recorded in the SeewoTCI RE evidence (testdata/re_methods.json) against the
// local dispatcher: every recorded call must produce a JSON response object
// without an error, and the documented implementations must answer with
// their observed keys.
func TestREMethodConformance(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "re_methods.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Methods map[string][]string `json:"methods"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Methods) < 100 {
		t.Fatalf("expected the full RE method list, got %d", len(doc.Methods))
	}
	a := newTestAgent(t)
	// Methods that validate required parameters answer an error when the
	// recorded fields are all empty; that is the documented behaviour.
	mustErr := map[string]bool{
		"method.image.downloadImage":                      true,
		"method.device.rename":                            true,
		"method.image.synchronousTransfer.confirmReceive": true, // nothing received yet
		"method.image.defrag":                             true, // needs a real image name
	}
	for method, fields := range doc.Methods {
		params := map[string]any{}
		for _, f := range fields {
			params[f] = ""
		}
		res, err := a.Dispatch(method, params)
		if mustErr[method] {
			if err == nil {
				t.Errorf("%s: expected a required-parameter error", method)
			}
			continue
		}
		if err != nil || res == nil {
			t.Errorf("%s: %v %v", method, res, err)
		}
	}
	checks := map[string]string{
		"method.sysInfo":         "deviceName",
		"method.restoreMode.get": "restoreDriveLetter",
		"method.sysInfo2":        "",
	}
	for method, key := range checks {
		if key == "" {
			continue
		}
		res, err := a.Dispatch(method, nil)
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		if _, ok := res[key]; !ok {
			t.Errorf("%s missing %q in %v", method, key, res)
		}
	}
	if res, _ := a.Dispatch("PCActive.GetIsActive", nil); res["IsActive"] != true {
		t.Errorf("PCActive.GetIsActive = %v", res)
	}
	if res, _ := a.Dispatch("method.imageImport.listUDiskImages", map[string]any{}); res["images"] == nil {
		t.Errorf("listUDiskImages = %v", res)
	}
}

// TestREMethodFieldsRound14 covers the methods whose wire fields were pinned
// in SeewoTCI RE rounds 14-15 (evidence/guesttool/method_fields.json).
func TestREMethodFieldsRound14(t *testing.T) {
	a := newTestAgent(t)
	// device.openUrl (RE round 16): field `url`; bad url -> {"result": -1}; valid
	// url without AllowSystemActions -> dry run {"result": 0}.
	res, err := a.Dispatch("method.device.openUrl", map[string]any{"url": "ftp://x"})
	if err != nil || res["result"] != -1 {
		t.Fatalf("openUrl bad url: %v %v", res, err)
	}
	if res, _ = a.Dispatch("method.device.openUrl", map[string]any{"url": `http://a/"b`}); res["result"] != -1 {
		t.Fatalf("openUrl quote in url: %v", res)
	}
	if res, _ = a.Dispatch("method.device.openUrl", map[string]any{"url": "https://example.com/x"}); res["result"] != 0 || res["dryRun"] != true {
		t.Fatalf("openUrl dry run: %v", res)
	}
	// device.status.monitor -> status/isOpen bools.
	res, _ = a.Dispatch("method.device.status.monitor", map[string]any{"isOpen": true})
	if res["isOpen"] != true || res["status"] != true {
		t.Fatalf("status.monitor = %v", res)
	}
	// device.set.hide.drive -> SetHideDriveParam{markId,versionId,driveLetter}.
	if _, err := a.Dispatch("method.device.set.hide.drive", map[string]any{"markId": "m1", "versionId": "v1", "driveLetter": "D"}); err != nil {
		t.Fatal(err)
	}
	var hd map[string]any
	if !a.readState("hide-drive.json", &hd) || hd["driveLetter"] != "D" {
		t.Fatalf("hide-drive state = %v", hd)
	}
	// deviceCode.edit / prepare.
	res, _ = a.Dispatch("method.deviceCode.edit", map[string]any{"key": "k", "type": 1, "deviceCode": "0421"})
	if res["deviceCode"] != "0421" || res["state"] == nil {
		t.Fatalf("deviceCode.edit = %v", res)
	}
	res, _ = a.Dispatch("method.deviceCode.prepare", map[string]any{"code": "7777"})
	if res["code"] != "7777" || res["deviceCode"] != "7777" {
		t.Fatalf("deviceCode.prepare = %v", res)
	}
	// property.config.set schoolLogo -> <dataDisk>/logo.bmp; get/clear by key.
	logo := base64.StdEncoding.EncodeToString([]byte("BMlogo"))
	res, _ = a.Dispatch("method.property.config.set", map[string]any{"type": "watermark", "key": "schoolLogo", "value": logo})
	if res["status"] != 0 {
		t.Fatalf("schoolLogo set = %v", res)
	}
	if b, err := os.ReadFile(filepath.Join(a.cfg.DiskDir, "logo.bmp")); err != nil || string(b) != "BMlogo" {
		t.Fatalf("logo.bmp = %q %v", b, err)
	}
	_, _ = a.Dispatch("method.property.config.set", map[string]any{"key": "device_role", "value": "teacher"})
	res, _ = a.Dispatch("method.property.config.get", map[string]any{"key": "device_role", "type": "role"})
	if res["value"] != "teacher" || res["type"] != "role" {
		t.Fatalf("property.config.get = %v", res)
	}
	_, _ = a.Dispatch("method.property.config.clear", map[string]any{"key": "device_role"})
	res, _ = a.Dispatch("method.property.config.get", map[string]any{"key": "device_role"})
	if res["value"] != "" {
		t.Fatalf("clear by key failed: %v", res)
	}
	// software_activity.v2.activity.get -> the 19 GetActivityResponse keys.
	_, _ = a.db.Exec(`INSERT INTO activity(software,version,boot_id,start_at,end_at,duration_ms) VALUES ('wps','12.1',1,'2026-12-21T00:00:00Z','2026-12-21T00:10:00Z',600000)`)
	res, _ = a.Dispatch("method.software_activity.v2.activity.get", map[string]any{"page": 1, "perPage": 10, "sortBy": "duration", "sortOrder": "desc"})
	for _, k := range []string{"asc", "desc", "dimensions", "duration", "iconData", "id", "items", "metrics", "name", "page", "perPage", "presence", "size", "software", "sortBy", "sortOrder", "timesOfRun", "total", "version"} {
		if _, ok := res[k]; !ok {
			t.Errorf("activity.get missing %q: %v", k, res)
		}
	}
	if res["total"] != 1 {
		t.Fatalf("activity total = %v", res["total"])
	}
	// software_activity.v3.icon.get_by_software.
	res, _ = a.Dispatch("method.software_activity.v3.icon.get_by_software", map[string]any{"softwareName": "wps"})
	if s, _ := res["dataUrl"].(string); !strings.HasPrefix(s, "data:image/") || res["sha1"] == "" {
		t.Fatalf("icon = %v", res)
	}
	// shareDataDisk.get, system.reboot (dry run), rebootToModifyImage.
	// shareDataDisk.get answers {shareDiskList: []} (RE round 17 live 12376).
	res, _ = a.Dispatch("method.shareDataDisk.get", nil)
	if _, has := res["dataDisk"]; has {
		t.Fatalf("shareDataDisk = %v", res)
	}
	if l, ok := res["shareDiskList"].([]any); !ok || len(l) != 0 || len(res) != 1 {
		t.Fatalf("shareDataDisk should be {shareDiskList: []}: %v", res)
	}
	if res, _ = a.Dispatch("method.system.reboot", nil); res["dryRun"] != true {
		t.Fatalf("system.reboot = %v", res)
	}
	if res, _ = a.Dispatch("method.system.rebootToModifyImage", nil); res["success"] != true {
		t.Fatalf("rebootToModifyImage = %v", res)
	}
	// log.collectLog (the real registered name) and the colletool alias; RE rounds
	// 16-17: request {uploadAddr,logName,startTime,finishTime}, reply {state,code,message}.
	res, _ = a.Dispatch("method.log.collectLog", map[string]any{"uploadAddr": "http://127.0.0.1:1/x", "logName": "probe", "startTime": 1700000000, "finishTime": 1700000100})
	if res["success"] != true || res["state"] != 0 || res["code"] == nil || res["message"] == nil {
		t.Fatalf("collectLog = %v", res)
	}
	if p, _ := res["file"].(string); !common.PathExists(p) {
		t.Fatalf("collectLog file missing: %v", res)
	}
	var cl map[string]any
	if !a.readState("collect-log.json", &cl) || cl["uploadAddr"] != "http://127.0.0.1:1/x" || cl["logName"] != "probe" {
		t.Fatalf("collect-log state = %v", cl)
	}
	if res, _ = a.Dispatch("method.log.colletool", nil); res["state"] != 0 {
		t.Fatalf("colletool alias = %v", res)
	}
	// shareDatafsType is not a method (RE round 16 dead literal): must error.
	if _, err := a.Dispatch("method.shareDatafsType", nil); err == nil {
		t.Fatal("method.shareDatafsType should be unknown")
	}
}
