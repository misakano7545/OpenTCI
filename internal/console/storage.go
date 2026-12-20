package console

import (
	"archive/zip"
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
)

func (s *Server) registerStorageRoutes() {
	s.handle("GET", "/api/logs/check-log-exporting", s.hCheckLogExporting)
	s.handle("GET", "/api/logs/heartbeat", s.hLogHeartbeat)
	s.handle("GET", "/api/logs/progress", s.hLogProgress)
	s.handle("POST", "/api/logs/export", s.hLogExport)
	s.handle("POST", "/api/logs/upload", s.hLogUpload)

	s.handle("GET", "/download", s.hDownload)
	s.handle("POST", "/api/check-file-exists", s.hCheckFileExists)
	s.handle("POST", "/api/file-md5", s.hFileMD5)
	s.handle("POST", "/api/v1/get-download-url", s.hGetDownloadURL)
	s.handle("POST", "/upload", s.hUpload)
	s.handle("POST", "/api/upload-precheck", s.hUploadPrecheck)
	s.handle("POST", "/api/empty-uploads", s.hEmptyUploads)
	s.handle("GET", "/api/sub-dirs", s.hSubDirs)
}

func (s *Server) uploadDir() string { return filepath.Join(s.cfg.DataDir, "uploads", "files") }

func (s *Server) hCheckLogExporting(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.logsMu.Lock()
	st := s.logsExport
	s.logsMu.Unlock()
	common.OK(w, map[string]any{"exporting": st.Exporting, "progress": st.Progress, "taskId": st.TaskID})
}

func (s *Server) hLogHeartbeat(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.logsMu.Lock()
	s.logsExport.LastBeat = common.Now()
	st := s.logsExport
	s.logsMu.Unlock()
	common.OK(w, map[string]any{"exporting": st.Exporting, "progress": st.Progress, "taskId": st.TaskID, "heartbeat": true})
}

func (s *Server) hLogProgress(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.logsMu.Lock()
	st := s.logsExport
	s.logsMu.Unlock()
	common.OK(w, map[string]any{"exporting": st.Exporting, "progress": st.Progress, "taskId": st.TaskID, "path": st.Path})
}

func (s *Server) startLogExport() string {
	s.logsMu.Lock()
	defer s.logsMu.Unlock()
	if s.logsExport.Exporting {
		return s.logsExport.TaskID
	}
	id := common.RandomID(8)
	s.logsExport = logExportState{Exporting: true, Progress: 1, TaskID: id, LastBeat: common.Now()}
	go func() {
		dstDir := filepath.Join(s.cfg.LogDir, "exports")
		_ = os.MkdirAll(dstDir, 0o755)
		dst := filepath.Join(dstDir, fmt.Sprintf("otci-logs-%s-%s.zip", time.Now().Format("20060102-150405"), id))
		f, err := os.Create(dst)
		if err != nil {
			s.logsMu.Lock()
			s.logsExport.Exporting = false
			s.logsExport.Progress = 0
			s.logsMu.Unlock()
			return
		}
		zw := zip.NewWriter(f)
		root := s.cfg.LogDir
		_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
			if err != nil || info == nil || info.IsDir() {
				return nil
			}
			if strings.HasPrefix(path, dstDir) {
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return nil
			}
			hdr, err := zip.FileInfoHeader(info)
			if err != nil {
				return nil
			}
			hdr.Name = filepath.ToSlash(rel)
			hdr.Method = zip.Deflate
			w, err := zw.CreateHeader(hdr)
			if err != nil {
				return nil
			}
			src, err := os.Open(path)
			if err != nil {
				return nil
			}
			_, _ = io.Copy(w, src)
			src.Close()
			return nil
		})
		zw.Close()
		f.Close()
		s.logsMu.Lock()
		s.logsExport.Exporting = false
		s.logsExport.Progress = 100
		s.logsExport.Path = dst
		s.logsExport.LastBeat = common.Now()
		s.logsMu.Unlock()
		s.broadcast("log-export", map[string]any{"taskId": id, "path": dst, "progress": 100})
	}()
	return id
}

func (s *Server) hLogExport(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := s.startLogExport()
	common.OK(w, map[string]any{"taskId": id, "exporting": true})
}

func (s *Server) hLogUpload(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := s.startLogExport()
	target := os.Getenv("OTCI_CSTORE_URL")
	if target == "" {
		common.Fail(w, http.StatusBadRequest, "400010", fmt.Errorf("上传地址未配置（OTCI_CSTORE_URL），日志已在本地打包：taskId=%s", id))
		return
	}
	common.OK(w, map[string]any{"taskId": id, "uploading": true, "target": target})
}

func md5Bytes(b []byte) string {
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:])
}

func (s *Server) hUpload(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name, tmpPath, size, err := saveMultipartFile(r, "file", s.uploadDir())
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400001", err)
		return
	}
	f, err := os.Open(tmpPath)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	h := md5.New()
	_, _ = io.Copy(h, f)
	f.Close()
	sum := hex.EncodeToString(h.Sum(nil))
	id := common.RandomID(12)
	final := filepath.Join(s.uploadDir(), id)
	if err := os.Rename(tmpPath, final); err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	now := common.Now()
	_, err = s.db.Exec(`INSERT INTO upload_files(create_time,update_time,is_deleted,file_id,original_name,size,md5,last_access_at) VALUES (?,?,0,?,?,?,?,?)`,
		now, now, id, name, size, sum, now)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	common.OK(w, map[string]any{"fileId": id, "name": name, "size": size, "md5": sum, "url": "/download?fileId=" + id, "filename": name})
}

func (s *Server) findUpload(by string, arg any) (id, name, md5sum string, size int64, ok bool) {
	var err error
	switch by {
	case "id":
		err = s.db.QueryRow(`SELECT file_id,original_name,COALESCE(md5,''),size FROM upload_files WHERE file_id=? AND is_deleted=0`, arg).Scan(&id, &name, &md5sum, &size)
	case "name":
		err = s.db.QueryRow(`SELECT file_id,original_name,COALESCE(md5,''),size FROM upload_files WHERE original_name=? AND is_deleted=0 ORDER BY id DESC LIMIT 1`, arg).Scan(&id, &name, &md5sum, &size)
	case "md5":
		err = s.db.QueryRow(`SELECT file_id,original_name,COALESCE(md5,''),size FROM upload_files WHERE md5=? AND is_deleted=0 ORDER BY id DESC LIMIT 1`, arg).Scan(&id, &name, &md5sum, &size)
	}
	if err != nil {
		return "", "", "", 0, false
	}
	if arg2, ok2 := arg.(string); ok2 {
		_ = arg2
	}
	return id, name, md5sum, size, true
}

func (s *Server) hDownload(w http.ResponseWriter, r *http.Request, c *Ctx) {
	q := r.URL.Query()
	fileID := common.FirstNonEmpty(q.Get("fileId"), q.Get("id"))
	if fileID != "" {
		if id, name, _, _, ok := s.findUpload("id", fileID); ok {
			s.serveUploadFile(w, r, id, name)
			return
		}
		common.Fail(w, http.StatusNotFound, "404001", errors.New("文件不存在"))
		return
	}
	p := common.FirstNonEmpty(q.Get("path"), q.Get("file"))
	if p == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("path 或 fileId 必填"))
		return
	}
	full, err := safeRel(s.cfg.DataDir, p)
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400001", err)
		return
	}
	if st, err := os.Stat(full); err != nil || st.IsDir() {
		common.Fail(w, http.StatusNotFound, "404001", errors.New("文件不存在"))
		return
	}
	http.ServeFile(w, r, full)
}

func (s *Server) serveUploadFile(w http.ResponseWriter, r *http.Request, id, name string) {
	full := filepath.Join(s.uploadDir(), filepath.Base(id))
	if _, err := os.Stat(full); err != nil {
		common.Fail(w, http.StatusNotFound, "404001", errors.New("文件内容不存在"))
		return
	}
	_, _ = s.db.Exec(`UPDATE upload_files SET last_access_at=? WHERE file_id=?`, common.Now(), id)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, strings.ReplaceAll(name, `"`, "")))
	http.ServeFile(w, r, full)
}

func (s *Server) hCheckFileExists(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := common.FirstNonEmpty(common.Str(c.JSON, "filename"), common.Str(c.JSON, "name"))
	md5v := common.Str(c.JSON, "md5")
	if name != "" {
		if id, _, sum, size, ok := s.findUpload("name", name); ok {
			common.OK(w, map[string]any{"exists": true, "fileId": id, "size": size, "md5": sum, "url": "/download?fileId=" + id})
			return
		}
	}
	if md5v != "" {
		if id, name, sum, size, ok := s.findUpload("md5", md5v); ok {
			common.OK(w, map[string]any{"exists": true, "fileId": id, "name": name, "size": size, "md5": sum, "url": "/download?fileId=" + id})
			return
		}
	}
	common.OK(w, map[string]any{"exists": false})
}

func (s *Server) hFileMD5(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := common.FirstNonEmpty(common.Str(c.JSON, "filename"), common.Str(c.JSON, "path"))
	fileID := common.Str(c.JSON, "fileId")
	if fileID != "" {
		if _, _, sum, _, ok := s.findUpload("id", fileID); ok {
			common.OK(w, map[string]any{"md5": sum, "fileId": fileID})
			return
		}
	}
	if name != "" {
		if _, _, sum, _, ok := s.findUpload("name", name); ok {
			common.OK(w, map[string]any{"md5": sum, "filename": name})
			return
		}
		if full, err := safeRel(s.cfg.DataDir, name); err == nil {
			if sum := md5File(full); sum != "" {
				common.OK(w, map[string]any{"md5": sum, "filename": name})
				return
			}
		}
	}
	common.Fail(w, http.StatusNotFound, "404001", errors.New("文件不存在"))
}

func (s *Server) hGetDownloadURL(w http.ResponseWriter, r *http.Request, c *Ctx) {
	fileID := common.Str(c.JSON, "fileId")
	name := common.FirstNonEmpty(common.Str(c.JSON, "filename"), common.Str(c.JSON, "name"))
	if fileID == "" && name != "" {
		if id, _, _, _, ok := s.findUpload("name", name); ok {
			fileID = id
		}
	}
	u := ""
	if fileID != "" {
		u = "/download?fileId=" + url.QueryEscape(fileID)
	} else if name != "" {
		u = "/download?path=" + url.QueryEscape(name)
	}
	common.OK(w, map[string]any{"url": u, "downloadUrl": u, "fileId": fileID})
}

func (s *Server) hUploadPrecheck(w http.ResponseWriter, r *http.Request, c *Ctx) {
	md5v := common.Str(c.JSON, "md5")
	name := common.FirstNonEmpty(common.Str(c.JSON, "filename"), common.Str(c.JSON, "name"))
	size := int64(common.Int(c.JSON, "size", 0))
	if md5v != "" {
		if id, n, sum, sz, ok := s.findUpload("md5", md5v); ok && (size == 0 || sz == size) {
			common.OK(w, map[string]any{"exists": true, "skipUpload": true, "fileId": id, "name": n, "size": sz, "md5": sum, "url": "/download?fileId=" + id})
			return
		}
	}
	if name != "" && size > 0 {
		row := s.db.QueryRow(`SELECT file_id,COALESCE(md5,''),size FROM upload_files WHERE original_name=? AND size=? AND is_deleted=0 ORDER BY id DESC LIMIT 1`, name, size)
		var id, sum string
		var sz int64
		if row.Scan(&id, &sum, &sz) == nil {
			common.OK(w, map[string]any{"exists": true, "skipUpload": true, "fileId": id, "name": name, "size": sz, "md5": sum, "url": "/download?fileId=" + id})
			return
		}
	}
	common.OK(w, map[string]any{"exists": false, "skipUpload": false})
}

func (s *Server) hEmptyUploads(w http.ResponseWriter, r *http.Request, c *Ctx) {
	n := 0
	entries, _ := os.ReadDir(s.uploadDir())
	for _, e := range entries {
		if !e.IsDir() {
			if os.Remove(filepath.Join(s.uploadDir(), e.Name())) == nil {
				n++
			}
		}
	}
	_, _ = s.db.Exec(`UPDATE upload_files SET is_deleted=1,update_time=? WHERE is_deleted=0`, common.Now())
	common.OK(w, map[string]any{"success": true, "removed": n})
}

func (s *Server) hSubDirs(w http.ResponseWriter, r *http.Request, c *Ctx) {
	root := common.FirstNonEmpty(r.URL.Query().Get("dir"), ".")
	full, err := safeRel(s.cfg.DataDir, root)
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400001", err)
		return
	}
	entries, _ := os.ReadDir(full)
	dirs := []map[string]any{}
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, map[string]any{"name": e.Name(), "path": filepath.ToSlash(filepath.Join(strings.TrimPrefix(filepath.ToSlash(root), "/"), e.Name()))})
		}
	}
	common.OK(w, map[string]any{"dirs": dirs, "total": len(dirs)})
}

var _ = bytes.MinRead
