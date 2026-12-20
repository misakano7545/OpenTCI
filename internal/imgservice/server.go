// Package imgservice implements the OpenTCI image / virtual machine service.
package imgservice

import (
	"context"
	"database/sql"
	_ "embed"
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
	"github.com/misakano7545/OpenTCI/internal/routes"
)

//go:embed schema.sql
var schemaSQL string

// Config holds service settings.
type Config struct {
	DataDir    string
	Listen     string
	StorageDir string
	QemuBin    string
	VncHost    string
}

// DefaultConfig reads environment overrides.
func DefaultConfig() Config {
	home, _ := os.UserHomeDir()
	dataDir := common.Env("OTCI_IMG_DATA_DIR", filepath.Join(home, ".local", "share", "opentci-imgservice"))
	return Config{
		DataDir:    dataDir,
		Listen:     common.Env("OTCI_IMG_LISTEN", "0.0.0.0:60088"),
		StorageDir: common.Env("OTCI_IMG_STORAGE_DIR", filepath.Join(dataDir, "storage")),
		QemuBin:    os.Getenv("OTCI_QEMU_BIN"),
		VncHost:    common.Env("OTCI_VNC_HOST", "127.0.0.1:5901"),
	}
}

// Ctx is the per-request context.
type Ctx struct {
	Server *Server
	JSON   map[string]any
	Params map[string]string
	Query  map[string]string
}

// Handler handles one route.
type Handler func(w http.ResponseWriter, r *http.Request, c *Ctx)

// Server is the image service HTTP server.
type Server struct {
	cfg      Config
	db       *sql.DB
	exact    map[string]Handler
	patterns []routePattern
	mu       sync.Mutex
	started  time.Time
}

type routePattern struct {
	method string
	parts  []string
	raw    string
	h      Handler
}

// New builds a server, opens SQLite and validates route coverage.
func New(cfg Config) (*Server, error) {
	for _, d := range []string{cfg.DataDir, cfg.StorageDir, filepath.Join(cfg.StorageDir, "files"), filepath.Join(cfg.StorageDir, "tmp")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	db, err := common.OpenSQLite(filepath.Join(cfg.DataDir, "imgservice.db"))
	if err != nil {
		return nil, err
	}
	if err := common.ExecScript(db, schemaSQL); err != nil {
		db.Close()
		return nil, err
	}
	s := &Server{cfg: cfg, db: db, exact: map[string]Handler{}, started: time.Now()}
	s.registerAll()
	if n := s.count(); n != len(routes.ImageService) {
		return nil, fmt.Errorf("imgservice route coverage mismatch: registered %d of %d", n, len(routes.ImageService))
	}
	return s, nil
}

// DB exposes the database.
func (s *Server) DB() *sql.DB { return s.db }

// Close closes the DB.
func (s *Server) Close() error { return s.db.Close() }

func (s *Server) count() int {
	n := len(s.exact)
	for _, p := range s.patterns {
		if p.h != nil {
			n++
		}
	}
	return n
}

func (s *Server) handle(method, pattern string, h Handler) {
	if strings.Contains(pattern, "{") {
		parts := splitPath(pattern)
		for _, p := range s.patterns {
			if p.method == method && p.raw == pattern {
				panic("duplicate route " + method + " " + pattern)
			}
		}
		s.patterns = append(s.patterns, routePattern{method: method, parts: parts, raw: pattern, h: h})
		return
	}
	key := method + " " + pattern
	if _, ok := s.exact[key]; ok {
		panic("duplicate route " + key)
	}
	s.exact[key] = h
}

func splitPath(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

func matchPattern(pat, path []string) (map[string]string, bool) {
	if len(pat) != len(path) {
		return nil, false
	}
	params := map[string]string{}
	for i := range pat {
		if strings.HasPrefix(pat[i], "{") && strings.HasSuffix(pat[i], "}") {
			params[strings.Trim(pat[i], "{}")] = path[i]
			continue
		}
		if pat[i] != path[i] {
			return nil, false
		}
	}
	return params, true
}

// ServeHTTP dispatches image service calls.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("imgservice panic: %v", rec)
			common.Fail0(w, http.StatusInternalServerError, 500, "internal error")
		}
	}()
	path := splitPath(r.URL.Path)
	key := r.Method + " " + "/" + strings.Join(path, "/")
	h, ok := s.exact[key]
	params := map[string]string{}
	if !ok {
		for _, p := range s.patterns {
			if p.method != r.Method {
				continue
			}
			if m, matched := matchPattern(p.parts, path); matched {
				h, ok, params = p.h, true, m
				break
			}
		}
	}
	if !ok {
		common.Fail0(w, http.StatusNotFound, 404, "route not found: "+r.Method+" "+r.URL.Path)
		return
	}
	// VNC proxy is a websocket upgrade; skip JSON parse for it.
	if h == nil {
		common.Fail0(w, http.StatusNotFound, 404, "route not found")
		return
	}
	c := &Ctx{Server: s, Params: params, Query: map[string]string{}}
	for k, v := range r.URL.Query() {
		if len(v) > 0 {
			c.Query[k] = v[0]
		}
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && strings.Contains(strings.ToLower(r.Header.Get("Content-Type")), "json") {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 16<<20))
		if len(strings.TrimSpace(string(body))) > 0 {
			dec := json.NewDecoder(strings.NewReader(string(body)))
			dec.UseNumber()
			m := map[string]any{}
			if err := dec.Decode(&m); err != nil {
				common.Fail0(w, http.StatusBadRequest, 400, "invalid json: "+err.Error())
				return
			}
			c.JSON = m
		}
	}
	if c.JSON == nil {
		c.JSON = map[string]any{}
	}
	h(w, r, c)
}

// Wrap returns an http.Handler.
func (s *Server) Wrap() http.Handler { return http.HandlerFunc(s.ServeHTTP) }

// Run starts the service until ctx is cancelled.
func Run(ctx context.Context, cfg Config) error {
	s, err := New(cfg)
	if err != nil {
		return err
	}
	defer s.Close()
	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s.Wrap(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	log.Printf("OpenTCI imgservice %s listening on %s (data=%s)", common.BuildVersion, cfg.Listen, cfg.DataDir)
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func (s *Server) audit(action, detail string) {
	_, _ = s.db.Exec(`INSERT INTO audit(action,detail,created_at) VALUES (?,?,?)`, action, detail, common.Now())
}

func (s *Server) now() string { return common.Now() }
