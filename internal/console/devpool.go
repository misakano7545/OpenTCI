package console

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/misakano7545/OpenTCI/internal/common"
)

// deviceReply is the terminal's answer to a signal command.
type deviceReply struct {
	ID      any            `json:"id"`
	Code    int            `json:"code"`
	Message string         `json:"message"`
	Result  map[string]any `json:"result"`
}

// deviceLink keeps one persistent WebSocket to a terminal's /signal endpoint.
type deviceLink struct {
	addr    string
	mu      sync.Mutex
	conn    *websocket.Conn
	pending map[string]chan deviceReply
	seq     int64
	closed  bool
}

// devicePool holds persistent links keyed by terminal address.
type devicePool struct {
	mu    sync.Mutex
	links map[string]*deviceLink
}

func (p *devicePool) get(addr string) *deviceLink {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.links == nil {
		p.links = map[string]*deviceLink{}
	}
	l, ok := p.links[addr]
	if !ok {
		l = &deviceLink{addr: addr, pending: map[string]chan deviceReply{}}
		p.links[addr] = l
	}
	return l
}

func (p *devicePool) closeAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, l := range p.links {
		l.close()
	}
	p.links = nil
}

func (l *deviceLink) close() {
	l.mu.Lock()
	l.closed = true
	if l.conn != nil {
		_ = l.conn.Close()
		l.conn = nil
	}
	for id, ch := range l.pending {
		close(ch)
		delete(l.pending, id)
	}
	l.mu.Unlock()
}

func (l *deviceLink) dialLocked() error {
	if l.closed {
		return errors.New("link closed")
	}
	if l.conn != nil {
		return nil
	}
	u := url.URL{Scheme: "ws", Host: l.addr, Path: "/signal"}
	d := websocket.Dialer{HandshakeTimeout: 2 * time.Second}
	conn, _, err := d.Dial(u.String(), nil)
	if err != nil {
		return err
	}
	l.conn = conn
	go l.readLoop(conn)
	return nil
}

func (l *deviceLink) readLoop(conn *websocket.Conn) {
	for {
		var rep deviceReply
		if err := conn.ReadJSON(&rep); err != nil {
			break
		}
		id := fmt.Sprintf("%v", rep.ID)
		l.mu.Lock()
		ch := l.pending[id]
		delete(l.pending, id)
		l.mu.Unlock()
		if ch != nil {
			ch <- rep
			close(ch)
		}
	}
	l.mu.Lock()
	if l.conn == conn {
		l.conn = nil
	}
	for id, ch := range l.pending {
		close(ch)
		delete(l.pending, id)
	}
	l.mu.Unlock()
}

// call sends one signal command on the persistent link and awaits the reply.
func (l *deviceLink) call(ctx context.Context, method string, params map[string]any, signKey string) (deviceReply, error) {
	l.mu.Lock()
	if err := l.dialLocked(); err != nil {
		l.mu.Unlock()
		return deviceReply{}, err
	}
	l.seq++
	id := strconv.FormatInt(l.seq, 10)
	ch := make(chan deviceReply, 1)
	l.pending[id] = ch
	conn := l.conn
	l.mu.Unlock()
	ts := time.Now().Unix()
	msg := map[string]any{"id": id, "method": method, "params": params, "timestamp": ts}
	if signKey != "" {
		msg["sign"] = common.Sign(signKey, method, params, ts)
	}
	if err := conn.WriteJSON(msg); err != nil {
		l.mu.Lock()
		if l.conn == conn {
			_ = conn.Close()
			l.conn = nil
		}
		delete(l.pending, id)
		l.mu.Unlock()
		return deviceReply{}, err
	}
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case rep, ok := <-ch:
		if !ok {
			return deviceReply{}, errors.New("终端连接已断开")
		}
		if rep.Code != 0 {
			return rep, errors.New(rep.Message)
		}
		return rep, nil
	case <-ctx.Done():
		return deviceReply{}, ctx.Err()
	case <-timer.C:
		l.mu.Lock()
		delete(l.pending, id)
		l.mu.Unlock()
		return deviceReply{}, errors.New("终端响应超时")
	}
}

func (s *Server) signalAddr(ip string) string {
	port := common.Env("OTCI_DEVICE_SIGNAL_PORT", "12377")
	return net.JoinHostPort(ip, port)
}

// deviceMethodFor maps a console command type onto the terminal method name.
// wakeup is handled by WOL and returns an empty method.
func deviceMethodFor(ctype string) string {
	switch ctype {
	case "wakeup":
		return ""
	case "reboot":
		return "method.device.reboot"
	case "shutdown":
		return "method.device.shutdown"
	case "restore":
		return "method.device.restore"
	case "rename":
		return "method.device.rename"
	case "synctime":
		return "method.device.synctime"
	}
	if strings.HasPrefix(ctype, "method.") {
		return ctype
	}
	return "method." + ctype
}
