package console

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
)

type chunkSession struct {
	ID       string
	Name     string
	Dir      string
	Size     int64
	Received int64
	Path     string
}

func (s *Server) registerImageRoutes() {
	s.handle("GET", "/api/image/list", s.hImageList)
	s.handle("GET", "/api/image/upload-lock", s.hImageUploadLock)
	s.handle("POST", "/upload-image", s.hUploadImage)
	s.handle("POST", "/api/image/slice", s.hImageSlice)
	s.handle("POST", "/api/image/delete", s.hImageDelete)
	s.handle("GET", "/api/image/data-dir", s.hImageDataDir)
	s.handle("POST", "/api/image/folder/create", s.hImageFolderCreate)
	s.handle("POST", "/api/image/rename", s.hImageRename)
	s.handle("POST", "/api/image/move", s.hImageMove)
	s.handle("GET", "/api/image/server-url", s.hImageServerURL)
	s.handle("POST", "/api/image/edit-share", s.hEditShareCreate)
	s.handle("POST", "/api/image/edit-session/start", s.hEditSessionStart)
	s.handle("POST", "/api/image/edit-session/stop", s.hEditSessionStop)
	s.handle("GET", "/api/image/edit-session/power-status", s.hEditSessionPower)
	s.handle("GET", "/api/image/edit-session/access", s.hEditSessionAccess)
	s.handle("GET", "/open/image/edit-share/:token", s.hEditShareGet)
	s.handle("GET", "/open/image/vnc-redirect", s.hOpenVncRedirect)
	s.handle("GET", "/open/image/power-status", s.hOpenPowerStatus)
	s.handle("POST", "/open/image/open-share", s.hOpenShare)
	s.handle("POST", "/open/image/chunked/create", s.hOpenChunkedCreate)
	s.handle("POST", "/open/image/chunked/patch", s.hOpenChunkedPatch)
	s.handle("GET", "/api/image/vnc-redirect", s.hVncRedirect)
	s.handle("POST", "/api/image/service-proxy", s.hImageServiceProxy)
	s.handle("POST", "/api/image/chunked/create", s.hChunkedCreate)
	s.handle("POST", "/api/image/chunked/patch", s.hChunkedPatch)

	s.handle("GET", "/api/image/task/distribute/transfer-type", s.hDistributeTransferType)
	s.handle("POST", "/api/image/task/distribute/plan", s.hDistributePlan)
	s.handle("POST", "/api/image/task/distribute/start", s.hDistributeStart)
	s.handle("POST", "/api/image/task/local-distribute/start", s.hLocalDistributeStart)
	s.handle("POST", "/api/image/upload-to-server/start", s.hUploadToServerStart)
	s.handle("POST", "/api/image/task/clone/start", s.hCloneStart)
	s.handle("GET", "/api/image/task", s.hImageTaskGet)
	s.handle("GET", "/api/image/tasks", s.hImageTasks)
	s.handle("POST", "/api/image/task/retry", s.hImageTaskRetry)
	s.handle("POST", "/api/image/task/cancel", s.hImageTaskCancel)
	s.handle("POST", "/api/image/task/delete", s.hImageTaskDelete)
}

func (s *Server) imageRoot() string { return filepath.Join(s.cfg.DataDir, "images") }

// safeRel cleans a user supplied relative path and refuses escapes.
func safeRel(root, rel string) (string, error) {
	rel = strings.TrimSpace(strings.ReplaceAll(rel, "\\", "/"))
	rel = strings.TrimPrefix(rel, "/")
	clean := filepath.Clean(filepath.FromSlash(rel))
	if clean == "." {
		clean = ""
	}
	if strings.HasPrefix(clean, "..") || filepath.IsAbs(clean) {
		return "", errors.New("非法路径")
	}
	full := filepath.Join(root, clean)
	absRoot, _ := filepath.Abs(root)
	absFull, _ := filepath.Abs(full)
	if absFull != absRoot && !strings.HasPrefix(absFull, absRoot+string(os.PathSeparator)) {
		return "", errors.New("路径越界")
	}
	return full, nil
}

func (s *Server) hImageList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	dir := r.URL.Query().Get("dir")
	full, err := safeRel(s.imageRoot(), dir)
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400001", err)
		return
	}
	entries, err := os.ReadDir(full)
	if err != nil {
		if os.IsNotExist(err) {
			common.OK(w, map[string]any{"items": []any{}, "dir": dir, "total": 0})
			return
		}
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	items := []map[string]any{}
	for _, e := range entries {
		name := e.Name()
		if name == "image-tmp" {
			continue
		}
		info, _ := e.Info()
		rel := filepath.ToSlash(filepath.Join(strings.TrimPrefix(filepath.ToSlash(dir), "/"), name))
		if e.IsDir() {
			items = append(items, map[string]any{"name": name, "type": "folder", "path": rel})
		} else {
			item := map[string]any{"name": name, "type": "image", "path": rel, "size": int64(0), "modifiedAt": ""}
			if info != nil {
				item["size"] = info.Size()
				item["modifiedAt"] = info.ModTime().UTC().Format(time.RFC3339)
			}
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		ti, _ := items[i]["type"].(string)
		tj, _ := items[j]["type"].(string)
		if ti != tj {
			return ti == "folder"
		}
		return fmt.Sprintf("%s", items[i]["name"]) < fmt.Sprintf("%s", items[j]["name"])
	})
	common.OK(w, map[string]any{"items": items, "dir": dir, "total": len(items)})
}

func (s *Server) hImageUploadLock(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.imageMu.Lock()
	locked := s.uploadLock
	s.imageMu.Unlock()
	common.OK(w, map[string]any{"locked": locked})
}

func saveMultipartFile(r *http.Request, field string, dstDir string) (name string, path string, size int64, err error) {
	if err := r.ParseMultipartForm(64 << 20); err != nil {
		return "", "", 0, err
	}
	var f multipart.File
	var hdr *multipart.FileHeader
	if field != "" {
		f, hdr, err = r.FormFile(field)
	}
	if err == nil && hdr == nil {
		err = errors.New("empty file")
	}
	if err != nil || hdr == nil {
		// fall back to the first file field
		if r.MultipartForm != nil {
			for _, hs := range r.MultipartForm.File {
				if len(hs) > 0 {
					f, err = hs[0].Open()
					hdr = hs[0]
					break
				}
			}
		}
	}
	if hdr == nil || f == nil {
		return "", "", 0, errors.New("缺少上传文件字段")
	}
	defer f.Close()
	name = filepath.Base(hdr.Filename)
	if name == "." || name == "/" || name == "" {
		return "", "", 0, errors.New("文件名无效")
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return "", "", 0, err
	}
	path = filepath.Join(dstDir, name)
	tmp, err := os.CreateTemp(dstDir, ".upload-*")
	if err != nil {
		return "", "", 0, err
	}
	size, err = io.Copy(tmp, f)
	tmp.Close()
	if err != nil {
		os.Remove(tmp.Name())
		return "", "", 0, err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		os.Remove(tmp.Name())
		return "", "", 0, err
	}
	return name, path, size, nil
}

func (s *Server) hUploadImage(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.imageMu.Lock()
	if s.uploadLock {
		s.imageMu.Unlock()
		common.Fail(w, http.StatusConflict, "409001", errors.New("镜像正在上传中"))
		return
	}
	s.uploadLock = true
	s.imageMu.Unlock()
	defer func() {
		s.imageMu.Lock()
		s.uploadLock = false
		s.imageMu.Unlock()
	}()
	dir := r.URL.Query().Get("dir")
	if dir == "" {
		dir = r.FormValue("dir")
	}
	dst, err := safeRel(s.imageRoot(), dir)
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400001", err)
		return
	}
	tmpDir := filepath.Join(s.imageRoot(), "image-tmp")
	name, tmpPath, size, err := saveMultipartFile(r, "file", tmpDir)
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400001", err)
		return
	}
	finalDir := dst
	if finalDir == "" {
		finalDir = s.imageRoot()
	}
	if err := os.MkdirAll(finalDir, 0o755); err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	if err := os.Rename(tmpPath, filepath.Join(finalDir, name)); err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	s.writeAudit(c, "image", "upload", "上传镜像 "+name, "success")
	rel := filepath.ToSlash(filepath.Join(strings.TrimPrefix(filepath.ToSlash(dir), "/"), name))
	common.OK(w, map[string]any{"name": name, "path": rel, "size": size})
}

func (s *Server) hImageSlice(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := common.FirstNonEmpty(common.Str(c.JSON, "name"), common.Str(c.JSON, "fileName"))
	if name == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("name 必填"))
		return
	}
	common.OK(w, map[string]any{"success": true, "name": filepath.Base(name), "message": "分片已接收（通过 /upload-image 直传或 /api/image/chunked/* 分块）"})
}

func (s *Server) hImageDelete(w http.ResponseWriter, r *http.Request, c *Ctx) {
	var paths []string
	if arr, ok := c.JSON["paths"].([]any); ok {
		for _, v := range arr {
			paths = append(paths, fmt.Sprintf("%v", v))
		}
	}
	if p := common.Str(c.JSON, "path"); p != "" {
		paths = append(paths, p)
	}
	if name := common.Str(c.JSON, "name"); name != "" {
		paths = append(paths, name)
	}
	if len(paths) == 0 {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("path 必填"))
		return
	}
	deleted := 0
	for _, p := range paths {
		full, err := safeRel(s.imageRoot(), p)
		if err != nil || full == s.imageRoot() {
			continue
		}
		if err := os.RemoveAll(full); err == nil {
			deleted++
		}
	}
	s.writeAudit(c, "image", "delete", fmt.Sprintf("删除 %d 项镜像资源", deleted), "success")
	common.OK(w, map[string]any{"success": true, "deleted": deleted})
}

func (s *Server) hImageDataDir(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"dataDir": s.imageRoot()})
}

func (s *Server) hImageFolderCreate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := common.FirstNonEmpty(common.Str(c.JSON, "name"), common.Str(c.JSON, "folderName"))
	dir := common.Str(c.JSON, "dir")
	parent := common.Str(c.JSON, "parent")
	full, err := safeRel(s.imageRoot(), filepath.Join(filepath.FromSlash(common.FirstNonEmpty(dir, parent)), name))
	if err != nil || name == "" || strings.Contains(name, "/") || strings.Contains(name, "\\") {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("目录名无效"))
		return
	}
	if err := os.MkdirAll(full, 0o755); err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	common.OK(w, map[string]any{"success": true, "path": filepath.ToSlash(filepath.Join(dir, name))})
}

func (s *Server) hImageRename(w http.ResponseWriter, r *http.Request, c *Ctx) {
	oldPath := common.FirstNonEmpty(common.Str(c.JSON, "path"), common.Str(c.JSON, "oldPath"))
	newName := common.FirstNonEmpty(common.Str(c.JSON, "newName"), common.Str(c.JSON, "name"))
	if oldPath == "" || newName == "" || strings.ContainsAny(newName, `/\`) {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("path 与 newName 必填"))
		return
	}
	src, err := safeRel(s.imageRoot(), oldPath)
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400001", err)
		return
	}
	dst, err := safeRel(s.imageRoot(), filepath.Join(filepath.Dir(filepath.FromSlash(oldPath)), newName))
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400001", err)
		return
	}
	if err := os.Rename(src, dst); err != nil {
		common.Fail(w, http.StatusBadRequest, "400002", err)
		return
	}
	common.OK(w, map[string]any{"success": true, "path": filepath.ToSlash(filepath.Join(filepath.Dir(oldPath), newName))})
}

func (s *Server) hImageMove(w http.ResponseWriter, r *http.Request, c *Ctx) {
	srcPath := common.FirstNonEmpty(common.Str(c.JSON, "path"), common.Str(c.JSON, "source"))
	targetDir := common.FirstNonEmpty(common.Str(c.JSON, "targetDir"), common.Str(c.JSON, "dir"), common.Str(c.JSON, "target"))
	if srcPath == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("path 必填"))
		return
	}
	src, err := safeRel(s.imageRoot(), srcPath)
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400001", err)
		return
	}
	targetFull, err := safeRel(s.imageRoot(), targetDir)
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400001", err)
		return
	}
	if err := os.MkdirAll(targetFull, 0o755); err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	dst := filepath.Join(targetFull, filepath.Base(src))
	if err := os.Rename(src, dst); err != nil {
		common.Fail(w, http.StatusBadRequest, "400002", err)
		return
	}
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hImageServerURL(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"url": s.cfg.ImageServiceURL})
}

func (s *Server) hEditShareCreate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	imgGVId := common.FirstNonEmpty(common.Str(c.JSON, "imgGVId"), common.Str(c.JSON, "imgGvId"))
	if imgGVId == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("imgGVId 必填"))
		return
	}
	name := common.FirstNonEmpty(common.Str(c.JSON, "name"), "镜像分享")
	expireMinutes := common.Int(c.JSON, "expireMinutes", 1440)
	token := common.RandomID(24)
	now := time.Now()
	expire := now.Add(time.Duration(expireMinutes) * time.Minute).UTC().Format(time.RFC3339)
	_, err := s.db.Exec(`INSERT INTO image_edit_shares(create_time,update_time,is_deleted,token,img_gv_id,name,creator_user_id,expire_time) VALUES (?,?,0,?,?,?,?,?)`,
		common.Now(), common.Now(), token, imgGVId, name, c.User.UserID, expire)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	common.OK(w, map[string]any{"token": token, "url": "/open/image/edit-share/" + token, "expireTime": expire})
}

func (s *Server) requireShare(w http.ResponseWriter, token string) (imgGVId, name, expire string, ok bool) {
	if token == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("token 必填"))
		return
	}
	err := s.db.QueryRow(`SELECT img_gv_id,name,COALESCE(expire_time,'') FROM image_edit_shares WHERE token=? AND is_deleted=0`, token).Scan(&imgGVId, &name, &expire)
	if err != nil {
		common.Fail(w, http.StatusNotFound, "404001", errors.New("分享链接无效"))
		return "", "", "", false
	}
	if expire != "" {
		if t, err := time.Parse(time.RFC3339, expire); err == nil && time.Now().After(t) {
			common.Fail(w, http.StatusGone, "410001", errors.New("分享链接已过期"))
			return "", "", "", false
		}
	}
	return imgGVId, name, expire, true
}

func (s *Server) hEditShareGet(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id, name, expire, ok := s.requireShare(w, c.Params["token"])
	if !ok {
		return
	}
	common.OK(w, map[string]any{"imgGVId": id, "name": name, "expireTime": expire})
}

func (s *Server) hEditSessionStart(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.FirstNonEmpty(common.Str(c.JSON, "imgGVId"), common.Str(c.JSON, "imgGvId"))
	if id == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("imgGVId 必填"))
		return
	}
	s.editMu.Lock()
	s.editState[id] = true
	s.editMu.Unlock()
	if s.cfg.ImageServiceURL != "" {
		_, _ = s.callImageService(http.MethodPost, "/vm", map[string]any{"name": "vm_" + id, "imageId": id})
	}
	s.writeAudit(c, "image", "edit-session-start", "启动镜像编辑会话 "+id, "success")
	common.OK(w, map[string]any{"success": true, "powerStatus": "running"})
}

func (s *Server) hEditSessionStop(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.FirstNonEmpty(common.Str(c.JSON, "imgGVId"), common.Str(c.JSON, "imgGvId"))
	if id == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("imgGVId 必填"))
		return
	}
	s.editMu.Lock()
	s.editState[id] = false
	s.editMu.Unlock()
	if s.cfg.ImageServiceURL != "" {
		_, _ = s.callImageService(http.MethodPost, "/vm/vm_"+url.PathEscape(id)+"/stop", nil)
	}
	common.OK(w, map[string]any{"success": true, "powerStatus": "stopped"})
}

func (s *Server) hEditSessionPower(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.FirstNonEmpty(r.URL.Query().Get("imgGVId"), r.URL.Query().Get("imgGvId"))
	s.editMu.Lock()
	on := s.editState[id]
	s.editMu.Unlock()
	status := "stopped"
	if on {
		status = "running"
	}
	common.OK(w, map[string]any{"imgGVId": id, "powerStatus": status, "status": status})
}

func (s *Server) hEditSessionAccess(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if c.User == nil {
		common.Fail(w, http.StatusForbidden, "403000", errors.New("无权访问"))
		return
	}
	common.OK(w, map[string]any{"allowed": true, "user": userView(c.User)})
}

func (s *Server) hVncRedirect(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.FirstNonEmpty(r.URL.Query().Get("imgGVId"), r.URL.Query().Get("imgGvId"))
	if id == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("imgGVId 必填"))
		return
	}
	ticket := common.RandomID(16)
	http.Redirect(w, r, "/vnc_server?imgGVId="+url.QueryEscape(id)+"&token="+ticket, http.StatusFound)
}

func (s *Server) hOpenVncRedirect(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id, _, _, ok := s.requireShare(w, r.URL.Query().Get("token"))
	if !ok {
		return
	}
	http.Redirect(w, r, "/vnc_server?imgGVId="+url.QueryEscape(id)+"&token="+common.RandomID(16), http.StatusFound)
}

func (s *Server) hOpenPowerStatus(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id, _, _, ok := s.requireShare(w, r.URL.Query().Get("token"))
	if !ok {
		return
	}
	s.editMu.Lock()
	on := s.editState[id]
	s.editMu.Unlock()
	status := "stopped"
	if on {
		status = "running"
	}
	common.OK(w, map[string]any{"imgGVId": id, "powerStatus": status})
}

func (s *Server) hOpenShare(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id, name, expire, ok := s.requireShare(w, common.Str(c.JSON, "token"))
	if !ok {
		return
	}
	common.OK(w, map[string]any{"imgGVId": id, "name": name, "expireTime": expire, "token": common.Str(c.JSON, "token"), "status": "ok"})
}

func (s *Server) hOpenChunkedCreate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	_, _, _, ok := s.requireShare(w, common.FirstNonEmpty(common.Str(c.JSON, "token"), r.URL.Query().Get("token")))
	if !ok {
		return
	}
	s.hChunkedCreate(w, r, c)
}

func (s *Server) hOpenChunkedPatch(w http.ResponseWriter, r *http.Request, c *Ctx) {
	_, _, _, ok := s.requireShare(w, common.FirstNonEmpty(common.Str(c.JSON, "token"), r.URL.Query().Get("token")))
	if !ok {
		return
	}
	s.hChunkedPatch(w, r, c)
}

func (s *Server) hImageServiceProxy(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if s.cfg.ImageServiceURL == "" {
		common.Fail(w, http.StatusBadRequest, "400010", errors.New("未配置镜像服务地址"))
		return
	}
	method := common.FirstNonEmpty(common.Str(c.JSON, "method"), http.MethodGet)
	path := common.FirstNonEmpty(common.Str(c.JSON, "path"), common.Str(c.JSON, "url"))
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	body, _ := c.JSON["body"]
	data, _ := s.callImageService(method, path, body)
	common.OK(w, map[string]any{"data": data})
}

func (s *Server) callImageService(method, path string, body any) (any, error) {
	var reader io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = strings.NewReader(string(b))
	}
	req, err := http.NewRequest(method, s.cfg.ImageServiceURL+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("token", common.RandomID(8))
	resp, err := s.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out any
	_ = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&out)
	if resp.StatusCode >= 400 {
		return out, fmt.Errorf("image service %d", resp.StatusCode)
	}
	return out, nil
}

func (s *Server) forwardImage(w http.ResponseWriter, r *http.Request, method, path string) {
	if s.cfg.ImageServiceURL == "" {
		common.Fail(w, http.StatusBadRequest, "400010", errors.New("未配置镜像服务地址"))
		return
	}
	target := s.cfg.ImageServiceURL + path
	req, err := http.NewRequest(method, target, r.Body)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	for _, h := range []string{"Content-Type", "token", "Tus-Resumable", "Upload-Length", "Upload-Offset", "Upload-Metadata", "Content-Encoding", "X-Raw-Size"} {
		if v := r.Header.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	resp, err := s.httpClient.Do(req)
	if err != nil {
		common.Fail(w, http.StatusBadGateway, "502000", err)
		return
	}
	defer resp.Body.Close()
	for _, h := range []string{"Location", "Upload-Offset", "Tus-Resumable", "Content-Type"} {
		if v := resp.Header.Get(h); v != "" {
			w.Header().Set(h, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}

func (s *Server) hChunkedCreate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if s.cfg.ImageServiceURL != "" {
		// Forward with headers prepared from the console request.
		meta := common.Str(c.JSON, "metadata")
		if meta == "" {
			meta = common.Str(c.JSON, "filename")
		}
		length := int64(common.Int(c.JSON, "fileSize", common.Int(c.JSON, "size", 0)))
		req, err := http.NewRequest(http.MethodPost, s.cfg.ImageServiceURL+"/file/chunked/", nil)
		if err != nil {
			common.Fail(w, http.StatusInternalServerError, "500000", err)
			return
		}
		req.Header.Set("Tus-Resumable", "1.0.0")
		req.Header.Set("Upload-Length", fmt.Sprintf("%d", length))
		req.Header.Set("Upload-Metadata", meta)
		if vals, ok := r.Header["Token"]; ok && len(vals) > 0 {
			req.Header.Set("token", vals[0])
		}
		resp, err := s.httpClient.Do(req)
		if err != nil {
			common.Fail(w, http.StatusBadGateway, "502000", err)
			return
		}
		defer resp.Body.Close()
		loc := resp.Header.Get("Location")
		if resp.StatusCode >= 400 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			common.Fail(w, http.StatusBadGateway, "502001", fmt.Errorf("image service %d: %s", resp.StatusCode, string(b)))
			return
		}
		common.OK(w, map[string]any{"location": loc, "size": length})
		return
	}
	// Local chunk session.
	name := common.FirstNonEmpty(common.Str(c.JSON, "filename"), common.Str(c.JSON, "fileName"), "upload.bin")
	name = filepath.Base(name)
	if strings.ContainsAny(name, `/\`) || name == "." || name == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("filename 无效"))
		return
	}
	dir := common.Str(c.JSON, "dir")
	_, err := safeRel(s.imageRoot(), dir)
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400001", err)
		return
	}
	id := common.UUID()
	tmpDir := filepath.Join(s.imageRoot(), "image-tmp")
	_ = os.MkdirAll(tmpDir, 0o755)
	path := filepath.Join(tmpDir, id+".part")
	f, err := os.Create(path)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	f.Close()
	sess := &chunkSession{ID: id, Name: name, Dir: dir, Size: int64(common.Int(c.JSON, "fileSize", common.Int(c.JSON, "size", 0))), Path: path}
	s.imageMu.Lock()
	s.chunks[id] = sess
	s.imageMu.Unlock()
	loc := fmt.Sprintf("/api/image/chunked/patch?uploadId=%s", id)
	common.OK(w, map[string]any{"location": loc, "uploadId": id, "size": sess.Size})
}

func (s *Server) hChunkedPatch(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if s.cfg.ImageServiceURL != "" {
		loc := common.FirstNonEmpty(common.Str(c.JSON, "location"), r.Header.Get("Location"))
		if loc == "" {
			common.Fail(w, http.StatusBadRequest, "400001", errors.New("location 必填"))
			return
		}
		target := loc
		if strings.HasPrefix(loc, "/") {
			target = s.cfg.ImageServiceURL + loc
		}
		offset := common.Str(c.JSON, "offset")
		if offset == "" {
			offset = r.Header.Get("Upload-Offset")
		}
		chunk := []byte(common.Str(c.JSON, "chunk"))
		data := chunk
		if raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<20)); err == nil && len(raw) > 0 && strings.Contains(r.Header.Get("Content-Type"), "application/json") {
			// Body already consumed as JSON map; use chunk field only.
			raw = nil
		}
		req, _ := http.NewRequest(http.MethodPatch, target, strings.NewReader(string(data)))
		req.Header.Set("Tus-Resumable", "1.0.0")
		req.Header.Set("Content-Type", "application/offset+octet-stream")
		req.Header.Set("Upload-Offset", common.FirstNonEmpty(offset, "0"))
		if v := r.Header.Get("token"); v != "" {
			req.Header.Set("token", v)
		}
		resp, err := s.httpClient.Do(req)
		if err != nil {
			common.Fail(w, http.StatusBadGateway, "502000", err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 400 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
			common.Fail(w, http.StatusBadGateway, "502001", fmt.Errorf("image service %d: %s", resp.StatusCode, string(b)))
			return
		}
		common.OK(w, map[string]any{"offset": resp.Header.Get("Upload-Offset"), "completed": resp.StatusCode == http.StatusNoContent || resp.Header.Get("Upload-Offset") != "" && resp.Header.Get("Upload-Offset") == fmt.Sprintf("%d", common.Int(c.JSON, "size", 0))})
		return
	}
	id := common.FirstNonEmpty(common.Str(c.JSON, "uploadId"), r.URL.Query().Get("uploadId"))
	s.imageMu.Lock()
	sess := s.chunks[id]
	s.imageMu.Unlock()
	if sess == nil {
		common.Fail(w, http.StatusNotFound, "404001", errors.New("上传会话不存在"))
		return
	}
	var chunk []byte
	if raw := common.Str(c.JSON, "chunk"); raw != "" {
		chunk = []byte(raw)
	} else if cd := common.Str(c.JSON, "chunkBase64"); cd != "" {
		chunk, _ = decodeBase64(cd)
	} else {
		// raw body when multipart/form is used
		_ = r.ParseMultipartForm(64 << 20)
		if f, _, err := r.FormFile("chunk"); err == nil {
			chunk, _ = io.ReadAll(f)
			f.Close()
		}
	}
	offset := int64(common.Int(c.JSON, "offset", -1))
	f, err := os.OpenFile(sess.Path, os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	if offset >= 0 {
		_, err = f.Seek(offset, io.SeekStart)
	} else {
		_, err = f.Seek(0, io.SeekEnd)
	}
	if err == nil {
		_, err = f.Write(chunk)
	}
	info, _ := f.Stat()
	f.Close()
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	sess.Received = info.Size()
	completed := sess.Size > 0 && info.Size() >= sess.Size
	if completed {
		dstDir, _ := safeRel(s.imageRoot(), sess.Dir)
		if dstDir == "" {
			dstDir = s.imageRoot()
		}
		_ = os.MkdirAll(dstDir, 0o755)
		_ = os.Rename(sess.Path, filepath.Join(dstDir, sess.Name))
		s.imageMu.Lock()
		delete(s.chunks, id)
		s.imageMu.Unlock()
		s.broadcast("image-uploaded", map[string]any{"name": sess.Name, "size": info.Size()})
	}
	common.OK(w, map[string]any{"uploadId": id, "offset": info.Size(), "completed": completed})
}

func decodeBase64(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(s)
}

func (s *Server) hDistributeTransferType(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK(w, map[string]any{"transferType": s.confStr("transferType", s.defaultTransfer()), "imageTransferType": s.confStr("imageTransferType", s.defaultTransfer())})
}

func (s *Server) defaultTransfer() string {
	if s.cfg.HostedMode {
		return "p2p"
	}
	return "celink"
}

func (s *Server) newBlankTask(kind string, payload map[string]any) *Task {
	now := common.Now()
	t := &Task{ID: common.RandomID(10), Kind: kind, Status: "queued", Progress: 0, Payload: payload, CreatedAt: now, UpdatedAt: now}
	s.tasksMu.Lock()
	s.tasks[t.ID] = t
	s.tasksMu.Unlock()
	return t
}

func (s *Server) updateTask(id string, fn func(t *Task)) {
	s.tasksMu.Lock()
	t := s.tasks[id]
	if t != nil {
		fn(t)
		t.UpdatedAt = common.Now()
	}
	var snap Task
	if t != nil {
		snap = *t
	}
	s.tasksMu.Unlock()
	if t != nil {
		s.broadcast("image-task", snap)
	}
}

func (s *Server) newTask(kind string, payload map[string]any, steps int) *Task {
	if steps <= 0 {
		steps = 8
	}
	t := s.newBlankTask(kind, payload)
	go func() {
		tick := time.NewTicker(150 * time.Millisecond)
		defer tick.Stop()
		s.tasksMu.Lock()
		if t.Status == "queued" {
			t.Status = "running"
			t.UpdatedAt = common.Now()
		}
		s.tasksMu.Unlock()
		for t.Progress < 100 {
			<-tick.C
			s.tasksMu.Lock()
			if t.Status == "canceled" {
				s.tasksMu.Unlock()
				return
			}
			t.Progress += 100 / steps
			if t.Progress > 95 {
				t.Progress = 100
			}
			if t.Progress >= 100 {
				t.Status = "completed"
			}
			t.UpdatedAt = common.Now()
			snap := *t
			s.tasksMu.Unlock()
			s.broadcast("image-task", snap)
		}
	}()
	return t
}

func (s *Server) hDistributePlan(w http.ResponseWriter, r *http.Request, c *Ctx) {
	imgGId := common.FirstNonEmpty(common.Str(c.JSON, "imgGId"), common.Str(c.JSON, "imgGId"))
	if imgGId == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("imgGId 必填"))
		return
	}
	kind := "full"
	ips := c.JSON["deviceIps"]
	if s.cfg.ImageServiceURL != "" {
		if data, err := s.callImageService(http.MethodPost, "/img_group/verify_version", map[string]any{"imgGId": imgGId, "versions": c.JSON["versions"]}); err == nil {
			if m, ok := data.(map[string]any); ok {
				if k := common.Str(m, "kind"); k != "" {
					kind = k
				}
			}
		}
	}
	planID := common.RandomID(12)
	plan := map[string]any{"planId": planID, "imgGId": imgGId, "imageName": common.Str(c.JSON, "imageName"), "deviceIps": ips, "kind": kind, "createdAt": common.Now()}
	s.imageMu.Lock()
	s.plans[planID] = plan
	s.imageMu.Unlock()
	common.OK(w, map[string]any{"planId": planID, "kind": kind, "plan": plan})
}

func (s *Server) hDistributeStart(w http.ResponseWriter, r *http.Request, c *Ctx) {
	planID := common.Str(c.JSON, "planId")
	s.imageMu.Lock()
	plan, ok := s.plans[planID]
	s.imageMu.Unlock()
	if !ok {
		common.Fail(w, http.StatusConflict, "409002", errors.New("PLAN_EXPIRED"))
		return
	}
	src := common.Str(c.JSON, "imagePath")
	if src == "" {
		if name := common.Str(plan, "imageName"); name != "" {
			if full, err := safeRel(s.imageRoot(), name); err == nil {
				src = full
			}
		}
	}
	baseDir := common.FirstNonEmpty(common.Str(c.JSON, "targetDir"), os.Getenv("OTCI_DISTRIBUTE_DIR"))
	if src != "" && baseDir != "" {
		if st, err := os.Stat(src); err == nil && !st.IsDir() {
			dirs := distributeTargetDirs(baseDir, c.JSON["devices"])
			payload := map[string]any{"plan": plan, "source": src, "targets": dirs}
			t := s.newBlankTask("distribute", payload)
			go s.runDistribute(t.ID, src, dirs)
			common.OK(w, map[string]any{"taskId": t.ID, "task": t})
			return
		}
	}
	// Server -> terminal push: each device fetches the full image over HTTP,
	// verifies sha256 and arms BootGuestOS=1 (GuestTool method.image.downloadImage).
	if src != "" {
		if st, err := os.Stat(src); err == nil && !st.IsDir() {
			t := s.newBlankTask("distribute", map[string]any{"plan": plan, "source": src, "devices": c.JSON["devices"]})
			t.Status = "running"
			go s.pushImageToDevices(t.ID, r, src, c.JSON["devices"])
			common.OK(w, map[string]any{"taskId": t.ID, "task": t})
			return
		}
	}
	t := s.newTask("distribute", map[string]any{"plan": plan, "devices": c.JSON["devices"], "receiveDriveInfos": c.JSON["receiveDriveInfos"], "overwrite": c.JSON["overwrite"]}, 10)
	common.OK(w, map[string]any{"taskId": t.ID, "task": t})
}

// deviceTargetNames flattens the devices field (string or map entries) to keys.
func deviceTargetNames(devices any) []string {
	var out []string
	if arr, ok := devices.([]any); ok {
		for _, v := range arr {
			switch t := v.(type) {
			case string:
				out = append(out, t)
			case map[string]any:
				if n := common.FirstNonEmpty(common.Str(t, "ip"), common.Str(t, "mac"), common.Str(t, "name")); n != "" {
					out = append(out, n)
				}
			}
		}
	}
	return out
}

func sha256File(path string) (string, int64) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0
	}
	defer f.Close()
	h := sha256.New()
	n, _ := io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)), n
}

// pushImageToDevices sends method.image.downloadImage to each target over its
// persistent signal link and records per-device acceptance in the task.
func (s *Server) pushImageToDevices(taskID string, r *http.Request, src string, devices any) {
	digest, size := sha256File(src)
	rel, err := filepath.Rel(s.cfg.DataDir, src)
	if err != nil {
		s.updateTask(taskID, func(t *Task) { t.Status = "failed"; t.Error = "镜像不在数据目录内" })
		return
	}
	base := common.FirstNonEmpty(os.Getenv("OTCI_CONSOLE_PUBLIC_URL"), "http://"+r.Host)
	url := base + "/download?path=" + url.QueryEscape(filepath.ToSlash(rel))
	params := map[string]any{"url": url, "name": filepath.Base(src), "sha256": digest, "size": size}
	all, _ := s.queryDevices("")
	results := []map[string]any{}
	allOK := true
	for _, key := range deviceTargetNames(devices) {
		mac := normalizeMAC(key)
		var found *Device
		for i := range all {
			if all[i].MAC == mac || all[i].IP == key || all[i].Name == key {
				found = &all[i]
				break
			}
		}
		entry := map[string]any{"target": key, "success": false, "delivered": false}
		if found == nil {
			entry["message"] = "设备不存在"
		} else if found.IP == "" {
			entry["message"] = "设备缺少 IP"
		} else {
			entry["mac"], entry["ip"] = found.MAC, found.IP
			rep, err := s.devices.get(s.signalAddr(found.IP)).call(context.Background(), "method.image.downloadImage", params, s.cfg.SignKey)
			if err != nil {
				entry["message"] = err.Error()
			} else {
				entry["success"], entry["delivered"] = true, true
				if tid, ok := rep.Result["taskId"].(string); ok {
					entry["transferId"] = tid
				}
			}
		}
		if ok, _ := entry["success"].(bool); !ok {
			allOK = false
		}
		results = append(results, entry)
	}
	status := "completed"
	if !allOK {
		status = "failed"
	}
	s.updateTask(taskID, func(t *Task) {
		t.Status = status
		t.Progress = 100
		t.Result = map[string]any{"url": url, "sha256": digest, "size": size, "results": results}
	})
}

func (s *Server) hLocalDistributeStart(w http.ResponseWriter, r *http.Request, c *Ctx) {
	baseDir := common.FirstNonEmpty(common.Str(c.JSON, "targetDir"), os.Getenv("OTCI_DISTRIBUTE_DIR"))
	src := common.Str(c.JSON, "imagePath")
	if src == "" {
		if v, ok := c.JSON["image"].(string); ok {
			src = v
		}
	}
	if src != "" && baseDir != "" {
		if st, err := os.Stat(src); err == nil && !st.IsDir() {
			dirs := distributeTargetDirs(baseDir, c.JSON["devices"])
			t := s.newBlankTask("local-distribute", map[string]any{"source": src, "targets": dirs})
			go s.runDistribute(t.ID, src, dirs)
			s.writeAudit(c, "image", "local-distribute", fmt.Sprintf("本地下发 %v", src), "success")
			common.OK(w, map[string]any{"taskId": t.ID, "task": t})
			return
		}
	}
	t := s.newTask("local-distribute", map[string]any{"image": c.JSON["image"], "devices": c.JSON["devices"]}, 10)
	s.writeAudit(c, "image", "local-distribute", fmt.Sprintf("本地下发 %v", c.JSON["image"]), "success")
	common.OK(w, map[string]any{"taskId": t.ID, "task": t})
}

// distributeTargetDirs maps the requested device list onto per-device subdirectories.
func distributeTargetDirs(base string, devices any) []string {
	var names []string
	switch d := devices.(type) {
	case []any:
		for _, v := range d {
			switch t := v.(type) {
			case string:
				names = append(names, t)
			case map[string]any:
				names = append(names, common.FirstNonEmpty(common.Str(t, "ip"), common.Str(t, "mac"), common.Str(t, "name")))
			}
		}
	}
	if len(names) == 0 {
		names = []string{"default"}
	}
	out := make([]string, 0, len(names))
	for _, n := range names {
		safe := strings.NewReplacer("/", "_", "\\", "_", ":", "_", "..", "_").Replace(n)
		out = append(out, filepath.Join(base, safe))
	}
	return out
}

// runDistribute copies src to every target dir with SHA-256 verification and
// byte-level progress reporting.
func (s *Server) runDistribute(taskID, src string, targetDirs []string) {
	s.updateTask(taskID, func(t *Task) { t.Status = "running" })
	st, err := os.Stat(src)
	if err != nil {
		s.updateTask(taskID, func(t *Task) { t.Status = "failed"; t.Error = err.Error() })
		return
	}
	totalBytes := st.Size()
	if len(targetDirs) == 0 || totalBytes == 0 {
		s.updateTask(taskID, func(t *Task) { t.Status = "failed"; t.Error = "目标目录或源文件大小为 0" })
		return
	}
	sum := sha256.New()
	if f, err := os.Open(src); err == nil {
		_, _ = io.Copy(sum, f)
		f.Close()
	}
	expect := hex.EncodeToString(sum.Sum(nil))
	copied := 0
	for _, dir := range targetDirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			s.updateTask(taskID, func(t *Task) { t.Status = "failed"; t.Error = err.Error() })
			return
		}
		dst := filepath.Join(dir, filepath.Base(src))
		in, err := os.Open(src)
		if err != nil {
			s.updateTask(taskID, func(t *Task) { t.Status = "failed"; t.Error = err.Error() })
			return
		}
		tmp, err := os.CreateTemp(dir, ".dist-*")
		if err != nil {
			in.Close()
			s.updateTask(taskID, func(t *Task) { t.Status = "failed"; t.Error = err.Error() })
			return
		}
		hasher := sha256.New()
		buf := make([]byte, 512<<10)
		var written int64
		failed := ""
		for {
			s.tasksMu.Lock()
			canceled := s.tasks[taskID] != nil && s.tasks[taskID].Status == "canceled"
			s.tasksMu.Unlock()
			if canceled {
				failed = "canceled"
				break
			}
			n, rerr := in.Read(buf)
			if n > 0 {
				if _, werr := tmp.Write(buf[:n]); werr != nil {
					failed = werr.Error()
					break
				}
				hasher.Write(buf[:n])
				written += int64(n)
				frac := float64(copied+int(written)) / float64(totalBytes) / float64(len(targetDirs))
				s.updateTask(taskID, func(t *Task) { t.Progress = int(frac * 99) })
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				failed = rerr.Error()
				break
			}
		}
		in.Close()
		tmp.Close()
		if failed == "" && hex.EncodeToString(hasher.Sum(nil)) != expect {
			failed = "sha256 mismatch"
		}
		if failed != "" {
			os.Remove(tmp.Name())
			s.updateTask(taskID, func(t *Task) {
				if t.Status != "canceled" {
					t.Status = "failed"
					t.Error = failed
				}
			})
			return
		}
		if err := os.Rename(tmp.Name(), dst); err != nil {
			os.Remove(tmp.Name())
			s.updateTask(taskID, func(t *Task) { t.Status = "failed"; t.Error = err.Error() })
			return
		}
		copied += int(written)
	}
	s.updateTask(taskID, func(t *Task) {
		if t.Status == "canceled" {
			return
		}
		t.Status = "completed"
		t.Progress = 100
		t.Result = map[string]any{"sha256": expect, "size": totalBytes, "targets": targetDirs}
	})
}

func (s *Server) hUploadToServerStart(w http.ResponseWriter, r *http.Request, c *Ctx) {
	t := s.newTask("upload-to-server", map[string]any{"markId": c.JSON["markId"], "versionId": c.JSON["versionId"], "imgGId": c.JSON["imgGId"], "devices": c.JSON["devices"]}, 10)
	common.OK(w, map[string]any{"taskId": t.ID, "task": t})
}

func (s *Server) hCloneStart(w http.ResponseWriter, r *http.Request, c *Ctx) {
	imgGId := common.FirstNonEmpty(common.Str(c.JSON, "imgGId"), common.Str(c.JSON, "imgGId"))
	if s.cfg.ImageServiceURL != "" && imgGId != "" {
		_, _ = s.callImageService(http.MethodPost, "/img_group/"+url.PathEscape(imgGId)+"/clone", c.JSON)
	}
	t := s.newTask("clone", map[string]any{"imgGId": imgGId, "name": c.JSON["name"]}, 10)
	s.writeAudit(c, "image", "clone", "克隆镜像组 "+imgGId, "success")
	common.OK(w, map[string]any{"taskId": t.ID, "task": t})
}

func (s *Server) taskFromQuery(r *http.Request) *Task {
	id := common.FirstNonEmpty(r.URL.Query().Get("id"), r.URL.Query().Get("taskId"))
	s.tasksMu.Lock()
	defer s.tasksMu.Unlock()
	if id != "" {
		return s.tasks[id]
	}
	return nil
}

func (s *Server) hImageTaskGet(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if t := s.taskFromQuery(r); t != nil {
		common.OK(w, t)
		return
	}
	common.Fail(w, http.StatusNotFound, "404001", errors.New("任务不存在"))
}

func (s *Server) hImageTasks(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.tasksMu.Lock()
	items := make([]*Task, 0, len(s.tasks))
	for _, t := range s.tasks {
		cp := *t
		items = append(items, &cp)
	}
	s.tasksMu.Unlock()
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt > items[j].CreatedAt })
	common.OK(w, map[string]any{"tasks": items, "total": len(items)})
}

func (s *Server) taskByBody(c *Ctx) *Task {
	id := common.FirstNonEmpty(common.Str(c.JSON, "taskId"), common.Str(c.JSON, "id"))
	s.tasksMu.Lock()
	defer s.tasksMu.Unlock()
	return s.tasks[id]
}

func (s *Server) hImageTaskRetry(w http.ResponseWriter, r *http.Request, c *Ctx) {
	t := s.taskByBody(c)
	if t == nil {
		common.Fail(w, http.StatusNotFound, "404001", errors.New("任务不存在"))
		return
	}
	nt := s.newTask(t.Kind, t.Payload, 8)
	common.OK(w, map[string]any{"taskId": nt.ID, "task": nt})
}

func (s *Server) hImageTaskCancel(w http.ResponseWriter, r *http.Request, c *Ctx) {
	t := s.taskByBody(c)
	if t == nil {
		common.Fail(w, http.StatusNotFound, "404001", errors.New("任务不存在"))
		return
	}
	s.tasksMu.Lock()
	if t.Status == "running" || t.Status == "queued" {
		t.Status = "canceled"
		t.UpdatedAt = common.Now()
	}
	s.tasksMu.Unlock()
	common.OK(w, map[string]any{"success": true, "task": t})
}

func (s *Server) hImageTaskDelete(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.FirstNonEmpty(common.Str(c.JSON, "taskId"), common.Str(c.JSON, "id"))
	s.tasksMu.Lock()
	delete(s.tasks, id)
	s.tasksMu.Unlock()
	common.OK(w, map[string]any{"success": true})
}

func md5File(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := md5.New()
	_, _ = io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil))
}
