package guesttool

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
)

func getBody(t *testing.T, url string) (int, string) {
	t.Helper()
	r, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return r.StatusCode, string(b)
}

// fakeSysBlock builds a /sys/block-like tree: sda (100 GiB disk), sdb (USB
// stick marked removable) and sr0 (cdrom, not a disk name).
func fakeSysBlock(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mk := func(name, size, model, removable string) {
		base := filepath.Join(dir, name)
		_ = os.MkdirAll(filepath.Join(base, "device"), 0o755)
		_ = os.WriteFile(filepath.Join(base, "size"), []byte(size+"\n"), 0o644)
		_ = os.WriteFile(filepath.Join(base, "device", "model"), []byte(model+"  \n"), 0o644)
		if removable != "" {
			_ = os.WriteFile(filepath.Join(base, "removable"), []byte(removable+"\n"), 0o644)
		}
	}
	mk("sda", "209715200", "TestDisk", "0")
	mk("sdb", "1024", "Stick", "1")
	mk("sr0", "2048", "CDROM", "0")
	// partition on the USB stick for the image maker target list
	base := filepath.Join(dir, "sdb", "sdb1")
	_ = os.MkdirAll(base, 0o755)
	_ = os.WriteFile(filepath.Join(base, "size"), []byte("1000\n"), 0o644)
	return dir
}

// TestInstallGUI covers the GUI installer page: disk list, confirm, reject bad
// disks, run -> done and run -> failed.
func TestInstallGUI(t *testing.T) {
	t.Setenv("OTCI_SYS_BLOCK_DIR", fakeSysBlock(t))
	a := newTestAgent(t)
	srv := httptest.NewServer(a.localMux())
	defer srv.Close()

	// entry page (原厂第一页): 请确认您的操作 → 安装云桌面系统 / 制作系统镜像
	_, body := getBody(t, srv.URL+"/install")
	for _, want := range []string{"请确认您的操作", "安装云桌面系统", "制作系统镜像"} {
		if !strings.Contains(body, want) {
			t.Errorf("entry page missing %q", want)
		}
	}
	// disk list moved to ?view=disks
	_, body = getBody(t, srv.URL+"/install?view=disks")
	for _, want := range []string{"/dev/sda", "100.0 GB", "TestDisk", "安装到此磁盘"} {
		if !strings.Contains(body, want) {
			t.Errorf("disk page missing %q", want)
		}
	}
	for _, bad := range []string{"/dev/sdb", "sr0"} {
		if strings.Contains(body, bad) {
			t.Errorf("install page should not offer %q", bad)
		}
	}
	// image maker view: source + USB target list (sdb is removable)
	_, body = getBody(t, srv.URL+"/install?view=image")
	for _, want := range []string{"制作系统镜像", "输出到 U 盘", "/dev/sdb"} {
		if !strings.Contains(body, want) {
			t.Errorf("image view missing %q", want)
		}
	}
	// op=image without source/usb is rejected
	if code, _ := getBody(t, srv.URL+"/install/op?op=image"); code != http.StatusBadRequest {
		t.Errorf("op=image with no usb should be 400, got %d", code)
	}
	if _, body := getBody(t, srv.URL+"/install?confirm=sda"); !strings.Contains(body, "确认安装") || !strings.Contains(body, "不可撤销") {
		t.Errorf("confirm page missing: %.300s", body)
	}
	if code, _ := getBody(t, srv.URL+"/install/op?op=start&disk=sdb"); code != http.StatusBadRequest {
		t.Errorf("start on removable disk should be 400, got %d", code)
	}
	if code, _ := getBody(t, srv.URL+"/install/op?op=nope"); code != http.StatusBadRequest {
		t.Errorf("unknown op should be 400, got %d", code)
	}
	if _, body := getBody(t, srv.URL+"/install?view=about"); !strings.Contains(body, "关于 OpenTCI 云桌面系统") {
		t.Errorf("about view missing: %.200s", body)
	}
	if runtime.GOOS == "windows" {
		return // runs the fake installer binary below
	}
	wait := func(contains string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			_, b := getBody(t, srv.URL+"/install")
			if strings.Contains(b, contains) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("install page never showed %q:\n%s", contains, b)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	t.Setenv("OTCI_INSTALL_BIN", "/bin/true")
	getBody(t, srv.URL+"/install/op?op=start&disk=sda")
	wait("安装完成")
	if _, body := getBody(t, srv.URL+"/install"); !strings.Contains(body, "已成功安装到 /dev/sda") || !strings.Contains(body, "立即重启") {
		t.Errorf("done page: %.300s", body)
	}
	t.Setenv("OTCI_INSTALL_BIN", "/bin/false")
	getBody(t, srv.URL+"/install/op?op=start&disk=sda")
	wait("安装失败")
	if _, body := getBody(t, srv.URL+"/install"); !strings.Contains(body, "返回重试") {
		t.Errorf("failed page: %.300s", body)
	}
}

// TestBrandOverride checks the neutral defaults and the /etc/otci/branding.json
// customisation hook used by both terminal pages.
func TestBrandOverride(t *testing.T) {
	a := newTestAgent(t)
	b := a.brand()
	if b.Product != "OpenTCI 云桌面" || b.Title != "OpenTCI 云桌面系统" || b.Edition != "V"+common.BuildVersion || b.Accent != "#2563eb" {
		t.Fatalf("default brand = %+v", b)
	}
	if !strings.Contains(b.Logo, `d="M12 3l8 4.5v9L12 21l-8-4.5v-9L12 3z"`) {
		t.Fatalf("default logo should be the neutral cube: %s", b.Logo)
	}
	f := filepath.Join(t.TempDir(), "branding.json")
	_ = os.WriteFile(f, []byte(`{"product":"Acme 云桌面","title":"Acme Desktop","edition":"V2.0","accent":"#10b981","logo":"<svg id=\"b\"></svg>"}`), 0o644)
	t.Setenv("OTCI_BRANDING_FILE", f)
	srv := httptest.NewServer(a.localMux())
	defer srv.Close()
	for _, path := range []string{"/shell", "/install"} {
		_, body := getBody(t, srv.URL+path)
		for _, want := range []string{"Acme 云桌面", "--accent:#10b981", `<div class="logo"><svg id="b"></svg></div>`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s missing %q", path, want)
			}
		}
		if strings.Contains(body, "OpenTCI 云桌面") {
			t.Errorf("%s still shows the default brand", path)
		}
	}
}

// defaultAbilityAddr follows the original Windows guest agent (12390); the
// Linux desktop host keeps our own 39602.
func TestDefaultAbilityAddr(t *testing.T) {
	t.Setenv("OTCI_GT_ABILITY_ADDR", "")
	want := "127.0.0.1:39602"
	if runtime.GOOS == "windows" {
		want = "0.0.0.0:12390"
	}
	if got := DefaultConfig().AbilityAddr; got != want {
		t.Fatalf("AbilityAddr = %q, want %q", got, want)
	}
}
