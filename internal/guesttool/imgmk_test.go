package guesttool

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
)

// TestImageMakerEndToEnd converts a small raw source through the real
// op=image path into the fake USB dir and checks qcow2 + meta sidecar.
func TestImageMakerEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("qemu-img"); err != nil {
		if _, err2 := os.Stat(`C:\Program Files\qemu\qemu-img.exe`); err2 != nil {
			t.Skip("qemu-img not installed")
		}
		t.Setenv("PATH", os.Getenv("PATH")+`;C:\Program Files\qemu`)
	}
	// usb mount is a linux syscall; on Windows tests point imageMakerDest at a dir via env and
	// skip the mount by making it succeed — simulate by pre-creating the dir and monkey-mount:

	t.Setenv("OTCI_SYS_BLOCK_DIR", fakeSysBlock(t))
	usb := t.TempDir()
	t.Setenv("OTCI_USB_IMG_DIR", usb)
	src := filepath.Join(t.TempDir(), "system.raw")
	if err := os.WriteFile(src, make([]byte, 8<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OTCI_IMAGE_SRC", src)
	a := newTestAgent(t)
	srv := httptest.NewServer(a.localMux())
	defer srv.Close()

	code, _ := getBody(t, srv.URL+"/install/op?op=image&usb=/dev/sdb1")
	if code != 200 && code != 303 && code != 302 {
		t.Fatalf("op=image = %d", code)
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		a.instMu.Lock()
		st := a.instStage
		a.instMu.Unlock()
		if st == "done" || st == "failed" {
			if st != "done" {
				b, _ := os.ReadFile(a.installLog())
				t.Fatalf("stage=%s log=%.400s", st, string(b))
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("image maker timed out")
		}
		time.Sleep(200 * time.Millisecond)
	}
	ents, _ := os.ReadDir(usb)
	var qcow, meta string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".qcow2") {
			qcow = e.Name()
		}
		if strings.HasSuffix(e.Name(), ".yaml") {
			meta = e.Name()
		}
	}
	if qcow == "" {
		t.Fatal("no qcow2 written")
	}
	if meta == "" || meta != qcow+".yaml" {
		t.Fatalf("meta sidecar missing: %q vs %q", meta, qcow)
	}
	if fi, err := os.Stat(filepath.Join(usb, qcow)); err != nil || fi.Size() == 0 {
		t.Fatalf("qcow2 bad: %v %v", fi, err)
	}
	_ = common.Now
	_ = httptest.NewServer
}
