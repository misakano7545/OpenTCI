package tcidrive

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestAttachRestoreDetachBoot(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "win11.qcow2")
	if err := os.WriteFile(base, []byte("qcow2"), 0o644); err != nil {
		t.Fatal(err)
	}
	sysBlock := filepath.Join(dir, "sysblock")
	if err := os.MkdirAll(filepath.Join(sysBlock, "nbd0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sysBlock, "nbd0", "size"), []byte("204800\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	cfg := DefaultConfig()
	cfg.SysBlockDir = sysBlock
	cfg.NBDDevice = "/dev/nbd0"
	cfg.Run = func(name string, args ...string) error {
		calls = append(calls, append([]string{name}, args...))
		if name == "qemu-img" && len(args) > 0 && args[0] == "create" {
			return os.WriteFile(args[len(args)-1], []byte("diff"), 0o644)
		}
		return nil
	}

	dev, err := cfg.Attach(base)
	if err != nil {
		t.Fatalf("Attach: %v", err)
	}
	if dev != "/dev/mapper/swsd_nvme" {
		t.Fatalf("device = %q", dev)
	}
	diff := DiffPath(base)
	if diff != filepath.Join(dir, "win11.diff.qcow2") {
		t.Fatalf("diff path = %q", diff)
	}
	if _, err := os.Stat(diff); err != nil {
		t.Fatalf("diff not created: %v", err)
	}
	want := [][]string{
		{"qemu-img", "create", "-f", "qcow2", "-b", base, "-F", "qcow2", diff},
		{"modprobe", "nbd", "max_part=8"},
		{"qemu-nbd", "--format=qcow2", "--connect=/dev/nbd0", diff},
		{"dmsetup", "create", "swsd_nvme", "--table", "0 204800 linear /dev/nbd0 0"},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("commands:\n got %v\nwant %v", calls, want)
	}

	// Second attach reuses the existing overlay (no new qemu-img create).
	calls = nil
	if _, err := cfg.Attach(base); err != nil {
		t.Fatal(err)
	}
	for _, c := range calls {
		if c[0] == "qemu-img" {
			t.Fatalf("overlay recreated: %v", calls)
		}
	}

	// Restore removes the overlay.
	removed, err := cfg.Restore(base)
	if err != nil || !removed {
		t.Fatalf("Restore = %v %v", removed, err)
	}
	if _, err := os.Stat(diff); !os.IsNotExist(err) {
		t.Fatalf("diff still present")
	}
	if removed, _ := cfg.Restore(base); removed {
		t.Fatal("second restore should be a no-op")
	}

	calls = nil
	if err := cfg.Detach(); err != nil {
		t.Fatal(err)
	}
	if calls[0][0] != "dmsetup" || calls[1][0] != "qemu-nbd" || calls[1][1] != "--disconnect" {
		t.Fatalf("detach commands = %v", calls)
	}

	calls = nil
	if err := cfg.BootTransparent(dev, "/boot/vmlinuz", "/boot/initrd", "quiet"); err != nil {
		t.Fatal(err)
	}
	if calls[0][0] != "kexec" || calls[0][1] != "-l" || !strings.Contains(strings.Join(calls[0], " "), "--append=root=/dev/mapper/swsd_nvme quiet") {
		t.Fatalf("kexec load = %v", calls[0])
	}
	if calls[1][0] != "kexec" || calls[1][1] != "-e" {
		t.Fatalf("kexec -e missing: %v", calls[1])
	}
}

func TestPrepareMissingBase(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Run = func(name string, args ...string) error { return nil }
	if _, err := cfg.Prepare(filepath.Join(t.TempDir(), "none.qcow2")); err == nil {
		t.Fatal("expected error for missing base image")
	}
}

func TestCreateBase(t *testing.T) {
	dir := t.TempDir()
	var calls [][]string
	cfg := DefaultConfig()
	cfg.Run = func(name string, args ...string) error {
		calls = append(calls, append([]string{name}, args...))
		return nil
	}
	path := filepath.Join(dir, "base.qcow2")
	if err := cfg.CreateBase(path, 8<<30); err != nil {
		t.Fatalf("CreateBase: %v", err)
	}
	if len(calls) != 1 || calls[0][0] != "qemu-img" || calls[0][1] != "create" || calls[0][4] != path || calls[0][5] != "8589934592" {
		t.Fatalf("calls = %v", calls)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cfg.CreateBase(path, 1<<30); err == nil {
		t.Fatal("expected error for existing image")
	}
	if err := cfg.CreateBase(path, 0); err == nil {
		t.Fatal("expected error for zero size")
	}
}

func TestPickBootFiles(t *testing.T) {
	root := t.TempDir()
	boot := filepath.Join(root, "boot")
	if err := os.MkdirAll(boot, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"vmlinuz-lts", "initramfs-lts", "System.map", "config"} {
		if err := os.WriteFile(filepath.Join(boot, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	k, i := pickBootFiles(root)
	if k != filepath.Join(boot, "vmlinuz-lts") || i != filepath.Join(boot, "initramfs-lts") {
		t.Fatalf("pick = %q %q", k, i)
	}
	if k, i := pickBootFiles(t.TempDir()); k != "" || i != "" {
		t.Fatalf("empty root should yield nothing, got %q %q", k, i)
	}
}

func TestMultiLevelDiffChain(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "img.qcow2")
	if err := os.WriteFile(base, []byte("qcow2"), 0o644); err != nil {
		t.Fatal(err)
	}
	sysBlock := filepath.Join(dir, "sysblock")
	if err := os.MkdirAll(filepath.Join(sysBlock, "nbd0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sysBlock, "nbd0", "size"), []byte("4096\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var calls [][]string
	cfg := DefaultConfig()
	cfg.SysBlockDir = sysBlock
	cfg.Run = func(name string, args ...string) error {
		calls = append(calls, append([]string{name}, args...))
		if name == "qemu-img" && len(args) > 0 && args[0] == "create" {
			return os.WriteFile(args[len(args)-1], []byte("qcow2"), 0o644)
		}
		return nil
	}
	l1, err := cfg.Prepare(base)
	if err != nil {
		t.Fatal(err)
	}
	l2, err := cfg.Prepare(l1)
	if err != nil {
		t.Fatal(err)
	}
	if l2 != filepath.Join(dir, "img.diff.diff.qcow2") {
		t.Fatalf("level2 path = %q", l2)
	}
	last := calls[len(calls)-1]
	if !strings.Contains(strings.Join(last, " "), "-b "+l1+" -F qcow2 "+l2) {
		t.Fatalf("level2 qemu-img args = %v", last)
	}
	// Attaching the top layer uses it directly (no new overlay) over its chain.
	calls = nil
	dev, err := cfg.Attach(l2)
	if err != nil {
		t.Fatalf("Attach(l2): %v", err)
	}
	if dev != "/dev/mapper/swsd_nvme" {
		t.Fatalf("device = %q", dev)
	}
	for _, c := range calls {
		if c[0] == "qemu-img" {
			t.Fatalf("attaching an overlay must not create another layer: %v", calls)
		}
	}
	if strings.Join(calls[1], " ") != "qemu-nbd --format=qcow2 --connect=/dev/nbd0 "+l2 {
		t.Fatalf("qemu-nbd args = %v", calls[1])
	}
	// Restore pops the top layer only; the lower overlay still exists.
	if removed, err := cfg.Restore(l2); err != nil || !removed {
		t.Fatalf("Restore(l2) = %v %v", removed, err)
	}
	if _, err := os.Stat(l2); !os.IsNotExist(err) {
		t.Fatal("top layer still present")
	}
	if _, err := os.Stat(l1); err != nil {
		t.Fatalf("lower layer was removed: %v", err)
	}
	// The remaining chain boots from l1.
	calls = nil
	if _, err := cfg.Attach(l1); err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls[1], " ") != "qemu-nbd --format=qcow2 --connect=/dev/nbd0 "+l1 {
		t.Fatalf("qemu-nbd args after pop = %v", calls[1])
	}
	if TopLayer(base) != l1 || TopLayer(l2) != l2 {
		t.Fatalf("TopLayer(base)=%q TopLayer(l2)=%q", TopLayer(base), TopLayer(l2))
	}
}
