package imgservice_test

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/misakano7545/OpenTCI/internal/imgservice"
	"github.com/misakano7545/OpenTCI/internal/routes"
)

type client struct {
	t    *testing.T
	base string
}

func (c *client) do(method, path string, body any) (int, map[string]any) {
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
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		c.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var m map[string]any
	raw, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(raw, &m)
	return resp.StatusCode, m
}

func dataOf(m map[string]any) map[string]any {
	if d, ok := m["data"].(map[string]any); ok {
		return d
	}
	return map[string]any{}
}

func newServer(t *testing.T) (*imgservice.Server, *client) {
	cfg := imgservice.DefaultConfig()
	cfg.DataDir = t.TempDir()
	cfg.StorageDir = cfg.DataDir + "/storage"
	cfg.Listen = "127.0.0.1:0"
	s, err := imgservice.New(cfg)
	if err != nil {
		t.Fatalf("imgservice.New: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	ts := httptest.NewServer(s.Wrap())
	t.Cleanup(ts.Close)
	return s, &client{t: t, base: ts.URL}
}

func TestImgserviceRouteCoverage(t *testing.T) {
	s, c := newServer(t)
	if s.DB() == nil {
		t.Fatal("db nil")
	}
	// Validate all 58 documented routes resolve (non-404 from router).
	for _, r := range routes.ImageService {
		if r.Method == "GET" && r.Path == "/vnc_server" {
			continue
		}
		path := r.Path
		// substitute path params with a probe id
		path = replaceParams(path)
		code, m := c.do(r.Method, path, map[string]any{})
		if code == http.StatusNotFound && m["message"] == "route not found: "+r.Method+" "+path {
			t.Errorf("route not resolved: %s %s", r.Method, r.Path)
		}
	}
}

func replaceParams(p string) string {
	var b strings.Builder
	in := false
	for _, r := range p {
		if r == '{' {
			in = true
			b.WriteString("probe")
			continue
		}
		if r == '}' {
			in = false
			continue
		}
		if !in {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func TestImgserviceCoreFlow(t *testing.T) {
	_, c := newServer(t)
	code, m := c.do("GET", "/hello", nil)
	if code != 200 || dataOf(m)["message"] != "hello" {
		t.Fatalf("hello: %d %v", code, m)
	}
	// File upload (multipart).
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "base.qcow2")
	fw.Write([]byte("qcow2-bytes"))
	mw.Close()
	req, _ := http.NewRequest("POST", c.base+"/file/upload", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var up map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&up)
	resp.Body.Close()
	if up["code"].(float64) != 0 {
		t.Fatalf("upload: %v", up)
	}
	fileID := dataOf(up)["id"].(string)
	// Directory CRUD.
	code, m = c.do("POST", "/directory", map[string]any{"name": "基础镜像"})
	if code != 200 || dataOf(m)["id"] == nil {
		t.Fatalf("directory create: %d %v", code, m)
	}
	dirID := dataOf(m)["id"].(string)
	code, m = c.do("PUT", "/directory/"+dirID, map[string]any{"name": "基础镜像2"})
	if code != 200 || dataOf(m)["name"] != "基础镜像2" {
		t.Fatalf("directory update: %d %v", code, m)
	}
	code, _ = c.do("GET", "/directory/tree", nil)
	if code != 200 {
		t.Fatalf("directory tree: %d", code)
	}
	// Image CRUD.
	code, m = c.do("POST", "/image", map[string]any{"name": "镜像A", "fileId": fileID, "diskId": 0})
	if code != 200 {
		t.Fatalf("image create: %d %v", code, m)
	}
	imageID := dataOf(m)["id"].(string)
	code, m = c.do("POST", "/image/"+imageID+"/clone", map[string]any{"name": "镜像A-克隆"})
	if code != 200 || dataOf(m)["id"] == nil {
		t.Fatalf("image clone: %d %v", code, m)
	}
	// Version CRUD/save.
	code, m = c.do("POST", "/version", map[string]any{"name": "2.6.1"})
	versionID := dataOf(m)["id"].(string)
	if code != 200 || versionID == "" {
		t.Fatalf("version create: %d %v", code, m)
	}
	code, _ = c.do("POST", "/version/"+versionID+"/save", map[string]any{})
	if code != 200 {
		t.Fatalf("version save: %d", code)
	}
	// Image group + version chain.
	code, m = c.do("POST", "/img_group", map[string]any{"name": "分组1", "dirId": dirID})
	groupID := dataOf(m)["id"].(string)
	if code != 200 || groupID == "" {
		t.Fatalf("group create: %d %v", code, m)
	}
	code, m = c.do("POST", "/img_group_ver", map[string]any{"imgGId": groupID, "name": "v2", "images": []map[string]any{{"imageId": imageID, "layer": 0}}})
	gvID := dataOf(m)["id"].(string)
	if code != 200 || gvID == "" {
		t.Fatalf("group version create: %d %v", code, m)
	}
	code, m = c.do("GET", "/img_group_ver/"+gvID, nil)
	if code != 200 || dataOf(m)["items"] == nil {
		t.Fatalf("group version get: %d %v", code, m)
	}
	code, _ = c.do("POST", "/img_group_ver/"+gvID+"/save", map[string]any{})
	if code != 200 {
		t.Fatalf("group ver save: %d", code)
	}
	code, _ = c.do("POST", "/img_group_ver/"+gvID+"/enable_share", map[string]any{})
	if code != 200 {
		t.Fatalf("enable share: %d", code)
	}
	code, m = c.do("POST", "/img_group/"+groupID+"/clone", map[string]any{"name": "分组1-克隆"})
	if code != 200 || dataOf(m)["id"] == nil {
		t.Fatalf("group clone: %d %v", code, m)
	}
	code, _ = c.do("POST", "/img_group/"+groupID+"/rollback", map[string]any{"imgGVId": gvID})
	if code != 200 {
		t.Fatalf("group rollback: %d", code)
	}
	code, m = c.do("GET", "/img_group/"+groupID+"/progress", nil)
	if code != 200 || dataOf(m)["status"] == nil {
		t.Fatalf("group progress: %d %v", code, m)
	}
	code, m = c.do("POST", "/img_group/verify_version", map[string]any{"imgGId": groupID})
	if code != 200 || dataOf(m)["exists"] != true {
		t.Fatalf("verify version: %d %v", code, m)
	}
	// VM lifecycle (simulated qemu when binary not configured).
	code, m = c.do("POST", "/vm", map[string]any{"name": "vm1", "imageId": imageID})
	if code != 200 || dataOf(m)["name"] != "vm1" {
		t.Fatalf("vm create: %d %v", code, m)
	}
	code, m = c.do("POST", "/vm/vm1/start", map[string]any{})
	if code != 200 || dataOf(m)["status"] != "running" {
		t.Fatalf("vm start: %d %v", code, m)
	}
	code, m = c.do("POST", "/vm/vm1/stop", map[string]any{})
	if code != 200 || dataOf(m)["status"] != "stopped" {
		t.Fatalf("vm stop: %d %v", code, m)
	}
	// Audit log.
	code, m = c.do("GET", "/audit", nil)
	if code != 200 || int(dataOf(m)["total"].(float64)) == 0 {
		t.Fatalf("audit: %d %v", code, m)
	}
}
