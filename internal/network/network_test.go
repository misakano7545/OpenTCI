package network

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidate(t *testing.T) {
	good := Config{Method: "static", NIC: "eth0", Address: "192.168.10.20", Prefix: 24, Gateway: "192.168.10.1", DNS: []string{"223.5.5.5, 1.1.1.1;8.8.8.8"}}
	if err := good.Validate(); err != nil {
		t.Fatalf("good config rejected: %v", err)
	}
	if len(good.DNS) != 3 {
		t.Fatalf("dns not split/deduped: %v", good.DNS)
	}
	bad := []Config{
		{Method: "static", NIC: "eth0", Address: "not-an-ip", Prefix: 24},
		{Method: "static", NIC: "eth0", Address: "127.0.0.1", Prefix: 24},
		{Method: "static", NIC: "eth0", Address: "192.168.1.2", Prefix: 33},
		{Method: "static", NIC: "eth0", Address: "192.168.1.2", Prefix: 24, Gateway: "10.0.0.1"},
		{Method: "static", NIC: "eth0", Address: "192.168.1.2", Prefix: 24, Gateway: "192.168.1.2"},
		{Method: "static", NIC: "eth0", Address: "192.168.1.2", Prefix: 24, DNS: []string{"bad-dns"}},
		{Method: "bogus", NIC: "eth0"},
		{Method: "static", NIC: "", Address: "192.168.1.2", Prefix: 24},
	}
	for i, cfg := range bad {
		if err := cfg.Validate(); err == nil {
			t.Errorf("bad config %d accepted: %+v", i, cfg)
		}
	}
	if got := ParsePrefix("255.255.255.0"); got != 24 {
		t.Errorf("ParsePrefix netmask = %d", got)
	}
	if got := ParsePrefix("16"); got != 16 {
		t.Errorf("ParsePrefix numeric = %d", got)
	}
	if got := ParsePrefix("bogus"); got != -1 {
		t.Errorf("ParsePrefix bad = %d", got)
	}
}

func TestRenderAndDryRunApply(t *testing.T) {
	root := t.TempDir()
	cfg := Config{Method: "static", NIC: "eth0", Address: "192.168.10.20", Prefix: 24, Gateway: "192.168.10.1", DNS: []string{"223.5.5.5", "1.1.1.1"}}
	res, err := Apply(cfg, Options{Root: root, DryRun: true})
	if err != nil || res.Status != "success" {
		t.Fatalf("apply: %v %v", res, err)
	}
	b, err := os.ReadFile(filepath.Join(root, "etc/network/interfaces"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, want := range []string{"auto eth0", "iface eth0 inet static", "address 192.168.10.20/24", "gateway 192.168.10.1", "dns-nameservers 223.5.5.5 1.1.1.1"} {
		if !strings.Contains(text, want) {
			t.Errorf("interfaces missing %q:\n%s", want, text)
		}
	}
	resolv, _ := os.ReadFile(filepath.Join(root, "etc/resolv.conf"))
	if !strings.Contains(string(resolv), "nameserver 223.5.5.5") {
		t.Errorf("resolv.conf: %s", string(resolv))
	}
	marker, _ := os.ReadFile(filepath.Join(root, "etc/otci/.network-configured"))
	if !strings.Contains(string(marker), "eth0 192.168.10.20/24") {
		t.Errorf("marker: %s", string(marker))
	}
	if _, err := os.Stat(res.Backup); err != nil {
		t.Errorf("backup dir missing: %v", err)
	}
	// Invalid config fails without writing marker.
	bad := Config{Method: "static", NIC: "eth0", Address: "192.168.10.20", Prefix: 24, Gateway: "10.0.0.1"}
	if _, err := Apply(bad, Options{Root: t.TempDir(), DryRun: true}); err == nil {
		t.Fatal("expected validation error")
	}
}
