package guesttool

// /vnc: browser noVNC client to the local X display (x11vnc on 127.0.0.1:5900),
// proxied as a WebSocket like the console's websockify route.

import (
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"

	"github.com/misakano7545/OpenTCI/internal/common"
)

var vncTarget = "127.0.0.1:5900"

var vncUpgrader = websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

// vncToken authenticates the /vnc page and its WebSocket: a random secret
// generated at startup, so a local page URL is required (no plain "any local
// process can watch the screen").
func (a *Agent) vncToken() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.vncSecret == "" {
		a.vncSecret = common.RandomID(24)
	}
	return a.vncSecret
}

func (a *Agent) vncAuth(r *http.Request) bool {
	return r.URL.Query().Get("t") == a.vncToken()
}

// vncProxyWS bridges one WebSocket connection to the local VNC server.
func vncProxyWS(w http.ResponseWriter, r *http.Request) bool {
	front, err := vncUpgrader.Upgrade(w, r, nil)
	if err != nil {
		return false
	}
	defer front.Close()
	back, err := net.DialTimeout("tcp", vncTarget, 3*time.Second)
	if err != nil {
		_ = front.WriteMessage(websocket.TextMessage, []byte("vnc connect failed: "+err.Error()))
		return true
	}
	defer back.Close()
	done := make(chan struct{}, 2)
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := back.Read(buf)
			if n > 0 {
				if werr := front.WriteMessage(websocket.BinaryMessage, buf[:n]); werr != nil {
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
			_, data, err := front.ReadMessage()
			if err != nil {
				break
			}
			if _, err := back.Write(data); err != nil {
				break
			}
		}
		done <- struct{}{}
	}()
	<-done
	return true
}

// vncHandler serves the noVNC page (/vnc) and proxies /vnc/ws.
func (a *Agent) vncHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/vnc/ws" {
		if !a.vncAuth(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		vncProxyWS(w, r)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/vnc/novnc/") {
		http.StripPrefix("/vnc/", guestWebHandler()).ServeHTTP(w, r)
		return
	}
	if !a.vncAuth(r) {
		http.Redirect(w, r, "/shell?view=vnc", http.StatusFound)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>远程协助</title>
<style>body{margin:0;background:#0b1220;color:#e8f0ff;font-family:sans-serif;display:flex;flex-direction:column;height:100vh}#bar{padding:6px 12px;font-size:13px;color:#9db6e0;display:flex;gap:14px;align-items:center}#st{color:#fbbf24}</style></head><body>
<div id="bar"><b>远程协助</b><span id="st">连接中…</span><a href="/shell" style="color:#60a5fa">返回主界面</a></div>
<div id="screen" style="flex:1"></div>
<script type="module">
import RFB from "/vnc/novnc/core/rfb.js";
const st = document.getElementById("st");
const rfb = new RFB(document.getElementById("screen"), (location.protocol==="https:"?"wss://":"ws://")+location.host+"/vnc/ws?t="+encodeURIComponent(location.search && new URLSearchParams(location.search).get("t") || ""),
  { onDisconnect: e => { st.textContent = "连接已断开" + (e.detail && e.detail.clean ? "" : "（本地 VNC 服务未运行或端口 5900 不可达）"); st.style.color = "#f87171"; },
    onConnect: () => { st.textContent = "已连接"; st.style.color = "#86efac"; } });
rfb.scaleViewport = true; rfb.resizeSession = false;
</script></body></html>`))
}
