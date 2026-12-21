// Package tcidrive exposes a QCOW2 base image with a differential overlay as
// a block device (qemu-nbd + device-mapper) and boots into the guest kernel
// without a firmware reboot (kexec), i.e. the TCI transparent-computing path.
package tcidrive

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config holds binary paths and device names.
type Config struct {
	NBDDevice   string
	MapperName  string
	NbdBin      string
	QemuImgBin  string
	DmSetupBin  string
	KexecBin    string
	ModprobeBin string
	MountBin    string
	UmountBin   string
	BlkidBin    string
	SysBlockDir string
	// Run is a test seam; nil means execute the real binary.
	Run func(name string, args ...string) error
}

// DefaultConfig uses the paths shipped in the desktop image.
func DefaultConfig() Config {
	return Config{
		NBDDevice: "/dev/nbd0", MapperName: "swsd_nvme",
		NbdBin: "qemu-nbd", QemuImgBin: "qemu-img", DmSetupBin: "dmsetup",
		KexecBin: "kexec", ModprobeBin: "modprobe", SysBlockDir: "/sys/block",
		MountBin: "mount", UmountBin: "umount", BlkidBin: "blkid",
	}
}

func (c Config) run(name string, args ...string) error {
	if c.Run != nil {
		return c.Run(name, args...)
	}
	cmd := exec.Command(name, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

// DiffPath returns the next overlay layer for an image (a base image or a
// lower overlay), so diffing a diff builds a multi-level chain:
// base.qcow2 -> base.diff.qcow2 -> base.diff.diff.qcow2.
func DiffPath(base string) string {
	return strings.TrimSuffix(base, ".qcow2") + ".diff.qcow2"
}

// IsDiff reports whether path is an overlay layer rather than a base image.
func IsDiff(path string) bool { return strings.HasSuffix(path, ".diff.qcow2") }

// TopLayer returns the file Attach exposes for path: an overlay path is used
// as-is (its backing chain pulls in the lower layers); a base image gets its
// first overlay created or reused.
func TopLayer(path string) string {
	if IsDiff(path) {
		return path
	}
	return DiffPath(path)
}

// Device returns the mapped block device path.
func (c Config) Device() string { return "/dev/mapper/" + c.MapperName }

// Prepare creates the differential overlay when it does not exist yet.
func (c Config) Prepare(base string) (string, error) {
	diff := DiffPath(base)
	if _, err := os.Stat(diff); err == nil {
		return diff, nil
	}
	if _, err := os.Stat(base); err != nil {
		return "", fmt.Errorf("基础镜像不存在: %s", base)
	}
	if err := c.run(c.QemuImgBin, "create", "-f", "qcow2", "-b", base, "-F", "qcow2", diff); err != nil {
		return "", err
	}
	return diff, nil
}

// CreateBase creates an empty QCOW2 base image of the given size.
func (c Config) CreateBase(path string, sizeBytes int64) error {
	if sizeBytes <= 0 {
		return errors.New("size must be positive")
	}
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("镜像已存在: %s", path)
	}
	return c.run(c.QemuImgBin, "create", "-f", "qcow2", path, strconv.FormatInt(sizeBytes, 10))
}

// Attach exposes base (+ overlay) as the device-mapper device. Passing an
// overlay path attaches that layer directly, which is how multi-level chains
// (ADR-0005) are booted: the top layer's backing file names the next one.
func (c Config) Attach(base string) (string, error) {
	var diff string
	if IsDiff(base) {
		if _, err := os.Stat(base); err != nil {
			return "", fmt.Errorf("差分层不存在: %s", base)
		}
		diff = base
	} else {
		var err error
		if diff, err = c.Prepare(base); err != nil {
			return "", err
		}
	}
	_ = c.run(c.ModprobeBin, "nbd", "max_part=8")
	if err := c.run(c.NbdBin, "--format=qcow2", "--connect="+c.NBDDevice, diff); err != nil {
		return "", err
	}
	sizePath := filepath.Join(c.SysBlockDir, filepath.Base(c.NBDDevice), "size")
	var sectors int64
	for i := 0; i < 30; i++ {
		if b, err := os.ReadFile(sizePath); err == nil {
			if n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64); err == nil && n > 0 {
				sectors = n
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if sectors == 0 {
		return "", fmt.Errorf("无法读取 %s 大小", c.NBDDevice)
	}
	table := fmt.Sprintf("0 %d linear %s 0", sectors, c.NBDDevice)
	if err := c.run(c.DmSetupBin, "create", c.MapperName, "--table", table); err != nil {
		return "", err
	}
	return c.Device(), nil
}

// Detach removes the mapper device and disconnects the NBD client.
func (c Config) Detach() error {
	if err := c.run(c.DmSetupBin, "remove", c.MapperName); err != nil {
		return err
	}
	return c.run(c.NbdBin, "--disconnect", c.NBDDevice)
}

// Restore drops one overlay layer. Given a base image it removes its first
// overlay; given a top overlay path it removes that layer, so calling restore
// repeatedly walks a multi-level chain back to the base image.
func (c Config) Restore(base string) (bool, error) {
	diff := DiffPath(base)
	if IsDiff(base) {
		diff = base
	}
	if _, err := os.Stat(diff); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if err := os.Remove(diff); err != nil {
		return false, err
	}
	return true, nil
}

// BootTransparent loads the guest kernel and jumps into it without rebooting
// through the firmware.
func (c Config) BootTransparent(device, kernel, initrd, extra string) error {
	return c.Boot(device, kernel, initrd, extra, nil)
}

// Boot loads the guest kernel, runs beforeExec (e.g. unmounting the borrowed
// files) and then jumps into the kernel.
func (c Config) Boot(device, kernel, initrd, extra string, beforeExec func()) error {
	appendLine := "root=" + device
	if extra != "" {
		appendLine += " " + extra
	}
	loadArgs := []string{"-l", kernel}
	if initrd != "" {
		loadArgs = append(loadArgs, "--initrd="+initrd)
	}
	loadArgs = append(loadArgs, "--append="+appendLine)
	if err := c.run(c.KexecBin, loadArgs...); err != nil {
		return err
	}
	if beforeExec != nil {
		beforeExec()
	}
	return c.run(c.KexecBin, "-e")
}

// pickBootFiles locates the guest kernel and initrd below a mounted root.
func pickBootFiles(root string) (kernel, initrd string) {
	entries, err := os.ReadDir(filepath.Join(root, "boot"))
	if err != nil {
		return "", ""
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		n := e.Name()
		if kernel == "" && strings.HasPrefix(n, "vmlinuz") {
			kernel = filepath.Join(root, "boot", n)
		}
		if initrd == "" && (strings.HasPrefix(n, "initramfs") || strings.HasPrefix(n, "initrd")) {
			initrd = filepath.Join(root, "boot", n)
		}
	}
	return kernel, initrd
}

// DiscoverBoot finds the guest kernel/initrd inside the attached image by
// mounting its first filesystem partition read-only. The caller must call
// cleanup to unmount.
func (c Config) DiscoverBoot(device string) (kernel, initrd string, cleanup func(), err error) {
	if err := c.run(c.ModprobeBin, "nbd", "max_part=8"); err != nil {
		return "", "", nil, err
	}
	dir, err := os.MkdirTemp("", "otci-guestroot-*")
	if err != nil {
		return "", "", nil, err
	}
	_ = c.run(c.BlkidBin, "-p", device)
	candidates := []string{device + "p1", device + "1", device}
	var mounted string
	for _, dev := range candidates {
		if _, statErr := os.Stat(dev); statErr != nil {
			continue
		}
		if _, typErr := c.blkidType(dev); typErr != nil {
			continue
		}
		if err := c.run(c.MountBin, "-o", "ro", dev, dir); err == nil {
			mounted = dev
			break
		}
	}
	if mounted == "" {
		_ = os.Remove(dir)
		return "", "", nil, fmt.Errorf("镜像 %s 中没有可挂载的文件系统", device)
	}
	kernel, initrd = pickBootFiles(dir)
	cleanup = func() {
		_ = c.run(c.UmountBin, dir)
		_ = os.Remove(dir)
	}
	if kernel == "" {
		cleanup()
		return "", "", nil, fmt.Errorf("镜像 %s 中未找到 /boot/vmlinuz*", device)
	}
	return kernel, initrd, cleanup, nil
}

func (c Config) blkidType(dev string) (string, error) {
	if c.Run != nil {
		return "ext4", c.Run(c.BlkidBin, "-o", "value", "-s", "TYPE", dev)
	}
	cmd := exec.Command(c.BlkidBin, "-o", "value", "-s", "TYPE", dev)
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) == "" {
		return "", fmt.Errorf("blkid: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// BootImage attaches base and boots its kernel. When kernel is empty it is
// discovered inside the image.
func (c Config) BootImage(base, kernel, initrd, extra string) error {
	dev, err := c.Attach(base)
	if err != nil {
		return err
	}
	cleanup := func() {}
	if kernel == "" {
		k2, i2, cl, derr := c.DiscoverBoot(dev)
		if derr != nil {
			return derr
		}
		kernel, initrd, cleanup = k2, i2, cl
	}
	err = c.Boot(dev, kernel, initrd, extra, cleanup)
	cleanup()
	return err
}
