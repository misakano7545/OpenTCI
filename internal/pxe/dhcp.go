// Package pxe implements the DHCPv4 and TFTP servers used by the PXE boot flow.
package pxe

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

// DHCPConfig describes the address pool and PXE options.
type DHCPConfig struct {
	Listen       string
	IPStart      net.IP
	IPEnd        net.IP
	SubnetMask   net.IP
	Gateway      net.IP
	DNS          []net.IP
	LeaseSeconds int
	ServerIP     net.IP
	NextServer   net.IP
	BootFile     string
	TFTPServer   string
	Domain       string
}

// Lease is an assigned address.
type Lease struct {
	MAC     string    `json:"mac"`
	IP      string    `json:"ip"`
	Expires time.Time `json:"expires"`
}

// DHCPServer serves DHCPv4 with a fixed pool.
type DHCPServer struct {
	cfg     DHCPConfig
	conn    *net.UDPConn
	bcast   bool
	mu      sync.Mutex
	leases  map[string]Lease
	exclude map[string]bool
	closed  bool
}

var dhcpMagic = []byte{99, 130, 83, 99}

// StartDHCP binds the UDP socket and starts serving in the background.
func StartDHCP(cfg DHCPConfig) (*DHCPServer, error) {
	if cfg.Listen == "" {
		cfg.Listen = "0.0.0.0:67"
	}
	if cfg.LeaseSeconds <= 0 {
		cfg.LeaseSeconds = 86400
	}
	if cfg.SubnetMask == nil {
		cfg.SubnetMask = net.IPv4(255, 255, 255, 0).To4()
	}
	if cfg.IPStart == nil || cfg.IPEnd == nil {
		return nil, errors.New("DHCP IP 范围必填")
	}
	start, end := ipv4ToUint(cfg.IPStart), ipv4ToUint(cfg.IPEnd)
	if start == 0 || end < start {
		return nil, errors.New("DHCP IP 范围无效")
	}
	if end-start > 65535 {
		return nil, errors.New("DHCP IP 范围过大")
	}
	if cfg.ServerIP == nil {
		cfg.ServerIP = cfg.Gateway
	}
	if cfg.NextServer == nil {
		cfg.NextServer = cfg.ServerIP
	}
	addr, err := net.ResolveUDPAddr("udp4", cfg.Listen)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return nil, err
	}
	_ = enablePktInfo(conn) // replies go back out the interface that asked (multi-NIC hosts)
	s := &DHCPServer{
		cfg: cfg, conn: conn, leases: map[string]Lease{},
		exclude: map[string]bool{}, bcast: enableBroadcast(conn) == nil,
	}
	if cfg.NextServer != nil {
		s.exclude[cfg.NextServer.String()] = true
	}
	if cfg.Gateway != nil {
		s.exclude[cfg.Gateway.String()] = true
	}
	go s.serve()
	return s, nil
}

// Addr returns the bound UDP address.
func (s *DHCPServer) Addr() string { return s.conn.LocalAddr().String() }

// Close stops the server.
func (s *DHCPServer) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	return s.conn.Close()
}

// Leases returns active leases sorted by MAC.
func (s *DHCPServer) Leases() []Lease {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	var out []Lease
	for mac, l := range s.leases {
		if l.Expires.After(now) {
			out = append(out, l)
		} else {
			delete(s.leases, mac)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MAC < out[j].MAC })
	return out
}

func (s *DHCPServer) serve() {
	buf := make([]byte, 1500)
	for {
		n, from, ifidx, err := readPacket(s.conn, buf)
		if err != nil {
			return
		}
		pkt, err := parseDHCP(buf[:n])
		if err != nil {
			continue
		}
		reply, broadcast := s.handle(pkt)
		if reply == nil {
			continue
		}
		s.reply(reply, from, pkt, broadcast, ifidx)
	}
}

func (s *DHCPServer) reply(b []byte, from *net.UDPAddr, req *dhcpPacket, broadcast bool, ifidx int) {
	// Test and relay clients arrive from a specific port: answer them directly.
	if from != nil && from.Port != 68 && !from.IP.IsUnspecified() {
		_ = writePacket(s.conn, b, from, 0)
		return
	}
	if req.GIAddr != [4]byte{} {
		_ = writePacket(s.conn, b, &net.UDPAddr{IP: net.IP(req.GIAddr[:]), Port: 67}, ifidx)
		return
	}
	if broadcast || req.CIAddr == [4]byte{} {
		if s.bcast {
			_ = writePacket(s.conn, b, &net.UDPAddr{IP: net.IPv4bcast, Port: 68}, ifidx)
			return
		}
		yi := net.IP(req.YIAddr[:])
		if yi.IsUnspecified() {
			return
		}
		_ = writePacket(s.conn, b, &net.UDPAddr{IP: yi, Port: 68}, ifidx)
		return
	}
	_ = writePacket(s.conn, b, &net.UDPAddr{IP: net.IP(req.CIAddr[:]), Port: 68}, ifidx)
}

type dhcpPacket struct {
	XID     uint32
	CIAddr  [4]byte
	YIAddr  [4]byte
	GIAddr  [4]byte
	CHAddr  [16]byte
	HLen    byte
	Flags   uint16
	MsgType byte
	Options map[byte][]byte
}

func parseDHCP(b []byte) (*dhcpPacket, error) {
	if len(b) < 240 || b[0] != 1 || b[1] != 1 || b[2] != 6 {
		return nil, errors.New("not a DHCP BOOTREQUEST")
	}
	p := &dhcpPacket{Options: map[byte][]byte{}}
	p.HLen = b[2]
	p.XID = binary.BigEndian.Uint32(b[4:8])
	p.Flags = binary.BigEndian.Uint16(b[10:12])
	copy(p.CIAddr[:], b[12:16])
	copy(p.GIAddr[:], b[24:28])
	copy(p.CHAddr[:], b[28:44])
	if len(b) < 244 || string(b[236:240]) != string(dhcpMagic) {
		return nil, errors.New("missing DHCP magic cookie")
	}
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
		val := append([]byte(nil), b[i:i+l]...)
		i += l
		p.Options[code] = val
	}
	if v, ok := p.Options[53]; ok && len(v) > 0 {
		p.MsgType = v[0]
	}
	return p, nil
}

func (s *DHCPServer) macOf(p *dhcpPacket) string {
	n := int(p.HLen)
	if n <= 0 || n > 16 {
		n = 6
	}
	return strings.ToUpper(net.HardwareAddr(p.CHAddr[:n]).String())
}

func (s *DHCPServer) pickIP(mac string) (net.IP, bool) {
	now := time.Now()
	// Reuse an existing lease for this MAC.
	if l, ok := s.leases[mac]; ok && l.Expires.After(now) {
		return net.ParseIP(l.IP).To4(), true
	}
	// Drop expired leases.
	used := map[string]bool{}
	for m, l := range s.leases {
		if l.Expires.After(now) {
			used[l.IP] = true
		} else {
			delete(s.leases, m)
		}
	}
	start, end := ipv4ToUint(s.cfg.IPStart), ipv4ToUint(s.cfg.IPEnd)
	for v := start; v <= end; v++ {
		ip := uintToIPv4(v)
		if used[ip.String()] || s.exclude[ip.String()] {
			continue
		}
		return ip, true
	}
	return nil, false
}

func (s *DHCPServer) handle(p *dhcpPacket) ([]byte, bool) {
	mac := s.macOf(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch p.MsgType {
	case 1: // DISCOVER
		ip, ok := s.pickIP(mac)
		if !ok {
			return nil, false
		}
		s.leases[mac] = Lease{MAC: mac, IP: ip.String(), Expires: time.Now().Add(60 * time.Second)}
		return s.buildReply(p, 2, ip, p.Flags&0x8000 != 0), true
	case 3: // REQUEST
		reqIP := net.IP(p.Options[50]).To4()
		if reqIP == nil {
			reqIP = net.IP(p.CIAddr[:]).To4()
		}
		if reqIP == nil {
			return s.buildNak(p), true
		}
		if !s.inPool(reqIP) || s.exclude[reqIP.String()] {
			return s.buildNak(p), true
		}
		now := time.Now()
		if s.isLeasedToOther(mac, reqIP.String(), now) {
			return s.buildNak(p), true
		}
		s.leases[mac] = Lease{MAC: mac, IP: reqIP.String(), Expires: now.Add(time.Duration(s.cfg.LeaseSeconds) * time.Second)}
		return s.buildReply(p, 5, reqIP, p.Flags&0x8000 != 0), true
	case 7: // RELEASE
		delete(s.leases, mac)
		return nil, false
	case 8: // INFORM
		return s.buildReply(p, 5, nil, p.Flags&0x8000 != 0), true
	}
	return nil, false
}

func (s *DHCPServer) inPool(ip net.IP) bool {
	v := ipv4ToUint(ip)
	return v >= ipv4ToUint(s.cfg.IPStart) && v <= ipv4ToUint(s.cfg.IPEnd)
}

func (s *DHCPServer) isLeasedToOther(mac, ip string, now time.Time) bool {
	for m, l := range s.leases {
		if m == mac {
			continue
		}
		if l.Expires.After(now) && l.IP == ip {
			return true
		}
	}
	return false
}

func (s *DHCPServer) baseReply(p *dhcpPacket, msgType byte, yi net.IP) []byte {
	b := make([]byte, 240, 320)
	b[0] = 2 // BOOTREPLY
	b[1] = 1
	b[2] = 6
	binary.BigEndian.PutUint32(b[4:8], p.XID)
	if p.Flags&0x8000 != 0 {
		binary.BigEndian.PutUint16(b[10:12], 0x8000)
	}
	copy(b[12:16], p.CIAddr[:])
	if yi != nil {
		copy(b[16:20], yi.To4())
	}
	copy(b[24:28], p.GIAddr[:])
	copy(b[28:44], p.CHAddr[:])
	copy(b[236:240], dhcpMagic)
	opts := map[byte][]byte{
		53: {msgType},
		54: s.cfg.ServerIP.To4(),
		51: uint32Bytes(uint32(s.cfg.LeaseSeconds)),
		58: uint32Bytes(uint32(s.cfg.LeaseSeconds / 2)),
		59: uint32Bytes(uint32(s.cfg.LeaseSeconds / 2 * 7 / 8 / 1)),
	}
	opts[1] = s.cfg.SubnetMask.To4()
	if s.cfg.Gateway != nil {
		opts[3] = s.cfg.Gateway.To4()
	}
	if len(s.cfg.DNS) > 0 {
		var dns []byte
		for _, d := range s.cfg.DNS {
			if d4 := d.To4(); d4 != nil {
				dns = append(dns, d4...)
			}
		}
		opts[6] = dns
	}
	if s.cfg.Domain != "" {
		opts[15] = []byte(s.cfg.Domain)
	}
	if s.cfg.BootFile != "" && (msgType == 2 || msgType == 5) {
		if ns := s.cfg.NextServer.To4(); ns != nil {
			copy(b[20:24], ns)
		}
		copy(b[108:236], []byte(s.cfg.BootFile))
		opts[66] = []byte(commonFirstNonEmpty(s.cfg.TFTPServer, ipString(s.cfg.NextServer)))
		opts[67] = []byte(s.cfg.BootFile)
	}
	for code, val := range opts {
		if len(val) == 0 || len(val) > 255 {
			continue
		}
		b = append(b, code, byte(len(val)))
		b = append(b, val...)
	}
	b = append(b, 255)
	return b
}

func (s *DHCPServer) buildReply(p *dhcpPacket, msgType byte, yi net.IP, broadcast bool) []byte {
	return s.baseReply(p, msgType, yi)
}

func (s *DHCPServer) buildNak(p *dhcpPacket) []byte {
	b := make([]byte, 240, 300)
	b[0] = 2
	b[1] = 1
	b[2] = 6
	binary.BigEndian.PutUint32(b[4:8], p.XID)
	copy(b[28:44], p.CHAddr[:])
	copy(b[236:240], dhcpMagic)
	opts := map[byte][]byte{53: {6}, 54: s.cfg.ServerIP.To4()}
	for code, val := range opts {
		b = append(b, code, byte(len(val)))
		b = append(b, val...)
	}
	b = append(b, 255)
	return b
}

func uint32Bytes(v uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return b
}

func commonFirstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func ipString(ip net.IP) string {
	if ip == nil {
		return ""
	}
	return ip.String()
}

func ipv4ToUint(ip net.IP) uint32 {
	v4 := ip.To4()
	if v4 == nil {
		return 0
	}
	return binary.BigEndian.Uint32(v4)
}

func uintToIPv4(v uint32) net.IP {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return net.IP(b)
}

// ParseDHCPConfig converts a JSON-ish request map into a DHCPConfig.
func ParseDHCPConfig(m map[string]any, defaultIP string) (DHCPConfig, error) {
	cfg := DHCPConfig{LeaseSeconds: 86400}
	if v, ok := m["listen"].(string); ok {
		cfg.Listen = v
	}
	if v, ok := m["gateway"].(string); ok && v != "" {
		cfg.Gateway = net.ParseIP(v).To4()
		if cfg.Gateway == nil {
			return cfg, fmt.Errorf("网关地址无效: %s", v)
		}
	}
	if v, ok := m["subnetMask"].(string); ok && v != "" {
		cfg.SubnetMask = net.ParseIP(v).To4()
		if cfg.SubnetMask == nil {
			return cfg, fmt.Errorf("子网掩码无效: %s", v)
		}
	}
	if v, ok := m["dns"].(string); ok && v != "" {
		for _, s := range strings.Split(v, ",") {
			if ip := net.ParseIP(strings.TrimSpace(s)).To4(); ip != nil {
				cfg.DNS = append(cfg.DNS, ip)
			}
		}
	}
	if v, ok := m["nextServer"].(string); ok && v != "" {
		cfg.NextServer = net.ParseIP(v).To4()
	}
	if v, ok := m["bootFile"].(string); ok {
		cfg.BootFile = v
	}
	if v, ok := m["localIp"].(string); ok && v != "" {
		cfg.ServerIP = net.ParseIP(v).To4()
	}
	if cfg.ServerIP == nil {
		if ip := net.ParseIP(defaultIP).To4(); ip != nil {
			cfg.ServerIP = ip
		}
	}
	switch r := m["ipRange"].(type) {
	case []string:
		if len(r) >= 2 {
			cfg.IPStart, cfg.IPEnd = net.ParseIP(r[0]).To4(), net.ParseIP(r[1]).To4()
		}
	case []any:
		if len(r) >= 2 {
			s, _ := r[0].(string)
			e, _ := r[1].(string)
			cfg.IPStart, cfg.IPEnd = net.ParseIP(s).To4(), net.ParseIP(e).To4()
		}
	}
	return cfg, nil
}
