package console_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/misakano7545/OpenTCI/internal/console"
	"github.com/misakano7545/OpenTCI/internal/routes"
)

type client struct {
	t     *testing.T
	base  string
	token string
}

func (c *client) do(method, path string, body any, headers map[string]string) (int, map[string]any) {
	c.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rdr = bytes.NewReader(b)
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
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp.StatusCode, m
}

func dataOf(m map[string]any) map[string]any {
	if d, ok := m["data"].(map[string]any); ok {
		return d
	}
	return map[string]any{}
}

func newTestServer(t *testing.T) (*console.Server, *client) {
	t.Helper()
	cfg := console.DefaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.LogDir = cfg.DataDir + "/logs"
	cfg.Port = 0
	cfg.Host = "127.0.0.1"
	s, err := console.New(cfg)
	if err != nil {
		t.Fatalf("console.New: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	ts := httptest.NewServer(s.Wrap())
	t.Cleanup(ts.Close)
	c := &client{t: t, base: ts.URL}
	code, m := c.do("POST", "/login", map[string]any{"name": "admin", "password": "admin"}, nil)
	if code != 200 || m["code"] != "000000" {
		t.Fatalf("login failed: %d %v", code, m)
	}
	c.token = dataOf(m)["token"].(string)
	return s, c
}

func TestConsoleRouteCoverage(t *testing.T) {
	s, _ := newTestServer(t)
	if s.HandlerCount() != len(routes.Console) || s.HandlerCount() != 193 {
		t.Fatalf("coverage: %d handlers vs %d routes", s.HandlerCount(), len(routes.Console))
	}
	for _, r := range routes.Console {
		if _, ok := s.HandlerFor(r); !ok {
			t.Errorf("missing handler: %s %s", r.Method, r.Path)
		}
	}
}

func TestConsoleAuthAndConfig(t *testing.T) {
	_, c := newTestServer(t)
	// Unauthenticated /api is rejected.
	c.token = ""
	code, m := c.do("GET", "/api/config", nil, nil)
	if code != 401 {
		t.Fatalf("expected 401, got %d %v", code, m)
	}
	// Public route works.
	code, m = c.do("GET", "/api/runmode", nil, nil)
	if code != 200 || dataOf(m)["runmode"] == nil {
		t.Fatalf("runmode: %d %v", code, m)
	}
	// Login with wrong password.
	code, _ = c.do("POST", "/login", map[string]any{"name": "admin", "password": "bad"}, nil)
	if code != 401 {
		t.Fatalf("expected 401 for bad password, got %d", code)
	}
	// Login again.
	_, m = c.do("POST", "/login", map[string]any{"name": "admin", "password": "admin"}, nil)
	c.token = dataOf(m)["token"].(string)
	code, m = c.do("POST", "/api/config", map[string]any{"transferType": "p2p", "allowWeb": false}, nil)
	if code != 200 {
		t.Fatalf("config set: %d %v", code, m)
	}
	code, m = c.do("GET", "/api/config", nil, nil)
	if code != 200 || dataOf(m)["transferType"] != "p2p" {
		t.Fatalf("config get: %d %v", code, m)
	}
}

func TestConsoleDevicesGroupsPolicies(t *testing.T) {
	_, c := newTestServer(t)
	// Register two devices through the public endpoint.
	for i, mac := range []string{"AA:BB:CC:DD:EE:01", "AA:BB:CC:DD:EE:02"} {
		code, m := c.do("POST", "/device/register", map[string]any{
			"mac": mac, "ip": "192.168.1." + string(rune('1'+i)), "name": "终端" + string(rune('A'+i)),
			"cpuModel": "Test CPU", "memorySize": 8 << 30, "diskSize": 256 << 30, "online": true,
		}, nil)
		if code != 200 || m["code"] != "000000" {
			t.Fatalf("register: %d %v", code, m)
		}
	}
	code, m := c.do("POST", "/api/device/list", map[string]any{}, nil)
	if code != 200 || int(dataOf(m)["total"].(float64)) != 2 {
		t.Fatalf("device list: %d %v", code, m)
	}
	// Groups + add device.
	code, m = c.do("POST", "/api/group/add", map[string]any{"name": "教室A"}, nil)
	gid := int(dataOf(m)["id"].(float64))
	if code != 200 || gid == 0 {
		t.Fatalf("group add: %d %v", code, m)
	}
	code, _ = c.do("POST", "/api/group/add-device", map[string]any{"id": gid, "devices": []map[string]any{{"mac": "AA:BB:CC:DD:EE:01", "ip": "192.168.1.1"}}}, nil)
	if code != 200 {
		t.Fatalf("group add-device: %d", code)
	}
	code, m = c.do("POST", "/api/group/device-list", map[string]any{"id": gid}, nil)
	if code != 200 || int(dataOf(m)["total"].(float64)) != 1 {
		t.Fatalf("group device list: %d %v", code, m)
	}
	// Command dispatch.
	code, m = c.do("POST", "/api/devices/command", map[string]any{"devices": []map[string]any{{"mac": "AA:BB:CC:DD:EE:01"}}, "command": map[string]any{"type": "reboot", "params": map[string]any{}}}, nil)
	if code != 200 || int(dataOf(m)["total"].(float64)) != 1 {
		t.Fatalf("command: %d %v", code, m)
	}
	// Policy CRUD.
	code, m = c.do("POST", "/api/local-device-policies", map[string]any{"taskId": "t1", "task": map[string]any{"id": "t1", "type": 1}}, nil)
	if code != 200 {
		t.Fatalf("policy save: %d %v", code, m)
	}
	code, m = c.do("GET", "/api/device-policies", nil, nil)
	if code != 200 || int(dataOf(m)["total"].(float64)) != 1 {
		t.Fatalf("policy list: %d %v", code, m)
	}
	// Remove device -> gray list -> excluded from list.
	code, _ = c.do("POST", "/api/device/remove", map[string]any{"mac": "AA:BB:CC:DD:EE:02"}, nil)
	if code != 200 {
		t.Fatalf("device remove: %d", code)
	}
	code, m = c.do("POST", "/api/device/list", map[string]any{}, nil)
	if int(dataOf(m)["total"].(float64)) != 1 {
		t.Fatalf("gray list filter: %v", m)
	}
	// Dashboard stats.
	code, m = c.do("POST", "/api/dashboard/stats", map[string]any{}, nil)
	if code != 200 || dataOf(m)["deviceTotal"] == nil {
		t.Fatalf("dashboard stats: %d %v", code, m)
	}
}

func TestConsoleImageUploadAndTasks(t *testing.T) {
	_, c := newTestServer(t)
	// Multipart upload of a local image.
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "demo.zip")
	fw.Write([]byte("fake image content"))
	mw.Close()
	req, _ := http.NewRequest("POST", c.base+"/upload-image", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("token", c.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var up map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&up)
	if resp.StatusCode != 200 || up["code"] != "000000" {
		t.Fatalf("upload-image: %d %v", resp.StatusCode, up)
	}
	code, m := c.do("GET", "/api/image/list", nil, nil)
	if code != 200 || int(dataOf(m)["total"].(float64)) != 1 {
		t.Fatalf("image list: %d %v", code, m)
	}
	// Start a distribute plan and task.
	code, m = c.do("POST", "/api/image/task/distribute/plan", map[string]any{"imgGId": "g1", "imageName": "demo.zip", "deviceIps": []string{"192.168.1.1"}}, nil)
	if code != 200 || dataOf(m)["planId"] == nil {
		t.Fatalf("plan: %d %v", code, m)
	}
	planID := dataOf(m)["planId"].(string)
	code, m = c.do("POST", "/api/image/task/distribute/start", map[string]any{"planId": planID, "devices": []string{"192.168.1.1"}}, nil)
	if code != 200 || dataOf(m)["taskId"] == nil {
		t.Fatalf("distribute start: %d %v", code, m)
	}
	code, m = c.do("GET", "/api/image/tasks", nil, nil)
	if code != 200 || int(dataOf(m)["total"].(float64)) < 1 {
		t.Fatalf("tasks: %d %v", code, m)
	}
	// Upload metadata endpoint.
	code, m = c.do("POST", "/api/upload-precheck", map[string]any{"filename": "demo.zip"}, nil)
	if code != 200 {
		t.Fatalf("upload-precheck: %d %v", code, m)
	}
}

func TestConsoleGroupTreeImport(t *testing.T) {
	_, c := newTestServer(t)
	body := map[string]any{
		"folder": map[string]any{"name": "导入根", "groups": []map[string]any{{"name": "导入分组", "devices": []map[string]any{{"mac": "11:22:33:44:55:66", "ip": "10.0.0.9"}}}}},
	}
	code, m := c.do("POST", "/api/group-tree/import", body, nil)
	if code != 200 || int(dataOf(m)["groups"].(float64)) != 1 {
		t.Fatalf("tree import: %d %v", code, m)
	}
	code, m = c.do("GET", "/api/group-folder/list", nil, nil)
	if code != 200 || int(dataOf(m)["total"].(float64)) != 1 {
		t.Fatalf("folder list: %d %v", code, m)
	}
	code, _ = c.do("POST", "/api/group/search-device", map[string]any{"keyword": "11:22:33"}, nil)
	if code != 200 {
		t.Fatalf("search device: %d", code)
	}
}

func TestConsoleUploadsAndLogs(t *testing.T) {
	_, c := newTestServer(t)
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "report.txt")
	fw.Write([]byte("hello open tci"))
	mw.Close()
	req, _ := http.NewRequest("POST", c.base+"/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("token", c.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var up map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&up)
	resp.Body.Close()
	if up["code"] != "000000" {
		t.Fatalf("upload: %v", up)
	}
	fileID := dataOf(up)["fileId"].(string)
	req, _ = http.NewRequest("GET", c.base+"/download?fileId="+fileID, nil)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "hello open tci") {
		t.Fatalf("download mismatch: %q", string(body))
	}
	code, m := c.do("POST", "/api/file-md5", map[string]any{"fileId": fileID}, nil)
	if code != 200 || dataOf(m)["md5"] == nil {
		t.Fatalf("file-md5: %d %v", code, m)
	}
	code, m = c.do("POST", "/api/logs/export", map[string]any{}, nil)
	if code != 200 || dataOf(m)["taskId"] == nil {
		t.Fatalf("logs export: %d %v", code, m)
	}
}
