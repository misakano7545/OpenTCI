package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"os"
	"strings"

	"github.com/misakano7545/OpenTCI/internal/common"
	"github.com/misakano7545/OpenTCI/internal/network"
)

func out(v any) {
	b, _ := json.Marshal(v)
	fmt.Println(string(b))
}

func main() {
	cmd := "apply"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	method := fs.String("method", "dhcp", "dhcp|static")
	nic := fs.String("nic", "", "network interface name")
	address := fs.String("address", "", "IPv4 address")
	prefix := fs.String("prefix", "24", "prefix length or dotted netmask")
	gateway := fs.String("gateway", "", "IPv4 gateway")
	dns := fs.String("dns", "", "comma separated DNS servers")
	dry := fs.Bool("dry-run", os.Getenv("OTCI_NET_DRY_RUN") == "1", "validate only")
	dry2 := fs.Bool("validate", false, "validate only")
	_ = fs.Parse(os.Args[min(2, len(os.Args)):])
	root := os.Getenv("OTCI_NET_ROOT")
	switch cmd {
	case "status":
		out(network.Status(root))
		return
	case "detect":
		ifaces, _ := net.Interfaces()
		var items []map[string]any
		for _, i := range ifaces {
			if i.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, _ := i.Addrs()
			var ips []string
			for _, a := range addrs {
				ips = append(ips, a.String())
			}
			items = append(items, map[string]any{"name": i.Name, "mac": i.HardwareAddr.String(), "up": i.Flags&net.FlagUp != 0, "addresses": ips})
		}
		out(map[string]any{"interfaces": items, "total": len(items)})
		return
	case "render":
		p := network.ParsePrefix(*prefix)
		cfg := network.Config{Method: *method, NIC: *nic, Address: *address, Prefix: p, Gateway: *gateway, DNS: []string{*dns}}
		if err := cfg.Validate(); err != nil {
			out(map[string]any{"type": "result", "status": "failed", "message": err.Error()})
			os.Exit(1)
		}
		out(map[string]any{"interfaces": cfg.RenderInterfaces(), "resolv": cfg.RenderResolvConf()})
		return
	case "apply":
		p := network.ParsePrefix(*prefix)
		cfg := network.Config{Method: *method, NIC: *nic, Address: *address, Prefix: p, Gateway: *gateway, DNS: []string{*dns}}
		out(map[string]any{"type": "progress", "stage": "validate", "message": "校验网络配置"})
		if err := cfg.Validate(); err != nil {
			out(map[string]any{"type": "result", "status": "failed", "message": err.Error()})
			os.Exit(1)
		}
		opt := network.Options{Root: root, DryRun: *dry || *dry2}
		res, err := network.Apply(cfg, opt)
		if err != nil {
			out(map[string]any{"type": "result", "status": "failed", "message": err.Error(), "result": res})
			os.Exit(1)
		}
		res.Message = "网络配置已应用"
		out(map[string]any{"type": "result", "status": res.Status, "result": res})
	default:
		fmt.Fprintf(os.Stderr, "usage: otci-network [apply|validate|render|status|detect]\n")
		os.Exit(2)
	}
}

var _ = common.Version
var _ = strings.TrimSpace
