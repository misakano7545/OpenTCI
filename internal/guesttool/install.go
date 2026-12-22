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

// imageMakerSource finds the block device to convert: on the installed system
// the root partition, on the live medium the boot device (the ISO/stick).
func imageMakerSource() string {
	// live medium first: the cdrom is the thing to image
	if _, err := os.Stat("/sys/block/sr0"); err == nil {
		return "/dev/sr0"
	}
	out, err := exec.Command("findmnt", "-n", "-o", "SOURCE", "/").Output()
	if err == nil {
		src := strings.TrimSpace(string(out))
		if strings.HasPrefix(src, "/dev/") && !strings.Contains(src, "loop") {
			return src
		}
	}
	// live: /proc/cmdline boot media (instiso/boot_from or the iso9660 mount)
	if b, err := os.ReadFile("/proc/mounts"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) >= 3 && (f[2] == "iso9660" || strings.HasPrefix(f[1], "/cdrom")) && strings.HasPrefix(f[0], "/dev/") {
				return f[0]
			}
		}
	}
	return ""
}

// usbTargets lists partitions of removable disks (the U 盘 to write the image to).
func usbTargets() []map[string]any {
	entries, _ := os.ReadDir(sysBlockDir())
	out := []map[string]any{}
	for _, e := range entries {
		n := e.Name()
		if !diskNameRe.MatchString(n) || readTrim(filepath.Join(sysBlockDir(), n, "removable")) != "1" {
			continue
		}
		subs, _ := os.ReadDir(filepath.Join(sysBlockDir(), n))
		for _, sub := range subs {
			part := sub.Name()
			if !strings.HasPrefix(part, n) {
				continue
			}
			var sectors int64
			_, _ = fmt.Sscanf(readTrim(filepath.Join(sysBlockDir(), n, part, "size")), "%d", &sectors)
			if sectors == 0 {
				continue
			}
			out = append(out, map[string]any{"name": part, "size": bytesLabel(sectors * 512)})
		}
	}
	if len(out) == 0 {
		// fallback: some environments (VMware virtual disks) never set removable=1;
		// offer partitions of any disk except the one the root filesystem lives on
		root := rootDisk()
		for _, e := range entries {
			n := e.Name()
			if !diskNameRe.MatchString(n) || n == root {
				continue
			}
			subs, _ := os.ReadDir(filepath.Join(sysBlockDir(), n))
			hasPart := false
			for _, sub := range subs {
				part := sub.Name()
				if !strings.HasPrefix(part, n) {
					continue
				}
				hasPart = true
				var sectors int64
				_, _ = fmt.Sscanf(readTrim(filepath.Join(sysBlockDir(), n, part, "size")), "%d", &sectors)
				if sectors > 0 {
					out = append(out, map[string]any{"name": part, "size": bytesLabel(sectors * 512)})
				}
			}
			if !hasPart { // whole-disk target (no partition table): offer the disk itself
				var sectors int64
				_, _ = fmt.Sscanf(readTrim(filepath.Join(sysBlockDir(), n, "size")), "%d", &sectors)
				if sectors > 0 {
					out = append(out, map[string]any{"name": n, "size": bytesLabel(sectors * 512)})
				}
			}
		}
	}
	return out
}

// rootDisk returns the disk holding the root filesystem ("sda" from /dev/sda3).
func rootDisk() string {
	var src string
	if b, err := os.ReadFile("/proc/mounts"); err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			f := strings.Fields(line)
			if len(f) >= 2 && f[1] == "/" && strings.HasPrefix(f[0], "/dev/") && !strings.Contains(f[0], "loop") {
				src = f[0]
				break
			}
		}
	}
	if src == "" {
		out, err := exec.Command("findmnt", "-n", "-o", "SOURCE", "/").Output()
		if err != nil {
			return ""
		}
		src = strings.TrimSpace(string(out))
	}
	if i := strings.LastIndexAny(src, "0123456789"); i > len("/dev/sd") {
		base := src[:i]
		for len(base) > 0 && base[len(base)-1] >= '0' && base[len(base)-1] <= '9' {
			base = base[:len(base)-1]
		}
		return strings.TrimPrefix(base, "/dev/")
	}
	return ""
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
			body = `<div class="panel"><h2>镜像制作完成</h2><div class="done"><div class="ok"><svg width="32" height="32" viewBox="0 0 24 24" fill="none" stroke="#fff" stroke-width="2.4"><path d="M4 12l5 5L20 7"/></svg></div><div class="big">qcow2 镜像已写入 U 盘</div><div class="sub">文件名见 U 盘根目录（MisakaOS-*.qcow2），可插到其它终端导入或上传控制台下发。</div><div class="acts"><a class="btn" href="/install">返回</a></div></div></div>`
		default:
			body = `<div class="panel"><h2>镜像制作失败</h2><div class="big err" style="text-align:center">制作失败（退出码 ` + itoa(ex) + `）</div><pre class="log">` + esc(tailLines(a.installLog(), 6)) + `</pre><div class="acts"><a class="btn" href="/install?view=image">返回重试</a></div></div>`
		}
	case q.Get("view") == "image":
		src := common.Env("OTCI_IMAGE_SRC", imageMakerSource())
		var usbs strings.Builder
		for _, u := range usbTargets() {
			n, _ := u["name"].(string)
			sz, _ := u["size"].(string)
			usbs.WriteString(`<div class="row" style="display:flex;gap:12px;align-items:center;margin:8px 0"><span style="flex:1;font-size:14px">/dev/` + esc(n) + ` <span style="color:#9db6e0;font-size:12px">` + esc(sz) + `</span></span><a class="btn" href="/install/op?op=image&usb=/dev/` + esc(n) + `">输出到 U 盘</a></div>`)
		}
		if usbs.Len() == 0 {
			usbs.WriteString(`<div style="color:#9db6e0;font-size:13px">未检测到 U 盘。插入 U 盘后刷新。</div>`)
		}
		body = `<div class="panel"><h2>制作系统镜像</h2><div class="ptext" style="margin-bottom:14px">把当前系统转换成 qcow2 镜像并写入 U 盘（qemu-img convert，2MB 对齐，与原厂 ImageMaker 同流程）。</div><div class="kv"><b>来源</b><span>` + esc(src) + `</span></div><div class="kv"><b>输出格式</b><span>qcow2（MisakaOS-<时间戳>.qcow2，重名自动加 (N)）</span></div><div style="margin-top:14px"><h3 style="font-size:15px;color:#cfe0ff;margin:0 0 8px">U 盘目标</h3>` + usbs.String() + `</div><div class="acts" style="margin-top:16px"><a class="btn ghost" href="/install">返回</a></div></div>`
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

// imageMakerUSB picks the first USB partition with free space (the U 盘 target).
func imageMakerUSB() string {
	for _, t := range usbTargets() {
		if n, _ := t["name"].(string); n != "" {
			return "/dev/" + n
		}
	}
	return ""
}

// imageMakerDest mounts the USB partition and returns the qcow2 destination
// path, deduping names like the original (name.qcow2, name(1).qcow2, ...).
func imageMakerDest(usbPart string) string {
	mnt := common.Env("OTCI_USB_IMG_DIR", "/mnt/usbimg")
	_ = os.MkdirAll(mnt, 0o755)
	if os.Getenv("OTCI_USB_IMG_DIR") != "" { // test/simulated mount
		return filepath.Join(mnt, usbImageName(mnt))
	}
	if out, err := exec.Command("mount", usbPart, mnt).CombinedOutput(); err != nil {
		// busybox mount can't probe ext4 (blkid quirk): retry with explicit type
		if out2, err2 := exec.Command("mount", "-t", "ext4", usbPart, mnt).CombinedOutput(); err2 != nil {
			if out3, err3 := exec.Command("mount", "-o", "remount,rw", usbPart, mnt).CombinedOutput(); err3 != nil {
				_ = out
				_ = out2
				_ = out3
				return ""
			}
		}
	}
	return filepath.Join(mnt, usbImageName(mnt))
}

func usbImageName(mnt string) string {
	name := "MisakaOS-" + time.Now().Format("20060102150405") + ".qcow2"
	for i := 1; ; i++ {
		if _, err := os.Stat(filepath.Join(mnt, name)); err != nil {
			break
		}
		name = fmt.Sprintf("MisakaOS-%s(%d).qcow2", time.Now().Format("20060102150405"), i)
	}
	return name
}

// imageSizes returns (needed bytes estimate, available bytes). Needed = full
// source size (conservative); qcow2 is sparse so the real usage is smaller.
func imageSizes(src, dir string) (int64, int64) {
	var need int64
	if fi, err := os.Stat(src); err == nil && !fi.Mode().IsRegular() {
		// block device: /sys/class/block/<name>/size
		base := filepath.Base(src)
		var sectors int64
		fmt.Sscanf(readTrim("/sys/class/block/"+base+"/size"), "%d", &sectors)
		need = sectors * 512
	} else if fi, err := os.Stat(src); err == nil {
		need = fi.Size()
	}
	var have int64
	out, err := exec.Command("df", "-B1", dir).Output()
	if err == nil {
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) == 2 {
			f := strings.Fields(lines[1])
			if len(f) >= 4 {
				fmt.Sscanf(f[3], "%d", &have)
			}
		}
	}
	return need, have
}

// writeImageMeta adds the markId/versionId sidecar like image_meta_tool does.
func (a *Agent) writeImageMeta(qcow2 string) {
	meta := map[string]any{
		"markId": common.RandomID(32), "versionId": common.RandomID(32),
		"fileName": filepath.Base(qcow2), "format": "qcow2", "osType": "MisakaOS",
		"createdAt": common.Now(),
	}
	_ = common.AtomicWriteFile(qcow2+".yaml", []byte(mustJSONYAML(meta)), 0o644)
}

func mustJSONYAML(m map[string]any) string {
	// minimal flat yaml: key: value lines (enough for enum_image.sh-style readers)
	keys := []string{"markId", "versionId", "fileName", "format", "osType", "createdAt"}
	var sb strings.Builder
	for _, k := range keys {
		if v, ok := m[k]; ok {
			sb.WriteString(k + ": " + fmt.Sprint(v) + "\n")
		}
	}
	return sb.String()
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
		// 制作系统镜像 (like the original local_make_image/raw_to_qcow2): convert the
		// system source to qcow2 onto the removable USB target with qemu-img.
		src := common.Env("OTCI_IMAGE_SRC", imageMakerSource())
		usb := common.FirstNonEmpty(q.Get("usb"), imageMakerUSB())
		if src == "" || usb == "" {
			http.Error(w, "no image source or USB target", http.StatusBadRequest)
			return
		}
		dst := imageMakerDest(usb)
		if dst == "" {
			http.Error(w, "cannot mount USB target", http.StatusBadRequest)
			return
		}
		if need, have := imageSizes(src, filepath.Dir(dst)); need > have {
			http.Error(w, fmt.Sprintf("U 盘剩余空间不足：需要约 %s，可用 %s（qcow2 稀疏，实际占用≈源已用空间，但保险按满盘校验）", bytesLabel(need), bytesLabel(have)), http.StatusBadRequest)
			return
		}
		a.instMu.Lock()
		if a.instStage == "running" {
			a.instMu.Unlock()
			http.Redirect(w, r, "/install?view=image-progress", http.StatusSeeOther)
			return
		}
		a.instStage, a.instDisk, a.instExit, a.instStarted = "running", "镜像", 0, time.Now()
		a.instMu.Unlock()
		go func() {
			code := 0
			if logf, err := os.Create(a.installLog()); err != nil {
				code = 1
			} else {
				defer logf.Close()
				// qemu-img convert gives the sparse qcow2 like the original (2MB-aligned raw in, cluster-size qcow2 out)
				cmd := exec.Command("qemu-img", "convert", "-p", "-f", "raw", "-O", "qcow2", src, dst)
				cmd.Stdout, cmd.Stderr = logf, logf
				if err := cmd.Run(); err != nil {
					code = 1
					if ee, ok := err.(*exec.ExitError); ok {
						code = ee.ExitCode()
					}
				}
				if code == 0 {
					a.writeImageMeta(dst)
				}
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
