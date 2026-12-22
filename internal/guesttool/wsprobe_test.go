package guesttool

import (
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
