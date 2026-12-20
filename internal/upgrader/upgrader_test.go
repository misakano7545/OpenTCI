package upgrader_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/misakano7545/OpenTCI/internal/routes"
	"github.com/misakano7545/OpenTCI/internal/upgrader"
)

const testToken = "upgrader-test-token"

type client struct {
	t     *testing.T
	base  string
	token string
}

func (c *client) do(method, path string, body any, raw []byte, headers map[string]string) (int, map[string]any, []byte) {
	c.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
	} else if raw != nil {
		rdr = bytes.NewReader(raw)
	}
	req, _ := http.NewRequest(method, c.base+path, rdr)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("token", c.token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return resp.StatusCode, m, b
}

func dataOf(m map[string]any) map[string]any {
	if d, ok := m["data"].(map[string]any); ok {
		return d
	}
	return map[string]any{}
}

func newServer(t *testing.T) (*upgrader.Server, *client) {
	t.Helper()
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "client-token")
	if err := os.WriteFile(tokenFile, []byte(testToken), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := upgrader.DefaultConfig()
	cfg.DataDir = dir
	cfg.IncomingDir = filepath.Join(dir, "incoming")
	cfg.KeysDir = filepath.Join(dir, "trusted-keys")
	cfg.ClientTokenFile = tokenFile
	cfg.TokenFile = ""
	cfg.PlainHTTP = true
	cfg.TLSAutoSelfSigned = false
	cfg.Listen = "127.0.0.1:0"
	s, err := upgrader.New(cfg)
	if err != nil {
		t.Fatalf("upgrader.New: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	ts := httptest.NewServer(s.Wrap())
	t.Cleanup(ts.Close)
	return s, &client{t: t, base: ts.URL, token: testToken}
}

func makePackage(t *testing.T, version string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	add := func(name, content string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(content))
	}
	add("manifest.json", `{"version":"`+version+`","image":"opentci/imgservice:`+version+`"}`)
	add("deployment.yaml", "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: imgservice\n")
	add("image.tar", "fake-oci-tar")
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func waitTask(t *testing.T, c *client, id string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, m, _ := c.do("GET", "/upgrade/task/"+id, nil, nil, nil)
		task := dataOf(m)["task"].(map[string]any)
		st := task["status"].(string)
		if st == "completed" || st == "failed" {
			return task
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("task %s did not finish", id)
	return nil
}

func TestUpgraderAuthAndVersion(t *testing.T) {
	_, c := newServer(t)
	c.token = ""
	code, m, _ := c.do("GET", "/upgrade/version", nil, nil, nil)
	if code != 401 || m["code"].(float64) != 401 {
		t.Fatalf("expected 401, got %d %v", code, m)
	}
	c.token = testToken
	code, m, _ = c.do("GET", "/upgrade/version", nil, nil, nil)
	if code != 200 || dataOf(m)["version"] == nil {
		t.Fatalf("version: %d %v", code, m)
	}
	code, m, _ = c.do("POST", "/upgrade/rollback", map[string]any{}, nil, nil)
	if code != 409 || m["code"].(float64) != 500705 {
		t.Fatalf("expected NO_BASELINE, got %d %v", code, m)
	}
}

func TestUpgraderRouteCoverage(t *testing.T) {
	_, c := newServer(t)
	// Every route should respond to the router (not the generic route-not-found message).
	for _, r := range routes.Upgrader {
		path := r.Path
		for _, seg := range strings.Split(path, "/") {
			if strings.HasPrefix(seg, "{") {
				path = strings.Replace(path, seg, "missing", 1)
			}
		}
		var body map[string]any
		if r.Method == "POST" {
			body = map[string]any{}
		}
		code, m, _ := c.do(r.Method, path, body, nil, nil)
		if code == 404 && m["message"] == "route not found: "+r.Method+" "+path {
			t.Errorf("route not resolved: %s %s", r.Method, r.Path)
		}
	}
}

func TestUpgraderUploadAndUpgrade(t *testing.T) {
	_, c := newServer(t)
	pkg := makePackage(t, "2.6.2")
	code, m, _ := c.do("POST", "/upgrade/package", nil, pkg, map[string]string{"X-File-Name": "upgrade-2.6.2.zip"})
	if code != 200 || dataOf(m)["packagePath"] == nil {
		t.Fatalf("upload package: %d %v", code, m)
	}
	pkgPath := dataOf(m)["packagePath"].(string)
	code, m, _ = c.do("POST", "/upgrade/package", nil, []byte("not a zip"), map[string]string{"X-File-Name": "bad.zip"})
	if code != 400 {
		t.Fatalf("expected 400 for bad zip, got %d %v", code, m)
	}
	code, m, _ = c.do("POST", "/upgrade", map[string]any{"packagePath": pkgPath}, nil, nil)
	if code != 200 || dataOf(m)["taskId"] == nil {
		t.Fatalf("create upgrade: %d %v", code, m)
	}
	taskID := dataOf(m)["taskId"].(string)
	task := waitTask(t, c, taskID)
	if task["status"] != "completed" {
		t.Fatalf("task not completed: %v", task)
	}
	// Logs pagination and download.
	code, m, _ = c.do("GET", "/upgrade/task/"+taskID+"/logs?after=0&limit=2", nil, nil, nil)
	if code != 200 || len(dataOf(m)["logs"].([]any)) != 2 || dataOf(m)["hasMore"] != true {
		t.Fatalf("logs page: %d %v", code, m)
	}
	code, _, raw := c.do("GET", "/upgrade/task/"+taskID+"/logs/download", nil, nil, nil)
	if code != 200 || !strings.Contains(string(raw), "preflight") {
		t.Fatalf("logs download: %d %s", code, string(raw))
	}
	// Progress.
	code, m, _ = c.do("GET", "/upgrade/task/"+taskID+"/progress", nil, nil, nil)
	if code != 200 || dataOf(m)["progress"].(float64) != 100 {
		t.Fatalf("progress: %d %v", code, m)
	}
	// Task list.
	code, m, _ = c.do("GET", "/upgrade/task", nil, nil, nil)
	if code != 200 || dataOf(m)["total"].(float64) < 1 {
		t.Fatalf("task list: %d %v", code, m)
	}
	// Status shows current release.
	code, m, _ = c.do("GET", "/upgrade/status", nil, nil, nil)
	if code != 200 || dataOf(m)["currentRelease"] == nil {
		t.Fatalf("status: %d %v", code, m)
	}
	// SSE events complete.
	req, _ := http.NewRequest("GET", c.base+"/upgrade/task/"+taskID+"/events", nil)
	req.Header.Set("token", testToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	ev, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(ev), "event: done") {
		t.Fatalf("events missing done: %s", string(ev))
	}
	// Second upgrade then rollback.
	pkg2 := makePackage(t, "2.6.3")
	_, m, _ = c.do("POST", "/upgrade/package", nil, pkg2, map[string]string{"X-File-Name": "upgrade-2.6.3.zip"})
	pkgPath2 := dataOf(m)["packagePath"].(string)
	_, m, _ = c.do("POST", "/upgrade", map[string]any{"packagePath": pkgPath2}, nil, nil)
	task2 := waitTask(t, c, dataOf(m)["taskId"].(string))
	if task2["status"] != "completed" {
		t.Fatalf("second upgrade failed: %v", task2)
	}
	code, m, _ = c.do("POST", "/upgrade/rollback", map[string]any{}, nil, nil)
	if code != 200 || dataOf(m)["status"] != "completed" {
		t.Fatalf("rollback: %d %v", code, m)
	}
	_, m, _ = c.do("GET", "/upgrade/status", nil, nil, nil)
	cur := dataOf(m)["currentRelease"].(map[string]any)
	if cur["version"] != "2.6.2" {
		t.Fatalf("rollback did not select previous release: %v", cur)
	}
}
