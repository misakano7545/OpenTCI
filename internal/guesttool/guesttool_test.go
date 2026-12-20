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
	"testing"
	"time"

	"github.com/gorilla/websocket"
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
	dir := t.TempDir()
	cfg := DefaultConfig()
	cfg.DataDir = filepath.Join(dir, "data")
	cfg.DiskDir = filepath.Join(dir, "disk")
	cfg.ConfigDir = filepath.Join(dir, "disk", "config")
	cfg.CowDir = filepath.Join(dir, "cow")
	cfg.HTTPAddr = "127.0.0.1:0"
	cfg.SignalAddr = "127.0.0.1:0"
	cfg.AbilityAddr = "127.0.0.1:0"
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
	res, err = a.Dispatch("method.image.downloadImage", map[string]any{"url": "http://example.invalid/img"})
	if err != nil || res["taskId"] == nil {
		t.Fatalf("downloadImage: %v %v", res, err)
	}
	// Generic method.* compatibility.
	res, err = a.Dispatch("method.some.future.action", map[string]any{"x": 1})
	if err != nil || res["accepted"] != true {
		t.Fatalf("generic method: %v %v", res, err)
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
