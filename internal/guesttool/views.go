package guesttool

// /shell?view=settings|import|sync|seat pages, mirroring the original
// MetaOSUI-Web Settings tabs (DefaultConfig/NetworkConfig/RestoreConfig/
// BootConfig/ConnectConfig/DeviceInfo/DeviceRole/VirtualDisk...), ImageImport
// and ImageSyncTransfer. Same server-render + meta-refresh style as /install.

import (
	"fmt"
	"html"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"

	"github.com/misakano7545/OpenTCI/internal/common"
)

// pageHeader is the brand header + back link shared by the /shell sub views.
func (a *Agent) pageHeader(b uiBrand, title string) string {
	return brandHeader(b, a.devicePairs()) + `<div class="main"><div class="panel"><div class="bar"><h2 style="margin:0;font-size:18px">` + html.EscapeString(title) + `</h2><span class="right"><a class="btn dim" href="/shell">返回主界面</a></span></div>`
}

// settingsPage renders one settings group with saved values from state/<key>.json.
func (a *Agent) settingsPage(w http.ResponseWriter, title string, kv map[string]string) {
	b := a.brand()
	var body strings.Builder
	keys := make([]string, 0, len(kv))
	for k := range kv {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	body.WriteString(`<div class="grid">`)
	body.WriteString(`<div class="sett"><h3>` + html.EscapeString(title) + `</h3>`)
	for _, k := range keys {
		body.WriteString(`<div class="kv kv2"><b>` + html.EscapeString(k) + `</b><span>` + html.EscapeString(kv[k]) + `</span></div>`)
	}
	body.WriteString(`</div></div>`)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(uiPage(b, shellCSS, a.pageHeader(b, title)+body.String()+`</div></div>`+dockSettings)))
}

// dockSettings is the bottom dock used on sub pages.
const dockSettings = `<div class="dock"><a href="/shell?view=import"><i>` + icoSet + `</i>导入</a><a href="/shell?view=sync"><i>` + icoNet + `</i>同传</a><a href="/shell?view=settings"><i>` + icoSet + `</i>设置</a><a href="/shell"><i>` + icoAdmin + `</i>主界面</a></div>`

// formPage wraps a small HTML form (no-JS, GET -> /shell/op?op=save-<key>).
func (a *Agent) formPage(w http.ResponseWriter, title, info, fieldsHTML, op string) {
	b := a.brand()
	form := `<form method="GET" action="/shell/op">` +
		`<input type="hidden" name="op" value="` + op + `">` + fieldsHTML +
		`<div class="acts"><button class="btn" type="submit">保存</button><a class="btn ghost" href="/shell?view=settings">返回</a></div></form>`
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(uiPage(b, shellCSS, a.pageHeader(b, title)+info+form+`</div></div>`+dockSettings)))
}

func strState(a *Agent, name, key string) string {
	var m map[string]any
	if a.readState(name, &m) {
		s, _ := m[key].(string)
		return s
	}
	return ""
}

func numState(a *Agent, name, key string, def int64) string {
	var m map[string]any
	if a.readState(name, &m) {
		if f, ok := m[key].(float64); ok {
			return itoa(int(f))
		}
	}
	return itoa(int(def))
}

// settingsView builds the settings landing page: the original's Settings tabs
// as cards linking to editable sub pages.
func (a *Agent) settingsView(esc func(string) string, info map[string]any) string {
	card := func(name, desc, href string) string {
		return `<a class="card sett" style="color:#e8f0ff;text-decoration:none" href="` + href + `"><h3>` + esc(name) + `</h3><span style="font-size:12px;color:#9db6e0">` + esc(desc) + `</span></a>`
	}
	seat, _ := info["deviceCode"].(string)
	return `<div class="panel"><div class="bar"><h2 style="margin:0;font-size:18px">设置</h2><span class="right"><a class="btn dim" href="/shell">返回主界面</a></span></div><div class="grid">` +
		card("座位号 / 设备编码", common.FirstNonEmpty(seat, "未设置"), "/shell?view=seat") +
		card("设备名称", common.Str(info, "name"), "/shell?op=rename&back=1") +
		card("默认配置", "开机进入云桌面 / 启动方式", "/shell?view=settings-default") +
		card("还原配置", "磁盘还原模式与还原周期", "/shell?view=settings-restore") +
		card("启动配置", "启动延时 / 启动模式", "/shell?view=settings-boot") +
		card("连接配置", "控制台地址 / 信令地址", "/shell?view=settings-connect") +
		card("设备信息", "CPU / 内存 / 磁盘 / 网卡", "/shell?view=settings-device") +
		card("设备角色", "学生机 / 教师机 / 备用机", "/shell?view=settings-role") +
		card("虚拟磁盘", "共享数据盘", "/shell?view=settings-vdisk") +
		card("镜像导入", "U 盘 / 本地镜像导入", "/shell?view=import") +
		card("镜像同传", "终端之间互传镜像", "/shell?view=sync") +
		card("远程协助", "浏览器 noVNC 查看本机屏幕", "/shell?view=vnc") +
		card("网络测速", "iperf3 带宽测试（4632）", "/shell?view=settings-benchmark") +
		`</div></div>`
}

// seatView edits the seat number / device code.
func (a *Agent) seatView(w http.ResponseWriter, esc func(string) string, seat string) {
	info := `<div class="kv"><b>当前</b><span>` + esc(common.FirstNonEmpty(seat, "未设置")) + `</span></div>`
	fields := `<div class="row"><label>座位号</label><input name="value" size="24" value="` + esc(seat) + `" placeholder="例如 A-12"></div>`
	a.formPage(w, "座位号 / 设备编码", info, fields, "save-seat")
}

// --- import view -----------------------------------------------------------

func (a *Agent) importView(esc func(string) string) string {
	d, _ := a.Dispatch("method.imageImport.listUDiskImages", nil)
	imgs, _ := d["images"].([]map[string]any)
	var rows string
	for _, im := range imgs {
		name, _ := im["name"].(string)
		path, _ := im["path"].(string)
		rows += `<div class="row"><span style="flex:1;font-size:13px">` + esc(name) + ` <span style="color:#9db6e0;font-size:12px">` + esc(sizeLabel(path)) + `</span></span><a class="btn" href="/shell/op?op=import&path=` + url.QueryEscape(path) + `">导入</a></div>`
	}
	if rows == "" {
		rows = `<div class="row"><span style="color:#9db6e0;font-size:13px">未在 /media、/mnt、/run/media 下找到 .qcow2 镜像。把 U 盘插到终端后刷新。</span></div>`
	}
	return `<div class="panel"><div class="bar"><h2 style="margin:0;font-size:18px">镜像导入</h2><span class="right"><a class="btn dim" href="/shell?view=settings">返回</a></span></div>
<div class="grid"><div class="sett"><h3>U 盘 / 本地镜像</h3>` + rows + `<meta http-equiv="refresh" content="15"></div></div></div>`
}

func sizeLabel(path string) string {
	st, err := os.Stat(path)
	if err != nil {
		return ""
	}
	return itoa(int(st.Size()/(1<<30))) + " GB"
}

// --- sync view -------------------------------------------------------------

func (a *Agent) syncView(esc func(string) string) string {
	d, _ := a.Dispatch("method.image.synchronousTransfer.progress", nil)
	st, _ := d["status"].(string)
	name, _ := d["name"].(string)
	prog, _ := d["progress"].(float64)
	statusTxt := map[string]string{"receiving": "接收中…", "sending": "发送中…", "received": "接收完成，待确认", "cancelled": "已取消", "failed": "失败", "completed": "完成"}[st]
	if statusTxt == "" {
		statusTxt = "空闲"
	}
	danger := ""
	if st == "failed" {
		if e, _ := d["error"].(string); e != "" {
			danger = `<div class="row"><span style="color:#fca5a5;font-size:12px">` + esc(e) + `</span></div>`
		}
	}
	var sendRows string
	for _, it := range a.listImages() {
		n, _ := it["name"].(string)
		sendRows += `<div class="row"><span style="flex:1;font-size:13px">` + esc(n) + `</span><a class="btn" href="/shell/op?op=send&name=` + url.QueryEscape(n) + `">发送</a></div>`
	}
	return `<div class="panel"><div class="bar"><h2 style="margin:0;font-size:18px">镜像同传</h2><span class="right"><a class="btn dim" href="/shell?view=settings">返回</a></span></div>
<div class="grid">
<div class="sett"><h3>当前任务</h3><div class="kv kv2"><b>状态</b><span>` + esc(statusTxt) + `</span></div><div class="kv kv2"><b>镜像</b><span>` + esc(name) + `</span></div><div class="prog"><i style="width:` + itoa(int(prog)) + `%;animation:none"></i></div><div class="kv kv2"><b>进度</b><span>` + itoa(int(prog)) + `%</span></div>` + danger +
		`<div class="acts">` + confirmHTML(st) + `<a class="btn ghost" href="/shell/op?op=sync-cancel">取消</a></div></div>
<div class="sett"><h3>发送镜像给其他终端</h3>` + sendRows + `<div class="row"><span style="color:#9db6e0;font-size:12px">对端在「同传」页接收（默认组播 239.10.10.10:47777）。</span></div></div>
</div><meta http-equiv="refresh" content="3"></div>`
}

func confirmHTML(st string) string {
	if st != "received" {
		return `<a class="btn dim" style="opacity:.5;pointer-events:none">确认并设为当前</a>`
	}
	return `<a class="btn" href="/shell/op?op=confirm-receive">确认并设为当前</a>`
}

// settingsSubPage renders the individual settings groups (the original's
// Settings__* tabs) with current values and no-JS forms.
func (a *Agent) settingsSubPage(w http.ResponseWriter, view string, esc func(string) string, info map[string]any) {
	switch view {
	case "settings-default":
		rm := a.restoreMode()
		a.settingsPage(w, "默认配置", map[string]string{
			"启动方式": "进入云桌面系统",
			"磁盘还原": map[bool]string{true: "还原", false: "不还原"}[common.Int(rm, "guestRestoreMode", 0) != 0],
			"还原模式": numState(a, "restore-mode.json", "restoreMode", 0),
			"还原周期": numState(a, "restore-mode.json", "restorePeriod", 0) + " 分钟",
			"还原盘符": strState(a, "restore-mode.json", "restoreDriveLetter"),
		})
	case "settings-restore":
		a.formPage(w, "还原配置",
			`<div class="kv kv2"><b>当前</b><span>`+esc(numState(a, "restore-mode.json", "guestRestoreMode", 0))+`</span></div>`,
			`<div class="row"><label>还原模式</label><select name="restoreMode"><option value="0">不还原</option><option value="1">每次还原</option><option value="2">定时还原</option></select></div>`+
				`<div class="row"><label>还原周期(分)</label><input name="restorePeriod" size="8" value="`+esc(numState(a, "restore-mode.json", "restorePeriod", 0))+`"></div>`,
			"save-restore")
	case "settings-boot":
		bm := a.bootModeConfig()
		a.formPage(w, "启动配置",
			`<div class="kv kv2"><b>固件</b><span>`+esc(numState(a, "", "bootMode", int64(common.Int(bm, "bootMode", 0))))+`</span></div>`,
			`<div class="row"><label>启动延时(秒)</label><input name="delayTime" size="8" value="`+esc(numState(a, "bootmode.json", "delayTime", 0))+`"></div>`+
				`<div class="row"><label>UEFI 延时(秒)</label><input name="uefiDelayTime" size="8" value="`+esc(numState(a, "bootmode.json", "uefiDelayTime", 0))+`"></div>`,
			"save-boot")
	case "settings-connect":
		a.formPage(w, "连接配置",
			`<div class="kv kv2"><b>控制台</b><span>`+esc(a.cfg.ConsoleURL)+`</span></div><div class="kv kv2"><b>信令</b><span>`+esc(a.cfg.SignalAddr)+`</span></div><div class="kv kv2"><b>运行模式</b><span>`+esc(a.mode())+`</span></div>`,
			`<div class="row"><label>控制台地址</label><input name="consoleUrl" size="34" placeholder="http://host:33633"></div>`,
			"save-connect")
	case "settings-device":
		mem, _ := info["memorySize"].(int64)
		a.settingsPage(w, "设备信息", map[string]string{
			"设备名称":  common.Str(info, "name"),
			"设备 ID": common.Str(info, "deviceId"),
			"型号":    common.Str(info, "model"),
			"序列号":   common.Str(info, "sn"),
			"CPU":   common.Str(info, "cpuModel"),
			"内存":    fmt.Sprintf("%.1f GB", float64(mem)/(1<<30)),
			"磁盘容量":  fmt.Sprintf("%.1f GB", float64(int64(common.Int(info, "diskSize", 0)))/(1<<30)),
			"IP":    common.Str(info, "ip"),
			"MAC":   common.Str(info, "mac"),
			"版本":    common.Str(info, "version"),
		})
	case "settings-role":
		a.formPage(w, "设备角色",
			`<div class="kv kv2"><b>当前</b><span>`+esc(strState(a, "property.json", "device_role"))+`</span></div>`,
			`<div class="row"><label>角色</label><select name="deviceRole"><option value="student">学生机</option><option value="teacher">教师机</option><option value="standby">备用机</option></select></div>`,
			"save-role")
	case "settings-benchmark":
		a.formPage(w, "网络测速",
			`<div class="kv kv2"><b>说明</b><span>对端需运行 iperf3 -s -p 4632（本机启动时已自动监听）</span></div>`,
			`<div class="row"><label>对端地址</label><input name="host" size="24" placeholder="192.168.1.10"></div>`,
			"bench")
	case "settings-vdisk":
		d, _ := a.Dispatch("method.shareDataDisk.get", nil)
		lst, _ := d["shareDiskList"].([]any)
		a.settingsPage(w, "虚拟磁盘", map[string]string{
			"共享数据盘": fmt.Sprintf("%d 个", len(lst)),
			"数据盘路径": a.cfg.DiskDir,
		})
	}
}
