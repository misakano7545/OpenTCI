package tunnel

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

var websocketDialer = websocket.Dialer{HandshakeTimeout: 5 * time.Second}

func TestTunnelRelay(t *testing.T) {
	// Local service reachable only from the client.
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Test", "local")
		_, _ = w.Write([]byte("hello via tunnel " + r.URL.Path + "?" + r.URL.RawQuery))
	}))
	defer local.Close()
	localAddr := strings.TrimPrefix(local.URL, "http://")

	relay := NewServer("secret")
	relaySrv := httptest.NewServer(relay.Handler())
	defer relaySrv.Close()
	wsURL := "ws" + strings.TrimPrefix(relaySrv.URL, "http") + "/tunnel"

	// Wrong token must be rejected before registration.
	badHeader := http.Header{"token": {"wrong"}}
	if ws, _, err := (&websocketDialer).Dial(wsURL, badHeader); err == nil {
		ws.Close()
		t.Fatal("expected 401 for wrong token")
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client, err := Dial(ctx, ClientConfig{URL: wsURL, Token: "secret", ClientID: "node-1", Tunnels: map[string]string{"web": localAddr}})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer client.Close()
	if !client.Connected() {
		t.Fatal("client not connected")
	}

	resp, err := http.Get(relaySrv.URL + "/relay/node-1/web/api/ping?x=1")
	if err != nil {
		t.Fatalf("relay GET: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "hello via tunnel /api/ping?x=1" {
		t.Fatalf("unexpected relay response: %d %q", resp.StatusCode, string(body))
	}
	if resp.Header.Get("X-Test") != "local" {
		t.Fatalf("missing proxied header")
	}

	// Unknown client yields a 502.
	resp, err = http.Get(relaySrv.URL + "/relay/unknown/web/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("expected 502 for unknown client, got %d", resp.StatusCode)
	}

	client.Close()
	time.Sleep(50 * time.Millisecond)
	if client.Connected() {
		t.Fatal("client still connected after Close")
	}
}

func TestParseTunnelsAndURL(t *testing.T) {
	m := ParseTunnels("console=127.0.0.1:33633, vnc = 127.0.0.1:5900 ,bad")
	if len(m) != 2 || m["console"] != "127.0.0.1:33633" || m["vnc"] != "127.0.0.1:5900" {
		t.Fatalf("ParseTunnels = %v", m)
	}
	if err := ValidateURL("http://x/tunnel"); err == nil {
		t.Fatal("expected non-ws URL error")
	}
	if err := ValidateURL("ws://127.0.0.1:1234/tunnel"); err != nil {
		t.Fatal(err)
	}
}

func TestTunnelTCPEcho(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 64)
		n, _ := conn.Read(buf)
		_, _ = conn.Write([]byte("echo:" + string(buf[:n])))
	}()
	relay := NewServer("")
	relaySrv := httptest.NewServer(relay.Handler())
	defer relaySrv.Close()
	wsURL := "ws" + strings.TrimPrefix(relaySrv.URL, "http") + "/tunnel"
	client, err := Dial(context.Background(), ClientConfig{URL: wsURL, ClientID: "node-tcp", Tunnels: map[string]string{"echo": ln.Addr().String()}})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	// Wait for registration to be visible on the server.
	var conn net.Conn
	for i := 0; i < 50; i++ {
		conn, err = relay.Open(context.Background(), "node-tcp", "echo")
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(buf[:n]) != "echo:ping" {
		t.Fatalf("got %q", string(buf[:n]))
	}
}
