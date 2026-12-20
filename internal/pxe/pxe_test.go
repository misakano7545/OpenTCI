package pxe

import (
	"bytes"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func buildClientPacket(msgType byte, xid uint32, mac net.HardwareAddr, options map[byte][]byte) []byte {
	b := make([]byte, 240)
	b[0] = 1
	b[1] = 1
	b[2] = 6
	binary.BigEndian.PutUint32(b[4:8], xid)
	copy(b[28:34], mac)
	copy(b[236:240], dhcpMagic)
	b = append(b, 53, 1, msgType)
	for code, val := range options {
		b = append(b, code, byte(len(val)))
		b = append(b, val...)
	}
	b = append(b, 255)
	return b
}

func TestDHCPDiscoverRequestRelease(t *testing.T) {
	srv, err := StartDHCP(DHCPConfig{
		Listen:     "127.0.0.1:0",
		IPStart:    net.ParseIP("192.168.50.10"),
		IPEnd:      net.ParseIP("192.168.50.12"),
		Gateway:    net.ParseIP("192.168.50.1"),
		DNS:        []net.IP{net.ParseIP("223.5.5.5")},
		ServerIP:   net.ParseIP("192.168.50.2"),
		NextServer: net.ParseIP("192.168.50.2"),
		BootFile:   "grubx64.efi",
	})
	if err != nil {
		t.Fatalf("StartDHCP: %v", err)
	}
	defer srv.Close()
	client, err := net.Dial("udp4", srv.Addr())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	mac, _ := net.ParseMAC("AA:BB:CC:DD:EE:01")

	send := func(pkt []byte) *dhcpPacket {
		t.Helper()
		if _, err := client.Write(pkt); err != nil {
			t.Fatal(err)
		}
		_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
		buf := make([]byte, 1500)
		n, err := client.Read(buf)
		if err != nil {
			t.Fatalf("read reply: %v", err)
		}
		p, err := parseDHCPReply(buf[:n])
		if err != nil {
			t.Fatalf("parse reply: %v", err)
		}
		return p
	}

	offer := send(buildClientPacket(1, 0x11223344, mac, map[byte][]byte{60: []byte("PXEClient")}))
	if offer.MsgType != 2 {
		t.Fatalf("expected OFFER, got %d", offer.MsgType)
	}
	if got := net.IP(offer.YIAddr[:]).String(); got != "192.168.50.10" {
		t.Fatalf("offer IP = %s", got)
	}
	if string(offer.Options[6]) != string(net.ParseIP("223.5.5.5").To4()) {
		t.Fatalf("offer DNS option = %v", offer.Options[6])
	}
	if string(offer.Options[67]) != "grubx64.efi" {
		t.Fatalf("bootfile option = %q", offer.Options[67])
	}
	if net.IP(offer.Options[54]).String() != "192.168.50.2" {
		t.Fatalf("server id = %v", offer.Options[54])
	}

	reqIP := net.ParseIP("192.168.50.10").To4()
	ack := send(buildClientPacket(3, 0x11223344, mac, map[byte][]byte{50: reqIP}))
	if ack.MsgType != 5 || net.IP(ack.YIAddr[:]).String() != "192.168.50.10" {
		t.Fatalf("expected ACK .10, got type=%d ip=%v", ack.MsgType, net.IP(ack.YIAddr[:]))
	}
	if leases := srv.Leases(); len(leases) != 1 || leases[0].IP != "192.168.50.10" {
		t.Fatalf("leases = %+v", leases)
	}

	// A second client gets the next address.
	if _, err := client.Write(buildClientPacket(1, 0x55667788, net.HardwareAddr{0xAA, 0xBB, 0xCC, 0xDD, 0xEE, 0x02}, nil)); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 1500)
	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := client.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	second, _ := parseDHCPReply(buf[:n])
	if got := net.IP(second.YIAddr[:]).String(); got != "192.168.50.11" {
		t.Fatalf("second offer = %s", got)
	}

	// Requesting an out-of-pool address yields NAK.
	nak := send(buildClientPacket(3, 0x99, mac, map[byte][]byte{50: net.ParseIP("10.0.0.5").To4()}))
	if nak.MsgType != 6 {
		t.Fatalf("expected NAK, got %d", nak.MsgType)
	}

	// Release frees the lease.
	if _, err := client.Write(buildClientPacket(7, 0x11223344, mac, nil)); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	for _, l := range srv.Leases() {
		if l.MAC == "AA:BB:CC:DD:EE:01" {
			t.Fatalf("lease not released: %+v", l)
		}
	}

	// Non-PXE DISCOVER without bootfile should still work.
	plain, err := StartDHCP(DHCPConfig{Listen: "127.0.0.1:0", IPStart: net.ParseIP("10.1.0.10"), IPEnd: net.ParseIP("10.1.0.11"), Gateway: net.ParseIP("10.1.0.1"), ServerIP: net.ParseIP("10.1.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if len(plain.Leases()) != 0 {
		t.Fatal("expected empty lease table")
	}
}

func parseDHCPReply(b []byte) (*dhcpPacket, error) {
	if len(b) < 240 {
		return nil, os.ErrInvalid
	}
	p := &dhcpPacket{Options: map[byte][]byte{}}
	p.XID = binary.BigEndian.Uint32(b[4:8])
	copy(p.YIAddr[:], b[16:20])
	p.HLen = b[2]
	i := 240
	for i < len(b) {
		code := b[i]
		i++
		if code == 0 {
			continue
		}
		if code == 255 || i >= len(b) {
			break
		}
		l := int(b[i])
		i++
		if i+l > len(b) {
			break
		}
		p.Options[code] = append([]byte(nil), b[i:i+l]...)
		i += l
	}
	if v := p.Options[53]; len(v) > 0 {
		p.MsgType = v[0]
	}
	return p, nil
}

func TestTFTPRead(t *testing.T) {
	root := t.TempDir()
	payload := bytes.Repeat([]byte("OpenTCI-tftp-data-"), 80)
	if err := os.WriteFile(filepath.Join(root, "grubx64.efi"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "pxelinux.cfg"), []byte("menu"), 0o644); err != nil {
		t.Fatal(err)
	}
	srv, err := StartTFTP("127.0.0.1:0", root)
	if err != nil {
		t.Fatalf("StartTFTP: %v", err)
	}
	defer srv.Close()

	srvAddr, _ := net.ResolveUDPAddr("udp4", srv.Addr())
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// RRQ with options.
	rrq := []byte{0, 1}
	rrq = append(rrq, "grubx64.efi"...)
	rrq = append(rrq, 0)
	rrq = append(rrq, "octet"...)
	rrq = append(rrq, 0)
	rrq = append(rrq, "blksize"...)
	rrq = append(rrq, 0)
	rrq = append(rrq, "512"...)
	rrq = append(rrq, 0)
	rrq = append(rrq, "tsize"...)
	rrq = append(rrq, 0)
	rrq = append(rrq, "0"...)
	rrq = append(rrq, 0)
	if _, err := conn.WriteToUDP(rrq, srvAddr); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 2048)
	read := func() (int, *net.UDPAddr) {
		t.Helper()
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			t.Fatalf("read packet: %v", err)
		}
		return n, from
	}
	n, peer := read()
	if binary.BigEndian.Uint16(buf[:2]) != 6 {
		t.Fatalf("expected OACK, got opcode %d", binary.BigEndian.Uint16(buf[:2]))
	}
	if !bytes.Contains(buf[:n], []byte("tsize")) || !bytes.Contains(buf[:n], []byte("blksize")) {
		t.Fatalf("OACK missing options: %q", string(buf[2:n]))
	}
	_, _ = conn.WriteToUDP([]byte{0, 4, 0, 0}, peer)
	var got []byte
	for {
		n, peer = read()
		if binary.BigEndian.Uint16(buf[:2]) != 3 {
			t.Fatalf("expected DATA, got opcode %d", binary.BigEndian.Uint16(buf[:2]))
		}
		block := binary.BigEndian.Uint16(buf[2:4])
		data := buf[4:n]
		got = append(got, data...)
		reply := []byte{0, 4, byte(block >> 8), byte(block)}
		_, _ = conn.WriteToUDP(reply, peer)
		if len(data) < 512 {
			break
		}
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch: got %d bytes want %d", len(got), len(payload))
	}

	// Traversal is rejected with an error packet.
	bad := append([]byte{0, 1}, "../../etc/passwd\x00octet\x00"...)
	_, _ = conn.WriteToUDP(bad, srvAddr)
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n2, _, err := conn.ReadFromUDP(buf)
	if err != nil {
		t.Fatalf("read error reply: %v", err)
	}
	if binary.BigEndian.Uint16(buf[:2]) != 5 || binary.BigEndian.Uint16(buf[2:4]) != 2 {
		t.Fatalf("expected access violation error, got opcode=%d code=%d len=%d", binary.BigEndian.Uint16(buf[:2]), binary.BigEndian.Uint16(buf[2:4]), n2)
	}
}
