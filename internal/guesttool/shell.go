package guesttool

import (
	"html"
	"net/http"
	"strings"

	"github.com/misakano7545/OpenTCI/internal/common"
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
	esc := html.EscapeString
	info := a.deviceInfo()
	img := func(k string) string { s, _ := info[k].(string); return esc(s) }
	var cur map[string]any
	_ = a.readState("current-image.json", &cur)
	curName, _ := cur["imageAliasName"].(string)
	rm := a.restoreMode()
	restore := "不还原"
	if common.Int(rm, "guestRestoreMode", 0) != 0 {
		restore = "还原"
	}
	seat := ""
	if v, ok := info["deviceCode"].(string); ok {
		seat = v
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
		body = `<div class="panel"><h2>关于 OpenTCI 云桌面系统</h2><div class="kv"><b>版本</b><span>` + esc(a.cfg.Version) + `</span></div><div class="kv"><b>设备 ID</b><span>` + esc(img("deviceId")) + `</span></div><div class="kv"><b>活动槽位</b><span>` + esc(ActiveSlot()) + `</span></div><div class="kv"><b>项目</b><span>github.com/misakano7545/OpenTCI</span></div></div>`
	default:
		if len(images) == 0 {
			body = `<div class="panel"><h2>OpenTCI 云桌面系统 V1.0</h2><div class="empty"><div class="box"><svg width="88" height="88" viewBox="0 0 24 24" fill="none" stroke="#7fa8e8" stroke-width="1.2"><path d="M12 3l8 4.5v9L12 21l-8-4.5v-9L12 3z"/><path d="M12 12l8-4.5M12 12v9M12 12L4 7.5"/></svg></div><div class="empty-t">暂无镜像，需要联系管理员进行添加</div><div class="empty-s">若您为管理员，可以<a href="/">登录</a>后自行添加</div></div></div>`
		} else {
			body = `<div class="panel"><div class="bar"><span class="count">共 ` + itoa(len(images)) + ` 个镜像</span><span class="right"><a class="btn dim" href="/">批量操作</a><a class="btn dim" href="/">添加镜像</a></span></div><div class="cards">` + cards.String() + `</div></div>`
		}
	}

	page := `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>OpenTCI 云桌面系统</title><style>
*{box-sizing:border-box}html,body{height:100%;margin:0;font-family:"WenQuanYi Zen Hei","Noto Sans CJK SC",sans-serif;color:#e8f0ff;overflow:hidden}
body{background:radial-gradient(900px 500px at 15% 10%,rgba(37,99,235,.28),transparent 60%),radial-gradient(900px 600px at 85% 90%,rgba(37,99,235,.22),transparent 60%),linear-gradient(135deg,#071224 0%,#0c2a5a 45%,#081a33 100%)}
body:before{content:"";position:fixed;inset:0;background:repeating-linear-gradient(115deg,rgba(255,255,255,.035) 0 2px,transparent 2px 90px),repeating-linear-gradient(65deg,rgba(255,255,255,.025) 0 2px,transparent 2px 130px);pointer-events:none}
.brand{position:absolute;left:34px;top:26px;display:flex;align-items:center;gap:12px;font-size:22px;font-weight:600}
.logo{width:40px;height:40px;border-radius:10px;background:linear-gradient(135deg,#3b82f6,#1d4ed8);display:flex;align-items:center;justify-content:center;font-size:20px}
.info{position:absolute;right:30px;top:22px;background:rgba(18,40,78,.55);border:1px solid rgba(120,170,255,.22);border-radius:14px;padding:14px 20px;min-width:290px;font-size:13px;line-height:1.95}
.info div{display:flex;justify-content:space-between;gap:24px}.info b{font-weight:400;color:#a8bfe6}
.main{position:absolute;left:50%;top:47%;transform:translate(-50%,-50%);width:min(880px,86vw)}
.panel{background:rgba(10,28,64,.78);border:1px solid rgba(96,150,255,.25);border-radius:22px;padding:26px 30px 30px;box-shadow:0 24px 60px rgba(0,0,0,.45)}
.panel h2{margin:0 0 16px;text-align:center;font-size:22px;letter-spacing:1px}
.bar{display:flex;justify-content:space-between;align-items:center;margin-bottom:16px}.count{font-size:13px;color:#9db6e0}
.cards{display:flex;gap:18px;flex-wrap:wrap}
.card{width:240px;border:1px solid rgba(96,150,255,.55);border-radius:16px;padding:16px;background:rgba(20,48,98,.55);text-align:center}
.card .os{font-size:13px;color:#9cc0ff;margin-bottom:8px}.card .imgname{font-size:14px;word-break:break-all;min-height:42px}
.cardbtns{display:flex;gap:8px;margin-top:12px}.btn{flex:1;display:inline-block;text-decoration:none;color:#fff;border:1px solid rgba(120,170,255,.4);border-radius:9px;padding:7px 0;font-size:13px;background:rgba(37,99,235,.75);text-align:center;cursor:pointer}
.btn.ghost{background:rgba(30,60,120,.6)}.btn.dim{flex:none;padding:7px 14px;background:rgba(30,60,120,.45);color:#b9cdf0}
.tag{font-size:11px;background:#2563eb;border-radius:6px;padding:1px 6px;margin-left:4px}
.empty{text-align:center;padding:26px 0 10px}.empty .box{font-size:60px;opacity:.9}.empty-t{margin-top:12px;font-size:16px}.empty-s{margin-top:10px;font-size:13px;color:#9db6e0}.empty-s a{color:#60a5fa}
.dock{position:absolute;left:50%;bottom:26px;transform:translateX(-50%);display:flex;gap:26px}
.dock a{display:flex;flex-direction:column;align-items:center;gap:8px;color:#cfe0ff;text-decoration:none;font-size:12px}
.dock i{width:58px;height:58px;border-radius:50%;background:rgba(20,48,98,.6);border:1px solid rgba(120,170,255,.35);display:flex;align-items:center;justify-content:center;font-size:24px;font-style:normal}
.kv{display:flex;justify-content:space-between;padding:8px 0;border-bottom:1px solid rgba(120,170,255,.12);font-size:14px}.kv b{font-weight:400;color:#a8bfe6}
</style></head><body>
<div class="brand"><div class="logo"><svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="#fff" stroke-width="1.8"><path d="M7 18h10a4 4 0 0 0 .6-7.95A6 6 0 0 0 6 9.5 4.25 4.25 0 0 0 7 18z"/></svg></div><span>OpenTCI 云桌面</span></div>
<div class="info">
<div><b>设备名称</b><span>` + img("name") + `</span></div>
<div><b>座位号</b><span>` + esc(common.FirstNonEmpty(seat, "-")) + `</span></div>
<div><b>用户名</b><span>-</span></div>
<div><b>IP</b><span>` + img("ip") + `</span></div>
<div><b>启动方式</b><span>进入云桌面系统</span></div>
<div><b>磁盘还原</b><span>` + restore + `</span></div>
<div><b>版本号</b><span>` + img("version") + `</span></div>
</div>
<div class="main">` + body + `</div>
<div class="dock">
<a href="/"><i><svg width="26" height="26" viewBox="0 0 24 24" fill="none" stroke="#cfe0ff" stroke-width="1.8"><circle cx="12" cy="8" r="4"/><path d="M4 21c0-4 3.6-6.5 8-6.5s8 2.5 8 6.5"/></svg></i>管理员</a><a href="/shell?view=net"><i><svg width="26" height="26" viewBox="0 0 24 24" fill="none" stroke="#cfe0ff" stroke-width="1.8"><rect x="3" y="4" width="18" height="12" rx="2"/><path d="M8 20h8M12 16v4"/></svg></i>网络</a><a href="/"><i><svg width="26" height="26" viewBox="0 0 24 24" fill="none" stroke="#cfe0ff" stroke-width="1.8"><circle cx="12" cy="12" r="3"/><path d="M12 2v3M12 19v3M2 12h3M19 12h3M4.9 4.9l2.1 2.1M17 17l2.1 2.1M19.1 4.9L17 7M7 17l-2.1 2.1"/></svg></i>设置</a><a href="/shell?view=about"><i><svg width="26" height="26" viewBox="0 0 24 24" fill="none" stroke="#cfe0ff" stroke-width="1.8"><circle cx="12" cy="12" r="9"/><path d="M12 11v6M12 7.5v.5"/></svg></i>关于</a><a href="/shell/op?op=poweroff"><i><svg width="26" height="26" viewBox="0 0 24 24" fill="none" stroke="#cfe0ff" stroke-width="1.8"><path d="M12 3v9"/><path d="M6.5 7a8 8 0 1 0 11 0"/></svg></i>电源</a>
</div>
</body></html>`
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(page))
}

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
	default:
		http.Error(w, "unknown op", http.StatusBadRequest)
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
