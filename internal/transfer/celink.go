// Package transfer implements real data transfer engines: UDP multicast
// broadcast (celink-style) and HTTP chunked peer distribution.
package transfer

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

var celMagic = []byte{'O', 'T', 'C', 'I'}

const (
	celTypeHeader = 1
	celTypeData   = 2
	celTypeEnd    = 3
)

// Sender broadcasts one file over UDP to multicast group and/or unicast targets.
type Sender struct {
	Group     string
	Port      int
	Targets   []string
	Repeats   int
	ChunkSize int

	conn   *net.UDPConn
	sent   int64
	total  int64
	done   atomic.Bool
	mu     sync.Mutex
	cancel context.CancelFunc
}

// NewSender prepares a sender. Either Group or Targets must be set.
func NewSender(group string, port int, targets []string) (*Sender, error) {
	if group == "" && len(targets) == 0 {
		return nil, errors.New("必须指定组播组或单播目标")
	}
	if group != "" {
		if ip := net.ParseIP(group).To4(); ip == nil || !ip.IsMulticast() {
			return nil, fmt.Errorf("组播地址无效: %s", group)
		}
	}
	if port <= 0 {
		port = 47777
	}
	s := &Sender{Group: group, Port: port, Targets: targets, Repeats: 1, ChunkSize: 1200}
	host := net.IPv4zero
	allLoopback := true
	for _, tgt := range targets {
		if h, _, err := net.SplitHostPort(tgt); err != nil || h != "127.0.0.1" {
			allLoopback = false
			break
		}
	}
	if len(targets) > 0 && allLoopback {
		host = net.IPv4(127, 0, 0, 1) // loopback-only send: no Windows firewall prompt
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: host})
	if err != nil {
		return nil, err
	}
	s.conn = conn
	return s, nil
}

// Stats returns bytes sent, total size and whether the send finished.
func (s *Sender) Stats() (sent, total int64, done bool) {
	return atomic.LoadInt64(&s.sent), atomic.LoadInt64(&s.total), s.done.Load()
}

// SendFile transmits path. It blocks until done or ctx is cancelled.
func (s *Sender) SendFile(ctx context.Context, path, name string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if name == "" {
		name = filepath.Base(path)
	}
	targets, err := s.resolveTargets()
	if err != nil {
		return err
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return err
	}
	digest := sum.Sum(nil)
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	chunkSize := s.ChunkSize
	if chunkSize <= 0 {
		chunkSize = 1200
	}
	total := info.Size()
	chunks := int((total + int64(chunkSize) - 1) / int64(chunkSize))
	session := uint64(time.Now().UnixNano())
	atomic.StoreInt64(&s.total, total)

	header := make([]byte, 0, 4+1+8+8+4+4+32+2+len(name))
	header = append(header, celMagic...)
	header = append(header, celTypeHeader)
	header = binary.BigEndian.AppendUint64(header, session)
	header = binary.BigEndian.AppendUint64(header, uint64(total))
	header = binary.BigEndian.AppendUint32(header, uint32(chunks))
	header = binary.BigEndian.AppendUint32(header, uint32(chunkSize))
	header = append(header, digest...)
	header = binary.BigEndian.AppendUint16(header, uint16(len(name)))
	header = append(header, name...)
	for i := 0; i < max(s.Repeats, 1); i++ {
		if err := s.emit(targets, header); err != nil {
			return err
		}
	}

	buf := make([]byte, chunkSize)
	for i := 0; i < chunks; i++ {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n, err := io.ReadFull(f, buf)
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			return err
		}
		data := buf[:n]
		pkt := make([]byte, 0, 4+1+8+4+len(data))
		pkt = append(pkt, celMagic...)
		pkt = append(pkt, celTypeData)
		pkt = binary.BigEndian.AppendUint64(pkt, session)
		pkt = binary.BigEndian.AppendUint32(pkt, uint32(i))
		pkt = append(pkt, data...)
		for r := 0; r < max(s.Repeats, 1); r++ {
			if err := s.emit(targets, pkt); err != nil {
				return err
			}
		}
		atomic.AddInt64(&s.sent, int64(n))
	}
	end := make([]byte, 0, 13)
	end = append(end, celMagic...)
	end = append(end, celTypeEnd)
	end = binary.BigEndian.AppendUint64(end, session)
	for i := 0; i < max(s.Repeats, 1); i++ {
		if err := s.emit(targets, end); err != nil {
			return err
		}
	}
	s.done.Store(true)
	return nil
}

// Close releases the socket.
func (s *Sender) Close() error {
	s.mu.Lock()
	cancel := s.cancel
	s.cancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return s.conn.Close()
}

func (s *Sender) resolveTargets() ([]*net.UDPAddr, error) {
	var out []*net.UDPAddr
	if s.Group != "" {
		ip := net.ParseIP(s.Group).To4()
		if ip == nil || !ip.IsMulticast() {
			return nil, fmt.Errorf("组播地址无效: %s", s.Group)
		}
		out = append(out, &net.UDPAddr{IP: ip, Port: s.Port})
	}
	for _, t := range s.Targets {
		addr, err := net.ResolveUDPAddr("udp4", t)
		if err != nil {
			return nil, err
		}
		out = append(out, addr)
	}
	return out, nil
}

func (s *Sender) emit(targets []*net.UDPAddr, pkt []byte) error {
	for _, addr := range targets {
		if _, err := s.conn.WriteToUDP(pkt, addr); err != nil {
			return err
		}
	}
	return nil
}

// ReceivedFile is the outcome of a broadcast reception.
type ReceivedFile struct {
	Name   string
	Path   string
	Size   int64
	SHA256 string
}

type celSession struct {
	name      string
	size      int64
	chunks    int
	chunkSize int
	digest    []byte
	have      map[int][]byte
	received  int
}

// Receiver listens for broadcast files and writes verified output to dir.
type Receiver struct {
	conn   *net.UDPConn
	dir    string
	out    chan *ReceivedFile
	errCh  chan error
	closed atomic.Bool
}

// Listen binds the receiver. group "" listens on all interfaces for unicast;
// port 0 picks an ephemeral port in that mode.
func Listen(group string, port int, dir string) (*Receiver, error) {
	if group != "" && port <= 0 {
		port = 47777
	}
	var conn *net.UDPConn
	var err error
	if group != "" {
		ip := net.ParseIP(group).To4()
		if ip == nil || !ip.IsMulticast() {
			return nil, fmt.Errorf("组播地址无效: %s", group)
		}
		conn, err = net.ListenMulticastUDP("udp4", nil, &net.UDPAddr{IP: ip, Port: port})
	} else {
		host := net.IPv4zero
		if port <= 0 {
			// test path (port 0, no group): bind loopback so Windows doesn't pop
			// the firewall prompt for wildcard binds
			host = net.IPv4(127, 0, 0, 1)
		}
		conn, err = net.ListenUDP("udp4", &net.UDPAddr{IP: host, Port: port})
	}
	if err != nil {
		return nil, err
	}
	_ = conn.SetReadBuffer(4 << 20)
	r := &Receiver{conn: conn, dir: dir, out: make(chan *ReceivedFile, 4), errCh: make(chan error, 1)}
	go r.serve()
	return r, nil
}

// Addr returns the bound address.
func (r *Receiver) Addr() string { return r.conn.LocalAddr().String() }

// Close stops listening.
func (r *Receiver) Close() error {
	r.closed.Store(true)
	return r.conn.Close()
}

// Wait blocks until one complete file is received and verified.
func (r *Receiver) Wait(ctx context.Context) (*ReceivedFile, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case err := <-r.errCh:
		return nil, err
	case f := <-r.out:
		return f, nil
	}
}

func (r *Receiver) serve() {
	buf := make([]byte, 65535)
	sessions := map[uint64]*celSession{}
	for {
		n, _, err := r.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if n < 5 || string(buf[:4]) != string(celMagic) {
			continue
		}
		switch buf[4] {
		case celTypeHeader:
			if n < 4+1+8+8+4+4+32+2 {
				continue
			}
			off := 5
			session := binary.BigEndian.Uint64(buf[off:])
			off += 8
			size := int64(binary.BigEndian.Uint64(buf[off:]))
			off += 8
			chunks := int(binary.BigEndian.Uint32(buf[off:]))
			off += 4
			chunkSize := int(binary.BigEndian.Uint32(buf[off:]))
			off += 4
			digest := append([]byte(nil), buf[off:off+32]...)
			off += 32
			nameLen := int(binary.BigEndian.Uint16(buf[off:]))
			off += 2
			if nameLen <= 0 || off+nameLen > n {
				continue
			}
			name := filepath.Base(string(buf[off : off+nameLen]))
			sessions[session] = &celSession{name: name, size: size, chunks: chunks, chunkSize: chunkSize, digest: digest, have: map[int][]byte{}}
		case celTypeData:
			if n < 4+1+8+4 {
				continue
			}
			off := 5
			session := binary.BigEndian.Uint64(buf[off:])
			off += 8
			idx := int(binary.BigEndian.Uint32(buf[off:]))
			off += 4
			s := sessions[session]
			if s == nil || s.have[idx] != nil {
				continue
			}
			if idx < 0 || idx >= s.chunks {
				continue
			}
			s.have[idx] = append([]byte(nil), buf[off:n]...)
			s.received++
			if s.received == s.chunks {
				if err := r.assemble(s); err != nil {
					select {
					case r.errCh <- err:
					default:
					}
				}
				delete(sessions, session)
			}
		case celTypeEnd:
			// The receiver assembles as soon as all chunks arrive; END is informational.
		}
	}
}

func (r *Receiver) assemble(s *celSession) error {
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(r.dir, ".cel-*")
	if err != nil {
		return err
	}
	h := sha256.New()
	var written int64
	for i := 0; i < s.chunks; i++ {
		data := s.have[i]
		if data == nil {
			tmp.Close()
			os.Remove(tmp.Name())
			return fmt.Errorf("missing chunk %d", i)
		}
		_, _ = h.Write(data)
		if _, err := tmp.Write(data); err != nil {
			tmp.Close()
			os.Remove(tmp.Name())
			return err
		}
		written += int64(len(data))
	}
	tmp.Close()
	if written != s.size {
		os.Remove(tmp.Name())
		return fmt.Errorf("size mismatch: got %d want %d", written, s.size)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if sum != hex.EncodeToString(s.digest) {
		os.Remove(tmp.Name())
		return fmt.Errorf("sha256 mismatch: got %s want %s", sum, hex.EncodeToString(s.digest))
	}
	final := filepath.Join(r.dir, filepath.Base(s.name))
	if err := os.Rename(tmp.Name(), final); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	select {
	case r.out <- &ReceivedFile{Name: s.name, Path: final, Size: written, SHA256: sum}:
	default:
	}
	return nil
}
