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

	"github.com/misakano7545/OpenTCI/internal/guesttool"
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
		fmt.Fprintf(os.Stderr, "usage: otci-guesttool [serve|info|restore|reset|switch-image|bootmode|version]\n")
		os.Exit(2)
	}
}
