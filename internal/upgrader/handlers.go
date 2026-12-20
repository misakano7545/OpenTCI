package upgrader

import (
	"archive/zip"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
)

func (s *Server) registerAll() {
	s.handle("POST", "/upgrade", s.hCreateUpgrade)
	s.handle("GET", "/upgrade/task", s.hTaskList)
	s.handle("GET", "/upgrade/status", s.hStatus)
	s.handle("GET", "/upgrade/task/{taskId}", s.hTaskGet)
	s.handle("GET", "/upgrade/task/{taskId}/logs", s.hTaskLogs)
	s.handle("POST", "/upgrade/rollback", s.hRollback)
	s.handle("GET", "/upgrade/task/{taskId}/progress", s.hTaskProgress)
	s.handle("POST", "/upgrade/package", s.hUploadPackage)
	s.handle("GET", "/upgrade/task/{taskId}/events", s.hTaskEvents)
	s.handle("GET", "/upgrade/task/{taskId}/logs/download", s.hTaskLogsDownload)
	s.handle("GET", "/upgrade/version", s.hVersion)
}

func (s *Server) now() string { return common.Now() }

func (s *Server) queryAll(q string, args ...any) []map[string]any {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return []map[string]any{}
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	out := []map[string]any{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if rows.Scan(ptrs...) != nil {
			continue
		}
		m := map[string]any{}
		for i, c := range cols {
			if b, ok := vals[i].([]byte); ok {
				m[c] = string(b)
			} else {
				m[c] = vals[i]
			}
		}
		out = append(out, m)
	}
	return out
}

func (s *Server) queryOne(q string, args ...any) (map[string]any, bool) {
	all := s.queryAll(q, args...)
	if len(all) == 0 {
		return nil, false
	}
	return all[0], true
}

func (s *Server) hVersion(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK0(w, map[string]any{"version": s.cfg.Version, "upgraderVersion": s.cfg.Version, "buildEnv": s.cfg.BuildEnv, "commit": common.Env("OTCI_COMMIT", "")})
}

func (s *Server) hStatus(w http.ResponseWriter, r *http.Request, c *Ctx) {
	inst, _ := s.queryOne(`SELECT current_release_id,previous_release_id,active_task,updated_at FROM installation WHERE id=1`)
	curID := ""
	if inst != nil {
		curID, _ = inst["current_release_id"].(string)
	}
	var current, previous any
	if curID != "" {
		if row, ok := s.queryOne(`SELECT * FROM releases WHERE id=?`, curID); ok {
			current = row
		}
	}
	prevID := ""
	if inst != nil {
		prevID, _ = inst["previous_release_id"].(string)
	}
	if prevID != "" {
		if row, ok := s.queryOne(`SELECT * FROM releases WHERE id=?`, prevID); ok {
			previous = row
		}
	}
	common.OK0(w, map[string]any{"installation": inst, "currentRelease": current, "previousRelease": previous, "version": s.cfg.Version, "executionEnabled": s.cfg.ExecutionEnabled})
}

func (s *Server) hUploadPackage(w http.ResponseWriter, r *http.Request, c *Ctx) {
	max := s.cfg.MaxArchiveBytes
	if max <= 0 {
		max = 64 << 30
	}
	name := filepath.Base(strings.ReplaceAll(r.Header.Get("X-File-Name"), "\\", "/"))
	if name == "" || name == "." || name == "/" {
		name = "upgrade-" + common.RandomID(6) + ".zip"
	}
	tmp, err := os.CreateTemp(s.cfg.IncomingDir, ".upload-*")
	if err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(r.Body, max+1))
	tmp.Close()
	if err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	if n > max {
		common.Fail0(w, http.StatusRequestEntityTooLarge, 413, "package too large")
		return
	}
	if n == 0 {
		common.Fail0(w, http.StatusBadRequest, 400, "empty package")
		return
	}
	// Validate that the package is a readable zip archive.
	zr, err := zip.OpenReader(tmpName)
	if err != nil {
		common.Fail0(w, http.StatusBadRequest, 400, "invalid zip package: "+err.Error())
		return
	}
	zr.Close()
	final := filepath.Join(s.cfg.IncomingDir, fmt.Sprintf("%s-%s", common.RandomID(6), name))
	if err := os.Rename(tmpName, final); err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	_ = os.Chmod(final, 0o600)
	sum := hex.EncodeToString(h.Sum(nil))
	common.OK0(w, map[string]any{"packagePath": final, "path": final, "sha256": sum, "size": n, "name": name})
}

func (s *Server) hCreateUpgrade(w http.ResponseWriter, r *http.Request, c *Ctx) {
	pkg := common.FirstNonEmpty(common.Str(c.JSON, "packagePath"), common.Str(c.JSON, "path"))
	if pkg == "" {
		common.Fail0(w, http.StatusBadRequest, 400, "packagePath required")
		return
	}
	full := pkg
	if !filepath.IsAbs(full) {
		full = filepath.Join(s.cfg.IncomingDir, filepath.Base(pkg))
	}
	absIncoming, _ := filepath.Abs(s.cfg.IncomingDir)
	absPkg, _ := filepath.Abs(full)
	if !strings.HasPrefix(absPkg, absIncoming+string(os.PathSeparator)) && !s.cfg.ExecutionEnabled {
		// allow staged packages outside incoming dir only when they exist (API users)
		if !common.PathExists(absPkg) {
			common.Fail0(w, http.StatusBadRequest, 400, "packagePath not found")
			return
		}
	}
	if !common.PathExists(absPkg) {
		common.Fail0(w, http.StatusBadRequest, 400, "packagePath not found")
		return
	}
	inst, _ := s.queryOne(`SELECT current_release_id,previous_release_id,active_task FROM installation WHERE id=1`)
	cur, _ := inst["current_release_id"].(string)
	prev, _ := inst["previous_release_id"].(string)
	expCur := common.Str(c.JSON, "expectedCurrentReleaseId")
	expPrev := common.Str(c.JSON, "expectedPreviousReleaseId")
	if expCur != "" && expCur != cur {
		common.Fail0(w, http.StatusConflict, 409, "expectedCurrentReleaseId mismatch")
		return
	}
	if expPrev != "" && expPrev != prev {
		common.Fail0(w, http.StatusConflict, 409, "expectedPreviousReleaseId mismatch")
		return
	}
	if active, _ := inst["active_task"].(string); active != "" {
		if t, ok := s.queryOne(`SELECT status FROM tasks WHERE id=?`, active); ok {
			st, _ := t["status"].(string)
			if st == "running" || st == "queued" {
				common.Fail0(w, http.StatusConflict, 409, "another upgrade task is active")
				return
			}
		}
	}
	info, err := os.Stat(absPkg)
	if err != nil {
		common.Fail0(w, http.StatusBadRequest, 400, err.Error())
		return
	}
	sum, err := fileSHA256(absPkg)
	if err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	id := common.RandomID(12)
	now := s.now()
	_, err = s.db.Exec(`INSERT INTO tasks(id,type,status,progress,package_path,sha256,size,current_release_id,previous_release_id,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		id, "upgrade", "queued", 0, absPkg, sum, info.Size(), cur, prev, now, now)
	if err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	_, _ = s.db.Exec(`UPDATE installation SET active_task=?,updated_at=? WHERE id=1`, id, now)
	go s.runUpgrade(id, absPkg, cur, prev)
	common.OK0(w, map[string]any{"taskId": id, "status": "queued", "taskUrl": "/upgrade/task/" + id, "eventsUrl": "/upgrade/task/" + id + "/events"})
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (s *Server) addEvent(taskID, level, message, detail string) {
	s.eventsMu.Lock()
	defer s.eventsMu.Unlock()
	var seq int64
	_ = s.db.QueryRow(`SELECT COALESCE(max(seq),0) FROM events WHERE task_id=?`, taskID).Scan(&seq)
	seq++
	now := s.now()
	_, _ = s.db.Exec(`INSERT INTO events(task_id,seq,time,level,message,detail) VALUES (?,?,?,?,?,?)`, taskID, seq, now, level, message, detail)
	_, _ = s.db.Exec(`INSERT INTO logs(task_id,seq,time,line) VALUES (?,?,?,?)`, taskID, seq, now, fmt.Sprintf("[%s] %s%s", level, message, func() string {
		if detail != "" {
			return ": " + detail
		}
		return ""
	}()))
}

func (s *Server) setProgress(taskID string, p int, status string) {
	if status != "" {
		_, _ = s.db.Exec(`UPDATE tasks SET progress=?,status=?,updated_at=? WHERE id=?`, p, status, s.now(), taskID)
	} else {
		_, _ = s.db.Exec(`UPDATE tasks SET progress=?,updated_at=? WHERE id=?`, p, s.now(), taskID)
	}
}

func (s *Server) failTask(taskID string, err error) {
	_, _ = s.db.Exec(`UPDATE tasks SET status='failed',error=?,updated_at=? WHERE id=?`, err.Error(), s.now(), taskID)
	s.addEvent(taskID, "error", "task failed", err.Error())
	_, _ = s.db.Exec(`UPDATE installation SET active_task='',updated_at=? WHERE id=1`, s.now())
}

func (s *Server) runUpgrade(taskID, packagePath, curRelease, prevRelease string) {
	s.setProgress(taskID, 5, "running")
	s.addEvent(taskID, "info", "preflight", "checking upgrade package")
	hr, err := os.Open(packagePath)
	if err != nil {
		s.failTask(taskID, err)
		return
	}
	h := sha256.New()
	_, err = io.Copy(h, hr)
	hr.Close()
	if err != nil {
		s.failTask(taskID, err)
		return
	}
	actual := hex.EncodeToString(h.Sum(nil))
	var stored string
	_ = s.db.QueryRow(`SELECT sha256 FROM tasks WHERE id=?`, taskID).Scan(&stored)
	if stored != "" && stored != actual {
		s.failTask(taskID, errors.New("package sha256 changed after upload"))
		return
	}
	zr, err := zip.OpenReader(packagePath)
	if err != nil {
		s.failTask(taskID, fmt.Errorf("open package: %w", err))
		return
	}
	defer zr.Close()
	if err := validateZip(zr.File); err != nil {
		s.failTask(taskID, err)
		return
	}
	s.setProgress(taskID, 20, "")
	s.addEvent(taskID, "info", "verify package", "zip structure and sha256 verified")

	// Signature verification (optional unless RequireSignature).
	manifestBytes, hasManifest := zipFile(zr.File, "manifest.json")
	sigBytes, hasSig := zipFile(zr.File, "signature.ed25519")
	if hasSig && hasManifest {
		if err := s.verifySignature(manifestBytes, sigBytes); err != nil {
			s.failTask(taskID, fmt.Errorf("signature verification failed: %w", err))
			return
		}
		s.addEvent(taskID, "info", "verify signature", "ed25519 signature verified")
	} else if s.cfg.RequireSignature {
		s.failTask(taskID, errors.New("package signature required but missing"))
		return
	} else {
		s.addEvent(taskID, "warning", "verify signature", "unsigned package accepted (signature not required)")
	}
	s.setProgress(taskID, 35, "")

	// Extract into release staging directory.
	newReleaseID := "rel-" + common.RandomID(8)
	releaseDir := filepath.Join(s.cfg.DataDir, "releases", newReleaseID)
	if err := os.MkdirAll(releaseDir, 0o755); err != nil {
		s.failTask(taskID, err)
		return
	}
	if err := extractZip(zr.File, releaseDir); err != nil {
		s.failTask(taskID, err)
		return
	}
	s.addEvent(taskID, "info", "stage release", "extracted to "+releaseDir)
	s.setProgress(taskID, 55, "")

	version := s.cfg.Version
	image := ""
	if hasManifest {
		var manifest map[string]any
		if json.Unmarshal(manifestBytes, &manifest) == nil {
			if v := common.Str(manifest, "version"); v != "" {
				version = v
			}
			image = common.FirstNonEmpty(common.Str(manifest, "image"), common.Str(manifest, "imageRef"))
		}
	}
	manifestPath := filepath.Join(releaseDir, "deployment.yaml")
	_, _ = s.db.Exec(`INSERT INTO releases(id,version,image,package_path,manifest_path,created_at,previous_id) VALUES (?,?,?,?,?,?,?)`,
		newReleaseID, version, image, packagePath, manifestPath, s.now(), curRelease)
	s.setProgress(taskID, 70, "")
	s.addEvent(taskID, "info", "render manifest", "release "+newReleaseID+" version "+version)

	// Real activation only when explicitly enabled; otherwise the release is recorded.
	if s.cfg.ExecutionEnabled {
		if err := s.activateRelease(releaseDir, newReleaseID, manifestPath); err != nil {
			s.failTask(taskID, fmt.Errorf("activate release: %w", err))
			return
		}
		s.addEvent(taskID, "info", "activate", "k3s deployment updated, service restarted")
		s.setProgress(taskID, 85, "")
		if err := s.checkHealth(); err != nil {
			s.failTask(taskID, fmt.Errorf("health check: %w", err))
			return
		}
		s.addEvent(taskID, "info", "health check", "service responded OK at "+s.cfg.HealthURL)
	} else {
		s.addEvent(taskID, "warning", "activate", "execution disabled; release staged only")
		s.addEvent(taskID, "info", "health check", "skipped (execution disabled)")
	}
	s.setProgress(taskID, 95, "")
	now := s.now()
	_, _ = s.db.Exec(`UPDATE tasks SET new_release_id=?,updated_at=? WHERE id=?`, newReleaseID, now, taskID)
	_, _ = s.db.Exec(`UPDATE installation SET previous_release_id=?,current_release_id=?,active_task='',updated_at=? WHERE id=1`, curRelease, newReleaseID, now)
	s.setProgress(taskID, 100, "completed")
}

// checkHealth polls the configured health endpoint until it answers or the
// configured timeout elapses.
func (s *Server) checkHealth() error {
	if s.cfg.HealthURL == "" {
		return errors.New("健康检查地址未配置")
	}
	client := &http.Client{
		Timeout:   3 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}},
	}
	deadline := time.Now().Add(s.cfg.HealthTimeout)
	var lastErr error
	for {
		resp, err := client.Get(s.cfg.HealthURL)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode < 500 {
				return nil
			}
			lastErr = fmt.Errorf("健康检查返回 HTTP %d", resp.StatusCode)
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("健康检查失败（%s）: %w", s.cfg.HealthURL, lastErr)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// restartK3s brings the cluster service back with the new manifests/images.
func (s *Server) restartK3s() error {
	var cmd *exec.Cmd
	switch {
	case s.cfg.RestartCmd != "":
		if runtime.GOOS == "windows" {
			cmd = exec.Command("cmd", "/c", s.cfg.RestartCmd)
		} else {
			cmd = exec.Command("sh", "-c", s.cfg.RestartCmd)
		}
	case lookupOk("rc-service"):
		cmd = exec.Command("rc-service", "k3s", "restart")
	default:
		cmd = exec.Command(s.cfg.SystemctlBin, "restart", "k3s")
	}
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("重启 k3s 失败: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func lookupOk(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

func (s *Server) activateRelease(releaseDir, releaseID, manifestPath string) error {
	imageTar := filepath.Join(releaseDir, "image.tar")
	if common.PathExists(imageTar) {
		if err := os.MkdirAll(s.cfg.ImagesDir, 0o755); err != nil {
			return fmt.Errorf("创建镜像目录 %s 失败: %w", s.cfg.ImagesDir, err)
		}
		dst := filepath.Join(s.cfg.ImagesDir, releaseID+".tar")
		if err := copyFile(imageTar, dst); err != nil {
			return fmt.Errorf("写入镜像包失败: %w", err)
		}
		if bin := s.cfg.K3sBin; bin != "" && lookupOk(bin) {
			cmd := exec.Command(bin, "ctr", "images", "import", dst)
			if out, err := cmd.CombinedOutput(); err != nil {
				return fmt.Errorf("导入镜像失败: %v: %s", err, strings.TrimSpace(string(out)))
			}
		}
	}
	if common.PathExists(manifestPath) {
		if err := os.MkdirAll(filepath.Dir(s.cfg.ManifestPath), 0o755); err != nil {
			return fmt.Errorf("创建清单目录失败: %w", err)
		}
		if err := copyFile(manifestPath, s.cfg.ManifestPath); err != nil {
			return fmt.Errorf("写入部署清单失败: %w", err)
		}
	}
	if err := s.restartK3s(); err != nil {
		return err
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".copy-*")
	if err != nil {
		return err
	}
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	tmp.Close()
	return os.Rename(tmp.Name(), dst)
}

func validateZip(files []*zip.File) error {
	if len(files) == 0 {
		return errors.New("empty archive")
	}
	for _, f := range files {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		if strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
			return fmt.Errorf("invalid archive path: %q", f.Name)
		}
		if f.UncompressedSize64 > 8<<30 {
			return fmt.Errorf("archive entry too large: %s", f.Name)
		}
	}
	return nil
}

func zipFile(files []*zip.File, name string) ([]byte, bool) {
	for _, f := range files {
		if f.Name == name {
			rc, err := f.Open()
			if err != nil {
				return nil, false
			}
			defer rc.Close()
			b, err := io.ReadAll(io.LimitReader(rc, 16<<20))
			if err != nil {
				return nil, false
			}
			return b, true
		}
	}
	return nil, false
}

func extractZip(files []*zip.File, dst string) error {
	for _, f := range files {
		name := strings.ReplaceAll(f.Name, "\\", "/")
		if strings.HasSuffix(name, "/") {
			continue
		}
		full := filepath.Join(dst, filepath.FromSlash(name))
		absDst, _ := filepath.Abs(dst)
		absFull, _ := filepath.Abs(full)
		if !strings.HasPrefix(absFull, absDst+string(os.PathSeparator)) {
			return fmt.Errorf("archive path escapes: %s", f.Name)
		}
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(full, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(out, io.LimitReader(rc, 4<<30))
		out.Close()
		rc.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) verifySignature(data, sig []byte) error {
	entries, err := os.ReadDir(s.cfg.KeysDir)
	if err != nil {
		return errors.New("no trusted keys directory")
	}
	if len(sig) != ed25519.SignatureSize {
		return errors.New("invalid signature length")
	}
	tried := 0
	for _, e := range entries {
		if e.IsDir() || !(strings.HasSuffix(e.Name(), ".pem") || strings.HasSuffix(e.Name(), ".pub")) {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.cfg.KeysDir, e.Name()))
		if err != nil {
			continue
		}
		block, _ := pem.Decode(b)
		if block == nil {
			continue
		}
		pubAny, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			continue
		}
		pub, ok := pubAny.(ed25519.PublicKey)
		if !ok {
			continue
		}
		tried++
		if ed25519.Verify(pub, data, sig) {
			return nil
		}
	}
	if tried == 0 {
		return errors.New("no ed25519 public key found")
	}
	return errors.New("no trusted key matched the signature")
}

func (s *Server) hRollback(w http.ResponseWriter, r *http.Request, c *Ctx) {
	inst, _ := s.queryOne(`SELECT current_release_id,previous_release_id FROM installation WHERE id=1`)
	cur, _ := inst["current_release_id"].(string)
	prev, _ := inst["previous_release_id"].(string)
	if prev == "" {
		common.Fail0(w, http.StatusConflict, 500705, "NO_BASELINE")
		return
	}
	id := common.RandomID(12)
	now := s.now()
	_, err := s.db.Exec(`INSERT INTO tasks(id,type,status,progress,current_release_id,previous_release_id,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?)`,
		id, "rollback", "running", 10, cur, prev, now, now)
	if err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	s.addEvent(id, "info", "rollback", fmt.Sprintf("rolling back from %s to %s", cur, prev))
	if s.cfg.ExecutionEnabled {
		relDir := filepath.Join(s.cfg.DataDir, "releases", prev)
		mp := filepath.Join(relDir, "deployment.yaml")
		if common.PathExists(relDir) {
			if err := s.activateRelease(relDir, prev, mp); err != nil {
				s.addEvent(id, "error", "rollback activate", err.Error())
				_, _ = s.db.Exec(`UPDATE tasks SET status='failed',error=?,updated_at=? WHERE id=?`, err.Error(), s.now(), id)
				common.Fail0(w, http.StatusInternalServerError, 500, "rollback activation failed: "+err.Error())
				return
			}
			if err := s.checkHealth(); err != nil {
				s.addEvent(id, "error", "rollback health", err.Error())
				_, _ = s.db.Exec(`UPDATE tasks SET status='failed',error=?,updated_at=? WHERE id=?`, err.Error(), s.now(), id)
				common.Fail0(w, http.StatusInternalServerError, 500, "rollback health check failed: "+err.Error())
				return
			}
		}
	}
	_, _ = s.db.Exec(`UPDATE installation SET current_release_id=?,previous_release_id=?,updated_at=? WHERE id=1`, prev, cur, now)
	_, _ = s.db.Exec(`UPDATE tasks SET status='completed',progress=100,new_release_id=?,updated_at=? WHERE id=?`, prev, s.now(), id)
	s.addEvent(id, "info", "rollback complete", "current release is now "+prev)
	common.OK0(w, map[string]any{"taskId": id, "status": "completed", "currentReleaseId": prev, "previousReleaseId": cur})
}

func (s *Server) hTaskList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	limit := 50
	offset := 0
	if v, err := strconv.Atoi(c.Query["limit"]); err == nil && v > 0 && v <= 500 {
		limit = v
	}
	if v, err := strconv.Atoi(c.Query["offset"]); err == nil && v >= 0 {
		offset = v
	}
	var total int
	_ = s.db.QueryRow(`SELECT count(*) FROM tasks`).Scan(&total)
	items := s.queryAll(`SELECT * FROM tasks ORDER BY created_at DESC LIMIT ? OFFSET ?`, limit, offset)
	common.OK0(w, map[string]any{"tasks": items, "total": total, "limit": limit, "offset": offset})
}

func (s *Server) hTaskGet(w http.ResponseWriter, r *http.Request, c *Ctx) {
	t, ok := s.queryOne(`SELECT * FROM tasks WHERE id=?`, c.Params["taskId"])
	if !ok {
		common.Fail0(w, http.StatusNotFound, 404, "task not found")
		return
	}
	common.OK0(w, map[string]any{"task": t})
}

func (s *Server) hTaskProgress(w http.ResponseWriter, r *http.Request, c *Ctx) {
	t, ok := s.queryOne(`SELECT id,status,progress,error,updated_at FROM tasks WHERE id=?`, c.Params["taskId"])
	if !ok {
		common.Fail0(w, http.StatusNotFound, 404, "task not found")
		return
	}
	common.OK0(w, map[string]any{"taskId": t["id"], "status": t["status"], "progress": t["progress"], "error": t["error"], "updatedAt": t["updated_at"]})
}

func (s *Server) hTaskLogs(w http.ResponseWriter, r *http.Request, c *Ctx) {
	taskID := c.Params["taskId"]
	if _, ok := s.queryOne(`SELECT id FROM tasks WHERE id=?`, taskID); !ok {
		common.Fail0(w, http.StatusNotFound, 404, "task not found")
		return
	}
	after, _ := strconv.ParseInt(c.Query["after"], 10, 64)
	limit := 100
	if v, err := strconv.Atoi(c.Query["limit"]); err == nil && v > 0 && v <= 1000 {
		limit = v
	}
	items := s.queryAll(`SELECT seq,time,COALESCE(level,'') AS level,COALESCE(message,'') AS message,COALESCE(detail,'') AS detail FROM events WHERE task_id=? AND seq>? ORDER BY seq LIMIT ?`, taskID, after, limit+1)
	hasMore := false
	if len(items) > limit {
		hasMore = true
		items = items[:limit]
	}
	nextAfter := after
	if len(items) > 0 {
		nextAfter = toInt64(items[len(items)-1]["seq"])
	}
	common.OK0(w, map[string]any{"logs": items, "nextAfter": nextAfter, "hasMore": hasMore})
}

func toInt64(v any) int64 {
	switch t := v.(type) {
	case int64:
		return t
	case int:
		return int64(t)
	case float64:
		return int64(t)
	case string:
		i, _ := strconv.ParseInt(t, 10, 64)
		return i
	}
	return 0
}

func (s *Server) hTaskLogsDownload(w http.ResponseWriter, r *http.Request, c *Ctx) {
	taskID := c.Params["taskId"]
	if _, ok := s.queryOne(`SELECT id FROM tasks WHERE id=?`, taskID); !ok {
		common.Fail0(w, http.StatusNotFound, 404, "task not found")
		return
	}
	rows := s.queryAll(`SELECT seq,time,line FROM logs WHERE task_id=? ORDER BY seq`, taskID)
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="task-%s.logs.ndjson"`, taskID))
	enc := json.NewEncoder(w)
	for _, row := range rows {
		_ = enc.Encode(map[string]any{"taskId": taskID, "seq": row["seq"], "time": row["time"], "line": row["line"]})
	}
}

func (s *Server) hTaskEvents(w http.ResponseWriter, r *http.Request, c *Ctx) {
	taskID := c.Params["taskId"]
	if _, ok := s.queryOne(`SELECT id FROM tasks WHERE id=?`, taskID); !ok {
		common.Fail0(w, http.StatusNotFound, 404, "task not found")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		common.Fail0(w, http.StatusInternalServerError, 500, "streaming unsupported")
		return
	}
	after, _ := strconv.ParseInt(c.Query["after"], 10, 64)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	last := after
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		rows := s.queryAll(`SELECT seq,time,COALESCE(level,'') AS level,COALESCE(message,'') AS message,COALESCE(detail,'') AS detail FROM events WHERE task_id=? AND seq>? ORDER BY seq`, taskID, last)
		for _, ev := range rows {
			seq := toInt64(ev["seq"])
			b, _ := json.Marshal(ev)
			fmt.Fprintf(w, "id: %d\nevent: upgrade\ndata: %s\n\n", seq, string(b))
			last = seq
		}
		flusher.Flush()
		t, _ := s.queryOne(`SELECT status FROM tasks WHERE id=?`, taskID)
		st, _ := t["status"].(string)
		if (st == "completed" || st == "failed" || st == "canceled") && len(rows) == 0 {
			fmt.Fprintf(w, "event: done\ndata: {\"status\":%q}\n\n", st)
			flusher.Flush()
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
		}
	}
}
