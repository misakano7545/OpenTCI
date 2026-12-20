// Command otci-tci attaches QCOW2 guest images as a block device and boots
// into the guest kernel without a firmware reboot (TCI transparent boot).
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/misakano7545/OpenTCI/internal/tcidrive"
)

func out(v any) {
	b, _ := json.Marshal(v)
	fmt.Println(string(b))
}

func main() {
	cmd := "status"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	cfg := tcidrive.DefaultConfig()
	switch cmd {
	case "attach":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "usage: otci-tci attach <base.qcow2>")
			os.Exit(2)
		}
		dev, err := cfg.Attach(os.Args[2])
		if err != nil {
			out(map[string]any{"success": false, "error": err.Error()})
			os.Exit(1)
		}
		out(map[string]any{"success": true, "device": dev, "diff": tcidrive.DiffPath(os.Args[2])})
	case "detach":
		if err := cfg.Detach(); err != nil {
			out(map[string]any{"success": false, "error": err.Error()})
			os.Exit(1)
		}
		out(map[string]any{"success": true})
	case "restore":
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "usage: otci-tci restore <base.qcow2>")
			os.Exit(2)
		}
		_ = cfg.Detach()
		removed, err := cfg.Restore(os.Args[2])
		if err != nil {
			out(map[string]any{"success": false, "error": err.Error()})
			os.Exit(1)
		}
		out(map[string]any{"success": true, "removed": removed, "diff": tcidrive.DiffPath(os.Args[2])})
	case "boot":
		fs := flag.NewFlagSet("boot", flag.ExitOnError)
		kernel := fs.String("kernel", "", "guest kernel path")
		initrd := fs.String("initrd", "", "guest initrd path")
		appendArgs := fs.String("append", "", "extra kernel command line")
		_ = fs.Parse(os.Args[2:])
		if fs.NArg() < 1 || *kernel == "" {
			fmt.Fprintln(os.Stderr, "usage: otci-tci boot --kernel <vmlinuz> [--initrd <initrd>] [--append ...] <base.qcow2>")
			os.Exit(2)
		}
		base := fs.Arg(0)
		dev, err := cfg.Attach(base)
		if err != nil {
			out(map[string]any{"success": false, "error": err.Error()})
			os.Exit(1)
		}
		if err := cfg.BootTransparent(dev, *kernel, *initrd, *appendArgs); err != nil {
			out(map[string]any{"success": false, "error": err.Error()})
			os.Exit(1)
		}
		out(map[string]any{"success": true, "device": dev})
	case "status":
		_, devErr := os.Stat(cfg.Device())
		res := map[string]any{"device": cfg.Device(), "attached": devErr == nil}
		if len(os.Args) > 2 {
			diff := tcidrive.DiffPath(os.Args[2])
			_, derr := os.Stat(diff)
			res["diff"] = diff
			res["diffPresent"] = derr == nil
		}
		out(res)
	default:
		fmt.Fprintln(os.Stderr, "usage: otci-tci [attach <qcow2>|detach|restore <qcow2>|boot --kernel <vmlinuz> [--initrd <initrd>] <qcow2>|status]")
		os.Exit(2)
	}
}
