package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/misakano7545/OpenTCI/internal/guesttool"
	"github.com/misakano7545/OpenTCI/internal/transfer"
)

func printJSON(v any) {
	b, _ := json.MarshalIndent(v, "", "  ")
	fmt.Println(string(b))
}

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	cfg := guesttool.DefaultConfig()
	switch cmd {
	case "version":
		fmt.Println("OpenTCI guesttool", cfg.Version)
		return
	case "serve":
		a, err := guesttool.New(cfg)
		if err != nil {
			log.Fatalf("guesttool: %v", err)
		}
		defer a.Close()
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		if err := a.Start(ctx); err != nil {
			log.Fatalf("guesttool: %v", err)
		}
	case "info":
		a, err := guesttool.New(cfg)
		if err != nil {
			log.Fatalf("guesttool: %v", err)
		}
		defer a.Close()
		res, _ := a.Dispatch("method.baseInfo", nil)
		printJSON(res)
	case "restore":
		a, err := guesttool.New(cfg)
		if err != nil {
			log.Fatalf("guesttool: %v", err)
		}
		defer a.Close()
		res, err := a.RunRestore()
		if err != nil {
			log.Fatalf("guesttool: %v", err)
		}
		printJSON(res)
	case "reset":
		a, err := guesttool.New(cfg)
		if err != nil {
			log.Fatalf("guesttool: %v", err)
		}
		defer a.Close()
		if err := a.RunReset(); err != nil {
			log.Fatalf("guesttool: %v", err)
		}
		fmt.Println(`{"success":true,"pendingReset":true}`)
	case "switch-image":
		fs := flag.NewFlagSet("switch-image", flag.ExitOnError)
		versionID := fs.String("version-id", "", "image version id")
		alias := fs.String("alias", "", "image alias name")
		fs.Parse(os.Args[2:])
		a, err := guesttool.New(cfg)
		if err != nil {
			log.Fatalf("guesttool: %v", err)
		}
		defer a.Close()
		res, err := a.RunSwitchImage(*versionID, *alias)
		if err != nil {
			log.Fatalf("guesttool: %v", err)
		}
		printJSON(res)
	case "restore-apply":
		a, err := guesttool.New(cfg)
		if err != nil {
			log.Fatalf("guesttool: %v", err)
		}
		defer a.Close()
		res, err := a.RunRestoreApply()
		if err != nil {
			log.Fatalf("guesttool: %v", err)
		}
		printJSON(res)
	case "selftest":
		if len(os.Args) < 3 || os.Args[2] != "multicast" {
			log.Fatal("usage: otci-guesttool selftest multicast [--group 239.10.10.10] [--port 47777]")
		}
		fs := flag.NewFlagSet("selftest", flag.ExitOnError)
		group := fs.String("group", "239.10.10.10", "multicast group")
		port := fs.Int("port", 47777, "udp port")
		_ = fs.Parse(os.Args[3:])
		dir, err := os.MkdirTemp("", "otci-mcast-*")
		if err != nil {
			log.Fatal(err)
		}
		defer os.RemoveAll(dir)
		recv, err := transfer.Listen(*group, *port, dir)
		if err != nil {
			log.Fatalf("listen: %v", err)
		}
		defer recv.Close()
		src := dir + "/payload.bin"
		payload := make([]byte, 256<<10)
		for i := range payload {
			payload[i] = byte(i * 31)
		}
		if err := os.WriteFile(src, payload, 0o644); err != nil {
			log.Fatal(err)
		}
		sender, err := transfer.NewSender(*group, *port, nil)
		if err != nil {
			log.Fatalf("sender: %v", err)
		}
		defer sender.Close()
		go func() {
			if err := sender.SendFile(context.Background(), src, "selftest.bin"); err != nil {
				log.Printf("send: %v", err)
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		got, err := recv.Wait(ctx)
		if err != nil {
			log.Fatalf("receive: %v", err)
		}
		body, err := os.ReadFile(got.Path)
		if err != nil || string(body) != string(payload) {
			log.Fatalf("payload mismatch")
		}
		printJSON(map[string]any{"ok": true, "group": *group, "port": *port, "bytes": len(body), "sha256": got.SHA256})
	case "mode":
		sub := ""
		if len(os.Args) > 2 {
			sub = os.Args[2]
		}
		switch sub {
		case "", "show":
			printJSON(map[string]any{"mode": cfg.Mode, "consoleUrl": cfg.ConsoleURL, "signal": cfg.SignalAddr})
		case "linked", "standalone", "server", "single", "联动", "单机":
			if err := guesttool.WriteMode(sub); err != nil {
				log.Fatalf("guesttool: %v", err)
			}
			printJSON(map[string]any{"success": true, "mode": cfg.Mode, "persisted": sub})
		default:
			log.Fatal("usage: otci-guesttool mode [show|linked|standalone]")
		}
	case "slot":
		sub := ""
		if len(os.Args) > 2 {
			sub = os.Args[2]
		}
		switch sub {
		case "", "show":
			printJSON(guesttool.SlotInfo())
		case "os1", "os2", "1", "2":
			if err := guesttool.SetActiveSlot(sub); err != nil {
				log.Fatalf("guesttool: %v", err)
			}
			printJSON(guesttool.SlotInfo())
		default:
			log.Fatal("usage: otci-guesttool slot [show|os1|os2]")
		}
	case "diskvar":
		dev := os.Getenv("OTCI_GT_DISKVAR_DEV")
		if len(os.Args) < 3 || dev == "" {
			log.Fatal("usage: OTCI_GT_DISKVAR_DEV=/dev/sda otci-guesttool diskvar [list|get <name>|set <name> <value>]")
		}
		switch os.Args[2] {
		case "list":
			printJSON(guesttool.DiskVars(dev))
		case "get":
			printJSON(map[string]any{"name": os.Args[3], "value": guesttool.DiskVars(dev)[os.Args[3]]})
		case "set":
			if len(os.Args) < 5 {
				log.Fatal("usage: otci-guesttool diskvar set <name> <value>")
			}
			if err := guesttool.SetDiskVar(dev, os.Args[3], os.Args[4]); err != nil {
				log.Fatalf("guesttool: %v", err)
			}
			printJSON(map[string]any{"success": true})
		default:
			log.Fatal("usage: otci-guesttool diskvar [list|get <name>|set <name> <value>]")
		}
	case "efivar":
		a, err := guesttool.New(cfg)
		if err != nil {
			log.Fatalf("guesttool: %v", err)
		}
		defer a.Close()
		sub := ""
		if len(os.Args) > 2 {
			sub = os.Args[2]
		}
		switch sub {
		case "list":
			printJSON(a.EFIVars())
		case "get":
			val, ok := a.EFIVar(os.Args[3])
			printJSON(map[string]any{"name": os.Args[3], "value": val, "found": ok})
		case "set":
			if len(os.Args) < 5 {
				log.Fatal("usage: otci-guesttool efivar set <name> <value>")
			}
			if err := a.SetEFIVar(os.Args[3], os.Args[4]); err != nil {
				log.Fatalf("guesttool: %v", err)
			}
			printJSON(map[string]any{"success": true, "name": os.Args[3], "value": os.Args[4]})
		default:
			log.Fatal("usage: otci-guesttool efivar [list|get <name>|set <name> <value>]")
		}
	case "bootmode":
		fs := flag.NewFlagSet("bootmode", flag.ExitOnError)
		be := fs.String("bootenv", "1", "bootenv")
		status := fs.String("guest-status", "0", "BootGuestOSStatus")
		guest := fs.String("boot-guestos", "2", "BootGuestOS")
		force := fs.String("force-once", "2", "BootHostForceOnce")
		ctrl := fs.String("ctrl-f5", "2", "CtrlF5Status")
		pending := fs.Bool("pending-reset", false, "pending reset flag")
		fs.Parse(os.Args[2:])
		printJSON(guesttool.DecideBootMode(guesttool.BootFlags{Bootenv: *be, BootGuestOSStatus: *status, BootGuestOS: *guest, BootHostForceOnce: *force, CtrlF5Status: *ctrl, PendingReset: *pending}))
	default:
		fmt.Fprintf(os.Stderr, "usage: otci-guesttool [serve|info|restore|reset|switch-image|bootmode|mode|slot|diskvar|efivar|selftest|version]\n")
		os.Exit(2)
	}
}
