package guesttool

import (
	"fmt"
	"html"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
)

// GUI installer for the live desktop medium (/install): disk list, confirm,
// install progress (log tail) and completion. Server-rendered with a
// meta-refresh while installing, so no JS is needed in the kiosk browser.

const installCSS = `.cards{justify-content:center}
.warn{text-align:center;color:#fbd38d;font-size:14px;line-height:1.8;margin:6px 0 18px}
.acts{display:flex;gap:14px;justify-content:center;margin-top:14px}
.disk .name{font-size:16px;margin:6px 0 2px}.disk .size{font-size:13px;color:#9db6e0}.disk .model{font-size:12px;color:#7f95b8;min-height:16px;margin-bottom:10px}
.prog{height:10px;background:rgba(20,48,98,.7);border:1px solid rgba(120,170,255,.25);border-radius:6px;overflow:hidden;margin:4px 0 10px}
.prog i{display:block;height:100%;width:38%;background:linear-gradient(90deg,var(--accent),#60a5fa);border-radius:6px;animation:ind 1.4s ease-in-out infinite}
@keyframes ind{0%{margin-left:-38%}100%{margin-left:100%}}
.ptext{text-align:center;font-size:14px;margin-bottom:12px}.muted{color:#9db6e0;font-size:12px;margin-left:8px}
pre.log{background:rgba(4,12,30,.75);border:1px solid rgba(120,170,255,.18);border-radius:12px;padding:10px 14px;font-size:12px;line-height:1.6;color:#a7f3d0;max-height:180px;overflow:hidden;white-space:pre-wrap;margin:0}
.done{text-align:center;padding:6px 0 4px}.done .ok{width:64px;height:64px;margin:0 auto;border-radius:50%;background:var(--accent);display:flex;align-items:center;justify-content:center}
.big{font-size:17px;margin-top:14px}.sub{font-size:13px;color:#9db6e0;margin-top:8px}.err{color:#fca5a5}
`

type installProgress struct {
	Stage   string // "", "running", "done", "failed"
	Disk    string
	Exit    int
	Started time.Time
}

func (a *Agent) installLog() string { return a.statePath("install.log") }

func sysBlockDir() string { return common.Env("OTCI_SYS_BLOCK_DIR", "/sys/block") }

var diskNameRe = regexp.MustCompile(`^(sd[a-z]+|vd[a-z]+|nvme[0-9]+n[0-9]+)$`)

// installDisks lists installable whole disks (removable media skipped: that is
// the install stick itself) as {name,size,model}.
func installDisks() []map[string]any {
	entries, _ := os.ReadDir(sysBlockDir())
	names := []string{}
	for _, e := range entries {
		n := e.Name()
		if !diskNameRe.MatchString(n) || readTrim(filepath.Join(sysBlockDir(), n, "removable")) == "1" {
			continue
		}
		names = append(names, n)
	}
	sort.Strings(names)
	out := []map[string]any{}
	for _, n := range names {
		var sectors int64
		_, _ = fmt.Sscanf(readTrim(filepath.Join(sysBlockDir(), n, "size")), "%d", &sectors)
		out = append(out, map[string]any{"name": n, "size": bytesLabel(sectors * 512), "model": readTrim(filepath.Join(sysBlockDir(), n, "device", "model"))})
	}
	return out
}

func bytesLabel(n int64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%d MB", n>>20)
}

func tailLines(path string, n int) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	lines := strings.Split(strings.TrimRight(string(b), "\r\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], "\r")
	}
	return strings.Join(lines, "\n")
}

func (a *Agent) installHandler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/install/op" {
		a.installOp(w, r)
		return
	}
	// like the original: the installer entry only exists on live media
	if common.PathExists("/etc/otci/installed") && r.URL.Path != "/install/op" {
		http.Redirect(w, r, "/shell", http.StatusFound)
		return
	}
	b := a.brand()
	esc := html.EscapeString
	a.instMu.Lock()
	st, disk := a.instStage, a.instDisk
	stExit, started := a.instExit, a.instStarted
	a.instMu.Unlock()
	q := r.URL.Query()
	confirm := q.Get("confirm")

	refresh := ""
	body := ""
	switch {
	case st == "running":
		refresh = `<meta http-equiv="refresh" content="2">`
		body = `<div class="panel"><h2>` + esc(b.Title) + ` 安装</h2>
<div class="prog"><i></i></div>
<div class="ptext">正在安装到 /dev/` + esc(disk) + ` …<span class="muted">已用时 ` + itoa(int(time.Since(started).Seconds())) + ` 秒</span></div>
<pre class="log">` + esc(tailLines(a.installLog(), 8)) + `</pre></div>`
	case st == "done":
		body = `<div class="panel"><h2>` + esc(b.Title) + ` 安装完成</h2><div class="done">
<div class="ok"><svg width="32" height="32" viewBox="0 0 24 24" fill="none" stroke="#fff" stroke-width="2.4"><path d="M4 12l5 5L20 7"/></svg></div>
<div class="big">已成功安装到 /dev/` + esc(disk) + `</div>
<div class="sub">移除安装介质（U 盘 / 光盘）后重启，系统将从硬盘引导。</div>
<div class="acts"><a class="btn" href="/install/op?op=reboot">立即重启</a><a class="btn ghost" href="/install">返回</a></div>
</div></div>`
	case st == "failed":
		body = `<div class="panel"><h2>` + esc(b.Title) + ` 安装失败</h2>
<div class="big err" style="text-align:center">安装到 /dev/` + esc(disk) + ` 失败（退出码 ` + itoa(stExit) + `）</div>
<pre class="log">` + esc(tailLines(a.installLog(), 8)) + `</pre>
<div class="acts"><a class="btn" href="/install">返回重试</a></div></div>`
	case q.Get("view") == "about":
		body = `<div class="panel"><h2>关于 ` + esc(b.Title) + `</h2><div class="kv"><b>版本</b><span>` + esc(a.cfg.Version) + `</span></div><div class="kv"><b>设备 ID</b><span>` + esc(a.str("deviceId")) + `</span></div><div class="kv"><b>项目</b><span>github.com/misakano7545/OpenTCI</span></div><div class="acts" style="margin-top:16px"><a class="btn ghost" href="/install">返回</a></div></div>`
	case confirm != "" && confirmDisk(confirm):
		body = `<div class="panel"><h2>确认安装到 /dev/` + esc(confirm) + `</h2>
<div class="warn">将清空整块磁盘 /dev/` + esc(confirm) + `（` + esc(diskSize(confirm)) + `）并安装 ` + esc(b.Title) + ` ` + esc(b.Edition) + `。<br>磁盘上原有数据将全部丢失，此操作不可撤销。</div>
<div class="acts"><a class="btn" href="/install/op?op=start&disk=` + esc(confirm) + `">确认安装</a><a class="btn ghost" href="/install">取消</a></div></div>`
	case q.Get("view") == "disks":
		var cards strings.Builder
		disks := installDisks()
		for _, d := range disks {
			name, _ := d["name"].(string)
			size, _ := d["size"].(string)
			model, _ := d["model"].(string)
			cards.WriteString(`<div class="card disk"><svg width="44" height="44" viewBox="0 0 24 24" fill="none" stroke="#9cc0ff" stroke-width="1.4"><rect x="3" y="6" width="18" height="12" rx="2"/><path d="M7 12h10M7 15h4"/></svg><div class="name">/dev/` + esc(name) + `</div><div class="size">` + esc(size) + `</div><div class="model">` + esc(model) + `</div><a class="btn" href="/install?confirm=` + esc(name) + `">安装到此磁盘</a></div>`)
		}
		if cards.Len() == 0 {
			cards.WriteString(`<div style="width:100%;text-align:center;color:#9db6e0">未检测到可安装的磁盘</div>`)
		}
		body = `<div class="panel"><h2>` + esc(b.Title) + ` ` + esc(b.Edition) + ` 安装</h2><div class="ptext" style="margin-bottom:16px">选择要安装到的磁盘（整盘将被清空）</div><div class="cards">` + cards.String() + `</div></div>`
	case q.Get("view") == "image-progress":
		a.instMu.Lock()
		stg, ex, st0 := a.instStage, a.instExit, a.instStarted
		a.instMu.Unlock()
		switch {
		case stg == "running":
			body = `<div class="panel"><h2>正在制作系统镜像</h2><div class="prog"><i></i></div><div class="ptext">正在把安装介质复制到数据盘 …<span class="muted">已用时 ` + itoa(int(time.Since(st0).Seconds())) + ` 秒</span></div><pre class="log">` + esc(tailLines(a.installLog(), 6)) + `</pre></div>`
			refresh = `<meta http-equiv="refresh" content="3">`
		case stg == "done":
			body = `<div class="panel"><h2>镜像制作完成</h2><div class="done"><div class="ok"><svg width="32" height="32" viewBox="0 0 24 24" fill="none" stroke="#fff" stroke-width="2.4"><path d="M4 12l5 5L20 7"/></svg></div><div class="big">已生成 /mnt/disk/opentci-image.iso</div><div class="sub">可在已装系统中把它上传到控制台，或直接分发给其它终端导入。</div><div class="acts"><a class="btn" href="/install">返回</a></div></div></div>`
		default:
			body = `<div class="panel"><h2>镜像制作失败</h2><div class="big err" style="text-align:center">制作失败（退出码 ` + itoa(ex) + `）</div><pre class="log">` + esc(tailLines(a.installLog(), 6)) + `</pre><div class="acts"><a class="btn" href="/install?view=image">返回重试</a></div></div>`
		}
	case q.Get("view") == "image":
		body = `<div class="panel"><h2>制作系统镜像</h2><div class="ptext" style="margin-bottom:14px">把当前安装介质制作成可分发的系统镜像（qcow2），供控制台批量下发。</div><div class="kv"><b>介质</b><span>当前 Live 介质</span></div><div class="kv"><b>输出</b><span>/mnt/disk/opentci-image.qcow2</span></div><div class="acts" style="margin-top:16px"><a class="btn" href="/install/op?op=image">开始制作</a><a class="btn ghost" href="/install">返回</a></div></div>`
	default:
		// entry page, like the original InstallEntry index: 请确认您的操作 with two options
		body = `<div class="panel"><h2>请确认您的操作</h2><div class="ptext" style="margin-bottom:16px">选择安装程序要执行的任务</div>
<div class="cards" style="justify-content:center">
<a class="card" style="color:#e8f0ff;text-decoration:none" href="/install?view=disks"><svg width="46" height="46" viewBox="0 0 24 24" fill="none" stroke="#9cc0ff" stroke-width="1.4"><rect x="3" y="6" width="18" height="12" rx="2"/><path d="M7 12h10M7 15h4"/></svg><div class="name" style="font-size:16px;margin-top:10px">安装云桌面系统</div><div class="size" style="font-size:12px;color:#9db6e0;margin-top:6px">把本系统安装到本地磁盘</div></a>
<a class="card" style="color:#e8f0ff;text-decoration:none" href="/install?view=image"><svg width="46" height="46" viewBox="0 0 24 24" fill="none" stroke="#9cc0ff" stroke-width="1.4"><path d="M12 3l8 4.5v9L12 21l-8-4.5v-9L12 3z"/><path d="M12 12l8-4.5M12 12v9M12 12L4 7.5"/></svg><div class="name" style="font-size:16px;margin-top:10px">制作系统镜像</div><div class="size" style="font-size:12px;color:#9db6e0;margin-top:6px">把当前介质制作为可分发的镜像</div></a>
</div></div>`
	}
	pairs := append(a.devicePairs(), [2]string{"启动方式", "安装介质 (Live)"})
	dock := `<div class="dock"><a href="/install?view=about"><i>` + icoAbout + `</i>关于</a><a href="/install/op?op=poweroff"><i>` + icoPower + `</i>电源</a></div>`
	page := uiPage(b, shellCSS+installCSS, brandHeader(b, pairs)+`<div class="main">`+body+`</div>`+dock)
	if refresh != "" {
		page = strings.Replace(page, `</head>`, refresh+`</head>`, 1)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(page))
}

func confirmDisk(name string) bool {
	for _, d := range installDisks() {
		if d["name"] == name {
			return true
		}
	}
	return false
}

func diskSize(name string) string {
	for _, d := range installDisks() {
		if d["name"] == name {
			s, _ := d["size"].(string)
			return s
		}
	}
	return ""
}

func (a *Agent) installOp(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch q.Get("op") {
	case "image":
		// 制作系统镜像: copy the live medium to the data disk (distributable image)
		src := common.Env("OTCI_IMAGE_SRC", "/dev/sr0")
		dst := filepath.Join(a.cfg.DiskDir, "opentci-image.iso")
		a.instMu.Lock()
		if a.instStage == "running" {
			a.instMu.Unlock()
			http.Redirect(w, r, "/install?view=image", http.StatusSeeOther)
			return
		}
		a.instStage, a.instDisk, a.instExit, a.instStarted = "running", "镜像", 0, time.Now()
		a.instMu.Unlock()
		go func() {
			code := 0
			if logf, err := os.Create(a.installLog()); err != nil {
				code = 1
			} else {
				cmd := exec.Command("dd", "if="+src, "of="+dst, "bs=4M", "status=none")
				cmd.Stdout, cmd.Stderr = logf, logf
				if err := cmd.Run(); err != nil {
					code = 1
					if ee, ok := err.(*exec.ExitError); ok {
						code = ee.ExitCode()
					}
				}
				_ = logf.Close()
			}
			a.instMu.Lock()
			a.instExit = code
			if code == 0 {
				a.instStage = "done"
			} else {
				a.instStage = "failed"
			}
			a.instMu.Unlock()
		}()
		http.Redirect(w, r, "/install?view=image-progress", http.StatusSeeOther)
		return
	case "start":
		disk := q.Get("disk")
		if !confirmDisk(disk) {
			http.Error(w, "unknown disk", http.StatusBadRequest)
			return
		}
		a.instMu.Lock()
		if a.instStage == "running" {
			a.instMu.Unlock()
			http.Redirect(w, r, "/install", http.StatusSeeOther)
			return
		}
		a.instStage, a.instDisk, a.instExit, a.instStarted = "running", disk, 0, time.Now()
		a.instMu.Unlock()
		go a.runInstall(disk)
		http.Redirect(w, r, "/install", http.StatusSeeOther)
	case "reboot":
		preferInstalledBoot()
		go func() { time.Sleep(700 * time.Millisecond); _ = runCommand("reboot") }()
		a.shellMessage(w, "正在重启…", "若仍从安装介质启动，请先移除 U 盘 / 光盘。", "/install")
	case "poweroff":
		go func() { time.Sleep(700 * time.Millisecond); _ = runCommand("poweroff") }()
		a.shellMessage(w, "正在关机…", "", "/install")
	default:
		http.Error(w, "unknown op", http.StatusBadRequest)
	}
}

// runInstall executes otci-install --yes /dev/<disk> in the background and
// records the exit code. OTCI_INSTALL_BIN overrides the binary (tests).
func (a *Agent) runInstall(disk string) {
	code := 0
	if logf, err := os.Create(a.installLog()); err != nil {
		code = 1
	} else {
		cmd := exec.Command(common.Env("OTCI_INSTALL_BIN", "otci-install"), "--yes", "/dev/"+disk)
		cmd.Stdout, cmd.Stderr = logf, logf
		if err := cmd.Run(); err != nil {
			code = 1
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			}
		}
		_ = logf.Close()
	}
	a.instMu.Lock()
	a.instExit = code
	if code == 0 {
		a.instStage = "done"
	} else {
		a.instStage = "failed"
	}
	a.instMu.Unlock()
}

// preferInstalledBoot makes the next UEFI boot use the installed disk entry
// (otci-install adds an efibootmgr entry named MisakaOS), so rebooting with the
// install medium still attached lands in the installed system.
func preferInstalledBoot() {
	out, err := exec.Command("efibootmgr").Output()
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(out), "\n") {
		p := strings.Fields(line)
		if len(p) >= 2 && strings.HasPrefix(p[0], "Boot") && strings.Contains(line, "MisakaOS") {
			_ = exec.Command("efibootmgr", "-n", strings.TrimPrefix(p[0], "Boot")).Run()
			return
		}
	}
}
