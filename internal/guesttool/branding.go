package guesttool

import (
	"encoding/json"
	"html"
	"os"
	"strings"

	"github.com/misakano7545/OpenTCI/internal/common"
)

// uiBrand is the neutral product identity shown by the terminal pages (/shell
// home screen, /install installer). Override with /etc/otci/branding.json or
// OTCI_BRANDING_FILE: {product,title,edition,accent,logo}; logo is inline SVG
// markup or a path to an SVG file. The default mark is a plain cube, not any
// vendor logo.
type uiBrand struct {
	Product string
	Title   string
	Edition string
	Accent  string
	Logo    string
}

const defaultBrandLogo = `<svg width="24" height="24" viewBox="0 0 24 24" fill="none" stroke="#fff" stroke-width="1.8"><path d="M12 3l8 4.5v9L12 21l-8-4.5v-9L12 3z"/><path d="M12 12l8-4.5M12 12v9M12 12L4 7.5"/></svg>`

func defaultBrand() uiBrand {
	return uiBrand{Product: "OpenTCI 云桌面", Title: "OpenTCI 云桌面系统", Edition: "V" + common.BuildVersion, Accent: "#2563eb", Logo: defaultBrandLogo}
}

func (a *Agent) brand() uiBrand {
	b := defaultBrand()
	raw, err := os.ReadFile(common.Env("OTCI_BRANDING_FILE", "/etc/otci/branding.json"))
	if err != nil {
		return b
	}
	var o struct {
		Product string `json:"product"`
		Title   string `json:"title"`
		Edition string `json:"edition"`
		Accent  string `json:"accent"`
		Logo    string `json:"logo"`
	}
	if json.Unmarshal(raw, &o) != nil {
		return b
	}
	if o.Product != "" {
		b.Product = o.Product
	}
	if o.Title != "" {
		b.Title = o.Title
	}
	if o.Edition != "" {
		b.Edition = o.Edition
	}
	if o.Accent != "" && !strings.ContainsAny(o.Accent, ";{}<>\"") {
		b.Accent = o.Accent
	}
	if l := strings.TrimSpace(o.Logo); strings.HasPrefix(l, "<") {
		b.Logo = l
	} else if l != "" {
		if svg, err := os.ReadFile(l); err == nil {
			b.Logo = string(svg)
		}
	}
	return b
}

// uiBaseCSS is the shared terminal look (dark blue gradient, translucent
// rounded panels, circular dock buttons), modelled on the MetaOS style.
const uiBaseCSS = `*{box-sizing:border-box}html,body{height:100%;margin:0;font-family:"WenQuanYi Zen Hei","Noto Sans CJK SC",sans-serif;color:#e8f0ff;overflow:hidden}
body{background:radial-gradient(900px 500px at 15% 10%,rgba(37,99,235,.28),transparent 60%),radial-gradient(900px 600px at 85% 90%,rgba(37,99,235,.22),transparent 60%),linear-gradient(135deg,#071224 0%,#0c2a5a 45%,#081a33 100%)}
body:before{content:"";position:fixed;inset:0;background:repeating-linear-gradient(115deg,rgba(255,255,255,.035) 0 2px,transparent 2px 90px),repeating-linear-gradient(65deg,rgba(255,255,255,.025) 0 2px,transparent 2px 130px);pointer-events:none}
.brand{position:absolute;left:34px;top:26px;display:flex;align-items:center;gap:12px;font-size:22px;font-weight:600}
.logo{width:40px;height:40px;border-radius:10px;background:var(--accent);display:flex;align-items:center;justify-content:center}
.info{position:absolute;right:30px;top:22px;background:rgba(18,40,78,.55);border:1px solid rgba(120,170,255,.22);border-radius:14px;padding:14px 20px;min-width:290px;font-size:13px;line-height:1.95}
.info div{display:flex;justify-content:space-between;gap:24px}.info b{font-weight:400;color:#a8bfe6}
.main{position:absolute;left:50%;top:47%;transform:translate(-50%,-52%);width:min(880px,86vw)}
.panel{background:rgba(10,28,64,.78);border:1px solid rgba(96,150,255,.25);border-radius:22px;padding:26px 30px 30px;box-shadow:0 24px 60px rgba(0,0,0,.45)}
.panel h2{margin:0 0 16px;text-align:center;font-size:22px;letter-spacing:1px}
.btn{display:inline-block;text-decoration:none;color:#fff;border:1px solid rgba(120,170,255,.4);border-radius:9px;padding:8px 16px;font-size:13px;background:var(--accent);text-align:center;cursor:pointer}
.btn.ghost{background:rgba(30,60,120,.6)}.btn.dim{background:rgba(30,60,120,.45);color:#b9cdf0}
.tag{font-size:11px;background:var(--accent);border-radius:6px;padding:1px 6px;margin-left:4px}
.kv{display:flex;justify-content:space-between;padding:8px 0;border-bottom:1px solid rgba(120,170,255,.12);font-size:14px}.kv b{font-weight:400;color:#a8bfe6}
.dock{position:absolute;left:50%;bottom:26px;transform:translateX(-50%);display:flex;gap:26px}
.dock a{display:flex;flex-direction:column;align-items:center;gap:8px;color:#cfe0ff;text-decoration:none;font-size:12px}
.dock i{width:58px;height:58px;border-radius:50%;background:rgba(20,48,98,.6);border:1px solid rgba(120,170,255,.35);display:flex;align-items:center;justify-content:center;font-style:normal}
`

const (
	icoAbout = `<svg width="26" height="26" viewBox="0 0 24 24" fill="none" stroke="#cfe0ff" stroke-width="1.8"><circle cx="12" cy="12" r="9"/><path d="M12 11v6M12 7.5v.5"/></svg>`
	icoPower = `<svg width="26" height="26" viewBox="0 0 24 24" fill="none" stroke="#cfe0ff" stroke-width="1.8"><path d="M12 3v9"/><path d="M6.5 7a8 8 0 1 0 11 0"/></svg>`
)

// uiPage wraps a page body with the shared CSS, brand colour and title.
func uiPage(b uiBrand, extraCSS, body string) string {
	return `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8"><title>` + html.EscapeString(b.Title) + `</title><style>:root{--accent:` + b.Accent + `}` + uiBaseCSS + extraCSS + `</style></head><body>` + body + `</body></html>`
}

// brandHeader renders the top-left brand mark and the top-right device panel.
func brandHeader(b uiBrand, pairs [][2]string) string {
	var h strings.Builder
	h.WriteString(`<div class="brand"><div class="logo">` + b.Logo + `</div><span>` + html.EscapeString(b.Product) + `</span></div><div class="info">`)
	for _, p := range pairs {
		h.WriteString(`<div><b>` + html.EscapeString(p[0]) + `</b><span>` + html.EscapeString(p[1]) + `</span></div>`)
	}
	h.WriteString(`</div>`)
	return h.String()
}

// devicePairs is the device panel shared by the terminal pages.
func (a *Agent) devicePairs() [][2]string {
	info := a.deviceInfo()
	get := func(k string) string { s, _ := info[k].(string); return s }
	return [][2]string{
		{"设备名称", get("name")},
		{"IP", get("ip")},
		{"版本号", get("version")},
	}
}
