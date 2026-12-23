package guesttool

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
)

const shellCSS = `.bar{display:flex;justify-content:space-between;align-items:center;margin-bottom:16px}.count{font-size:13px;color:#9db6e0}
.cards{display:flex;gap:18px;flex-wrap:wrap}
.card{width:240px;border:1px solid rgba(96,150,255,.55);border-radius:16px;padding:16px;background:rgba(20,48,98,.55);text-align:center}
.grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(200px,1fr));gap:14px}
.sett{border:1px solid rgba(96,150,255,.4);border-radius:14px;padding:14px 16px;background:rgba(20,48,98,.45);text-align:left}
.sett h3{margin:0 0 10px;font-size:15px;color:#cfe0ff}
.sett .row{display:flex;gap:8px;margin:8px 0;align-items:center;flex-wrap:wrap}
.sett input,.sett select{background:rgba(4,12,30,.7);border:1px solid rgba(120,170,255,.3);border-radius:8px;color:#e8f0ff;padding:7px 10px;font-size:13px;min-width:0}
.sett label{font-size:13px;color:#9db6e0}
.kv2{margin:0}.kv2 b{width:96px}
.card .os{font-size:13px;color:#9cc0ff;margin-bottom:8px}.card .imgname{font-size:14px;word-break:break-all;min-height:42px}
.cardbtns{display:flex;gap:8px;margin-top:12px}.cardbtns .btn{flex:1;padding:7px 0}
.empty{text-align:center;padding:26px 0 10px}.empty .box{font-size:60px;opacity:.9}.empty-t{margin-top:12px;font-size:16px}.empty-s{margin-top:10px;font-size:13px;color:#9db6e0}.empty-s a{color:#60a5fa}
.wm{position:fixed;inset:0;display:flex;align-items:center;justify-content:center;pointer-events:none;z-index:9;font-size:64px;font-weight:700;color:#fff;letter-spacing:8px;transform:rotate(-24deg);white-space:nowrap}
`

const (
	icoAdmin = `<svg width="26" height="26" viewBox="0 0 24 24" fill="none" stroke="#cfe0ff" stroke-width="1.8"><circle cx="12" cy="8" r="4"/><path d="M4 21c0-4 3.6-6.5 8-6.5s8 2.5 8 6.5"/></svg>`
	icoNet   = `<svg width="26" height="26" viewBox="0 0 24 24" fill="none" stroke="#cfe0ff" stroke-width="1.8"><rect x="3" y="4" width="18" height="12" rx="2"/><path d="M8 20h8M12 16v4"/></svg>`
	icoSet   = `<svg width="26" height="26" viewBox="0 0 24 24" fill="none" stroke="#cfe0ff" stroke-width="1.8"><circle cx="12" cy="12" r="3"/><path d="M12 2v3M12 19v3M2 12h3M19 12h3M4.9 4.9l2.1 2.1M17 17l2.1 2.1M19.1 4.9L17 7M7 17l-2.1 2.1"/></svg>`
)

// Terminal home screen shown on the local X session (the "云桌面系统" main UI):
// brand, device status panel, image card list with start/manage actions and
// the bottom menu bar. Server-rendered HTML so it works in any WebKit build
// without relying on JS fetch.
func (a *Agent) shellHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/shell/op" {
		a.shellOp(w, r)
		return
	}
	b := a.brand()
	esc := html.EscapeString
	info := a.deviceInfo()
	var cur map[string]any
	_ = a.readState("current-image.json", &cur)
	curName, _ := cur["imageAliasName"].(string)
	rm := a.restoreMode()
	restore := "不还原"
	if common.Int(rm, "guestRestoreMode", 0) != 0 {
		restore = "还原"
	}
	seat, _ := info["deviceCode"].(string)
	if seat == "" {
		var dc map[string]any
		if a.readState("device-code.json", &dc) {
			seat, _ = dc["deviceCode"].(string)
		}
	}
	view := r.URL.Query().Get("view")

	images := a.listImages()
	var cards strings.Builder
	for _, it := range images {
		name, _ := it["name"].(string)
		active := ""
		if name == curName {
			active = `<span class="tag">当前</span>`
		}
		cards.WriteString(`<div class="card"><div class="os">` + esc(imageOS(name)) + `</div><div class="imgname">` + esc(name) + ` ` + active +
			`</div><div class="cardbtns"><a class="btn" href="/shell/op?op=start&name=` + esc(name) + `">启动</a><a class="btn ghost" href="/">管理</a></div></div>`)
	}
	body := ""
	switch view {
	case "net":
		ips, _ := info["ips"].([]string)
		macs, _ := info["macs"].([]string)
		body = `<div class="panel"><h2>网络</h2><div class="kv"><b>IP 地址</b><span>` + esc(strings.Join(ips, ", ")) + `</span></div><div class="kv"><b>MAC 地址</b><span>` + esc(strings.Join(macs, ", ")) + `</span></div><div class="kv"><b>控制台</b><span>` + esc(a.cfg.ConsoleURL) + `</span></div><div class="kv"><b>运行模式</b><span>` + esc(a.mode()) + `</span></div></div>`
	case "about":
		body = `<div class="panel"><h2>关于 ` + esc(b.Title) + `</h2><div class="kv"><b>版本</b><span>` + esc(a.cfg.Version) + `</span></div><div class="kv"><b>设备 ID</b><span>` + esc(a.str("deviceId")) + `</span></div><div class="kv"><b>活动槽位</b><span>` + esc(ActiveSlot()) + `</span></div><div class="kv"><b>项目</b><span>github.com/misakano7545/OpenTCI</span></div></div>`
	case "vnc":
		body = `<div class="panel"><h2>远程协助</h2><div class="kv"><b>说明</b><span>浏览器内直接查看/操作本机屏幕（noVNC）</span></div><div class="acts" style="margin-top:14px"><a class="btn" href="/vnc?t=` + esc(a.vncToken()) + `">打开远程协助</a><a class="btn ghost" href="/shell">返回</a></div></div>`
	case "import":
		body = a.importView(esc)
	case "sync":
		body = a.syncView(esc)
	case "seat":
		a.seatView(w, esc, seat)
		return
	case "settings":
		body = a.settingsView(esc, info)
	case "settings-default", "settings-restore", "settings-boot", "settings-connect", "settings-device", "settings-role", "settings-vdisk", "settings-benchmark":
		a.settingsSubPage(w, view, esc, info)
		return
	default:
		if len(images) == 0 {
			body = `<div class="panel"><h2>` + esc(b.Title) + ` ` + esc(b.Edition) + `</h2><div class="empty"><div class="box"><svg width="88" height="88" viewBox="0 0 24 24" fill="none" stroke="#7fa8e8" stroke-width="1.2"><path d="M12 3l8 4.5v9L12 21l-8-4.5v-9L12 3z"/><path d="M12 12l8-4.5M12 12v9M12 12L4 7.5"/></svg></div><div class="empty-t">暂无镜像，需要联系管理员进行添加</div><div class="empty-s">若您为管理员，可以<a href="/">登录</a>后自行添加</div></div></div>`
		} else {
			body = `<div class="panel"><div class="bar"><span class="count">共 ` + itoa(len(images)) + ` 个镜像</span><span class="right"><a class="btn dim" href="/">批量操作</a><a class="btn dim" href="/">添加镜像</a></span></div><div class="cards">` + cards.String() + `</div></div>`
		}
	}

	pairs := append(a.devicePairs(),
		[2]string{"座位号", common.FirstNonEmpty(seat, "-")},
		[2]string{"用户名", "-"},
		[2]string{"启动方式", "进入云桌面系统"},
		[2]string{"磁盘还原", restore},
	)
	dock := `<div class="dock"><a href="/"><i>` + icoAdmin + `</i>管理员</a><a href="/shell?view=net"><i>` + icoNet + `</i>网络</a><a href="/shell?view=settings"><i>` + icoSet + `</i>设置</a><a href="/shell?view=about"><i>` + icoAbout + `</i>关于</a><a href="/shell/op?op=poweroff"><i>` + icoPower + `</i>电源</a></div>`
	wmLayer := ""
	var wm map[string]any
	if a.readState("watermark.json", &wm) && common.Bool(wm, "enabled", false) {
		if txt, _ := wm["text"].(string); txt != "" {
			op := common.Int(wm, "opacity", 30)
			if op <= 0 {
				op = 30
			}
			wmLayer = fmt.Sprintf(`<div class="wm" style="opacity:%.2f">%s</div>`, float64(op)/100, html.EscapeString(txt))
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(uiPage(b, shellCSS, brandHeader(b, pairs)+`<div class="main">`+body+`</div>`+dock+wmLayer)))
}

func (a *Agent) str(key string) string { s, _ := a.deviceInfo()[key].(string); return s }

func (a *Agent) shellOp(w http.ResponseWriter, r *http.Request) {
	op := r.URL.Query().Get("op")
	switch op {
	case "start":
		name := r.URL.Query().Get("name")
		safe := safeImageName(name)
		if safe == "" || safe != name {
			http.Error(w, "bad image name", http.StatusBadRequest)
			return
		}
		_, _ = a.switchImage(map[string]any{"imageAliasName": safe})
		_ = a.setEfiVar("BootGuestOS", "1")
		a.shellMessage(w, "正在启动镜像 "+safe+" …", "下次启动将进入所选镜像。", "/shell")
	case "reboot":
		_, _ = a.systemAction("shell.reboot", "reboot")
		a.shellMessage(w, "正在重启…", "", "/shell")
	case "poweroff":
		_, _ = a.systemAction("shell.poweroff", "poweroff")
		a.shellMessage(w, "正在关机…", "", "/shell")
	case "save-seat":
		v := r.URL.Query().Get("value")
		a.deviceCodeEdit(map[string]any{"deviceCode": v})
		a.shellMessage(w, "座位号已保存", common.FirstNonEmpty(v, "(空)"), "/shell?view=seat")
	case "save-restore", "save-boot", "save-connect", "save-role":
		a.saveSettingsOp(w, r)
	case "import":
		path := r.URL.Query().Get("path")
		_, err := a.importImages(map[string]any{"path": path})
		if err != nil {
			a.shellMessage(w, "导入失败", err.Error(), "/shell?view=import")
			return
		}
		a.shellMessage(w, "导入已开始", "进度见「镜像同传 / 导入」页。", "/shell?view=import")
	case "send":
		name := r.URL.Query().Get("name")
		_, err := a.syncStartSend(map[string]any{"name": name})
		if err != nil {
			a.shellMessage(w, "发送失败", err.Error(), "/shell?view=sync")
			return
		}
		a.shellMessage(w, "发送已开始", "对端在同传页接收。", "/shell?view=sync")
	case "confirm-receive":
		_, err := a.syncConfirmReceive(nil)
		if err != nil {
			a.shellMessage(w, "确认失败", err.Error(), "/shell?view=sync")
			return
		}
		a.shellMessage(w, "已确认为当前镜像", "下次启动进入该镜像。", "/shell?view=sync")
	case "bench":
		host := r.URL.Query().Get("host")
		if host == "" || strings.ContainsAny(host, " \t;|&`$<>\"'\n") {
			http.Error(w, "bad host", http.StatusBadRequest)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		out, err := exec.CommandContext(ctx, "iperf3", "-c", host, "-p", "4632", "-t", "3", "-f", "M").CombinedOutput()
		msg := string(out)
		if err != nil {
			msg = "测速失败: " + err.Error() + "\n" + msg
		}
		a.shellMessage(w, "网络测速", msg, "/shell?view=settings-benchmark")
	case "sync-cancel":
		a.syncCancel(nil)
		a.shellMessage(w, "已取消", "", "/shell?view=sync")
	default:
		http.Error(w, "unknown op", http.StatusBadRequest)
	}
}

// saveSettingsOp persists the no-JS settings forms (restore/boot/connect/role).
func (a *Agent) saveSettingsOp(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	gs := func(k string) string { return q.Get(k) }
	gi := func(k string, def int) int {
		n, _ := strconv.Atoi(q.Get(k))
		if n == 0 {
			return def
		}
		return n
	}
	back := "/shell?view=settings"
	switch r.URL.Query().Get("op") {
	case "save-restore":
		m := map[string]any{"guestRestoreMode": common.Int(map[string]any{"v": gs("restoreMode")}, "v", 0), "restorePeriod": gi("restorePeriod", 0)}
		if _, err := a.Dispatch("method.device.set.restore.mode", m); err != nil {
			a.shellMessage(w, "保存失败", err.Error(), back)
			return
		}
		a.shellMessage(w, "还原配置已保存", "", "/shell?view=settings-restore")
	case "save-boot":
		_, _ = a.Dispatch("method.device.set.bootMode", map[string]any{"bootMode": 1, "delayTime": gi("delayTime", 0), "uefiDelayTime": gi("uefiDelayTime", 0)})
		a.shellMessage(w, "启动配置已保存", "", "/shell?view=settings-boot")
	case "save-connect":
		if u := gs("consoleUrl"); u != "" {
			_ = common.AtomicWriteFile("/etc/otci/console.url", []byte(u), 0o644)
		}
		a.shellMessage(w, "连接配置已保存", "重启后生效。", "/shell?view=settings-connect")
	case "save-role":
		a.setPropertyConfig(map[string]any{"key": "device_role", "value": gs("deviceRole")})
		a.shellMessage(w, "设备角色已保存", "", "/shell?view=settings-role")
	}
}

func (a *Agent) shellMessage(w http.ResponseWriter, title, sub, back string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(`<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>` + html.EscapeString(title) + `</title><style>body{margin:0;height:100vh;display:flex;align-items:center;justify-content:center;background:linear-gradient(135deg,#071224,#0c2a5a);color:#e8f0ff;font-family:"WenQuanYi Zen Hei",sans-serif}.b{background:rgba(10,28,64,.8);border:1px solid rgba(96,150,255,.3);border-radius:18px;padding:30px 46px;text-align:center}h1{font-size:22px;margin:0 0 10px}p{color:#9db6e0;margin:0 0 16px}a{color:#60a5fa}</style></head><body><div class="b"><h1>` + html.EscapeString(title) + `</h1><p>` + html.EscapeString(sub) + `</p><a href="` + back + `">返回</a></div></body></html>`))
}

// imageOS guesses the OS label shown on an image card from its file name.
func imageOS(name string) string {
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "win"):
		return "Windows"
	case strings.Contains(n, "kylin"), strings.Contains(n, "uos"):
		return "国产 Linux"
	case strings.Contains(n, "linux"), strings.Contains(n, "ubuntu"), strings.Contains(n, "debian"):
		return "Linux"
	}
	return "系统镜像"
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
