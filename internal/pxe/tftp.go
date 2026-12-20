package pxe

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// TFTPServer serves RFC 1350 read requests from a directory, with blksize/tsize options.
type TFTPServer struct {
	root   string
	conn   *net.UDPConn
	closed sync.Once
}

// StartTFTP listens on listen (host:port) and serves files below root.
func StartTFTP(listen, root string) (*TFTPServer, error) {
	if listen == "" {
		listen = "0.0.0.0:69"
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	addr, err := net.ResolveUDPAddr("udp4", listen)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return nil, err
	}
	s := &TFTPServer{root: absRoot, conn: conn}
	go s.serve()
	return s, nil
}

// Addr returns the bound UDP address.
func (s *TFTPServer) Addr() string { return s.conn.LocalAddr().String() }

// Close stops the server.
func (s *TFTPServer) Close() error {
	var err error
	s.closed.Do(func() { err = s.conn.Close() })
	return err
}

func (s *TFTPServer) serve() {
	buf := make([]byte, 1500)
	for {
		n, from, err := s.conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		pkt := append([]byte(nil), buf[:n]...)
		go s.handle(pkt, from)
	}
}

func (s *TFTPServer) handle(pkt []byte, from *net.UDPAddr) {
	// A connected UDP socket per transfer keeps the source port consistent.
	conn, err := net.DialUDP("udp4", nil, from)
	if err != nil {
		return
	}
	defer conn.Close()
	if len(pkt) < 4 {
		return
	}
	op := binary.BigEndian.Uint16(pkt[:2])
	if op != 1 {
		if op == 2 {
			sendTFTPError(conn, 2, "write requests are not supported")
			return
		}
		return
	}
	parts := bytes.Split(pkt[2:], []byte{0})
	if len(parts) < 3 {
		sendTFTPError(conn, 4, "malformed request")
		return
	}
	name, mode := string(parts[0]), string(parts[1])
	if !strings.EqualFold(mode, "octet") && !strings.EqualFold(mode, "netascii") {
		sendTFTPError(conn, 4, "unsupported transfer mode")
		return
	}
	opts := parseTFTPOptions(parts[2:])
	full, err := s.resolve(name)
	if err != nil {
		sendTFTPError(conn, 2, "access violation")
		return
	}
	f, err := os.Open(full)
	if err != nil {
		sendTFTPError(conn, 1, "file not found")
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.IsDir() {
		sendTFTPError(conn, 1, "file not found")
		return
	}
	blksize := 512
	if v, ok := opts["blksize"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 8 {
			blksize = min(n, 1468)
		}
	}
	var accepted [][2]string
	if _, ok := opts["blksize"]; ok {
		accepted = append(accepted, [2]string{"blksize", strconv.Itoa(blksize)})
	}
	if _, ok := opts["tsize"]; ok {
		accepted = append(accepted, [2]string{"tsize", strconv.FormatInt(info.Size(), 10)})
	}
	buf := make([]byte, 4+blksize)
	ack := make([]byte, 4)
	if len(accepted) > 0 {
		oack := make([]byte, 2, 64)
		binary.BigEndian.PutUint16(oack[:2], 6)
		for _, kv := range accepted {
			oack = append(oack, kv[0]...)
			oack = append(oack, 0)
			oack = append(oack, kv[1]...)
			oack = append(oack, 0)
		}
		if err := sendAndWaitAck(conn, oack, 0, ack, 3, 2*time.Second); err != nil {
			return
		}
	}
	block := uint16(1)
	for {
		n, err := io.ReadFull(f, buf[4:4+blksize])
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			sendTFTPError(conn, 0, err.Error())
			return
		}
		binary.BigEndian.PutUint16(buf[:2], 3)
		binary.BigEndian.PutUint16(buf[2:4], block)
		if err := sendAndWaitAck(conn, buf[:4+n], block, ack, 4, 2*time.Second); err != nil {
			return
		}
		if n < blksize {
			return
		}
		block++
	}
}

func (s *TFTPServer) resolve(name string) (string, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	name = strings.TrimPrefix(name, "/")
	if name == "" {
		return "", errors.New("empty filename")
	}
	clean := filepath.Clean(filepath.FromSlash(name))
	if clean == "." || strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return "", errors.New("invalid filename")
	}
	full := filepath.Join(s.root, clean)
	abs, err := filepath.Abs(full)
	if err != nil {
		return "", err
	}
	if abs != s.root && !strings.HasPrefix(abs, s.root+string(os.PathSeparator)) {
		return "", errors.New("path escapes root")
	}
	return abs, nil
}

func parseTFTPOptions(parts [][]byte) map[string]string {
	out := map[string]string{}
	for i := 0; i+1 < len(parts); i += 2 {
		k := strings.ToLower(string(parts[i]))
		v := string(parts[i+1])
		if k == "" {
			continue
		}
		out[k] = v
	}
	return out
}

func sendAndWaitAck(conn *net.UDPConn, pkt []byte, wantBlock uint16, ack []byte, retries int, timeout time.Duration) error {
	for i := 0; i < retries; i++ {
		if _, err := conn.Write(pkt); err != nil {
			return err
		}
		_ = conn.SetReadDeadline(time.Now().Add(timeout))
		n, err := conn.Read(ack)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			return err
		}
		if n < 4 || binary.BigEndian.Uint16(ack[:2]) != 4 || binary.BigEndian.Uint16(ack[2:4]) != wantBlock {
			return fmt.Errorf("unexpected TFTP reply")
		}
		return nil
	}
	return errors.New("TFTP transfer timed out")
}

func sendTFTPError(conn *net.UDPConn, code uint16, msg string) {
	b := make([]byte, 4, 5+len(msg))
	binary.BigEndian.PutUint16(b[:2], 5)
	binary.BigEndian.PutUint16(b[2:4], code)
	b = append(b, msg...)
	b = append(b, 0)
	_, _ = conn.Write(b)
}
