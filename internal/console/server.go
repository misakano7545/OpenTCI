// Package console implements the OpenTCI management console server.
package console

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
	"github.com/misakano7545/OpenTCI/internal/pxe"
	"github.com/misakano7545/OpenTCI/internal/routes"
	"github.com/misakano7545/OpenTCI/internal/transfer"
	"github.com/misakano7545/OpenTCI/internal/tunnel"
)

// Config holds runtime settings for the console.
type Config struct {
	DataDir           string
	Host              string
	Port              int
	HostedMode        bool
	ImageServiceURL   string
	UpgraderURL       string
	UpgraderTokenFile string
	LogDir            string
	SignKey           string
	RunMode           string
	TLSEnabled        bool
	TLSCertFile       string
	TLSKeyFile        string
	AllowWeb          bool
}

// DefaultConfig builds Config from the environment.
func DefaultConfig() Config {
	home, _ := os.UserHomeDir()
	dataDir := common.Env("OTCI_DATA_DIR", filepath.Join(home, ".local", "share", "opentci-console"))
	imgURL := os.Getenv("OTCI_IMAGE_SERVICE_URL")
	hosted := common.Bool(map[string]any{"v": os.Getenv("OTCI_HOSTED_MODE")}, "v", false) || imgURL != ""
	port := 33633
	if p := os.Getenv("OTCI_PORT"); p != "" {
		fmt.Sscanf(p, "%d", &port)
	}
	logDir := common.Env("OTCI_LOG_DIR", filepath.Join(dataDir, "logs"))
	upURL := os.Getenv("OTCI_UPGRADER_URL")
	if upURL == "" {
		ip := "127.0.0.1"
		if ips := common.LocalIPs(); len(ips) > 0 {
			ip = ips[0]
		}
		upURL = "https://" + ip + ":60180"
	}
	return Config{
		DataDir:           dataDir,
		Host:              common.Env("OTCI_HOST", "0.0.0.0"),
		Port:              port,
		HostedMode:        hosted,
		ImageServiceURL:   strings.TrimRight(imgURL, "/"),
		UpgraderURL:       strings.TrimRight(upURL, "/"),
		UpgraderTokenFile: common.Env("OTCI_UPGRADER_TOKEN_FILE", filepath.Join(dataDir, "upgrader-auth", "client-token")),
		LogDir:            logDir,
		SignKey:           common.Env("OTCI_SIGN_KEY", "opentci-console"),
		RunMode:           common.Env("OTCI_RUNMODE", "pro"),
		TLSEnabled:        common.Bool(map[string]any{"v": os.Getenv("OTCI_TLS")}, "v", false),
		TLSCertFile:       os.Getenv("OTCI_TLS_CERT"),
		TLSKeyFile:        os.Getenv("OTCI_TLS_KEY"),
		AllowWeb:          true,
	}
}

// User is the authenticated console user.
type User struct {
	ID          int64
	UserID      string
	Name        string
	DisplayName string
	RoleID      int64
	RoleKey     string
	Permissions map[string]bool
}

// Ctx is per-request context passed to handlers.
type Ctx struct {
	Server *Server
	User   *User
	JSON   map[string]any
	Token  string
	Params map[string]string
}

// Handler handles one console API route.
type Handler func(w http.ResponseWriter, r *http.Request, c *Ctx)

// Session is an in-memory login session.
type Session struct {
	Token     string
	User      *User
	CreatedAt time.Time
	ExpiresAt time.Time
}

// Task is an in-memory console async task (image distribute/upload/clone...).
type Task struct {
	ID        string         `json:"id"`
	Kind      string         `json:"kind"`
	Status    string         `json:"status"`
	Progress  int            `json:"progress"`
	Error     string         `json:"error,omitempty"`
	Payload   map[string]any `json:"payload,omitempty"`
	Result    map[string]any `json:"result,omitempty"`
	CreatedAt string         `json:"createdAt"`
	UpdatedAt string         `json:"updatedAt"`
}

// Server is the console HTTP server.
type Server struct {
	cfg       Config
	db        *sql.DB
	mux       map[string]Handler
	sessions  map[string]*Session
	sessMu    sync.Mutex
	handlersN int
	startedAt time.Time

	tasks   map[string]*Task
	tasksMu sync.Mutex

	discoveryMu sync.Mutex
	discoveryOn bool
	discoveryCh chan struct{}

	celinkMu     sync.Mutex
	celink       celinkState
	celinkSnd    *transfer.Sender
	celinkCancel context.CancelFunc
	celinkStart  time.Time

	shareMu sync.Mutex

	imageMu    sync.Mutex
	uploadLock bool
	chunks     map[string]*chunkSession
	plans      map[string]map[string]any

	dhcpMu   sync.Mutex
	dhcpOn   bool
	dhcpSrv  *pxe.DHCPServer
	pxeMu    sync.Mutex
	pxeState map[string]any
	services networkServices
	frpMu    sync.Mutex
	frpOn    bool
	tunnelW  *tunnel.Client
	cloudMu  sync.Mutex
	cloudCn  context.CancelFunc
	sseMu    sync.Mutex
	sseConns map[chan string]struct{}

	wsMu      sync.Mutex
	wsServer  *http.Server
	wsTarget  string
	wsRunning bool

	vncMu sync.Mutex

	codeMu    sync.Mutex
	codeState codingState

	editMu    sync.Mutex
	editState map[string]bool

	transferMu sync.Mutex
	transfers  map[string]int64

	logsMu      sync.Mutex
	logsExport  logExportState
	eventSeq    int64
	eventBroker map[chan string]struct{}
	eventMu     sync.Mutex

	httpClient *http.Client
	devices    *devicePool

	install installState
}

type celinkState struct {
	Running bool           `json:"running"`
	Paused  bool           `json:"paused"`
	Targets []any          `json:"targets"`
	Speed   map[string]any `json:"speed"`
	Task    map[string]any `json:"task"`
}

type codingState struct {
	Running bool   `json:"running"`
	Prefix  string `json:"prefix"`
	Next    int    `json:"next"`
	Count   int    `json:"count"`
	Done    int    `json:"done"`
}

type logExportState struct {
	Exporting bool   `json:"exporting"`
	Progress  int    `json:"progress"`
	TaskID    string `json:"taskId"`
	Path      string `json:"path"`
	LastBeat  string `json:"lastBeat"`
}

// New creates a Server: opens the DB, applies schema, seeds defaults.
func New(cfg Config) (*Server, error) {
	for _, d := range []string{cfg.DataDir, cfg.LogDir, filepath.Join(cfg.DataDir, "images"), filepath.Join(cfg.DataDir, "uploads", "files"), filepath.Join(cfg.DataDir, "uploads", "logs"), filepath.Join(cfg.DataDir, "uploads", "tmp"), filepath.Join(cfg.DataDir, "custom-scripts", "files"), filepath.Join(cfg.DataDir, "tls"), filepath.Join(cfg.DataDir, "pxe")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	db, err := common.OpenSQLite(filepath.Join(cfg.DataDir, "local.db"))
	if err != nil {
		return nil, err
	}
	if err := common.EnsureSchema(db, schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	s := &Server{
		cfg:         cfg,
		db:          db,
		mux:         map[string]Handler{},
		sessions:    map[string]*Session{},
		startedAt:   time.Now(),
		tasks:       map[string]*Task{},
		discoveryCh: make(chan struct{}),
		celink:      celinkState{Speed: map[string]any{}, Task: map[string]any{}},
		pxeState:    map[string]any{},
		sseConns:    map[chan string]struct{}{},
		editState:   map[string]bool{},
		chunks:      map[string]*chunkSession{},
		plans:       map[string]map[string]any{},
		transfers:   map[string]int64{},
		eventBroker: map[chan string]struct{}{},
		devices:     &devicePool{},
		httpClient:  &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}},
	}
	s.registerAll()
	if s.handlersN != len(routes.Console) {
		return nil, fmt.Errorf("console route coverage mismatch: registered %d of %d", s.handlersN, len(routes.Console))
	}
	if err := s.seed(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// DB exposes the database to tests.
func (s *Server) DB() *sql.DB { return s.db }

// Config exposes the resolved config.
func (s *Server) Config() Config { return s.cfg }

// Close releases resources.
func (s *Server) Close() error {
	if s.devices != nil {
		s.devices.closeAll()
	}
	return s.db.Close()
}

func (s *Server) handle(method, path string, h Handler) {
	key := strings.ToUpper(method) + " " + path
	if _, ok := s.mux[key]; ok {
		panic("duplicate route " + key)
	}
	s.mux[key] = h
	s.handlersN++
}

// HandlerCount returns how many routes are registered.
func (s *Server) HandlerCount() int { return s.handlersN }

// HandlerFor returns the handler for a route definition.
func (s *Server) HandlerFor(r routes.Route) (Handler, bool) {
	h, ok := s.mux[strings.ToUpper(r.Method)+" "+r.Path]
	return h, ok
}

// ServeHTTP dispatches requests.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	w.Header().Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
	w.Header().Set("Access-Control-Allow-Credentials", "true")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, token, Authorization")
	w.Header().Set("Access-Control-Allow-Methods", "GET,POST,PUT,DELETE,OPTIONS")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("panic %s %s: %v", r.Method, r.URL.Path, rec)
			common.Fail(w, http.StatusInternalServerError, "500000", fmt.Errorf("internal error"))
		}
		log.Printf("%s %s -> %d (%s)", r.Method, r.URL.Path, statusOf(w), time.Since(start).Round(time.Millisecond))
	}()

	// Live-ISO installer page and its API (no login; only before install).
	if s.tryInstall(w, r) {
		return
	}
	// Web and WebSocket special paths.
	if strings.HasPrefix(r.URL.Path, "/websockify") && s.tryWebsockify(w, r) {
		return
	}
	if r.URL.Path == "/rvnc/websockify" && s.tryWebsockify(w, r) {
		return
	}
	if r.URL.Path == "/" || r.URL.Path == "/console" || strings.HasPrefix(r.URL.Path, "/assets/") || r.URL.Path == "/favicon.ico" {
		s.serveWeb(w, r)
		return
	}
	if r.URL.Path == "/sse" {
		s.handleSSE(w, r)
		return
	}

	path := r.URL.Path
	param := map[string]string{}
	var h Handler
	key := r.Method + " " + path
	if found, ok := s.mux[key]; ok {
		h = found
	} else if strings.HasPrefix(path, "/open/image/edit-share/") && r.Method == http.MethodGet {
		h = s.mux["GET /open/image/edit-share/:token"]
		param["token"] = strings.TrimPrefix(path, "/open/image/edit-share/")
	}
	if h == nil {
		// Static file fallback for SPA routes.
		if !strings.HasPrefix(path, "/api/") && !strings.HasPrefix(path, "/open/") {
			s.serveWeb(w, r)
			return
		}
		common.Fail(w, http.StatusNotFound, "404000", fmt.Errorf("route not found: %s", path))
		return
	}
	// Public routes are those not under /api, except /api/runmode and the
	// token-validated public share endpoints.
	public := !strings.HasPrefix(strings.ToLower(path), "/api")
	if strings.EqualFold(path, "/api/runmode") {
		public = true
	}
	if strings.HasPrefix(path, "/open/") {
		public = true
	}
	c := &Ctx{Server: s, Params: param}
	token := sessionToken(r)
	if token != "" {
		c.Token = token
		c.User = s.sessionUser(token)
	}
	if !public && c.User == nil {
		common.Fail(w, http.StatusUnauthorized, "401000", errors.New("未登录或登录已过期"))
		return
	}
	ct := r.Header.Get("Content-Type")
	if r.Method != http.MethodGet && r.Method != http.MethodHead && strings.Contains(strings.ToLower(ct), "json") {
		body, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
		if err != nil {
			common.Fail(w, http.StatusBadRequest, "400000", err)
			return
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			dec := json.NewDecoder(strings.NewReader(string(body)))
			dec.UseNumber()
			m := map[string]any{}
			if err := dec.Decode(&m); err != nil {
				common.Fail(w, http.StatusBadRequest, "400001", fmt.Errorf("invalid json: %w", err))
				return
			}
			c.JSON = m
		} else {
			c.JSON = map[string]any{}
		}
	} else {
		c.JSON = map[string]any{}
	}
	h(w, r, c)
}

func statusOf(w http.ResponseWriter) int {
	if sw, ok := w.(*statusWriter); ok {
		return sw.status
	}
	return http.StatusOK
}

// Wrap returns the server as an http.Handler with status tracking.
func (s *Server) Wrap() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.ServeHTTP(&statusWriter{ResponseWriter: w}, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

// ListenAndServe starts the console HTTP(S) server.
func (s *Server) ListenAndServe(ctx context.Context) error {
	addr := net.JoinHostPort(s.cfg.Host, fmt.Sprintf("%d", s.cfg.Port))
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s.Wrap(), ReadHeaderTimeout: 10 * time.Second}
	if s.cfg.TLSEnabled {
		cert := s.cfg.TLSCertFile
		key := s.cfg.TLSKeyFile
		if cert == "" || key == "" {
			cert = filepath.Join(s.cfg.DataDir, "tls", "server.crt")
			key = filepath.Join(s.cfg.DataDir, "tls", "server.key")
		}
		if err := s.ensureSelfSigned(cert, key); err != nil {
			return err
		}
		go func() {
			<-ctx.Done()
			_ = srv.Close()
		}()
		return srv.ServeTLS(ln, cert, key)
	}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	return srv.Serve(ln)
}

// Run starts the server and blocks until ctx is cancelled.
func Run(ctx context.Context, cfg Config) error {
	s, err := New(cfg)
	if err != nil {
		return err
	}
	defer s.Close()
	log.Printf("OpenTCI console %s listening on %s:%d (hosted=%v, data=%s)", common.BuildVersion, cfg.Host, cfg.Port, cfg.HostedMode, cfg.DataDir)
	return s.ListenAndServe(ctx)
}
