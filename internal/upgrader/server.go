// Package upgrader implements the OpenTCI server upgrade service.
package upgrader

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql"
	_ "embed"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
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

// Config holds upgrader settings.
type Config struct {
	DataDir           string
	IncomingDir       string
	ClientTokenFile   string
	TokenFile         string
	TLSCert           string
	TLSKey            string
	Listen            string
	TLSAutoSelfSigned bool
	PlainHTTP         bool
	RequireSignature  bool
	KeysDir           string
	ExecutionEnabled  bool
	BuildEnv          string
	Version           string
	MaxArchiveBytes   int64
	K3sBin            string
	SystemctlBin      string
	RestartCmd        string
	HealthURL         string
	HealthTimeout     time.Duration
	ManifestPath      string
	ImagesDir         string
}

// DefaultConfig builds Config from the environment.
func DefaultConfig() Config {
	home, _ := os.UserHomeDir()
	dataDir := common.Env("OTCI_UPG_DATA_DIR", filepath.Join(home, ".local", "share", "opentci-upgrader"))
	return Config{
		DataDir:           dataDir,
		IncomingDir:       common.Env("OTCI_UPG_INCOMING_DIR", filepath.Join(dataDir, "incoming")),
		ClientTokenFile:   os.Getenv("OTCI_UPG_CLIENT_TOKEN_FILE"),
		TokenFile:         os.Getenv("OTCI_UPG_TOKEN_FILE"),
		TLSCert:           common.Env("OTCI_UPG_TLS_CERT", filepath.Join(dataDir, "tls", "server.crt")),
		TLSKey:            common.Env("OTCI_UPG_TLS_KEY", filepath.Join(dataDir, "tls", "server.key")),
		Listen:            common.Env("OTCI_UPG_LISTEN", "0.0.0.0:60180"),
		TLSAutoSelfSigned: os.Getenv("OTCI_UPG_NO_TLS") != "1",
		PlainHTTP:         os.Getenv("OTCI_UPG_NO_TLS") == "1",
		RequireSignature:  os.Getenv("OTCI_UPG_REQUIRE_SIGNATURE") == "1",
		KeysDir:           common.Env("OTCI_UPG_KEYS_DIR", filepath.Join(dataDir, "trusted-keys")),
		ExecutionEnabled:  os.Getenv("OTCI_UPG_EXECUTION") == "1",
		BuildEnv:          common.Env("OTCI_UPG_BUILD_ENV", "prod"),
		Version:           common.Env("OTCI_UPG_VERSION", common.Version),
		MaxArchiveBytes:   64 << 30,
		K3sBin:            common.Env("OTCI_K3S_BIN", "k3s"),
		SystemctlBin:      common.Env("OTCI_SYSTEMCTL_BIN", "systemctl"),
		RestartCmd:        os.Getenv("OTCI_K3S_RESTART_CMD"),
		HealthURL:         common.Env("OTCI_UPG_HEALTH_URL", "http://127.0.0.1:60088/hello"),
		HealthTimeout:     healthTimeout(),
		ManifestPath:      common.Env("OTCI_UPG_MANIFEST_PATH", "/var/lib/rancher/k3s/server/manifests/deployment.yaml"),
		ImagesDir:         common.Env("OTCI_UPG_IMAGES_DIR", "/var/lib/rancher/k3s/agent/images"),
	}
}

// Ctx is per-request state.
type Ctx struct {
	Server *Server
	JSON   map[string]any
	Params map[string]string
	Query  map[string]string
}

// Handler is a route handler.
type Handler func(w http.ResponseWriter, r *http.Request, c *Ctx)

// Server is the upgrade service.
type Server struct {
	cfg      Config
	db       *sql.DB
	exact    map[string]Handler
	patterns []routePattern
	sseMu    sync.Mutex
	sseSubs  map[string]map[chan string]struct{}
	eventsMu sync.Mutex
}

type routePattern struct {
	method string
	parts  []string
	h      Handler
}

// New opens storage and validates route coverage.
func New(cfg Config) (*Server, error) {
	for _, d := range []string{cfg.DataDir, cfg.IncomingDir, cfg.KeysDir, filepath.Join(cfg.DataDir, "releases")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, err
		}
	}
	db, err := common.OpenSQLite(filepath.Join(cfg.DataDir, "upgrader.db"))
	if err != nil {
		return nil, err
	}
	if err := common.ExecScript(db, schemaSQL); err != nil {
		db.Close()
		return nil, err
	}
	s := &Server{cfg: cfg, db: db, exact: map[string]Handler{}, sseSubs: map[string]map[chan string]struct{}{}}
	s.registerAll()
	if n := s.count(); n != len(routes.Upgrader) {
		return nil, fmt.Errorf("upgrader route coverage mismatch: registered %d of %d", n, len(routes.Upgrader))
	}
	if cfg.TLSAutoSelfSigned && !cfg.PlainHTTP {
		if err := ensureSelfSigned(cfg.TLSCert, cfg.TLSKey); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Server) count() int {
	n := len(s.exact)
	for _, p := range s.patterns {
		if p.h != nil {
			n++
		}
	}
	return n
}

// Close closes the DB.
func (s *Server) Close() error { return s.db.Close() }

func (s *Server) handle(method, pattern string, h Handler) {
	if strings.Contains(pattern, "{") {
		parts := splitPath(pattern)
		for _, p := range s.patterns {
			if p.method == method && strings.Join(p.parts, "/") == strings.Join(parts, "/") {
				panic("duplicate route " + method + " " + pattern)
			}
		}
		s.patterns = append(s.patterns, routePattern{method: method, parts: parts, h: h})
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

// ServeHTTP dispatches requests with token authentication.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("upgrader panic: %v", rec)
			common.Fail0(w, http.StatusInternalServerError, 500, "internal error")
		}
	}()
	if r.Header.Get("X-Request-ID") == "" {
		w.Header().Set("X-Request-ID", common.RandomID(8))
	} else {
		w.Header().Set("X-Request-ID", r.Header.Get("X-Request-ID"))
	}
	if !s.authorized(r) {
		common.Fail0(w, http.StatusUnauthorized, 401, "unauthorized")
		return
	}
	path := splitPath(r.URL.Path)
	h, ok := s.exact[r.Method+" "+"/"+strings.Join(path, "/")]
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
	if !ok || h == nil {
		common.Fail0(w, http.StatusNotFound, 404, "route not found: "+r.Method+" "+r.URL.Path)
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
				common.Fail0(w, http.StatusBadRequest, 400, "invalid json")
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

func (s *Server) authorized(r *http.Request) bool {
	token := r.Header.Get("token")
	if token == "" {
		token = r.Header.Get("X-Auth-Token")
	}
	if token == "" {
		if a := r.Header.Get("Authorization"); strings.HasPrefix(a, "Bearer ") {
			token = strings.TrimPrefix(a, "Bearer ")
		}
	}
	if token == "" {
		return false
	}
	if s.cfg.ClientTokenFile != "" {
		if b, err := os.ReadFile(s.cfg.ClientTokenFile); err == nil {
			want := strings.TrimSpace(string(b))
			if want != "" {
				return subtle.ConstantTimeCompare([]byte(token), []byte(want)) == 1
			}
		}
	}
	if s.cfg.TokenFile != "" {
		if b, err := os.ReadFile(s.cfg.TokenFile); err == nil {
			var doc struct {
				Tokens []string `json:"tokens"`
			}
			if json.Unmarshal(b, &doc) == nil {
				for _, t := range doc.Tokens {
					if subtle.ConstantTimeCompare([]byte(token), []byte(t)) == 1 {
						return true
					}
				}
			}
		}
	}
	// No token source configured: allow loopback only for local development.
	if s.cfg.ClientTokenFile == "" && s.cfg.TokenFile == "" {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			return false
		}
		ip := net.ParseIP(host)
		return ip != nil && ip.IsLoopback()
	}
	return false
}

// Run serves until ctx is cancelled.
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
	log.Printf("OpenTCI upgrader %s listening on %s (tls=%v, data=%s)", cfg.Version, cfg.Listen, !cfg.PlainHTTP, cfg.DataDir)
	if cfg.PlainHTTP {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
	cert, err := tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
	if err != nil {
		return err
	}
	srv.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	if err := srv.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func healthTimeout() time.Duration {
	secs := 60
	if v := os.Getenv("OTCI_UPG_HEALTH_TIMEOUT"); v != "" {
		fmt.Sscanf(v, "%d", &secs)
	}
	if secs <= 0 {
		secs = 60
	}
	return time.Duration(secs) * time.Second
}

func ensureSelfSigned(certPath, keyPath string) error {
	if common.PathExists(certPath) && common.PathExists(keyPath) {
		return nil
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	serial, _ := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	tpl := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "localhost"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(10, 0, 0),
		KeyUsage:    x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, BasicConstraintsValid: true,
		DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
	}
	for _, ip := range common.LocalIPs() {
		if p := net.ParseIP(ip); p != nil {
			tpl.IPAddresses = append(tpl.IPAddresses, p)
		}
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(certPath), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o644); err != nil {
		return err
	}
	return common.AtomicWriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}), 0o600)
}
