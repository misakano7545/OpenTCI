package console_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/misakano7545/OpenTCI/internal/transfer"
	"github.com/misakano7545/OpenTCI/internal/tunnel"
)

func TestConsoleDHCPAndPXEServices(t *testing.T) {
	_, c := newTestServer(t)
	body := map[string]any{
		"ipRange": []string{"192.168.60.10", "192.168.60.20"}, "gateway": "192.168.60.1",
		"localIp": "192.168.60.2", "listen": "127.0.0.1:0", "firstDns": "223.5.5.5",
	}
	code, m := c.do("POST", "/api/dhcp/start", body, nil)
	if code != 200 || m["code"] != "000000" {
		t.Fatalf("dhcp start: %d %v", code, m)
	}
	listen, _ := dataOf(m)["listen"].(string)
	if !strings.HasPrefix(listen, "127.0.0.1:") {
		t.Fatalf("dhcp listen = %q", listen)
	}
	// Second start conflicts.
	code, _ = c.do("POST", "/api/dhcp/start", body, nil)
	if code != 409 {
		t.Fatalf("expected 409 for duplicate dhcp start, got %d", code)
	}
	code, m = c.do("POST", "/api/dhcp/end", map[string]any{}, nil)
	if code != 200 || dataOf(m)["running"] != false {
		t.Fatalf("dhcp end: %d %v", code, m)
	}

	// PXE starts TFTP, HTTP and DHCP together.
	pxeBody := map[string]any{
		"ip": "127.0.0.1", "ipRange": []string{"192.168.61.10", "192.168.61.20"},
		"gateway": "192.168.61.1", "listen": "127.0.0.1:0",
		"tftpListen": "127.0.0.1:0", "httpListen": "127.0.0.1:0", "bootFile": "grubx64.efi",
	}
	code, m = c.do("POST", "/api/pxe/start", pxeBody, nil)
	if code != 200 {
		t.Fatalf("pxe start: %d %v", code, m)
	}
	d := dataOf(m)
	tftpAddr, _ := d["tftpListen"].(string)
	httpAddr, _ := d["httpListen"].(string)
	if tftpAddr == "" || httpAddr == "" || d["dhcpListen"] == "" {
		t.Fatalf("pxe listeners missing: %v", d)
	}
	// The PXE HTTP server serves files from the http-root.
	if resp, err := http.Get("http://" + httpAddr + "/"); err != nil || resp.StatusCode != 200 {
		t.Fatalf("pxe http server not reachable: %v %v", resp, err)
	} else {
		resp.Body.Close()
	}
	code, m = c.do("POST", "/api/pxe/stop", map[string]any{}, nil)
	if code != 200 || dataOf(m)["running"] != false {
		t.Fatalf("pxe stop: %d %v", code, m)
	}
	// Connections to the stopped TFTP listener are refused.
	conn, err := net.DialTimeout("udp4", tftpAddr, 200*time.Millisecond)
	if err == nil {
		_, werr := conn.Write([]byte{0, 1})
		if werr == nil {
			// stopped UDP socket may accept a write locally; expect no reply
			_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			buf := make([]byte, 16)
			if _, rerr := conn.Read(buf); rerr == nil {
				t.Fatal("unexpected reply from stopped TFTP server")
			}
		}
		conn.Close()
	}
}

func TestConsoleTunnelRelay(t *testing.T) {
	_, c := newTestServer(t)
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("relayed:" + r.URL.Path))
	}))
	defer local.Close()
	relay := tunnel.NewServer("secret-token")
	relaySrv := httptest.NewServer(relay.Handler())
	defer relaySrv.Close()
	wsURL := "ws" + strings.TrimPrefix(relaySrv.URL, "http") + "/tunnel"
	code, m := c.do("POST", "/api/frpc/start", map[string]any{
		"server": wsURL, "token": "secret-token", "clientId": "office-1",
		"tunnels": map[string]any{"web": strings.TrimPrefix(local.URL, "http://")},
	}, nil)
	if code != 200 || dataOf(m)["running"] != true {
		t.Fatalf("frpc start: %d %v", code, m)
	}
	resp, err := http.Get(relaySrv.URL + "/relay/office-1/web/hello")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "relayed:/hello" {
		t.Fatalf("relay response = %q", string(b))
	}
	code, m = c.do("GET", "/api/cloud-sse/status", nil, nil)
	if code != 200 || dataOf(m)["connected"] != true || dataOf(m)["clientId"] != "office-1" {
		t.Fatalf("cloud status: %d %v", code, m)
	}
	// Wrong token fails cleanly.
	code, _ = c.do("POST", "/api/frpc/stop", map[string]any{}, nil)
	if code != 200 {
		t.Fatalf("frpc stop: %d", code)
	}
	code, _ = c.do("POST", "/api/frpc/start", map[string]any{"server": wsURL, "token": "bad", "clientId": "x"}, nil)
	if code != 502 {
		t.Fatalf("expected 502 for bad token, got %d", code)
	}
}

func TestConsoleCelinkBroadcast(t *testing.T) {
	_, c := newTestServer(t)
	outDir := t.TempDir()
	recv, err := transfer.Listen("", 0, outDir)
	if err != nil {
		t.Fatal(err)
	}
	defer recv.Close()
	_, port, _ := net.SplitHostPort(recv.Addr())
	src := filepath.Join(t.TempDir(), "payload.bin")
	payload := bytes.Repeat([]byte("celink-data-"), 2000)
	if err := os.WriteFile(src, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	code, m := c.do("POST", "/api/celink/start", map[string]any{
		"path": src, "targets": []string{net.JoinHostPort("127.0.0.1", port)},
	}, nil)
	if code != 200 || dataOf(m)["running"] != true {
		t.Fatalf("celink start: %d %v", code, m)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got, err := recv.Wait(ctx)
	if err != nil {
		t.Fatalf("receive: %v", err)
	}
	body, _ := os.ReadFile(got.Path)
	if !bytes.Equal(body, payload) {
		t.Fatalf("payload mismatch: %d vs %d", len(body), len(payload))
	}
	// Wait for the sender goroutine to mark the session finished.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		_, m = c.do("GET", "/api/celink/running", nil, nil)
		if dataOf(m)["running"] == false {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	code, m = c.do("POST", "/api/celink/speed", map[string]any{}, nil)
	if code != 200 {
		t.Fatalf("celink speed: %d %v", code, m)
	}
	speed, _ := dataOf(m)["speed"].(map[string]any)
	if int64(speed["sent"].(float64)) != int64(len(payload)) {
		t.Fatalf("celink speed stats = %v", speed)
	}
	code, _ = c.do("POST", "/api/celink/end", map[string]any{}, nil)
	if code != 200 {
		t.Fatalf("celink end: %d", code)
	}
}

func TestConsoleDistributeRealCopy(t *testing.T) {
	s, c := newTestServer(t)
	imgDir := filepath.Join(s.Config().DataDir, "images")
	src := filepath.Join(imgDir, "demo.img")
	payload := bytes.Repeat([]byte("0123456789abcdef"), 20000)
	if err := os.WriteFile(src, payload, 0o644); err != nil {
		t.Fatal(err)
	}
	code, m := c.do("POST", "/api/image/task/distribute/plan", map[string]any{"imgGId": "g1", "imageName": "demo.img", "deviceIps": []string{"192.168.1.10"}}, nil)
	if code != 200 {
		t.Fatalf("plan: %d %v", code, m)
	}
	planID := dataOf(m)["planId"].(string)
	targetBase := t.TempDir()
	code, m = c.do("POST", "/api/image/task/distribute/start", map[string]any{
		"planId": planID, "devices": []string{"192.168.1.10"}, "targetDir": targetBase,
	}, nil)
	if code != 200 || dataOf(m)["taskId"] == nil {
		t.Fatalf("distribute start: %d %v", code, m)
	}
	taskID := dataOf(m)["taskId"].(string)
	var task map[string]any
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, tm := c.do("GET", "/api/image/task?id="+taskID, nil, nil)
		task = dataOf(tm)
		st, _ := task["status"].(string)
		if st == "completed" || st == "failed" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if task["status"] != "completed" || task["progress"].(float64) != 100 {
		t.Fatalf("task = %v", task)
	}
	got, err := os.ReadFile(filepath.Join(targetBase, "192.168.1.10", "demo.img"))
	if err != nil {
		t.Fatalf("distributed file missing: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("distributed payload mismatch")
	}
	res, _ := task["result"].(map[string]any)
	if res["sha256"] == "" || res["sha256"] == nil {
		t.Fatalf("task result missing sha256: %v", resultJSON(task))
	}
}

func resultJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
