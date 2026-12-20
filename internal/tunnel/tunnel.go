// Package tunnel implements a WebSocket reverse tunnel client/server used for
// NAT traversal and for reaching a console behind a private network.
package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Message is the JSON frame exchanged over the tunnel WebSocket.
type Message struct {
	Type     string   `json:"type"`
	ClientID string   `json:"clientId,omitempty"`
	Token    string   `json:"token,omitempty"`
	ID       string   `json:"id,omitempty"`
	Tunnel   string   `json:"tunnel,omitempty"`
	Tunnels  []string `json:"tunnels,omitempty"`
	Data     []byte   `json:"data,omitempty"`
	Message  string   `json:"message,omitempty"`
}

// ClientConfig describes the local side of a tunnel.
type ClientConfig struct {
	URL      string // ws(s)://host/tunnel
	Token    string
	ClientID string
	Tunnels  map[string]string // tunnel name -> local host:port
}

// Client keeps a reverse tunnel connected to a relay server.
type Client struct {
	cfg        ClientConfig
	mu         sync.Mutex
	conn       *websocket.Conn
	writeMu    sync.Mutex
	connected  bool
	streams    map[string]net.Conn
	lost       chan struct{}
	done       chan struct{}
	closeOnce  sync.Once
	reconnects int64
}

// Dial connects, registers the tunnel list and starts handling streams.
func Dial(ctx context.Context, cfg ClientConfig) (*Client, error) {
	if cfg.URL == "" {
		return nil, errors.New("tunnel URL 必填")
	}
	if cfg.ClientID == "" {
		cfg.ClientID = "otci-" + fmt.Sprintf("%d", time.Now().UnixNano())
	}
	if len(cfg.Tunnels) == 0 {
		return nil, errors.New("至少需要一个隧道映射")
	}
	c := &Client{cfg: cfg, streams: map[string]net.Conn{}, done: make(chan struct{})}
	if err := c.connect(ctx); err != nil {
		return nil, err
	}
	go c.keepAlive()
	return c, nil
}

func (c *Client) connect(ctx context.Context) error {
	header := http.Header{}
	if c.cfg.Token != "" {
		header.Set("token", c.cfg.Token)
	}
	defaultDialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second, Proxy: http.ProxyFromEnvironment}
	ws, resp, err := defaultDialer.DialContext(ctx, c.cfg.URL, header)
	if err != nil {
		if resp != nil {
			return fmt.Errorf("连接隧道失败: HTTP %s", resp.Status)
		}
		return err
	}
	names := make([]string, 0, len(c.cfg.Tunnels))
	for k := range c.cfg.Tunnels {
		names = append(names, k)
	}
	sort.Strings(names)
	if err := ws.WriteJSON(Message{Type: "register", ClientID: c.cfg.ClientID, Tunnels: names}); err != nil {
		ws.Close()
		return err
	}
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	var ack Message
	if err := ws.ReadJSON(&ack); err != nil || ack.Type != "registered" {
		ws.Close()
		if err != nil {
			return fmt.Errorf("注册隧道失败: %w", err)
		}
		return fmt.Errorf("注册隧道失败: %s", ack.Message)
	}
	_ = ws.SetReadDeadline(time.Time{})
	lost := make(chan struct{})
	c.mu.Lock()
	c.conn = ws
	c.connected = true
	c.lost = lost
	c.mu.Unlock()
	go c.readLoop(ws, lost)
	return nil
}

func (c *Client) keepAlive() {
	backoff := time.Second
	for {
		select {
		case <-c.done:
			return
		default:
		}
		c.mu.Lock()
		lost := c.lost
		conn := c.conn
		c.mu.Unlock()
		if conn == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err := c.connect(ctx)
			cancel()
			if err != nil {
				select {
				case <-c.done:
					return
				case <-time.After(backoff):
				}
				if backoff < 30*time.Second {
					backoff *= 2
				}
				continue
			}
			atomic.AddInt64(&c.reconnects, 1)
			backoff = time.Second
			continue
		}
		select {
		case <-c.done:
			return
		case <-lost:
		}
	}
}

// Connected reports whether the tunnel WebSocket is currently up.
func (c *Client) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected
}

// ClientID returns the configured identifier.
func (c *Client) ClientID() string { return c.cfg.ClientID }

// TunnelNames returns the advertised tunnel names.
func (c *Client) TunnelNames() []string {
	out := make([]string, 0, len(c.cfg.Tunnels))
	for k := range c.cfg.Tunnels {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Close tears down the tunnel and all local streams.
func (c *Client) Close() {
	c.closeOnce.Do(func() {
		close(c.done)
		c.mu.Lock()
		if c.conn != nil {
			_ = c.conn.Close()
		}
		for id, conn := range c.streams {
			_ = conn.Close()
			delete(c.streams, id)
		}
		c.connected = false
		c.mu.Unlock()
	})
}

func (c *Client) write(msg Message) error {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn == nil {
		return errors.New("tunnel disconnected")
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return conn.WriteJSON(msg)
}

func (c *Client) readLoop(ws *websocket.Conn, lost chan struct{}) {
	defer func() {
		c.mu.Lock()
		if c.conn == ws {
			c.conn = nil
			c.connected = false
			for id, conn := range c.streams {
				_ = conn.Close()
				delete(c.streams, id)
			}
		}
		c.mu.Unlock()
		_ = ws.Close()
		close(lost)
	}()
	for {
		var msg Message
		if err := ws.ReadJSON(&msg); err != nil {
			return
		}
		switch msg.Type {
		case "open":
			go c.handleOpen(msg)
		case "data":
			c.mu.Lock()
			conn := c.streams[msg.ID]
			c.mu.Unlock()
			if conn != nil {
				if _, err := conn.Write(msg.Data); err != nil {
					c.closeStream(msg.ID, true)
				}
			}
		case "close":
			c.closeStream(msg.ID, false)
		}
	}
}

func (c *Client) handleOpen(msg Message) {
	target, ok := c.cfg.Tunnels[msg.Tunnel]
	if !ok {
		_ = c.write(Message{Type: "error", ID: msg.ID, Message: "unknown tunnel: " + msg.Tunnel})
		return
	}
	conn, err := net.DialTimeout("tcp", target, 5*time.Second)
	if err != nil {
		_ = c.write(Message{Type: "error", ID: msg.ID, Message: err.Error()})
		return
	}
	c.mu.Lock()
	if !c.connected {
		c.mu.Unlock()
		conn.Close()
		return
	}
	c.streams[msg.ID] = conn
	c.mu.Unlock()
	if err := c.write(Message{Type: "opened", ID: msg.ID}); err != nil {
		c.closeStream(msg.ID, true)
		return
	}
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				if werr := c.write(Message{Type: "data", ID: msg.ID, Data: append([]byte(nil), buf[:n]...)}); werr != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		c.closeStream(msg.ID, true)
	}()
}

func (c *Client) closeStream(id string, notify bool) {
	c.mu.Lock()
	conn := c.streams[id]
	delete(c.streams, id)
	c.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	if notify {
		_ = c.write(Message{Type: "close", ID: id})
	}
}

// ---------- relay server ----------

// Server accepts tunnel clients and exposes remote services through a relay.
type Server struct {
	Token    string
	upgrader websocket.Upgrader
	mu       sync.Mutex
	conns    map[string]*serverConn
	seq      int64
}

// NewServer creates a relay with an optional shared token.
func NewServer(token string) *Server {
	return &Server{Token: token, conns: map[string]*serverConn{}, upgrader: websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}}
}

// Handler serves /tunnel (WebSocket endpoint) and /relay/{clientId}/{tunnel}/... .
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/tunnel", s.handleTunnel)
	mux.HandleFunc("/relay/", s.handleRelay)
	return mux
}

func (s *Server) handleTunnel(w http.ResponseWriter, r *http.Request) {
	if s.Token != "" && r.Header.Get("token") != s.Token && r.URL.Query().Get("token") != s.Token {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ws, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	var reg Message
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	if err := ws.ReadJSON(&reg); err != nil || reg.Type != "register" || reg.ClientID == "" {
		_ = ws.WriteJSON(Message{Type: "error", Message: "invalid register message"})
		ws.Close()
		return
	}
	_ = ws.SetReadDeadline(time.Time{})
	sc := &serverConn{clientID: reg.ClientID, tunnels: reg.Tunnels, ws: ws, streams: map[string]*stream{}, waiters: map[string]chan Message{}, done: make(chan struct{})}
	s.mu.Lock()
	if old := s.conns[reg.ClientID]; old != nil {
		_ = old.ws.Close()
	}
	s.conns[reg.ClientID] = sc
	s.mu.Unlock()
	_ = sc.write(Message{Type: "registered"})
	sc.readLoop()
	s.mu.Lock()
	if s.conns[reg.ClientID] == sc {
		delete(s.conns, reg.ClientID)
	}
	s.mu.Unlock()
}

type serverConn struct {
	clientID string
	tunnels  []string
	ws       *websocket.Conn
	writeMu  sync.Mutex
	mu       sync.Mutex
	streams  map[string]*stream
	waiters  map[string]chan Message
	done     chan struct{}
}

type stream struct {
	mu     sync.Mutex
	buf    [][]byte
	cond   *sync.Cond
	closed bool
}

func newStream() *stream {
	st := &stream{}
	st.cond = sync.NewCond(&st.mu)
	return st
}

func (st *stream) push(data []byte) {
	st.mu.Lock()
	if !st.closed {
		st.buf = append(st.buf, append([]byte(nil), data...))
		st.cond.Signal()
	}
	st.mu.Unlock()
}

func (st *stream) close() {
	st.mu.Lock()
	st.closed = true
	st.cond.Broadcast()
	st.mu.Unlock()
}

func (st *stream) read(p []byte) (int, error) {
	st.mu.Lock()
	for len(st.buf) == 0 && !st.closed {
		st.cond.Wait()
	}
	if len(st.buf) == 0 && st.closed {
		st.mu.Unlock()
		return 0, io.EOF
	}
	chunk := st.buf[0]
	n := copy(p, chunk)
	if n < len(chunk) {
		st.buf[0] = chunk[n:]
	} else {
		st.buf = st.buf[1:]
	}
	st.mu.Unlock()
	return n, nil
}

func (sc *serverConn) write(msg Message) error {
	sc.writeMu.Lock()
	defer sc.writeMu.Unlock()
	return sc.ws.WriteJSON(msg)
}

func (sc *serverConn) readLoop() {
	defer func() {
		sc.mu.Lock()
		for _, st := range sc.streams {
			st.close()
		}
		close(sc.done)
		sc.mu.Unlock()
		_ = sc.ws.Close()
	}()
	for {
		var msg Message
		if err := sc.ws.ReadJSON(&msg); err != nil {
			return
		}
		switch msg.Type {
		case "opened", "error":
			sc.mu.Lock()
			ch := sc.waiters[msg.ID]
			delete(sc.waiters, msg.ID)
			sc.mu.Unlock()
			if ch != nil {
				ch <- msg
			}
		case "data":
			sc.mu.Lock()
			st := sc.streams[msg.ID]
			sc.mu.Unlock()
			if st != nil {
				st.push(msg.Data)
			}
		case "close":
			sc.mu.Lock()
			st := sc.streams[msg.ID]
			delete(sc.streams, msg.ID)
			sc.mu.Unlock()
			if st != nil {
				st.close()
			}
		}
	}
}

// Open establishes a stream through the tunnel to the client's local target.
func (s *Server) Open(ctx context.Context, clientID, tunnelName string) (net.Conn, error) {
	s.mu.Lock()
	sc := s.conns[clientID]
	s.mu.Unlock()
	if sc == nil {
		return nil, fmt.Errorf("client %s not connected", clientID)
	}
	id := fmt.Sprintf("s%d", atomic.AddInt64(&s.seq, 1))
	st := newStream()
	ch := make(chan Message, 1)
	sc.mu.Lock()
	select {
	case <-sc.done:
		sc.mu.Unlock()
		return nil, errors.New("tunnel closed")
	default:
	}
	sc.streams[id] = st
	sc.waiters[id] = ch
	sc.mu.Unlock()
	if err := sc.write(Message{Type: "open", ID: id, Tunnel: tunnelName}); err != nil {
		sc.dropStream(id)
		return nil, err
	}
	select {
	case <-ctx.Done():
		sc.dropStream(id)
		return nil, ctx.Err()
	case msg := <-ch:
		if msg.Type == "error" {
			sc.dropStream(id)
			return nil, fmt.Errorf("remote open failed: %s", msg.Message)
		}
	}
	return &streamConn{sc: sc, st: st, id: id}, nil
}

func (sc *serverConn) dropStream(id string) {
	sc.mu.Lock()
	delete(sc.streams, id)
	delete(sc.waiters, id)
	sc.mu.Unlock()
}

type streamConn struct {
	sc *serverConn
	st *stream
	id string
}

func (c *streamConn) Read(p []byte) (int, error) {
	return c.st.read(p)
}

func (c *streamConn) Write(p []byte) (int, error) {
	if err := c.sc.write(Message{Type: "data", ID: c.id, Data: append([]byte(nil), p...)}); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *streamConn) Close() error {
	c.sc.dropStream(c.id)
	c.st.close()
	_ = c.sc.write(Message{Type: "close", ID: c.id})
	return nil
}

func (c *streamConn) LocalAddr() net.Addr                { return dummyAddr("tunnel-local") }
func (c *streamConn) RemoteAddr() net.Addr               { return dummyAddr("tunnel-remote") }
func (c *streamConn) SetDeadline(t time.Time) error      { return nil }
func (c *streamConn) SetReadDeadline(t time.Time) error  { return nil }
func (c *streamConn) SetWriteDeadline(t time.Time) error { return nil }

type dummyAddr string

func (a dummyAddr) Network() string { return "tunnel" }
func (a dummyAddr) String() string  { return string(a) }

// handleRelay reverse-proxies HTTP requests to a tunneled local service.
func (s *Server) handleRelay(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/relay/")
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		http.Error(w, "relay path must be /relay/{clientId}/{tunnel}/{path}", http.StatusBadRequest)
		return
	}
	clientID, tunnelName := parts[0], parts[1]
	path := "/"
	if len(parts) == 3 && parts[2] != "" {
		path = "/" + parts[2]
	}
	proxy := &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = "http"
			req.URL.Host = "tunnel"
			req.URL.Path = path
			req.URL.RawQuery = r.URL.RawQuery
		},
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return s.Open(ctx, clientID, tunnelName)
			},
			DisableKeepAlives: true,
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			http.Error(w, err.Error(), http.StatusBadGateway)
		},
	}
	proxy.ServeHTTP(w, r)
}

// ParseTunnels parses "name=host:port,name2=host2:port2" into a map.
func ParseTunnels(spec string) map[string]string {
	out := map[string]string{}
	for _, item := range strings.Split(spec, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		kv := strings.SplitN(item, "=", 2)
		if len(kv) != 2 || kv[0] == "" || kv[1] == "" {
			continue
		}
		out[strings.TrimSpace(kv[0])] = strings.TrimSpace(kv[1])
	}
	return out
}

// ValidateURL checks that the tunnel URL is a ws:// or wss:// URL.
func ValidateURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return fmt.Errorf("tunnel URL 必须是 ws:// 或 wss://: %s", raw)
	}
	if u.Host == "" {
		return errors.New("tunnel URL 缺少主机")
	}
	return nil
}

var _ = json.Marshal
