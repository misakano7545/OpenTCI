package guesttool

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestVncProxyForwardsBanner(t *testing.T) {
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	go func() {
		c, _ := ln.Accept()
		c.Write([]byte("RFB 003.008\n"))
		buf := make([]byte, 12)
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		_, _ = c.Read(buf)
		c.Close()
	}()
	orig := vncTarget
	vncTarget = ln.Addr().String()
	defer func() { vncTarget = orig }()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { vncProxyWS(w, r) }))
	defer srv.Close()
	u := "ws" + strings.TrimPrefix(srv.URL, "http")
	ws, _, err := websocket.DefaultDialer.Dial(u, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ws.Close()
	ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, msg, err := ws.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	if string(msg) != "RFB 003.008\n" {
		t.Fatalf("banner = %q", msg)
	}
}

// /vnc requires the per-agent token: the page and ws reject requests without it.
func TestVncTokenGate(t *testing.T) {
	a := newTestAgent(t)
	srv := httptest.NewServer(a.localMux())
	defer srv.Close()
	r, err := http.Get(srv.URL + "/vnc?t=" + a.vncToken())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != 200 || !strings.Contains(string(b), "/vnc/ws?t=") {
		t.Fatalf("page = %d, token missing", r.StatusCode)
	}
	// extract the token from the settings page link and verify the ws accepts it
	tok := a.vncToken()
	u := "ws" + strings.TrimPrefix(srv.URL, "http") + "/vnc/ws?t=" + tok
	ws, resp, err := websocket.DefaultDialer.Dial(u, nil)
	if err != nil {
		t.Fatalf("dial with token: %v (%v)", err, resp)
	}
	ws.Close()
	// and rejects without it
	_, resp, err = websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/vnc/ws", nil)
	if err == nil || (resp != nil && resp.StatusCode != http.StatusForbidden) {
		t.Fatalf("dial without token: err=%v resp=%v", err, resp)
	}
	// page without token redirects to the settings card (don't follow)
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp2, err := c.Get(srv.URL + "/vnc")
	if err != nil {
		t.Fatal(err)
	}
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusFound {
		t.Fatalf("page without token = %d, want 302", resp2.StatusCode)
	}
}
