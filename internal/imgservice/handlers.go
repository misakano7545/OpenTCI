package imgservice

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/gorilla/websocket"
	"github.com/misakano7545/OpenTCI/internal/common"
)

func (s *Server) registerAll() {
	s.handle("GET", "/hello", s.hHello)
	s.handle("GET", "/audit", s.hAuditList)
	s.handle("GET", "/file", s.hFileList)
	s.handle("POST", "/file/upload", s.hFileUpload)
	s.handle("GET", "/file/{fileId}", s.hFileGet)
	s.handle("DELETE", "/file/{fileId}", s.hFileDelete)

	s.handle("GET", "/directory", s.hDirList)
	s.handle("POST", "/directory", s.hDirCreate)
	s.handle("GET", "/directory/tree", s.hDirTree)
	s.handle("GET", "/directory/{dirId}", s.hDirGet)
	s.handle("PUT", "/directory/{dirId}", s.hDirUpdate)
	s.handle("DELETE", "/directory/{dirId}", s.hDirDelete)
	s.handle("POST", "/directory/{dirId}/move", s.hDirMove)

	s.handle("GET", "/image", s.hImageList)
	s.handle("POST", "/image", s.hImageCreate)
	s.handle("GET", "/image/{imageId}", s.hImageGet)
	s.handle("PUT", "/image/{imageId}", s.hImageUpdate)
	s.handle("DELETE", "/image/{imageId}", s.hImageDelete)
	s.handle("POST", "/image/{imageId}/clone", s.hImageClone)

	s.handle("GET", "/version", s.hVersionList)
	s.handle("POST", "/version", s.hVersionCreate)
	s.handle("GET", "/version/{versionId}", s.hVersionGet)
	s.handle("PUT", "/version/{versionId}", s.hVersionUpdate)
	s.handle("DELETE", "/version/{versionId}", s.hVersionDelete)
	s.handle("POST", "/version/{versionId}/save", s.hVersionSave)

	s.handle("GET", "/img_group", s.hGroupList)
	s.handle("POST", "/img_group", s.hGroupCreate)
	s.handle("GET", "/img_group/{imgGId}", s.hGroupGet)
	s.handle("POST", "/img_group/{imgGId}", s.hGroupUpdate)
	s.handle("DELETE", "/img_group/{imgGId}", s.hGroupDelete)
	s.handle("POST", "/img_group/{imgGId}/clone", s.hGroupClone)
	s.handle("POST", "/img_group/{imgGId}/cancel_clone", s.hGroupCancelClone)
	s.handle("POST", "/img_group/{imgGId}/rollback", s.hGroupRollback)
	s.handle("POST", "/img_group/{imgGId}/move", s.hGroupMove)
	s.handle("GET", "/img_group/{imgGId}/progress", s.hGroupProgress)
	s.handle("POST", "/img_group/{imgGId}/set_downloading", s.hGroupSetDownloading)
	s.handle("POST", "/img_group/{imgGId}/clear_downloading", s.hGroupClearDownloading)
	s.handle("POST", "/img_group/verify_version", s.hGroupVerifyVersion)

	s.handle("GET", "/img_group_ver", s.hGroupVerList)
	s.handle("POST", "/img_group_ver", s.hGroupVerCreate)
	s.handle("GET", "/img_group_ver/{imgGVId}", s.hGroupVerGet)
	s.handle("PUT", "/img_group_ver/{imgGVId}", s.hGroupVerUpdate)
	s.handle("DELETE", "/img_group_ver/{imgGVId}", s.hGroupVerDelete)
	s.handle("POST", "/img_group_ver/register", s.hGroupVerRegister)
	s.handle("POST", "/img_group_ver/{imgGVId}/save", s.hGroupVerSave)
	s.handle("POST", "/img_group_ver/{imgGVId}/enable_share", s.hGroupVerEnableShare)
	s.handle("POST", "/img_group_ver/{imgGVId}/disable_share", s.hGroupVerDisableShare)

	s.handle("GET", "/vm", s.hVMList)
	s.handle("POST", "/vm", s.hVMCreate)
	s.handle("GET", "/vm/{name}", s.hVMGet)
	s.handle("DELETE", "/vm/{name}", s.hVMDelete)
	s.handle("POST", "/vm/{name}/start", s.hVMStart)
	s.handle("POST", "/vm/{name}/stop", s.hVMStop)
	s.handle("POST", "/vm/{name}/pause", s.hVMPause)
	s.handle("POST", "/vm/{name}/resume", s.hVMResume)
	s.handle("POST", "/vm/{name}/reboot", s.hVMReboot)
	s.handle("POST", "/vm/open_share", s.hVMOpenShare)
	s.handle("GET", "/vnc_server", s.hVNCServer)
}

func (s *Server) hHello(w http.ResponseWriter, r *http.Request, c *Ctx) {
	common.OK0(w, map[string]any{"message": "hello", "version": common.BuildVersion, "service": "imgservice"})
}

func (s *Server) hAuditList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rows, err := s.db.Query(`SELECT id,COALESCE(action,''),COALESCE(detail,''),COALESCE(created_at,'') FROM audit ORDER BY id DESC LIMIT 500`)
	if err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var id int64
		var action, detail, ct string
		if rows.Scan(&id, &action, &detail, &ct) == nil {
			items = append(items, map[string]any{"id": id, "action": action, "detail": detail, "createdAt": ct})
		}
	}
	common.OK0(w, map[string]any{"items": items, "total": len(items)})
}

// ---------- shared query helpers ----------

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
		for i, col := range cols {
			if b, ok := vals[i].([]byte); ok {
				m[col] = string(b)
			} else {
				m[col] = vals[i]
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

func field(c *Ctx, keys ...string) string {
	for _, k := range keys {
		if v, ok := c.JSON[k]; ok && v != nil {
			if str, ok := v.(string); ok {
				return str
			}
			return fmt.Sprintf("%v", v)
		}
		if v, ok := c.Params[k]; ok {
			return v
		}
	}
	return ""
}

func intField(c *Ctx, key string, def int) int {
	if _, ok := c.JSON[key]; ok {
		return common.Int(c.JSON, key, def)
	}
	return def
}

func (s *Server) mustExists(w http.ResponseWriter, table, id string) (map[string]any, bool) {
	key := "id"
	if table == "vm" {
		key = "name"
	}
	row, ok := s.queryOne(`SELECT * FROM `+table+` WHERE `+key+`=?`, id)
	if !ok {
		common.Fail0(w, http.StatusNotFound, 404, table+" not found")
		return nil, false
	}
	return row, true
}

// ---------- file ----------

func (s *Server) hFileList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	items := s.queryAll(`SELECT id,name,path,size,md5,mime,created_at,updated_at FROM file ORDER BY created_at DESC LIMIT 1000`)
	common.OK0(w, map[string]any{"items": items, "files": items, "total": len(items)})
}

func (s *Server) hFileUpload(w http.ResponseWriter, r *http.Request, c *Ctx) {
	tmpDir := filepath.Join(s.cfg.StorageDir, "tmp")
	filesDir := filepath.Join(s.cfg.StorageDir, "files")
	id := common.UUID()
	name := r.URL.Query().Get("name")
	if name == "" {
		name = r.Header.Get("X-File-Name")
	}
	var dstPath string
	var size int64
	if strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/") {
		if err := r.ParseMultipartForm(64 << 20); err != nil {
			common.Fail0(w, http.StatusBadRequest, 400, err.Error())
			return
		}
		f, hdr, err := r.FormFile("file")
		if err != nil {
			common.Fail0(w, http.StatusBadRequest, 400, "missing file field")
			return
		}
		defer f.Close()
		if name == "" {
			name = filepath.Base(hdr.Filename)
		}
		dstPath = filepath.Join(filesDir, id)
		out, err := os.Create(dstPath)
		if err != nil {
			common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
			return
		}
		size, err = io.Copy(out, f)
		out.Close()
		if err != nil {
			common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
			return
		}
	} else {
		if name == "" {
			name = "file-" + id
		}
		tmp := filepath.Join(tmpDir, id)
		out, err := os.Create(tmp)
		if err != nil {
			common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
			return
		}
		size, err = io.Copy(out, r.Body)
		out.Close()
		if err != nil {
			common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
			return
		}
		dstPath = filepath.Join(filesDir, id)
		if err := os.Rename(tmp, dstPath); err != nil {
			common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
			return
		}
	}
	name = filepath.Base(name)
	f, err := os.Open(dstPath)
	if err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	h := md5.New()
	_, _ = io.Copy(h, f)
	f.Close()
	sum := hex.EncodeToString(h.Sum(nil))
	now := s.now()
	_, err = s.db.Exec(`INSERT INTO file(id,name,path,size,md5,mime,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?)`,
		id, name, dstPath, size, sum, r.Header.Get("Content-Type"), now, now)
	if err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	s.audit("file.upload", name)
	rec, _ := s.queryOne(`SELECT * FROM file WHERE id=?`, id)
	if r.Header.Get("Tus-Resumable") != "" {
		w.Header().Set("Location", "/file/"+id)
		w.Header().Set("Tus-Resumable", "1.0.0")
	}
	common.OK0(w, rec)
}

func (s *Server) hFileGet(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rec, ok := s.mustExists(w, "file", c.Params["fileId"])
	if !ok {
		return
	}
	common.OK0(w, rec)
}

func (s *Server) hFileDelete(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["fileId"]
	if rec, ok := s.queryOne(`SELECT path FROM file WHERE id=?`, id); ok {
		if p, _ := rec["path"].(string); p != "" {
			_ = os.Remove(p)
		}
	}
	_, _ = s.db.Exec(`DELETE FROM file WHERE id=?`, id)
	s.audit("file.delete", id)
	common.OK0(w, map[string]any{"success": true})
}

// ---------- directory ----------

func (s *Server) hDirList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	parent := c.Query["parentId"]
	var items []map[string]any
	if parent == "" {
		items = s.queryAll(`SELECT * FROM directory ORDER BY name`)
	} else {
		items = s.queryAll(`SELECT * FROM directory WHERE parent_id=? ORDER BY name`, parent)
	}
	common.OK0(w, map[string]any{"items": items, "directories": items, "total": len(items)})
}

func (s *Server) hDirCreate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := field(c, "name")
	if name == "" {
		common.Fail0(w, http.StatusBadRequest, 400, "name required")
		return
	}
	id := common.UUID()
	now := s.now()
	_, err := s.db.Exec(`INSERT INTO directory(id,name,parent_id,created_at,updated_at) VALUES (?,?,?,?,?)`, id, name, field(c, "parentId", "parent_id"), now, now)
	if err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	rec, _ := s.queryOne(`SELECT * FROM directory WHERE id=?`, id)
	common.OK0(w, rec)
}

func (s *Server) hDirTree(w http.ResponseWriter, r *http.Request, c *Ctx) {
	all := s.queryAll(`SELECT * FROM directory ORDER BY name`)
	common.OK0(w, map[string]any{"tree": buildTree(all, ""), "items": all})
}

func buildTree(all []map[string]any, parent string) []map[string]any {
	out := []map[string]any{}
	for _, d := range all {
		p, _ := d["parent_id"].(string)
		if p == parent {
			nd := map[string]any{}
			for k, v := range d {
				nd[k] = v
			}
			nd["children"] = buildTree(all, fmt.Sprintf("%v", d["id"]))
			out = append(out, nd)
		}
	}
	return out
}

func (s *Server) hDirGet(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rec, ok := s.mustExists(w, "directory", c.Params["dirId"])
	if !ok {
		return
	}
	common.OK0(w, rec)
}

func (s *Server) hDirUpdate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["dirId"]
	if _, ok := s.mustExists(w, "directory", id); !ok {
		return
	}
	name := field(c, "name")
	if name == "" {
		common.Fail0(w, http.StatusBadRequest, 400, "name required")
		return
	}
	_, _ = s.db.Exec(`UPDATE directory SET name=?,updated_at=? WHERE id=?`, name, s.now(), id)
	rec, _ := s.queryOne(`SELECT * FROM directory WHERE id=?`, id)
	common.OK0(w, rec)
}

func (s *Server) hDirDelete(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["dirId"]
	_, _ = s.db.Exec(`DELETE FROM directory WHERE id=?`, id)
	s.audit("directory.delete", id)
	common.OK0(w, map[string]any{"success": true})
}

func (s *Server) hDirMove(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["dirId"]
	parent := field(c, "targetParentId", "parentId", "targetId")
	if parent == id {
		common.Fail0(w, http.StatusBadRequest, 400, "cannot move into itself")
		return
	}
	_, _ = s.db.Exec(`UPDATE directory SET parent_id=?,updated_at=? WHERE id=?`, parent, s.now(), id)
	rec, _ := s.queryOne(`SELECT * FROM directory WHERE id=?`, id)
	common.OK0(w, rec)
}

// ---------- image ----------

func (s *Server) hImageList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	items := s.queryAll(`SELECT * FROM image ORDER BY created_at DESC`)
	common.OK0(w, map[string]any{"items": items, "images": items, "total": len(items)})
}

func (s *Server) hImageCreate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := field(c, "name")
	if name == "" {
		name = "image-" + common.RandomID(4)
	}
	id := common.UUID()
	now := s.now()
	_, err := s.db.Exec(`INSERT INTO image(id,name,file_id,disk_id,description,created_at,updated_at) VALUES (?,?,?,?,?,?,?)`,
		id, name, field(c, "fileId"), intField(c, "diskId", 0), field(c, "description"), now, now)
	if err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	s.audit("image.create", name)
	rec, _ := s.queryOne(`SELECT * FROM image WHERE id=?`, id)
	common.OK0(w, rec)
}

func (s *Server) hImageGet(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rec, ok := s.mustExists(w, "image", c.Params["imageId"])
	if !ok {
		return
	}
	common.OK0(w, rec)
}

func (s *Server) hImageUpdate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imageId"]
	cur, ok := s.mustExists(w, "image", id)
	if !ok {
		return
	}
	name := field(c, "name")
	if name == "" {
		name, _ = cur["name"].(string)
	}
	fileID := field(c, "fileId")
	if fileID == "" {
		fileID, _ = cur["file_id"].(string)
	}
	desc := field(c, "description")
	if desc == "" {
		if v, ok := cur["description"].(string); ok {
			desc = v
		}
	}
	_, _ = s.db.Exec(`UPDATE image SET name=?,file_id=?,description=?,updated_at=? WHERE id=?`, name, fileID, desc, s.now(), id)
	rec, _ := s.queryOne(`SELECT * FROM image WHERE id=?`, id)
	common.OK0(w, rec)
}

func (s *Server) hImageDelete(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imageId"]
	_, _ = s.db.Exec(`DELETE FROM image WHERE id=?`, id)
	s.audit("image.delete", id)
	common.OK0(w, map[string]any{"success": true})
}

func (s *Server) hImageClone(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imageId"]
	cur, ok := s.mustExists(w, "image", id)
	if !ok {
		return
	}
	newID := common.UUID()
	name := field(c, "name")
	if name == "" {
		name = fmt.Sprintf("%v_clone", cur["name"])
	}
	now := s.now()
	_, err := s.db.Exec(`INSERT INTO image(id,name,file_id,disk_id,description,created_at,updated_at) VALUES (?,?,?,?,?,?,?)`,
		newID, name, cur["file_id"], cur["disk_id"], cur["description"], now, now)
	if err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	s.audit("image.clone", id+" -> "+newID)
	rec, _ := s.queryOne(`SELECT * FROM image WHERE id=?`, newID)
	common.OK0(w, rec)
}

// ---------- version ----------

func (s *Server) hVersionList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	items := s.queryAll(`SELECT * FROM version ORDER BY created_at DESC`)
	common.OK0(w, map[string]any{"items": items, "versions": items, "total": len(items)})
}

func (s *Server) hVersionCreate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := field(c, "name")
	if name == "" {
		name = "version-" + common.RandomID(4)
	}
	id := common.UUID()
	now := s.now()
	_, err := s.db.Exec(`INSERT INTO version(id,name,description,created_at,updated_at) VALUES (?,?,?,?,?)`, id, name, field(c, "description"), now, now)
	if err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	rec, _ := s.queryOne(`SELECT * FROM version WHERE id=?`, id)
	common.OK0(w, rec)
}

func (s *Server) hVersionGet(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rec, ok := s.mustExists(w, "version", c.Params["versionId"])
	if !ok {
		return
	}
	common.OK0(w, rec)
}

func (s *Server) hVersionUpdate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["versionId"]
	cur, ok := s.mustExists(w, "version", id)
	if !ok {
		return
	}
	name := field(c, "name")
	if name == "" {
		name, _ = cur["name"].(string)
	}
	desc := field(c, "description")
	if desc == "" {
		desc, _ = cur["description"].(string)
	}
	_, _ = s.db.Exec(`UPDATE version SET name=?,description=?,updated_at=? WHERE id=?`, name, desc, s.now(), id)
	rec, _ := s.queryOne(`SELECT * FROM version WHERE id=?`, id)
	common.OK0(w, rec)
}

func (s *Server) hVersionDelete(w http.ResponseWriter, r *http.Request, c *Ctx) {
	_, _ = s.db.Exec(`DELETE FROM version WHERE id=?`, c.Params["versionId"])
	common.OK0(w, map[string]any{"success": true})
}

func (s *Server) hVersionSave(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["versionId"]
	if _, ok := s.mustExists(w, "version", id); !ok {
		return
	}
	_, _ = s.db.Exec(`UPDATE version SET updated_at=? WHERE id=?`, s.now(), id)
	s.audit("version.save", id)
	rec, _ := s.queryOne(`SELECT * FROM version WHERE id=?`, id)
	common.OK0(w, rec)
}

// ---------- image group ----------

func (s *Server) hGroupList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	items := s.queryAll(`SELECT * FROM img_group ORDER BY created_at DESC`)
	common.OK0(w, map[string]any{"items": items, "groups": items, "total": len(items)})
}

func (s *Server) hGroupCreate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := field(c, "name")
	if name == "" {
		name = "group-" + common.RandomID(4)
	}
	id := common.UUID()
	now := s.now()
	_, err := s.db.Exec(`INSERT INTO img_group(id,name,dir_id,created_at,updated_at) VALUES (?,?,?,?,?)`, id, name, field(c, "dirId"), now, now)
	if err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	// Every new group starts with an initial version node.
	_, _ = s.db.Exec(`INSERT INTO img_group_version(id,img_g_id,name,status,is_saved,created_at,updated_at) VALUES (?,?,?,?,1,?,?)`,
		common.UUID(), id, "v1", "ready", now, now)
	s.audit("img_group.create", name)
	s.okGroup(w, id)
}

func (s *Server) okGroup(w http.ResponseWriter, id string) {
	rec, ok := s.queryOne(`SELECT * FROM img_group WHERE id=?`, id)
	if !ok {
		common.Fail0(w, http.StatusNotFound, 404, "img_group not found")
		return
	}
	vers := s.queryAll(`SELECT * FROM img_group_version WHERE img_g_id=? ORDER BY created_at`, id)
	rec["versions"] = vers
	common.OK0(w, rec)
}

func (s *Server) hGroupGet(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.okGroup(w, c.Params["imgGId"])
}

func (s *Server) hGroupUpdate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imgGId"]
	cur, ok := s.mustExists(w, "img_group", id)
	if !ok {
		return
	}
	name := field(c, "name")
	if name == "" {
		name, _ = cur["name"].(string)
	}
	dirID := field(c, "dirId")
	if dirID == "" {
		dirID, _ = cur["dir_id"].(string)
	}
	_, _ = s.db.Exec(`UPDATE img_group SET name=?,dir_id=?,updated_at=? WHERE id=?`, name, dirID, s.now(), id)
	s.okGroup(w, id)
}

func (s *Server) hGroupDelete(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imgGId"]
	_, _ = s.db.Exec(`DELETE FROM img_group WHERE id=?`, id)
	_, _ = s.db.Exec(`DELETE FROM img_group_version WHERE img_g_id=?`, id)
	_, _ = s.db.Exec(`DELETE FROM img_group_operation WHERE img_g_id=?`, id)
	s.audit("img_group.delete", id)
	common.OK0(w, map[string]any{"success": true})
}

func (s *Server) startOperation(imgGId, typ string, steps int) int64 {
	now := s.now()
	res, _ := s.db.Exec(`INSERT INTO img_group_operation(img_g_id,type,status,progress,message,created_at,updated_at) VALUES (?,?,?,0,?,?,?)`, imgGId, typ, "running", typ, now, now)
	id, _ := res.LastInsertId()
	go func() {
		for p := 25; p <= 100; p += 25 {
			time.Sleep(120 * time.Millisecond)
			_, _ = s.db.Exec(`UPDATE img_group_operation SET progress=?,updated_at=? WHERE id=?`, p, s.now(), id)
		}
		_, _ = s.db.Exec(`UPDATE img_group_operation SET status='completed',progress=100,message='completed',updated_at=? WHERE id=?`, s.now(), id)
	}()
	return id
}

func (s *Server) hGroupClone(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imgGId"]
	cur, ok := s.mustExists(w, "img_group", id)
	if !ok {
		return
	}
	newID := common.UUID()
	name := field(c, "name")
	if name == "" {
		name = fmt.Sprintf("%v_clone", cur["name"])
	}
	now := s.now()
	_, _ = s.db.Exec(`INSERT INTO img_group(id,name,dir_id,created_at,updated_at) VALUES (?,?,?,?,?)`, newID, name, cur["dir_id"], now, now)
	vers := s.queryAll(`SELECT * FROM img_group_version WHERE img_g_id=?`, id)
	for _, v := range vers {
		nid := common.UUID()
		_, _ = s.db.Exec(`INSERT INTO img_group_version(id,img_g_id,name,parent_id,version_id,status,is_saved,share_enabled,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)`,
			nid, newID, v["name"], v["parent_id"], v["version_id"], "ready", 0, 0, now, now)
		items := s.queryAll(`SELECT * FROM img_group_ver_item WHERE img_gv_id=?`, v["id"])
		for _, it := range items {
			_, _ = s.db.Exec(`INSERT INTO img_group_ver_item(img_gv_id,image_id,layer,order_num) VALUES (?,?,?,?)`, nid, it["image_id"], it["layer"], it["order_num"])
		}
	}
	op := s.startOperation(newID, "clone", 4)
	s.audit("img_group.clone", id+" -> "+newID)
	common.OK0(w, map[string]any{"id": newID, "operationId": op, "status": "running", "progress": 0})
}

func (s *Server) hGroupCancelClone(w http.ResponseWriter, r *http.Request, c *Ctx) {
	_, _ = s.db.Exec(`UPDATE img_group_operation SET status='canceled',updated_at=? WHERE img_g_id=? AND status='running'`, s.now(), c.Params["imgGId"])
	common.OK0(w, map[string]any{"success": true, "canceled": true})
}

func (s *Server) hGroupRollback(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imgGId"]
	if _, ok := s.mustExists(w, "img_group", id); !ok {
		return
	}
	target := field(c, "imgGVId", "versionId", "targetVersionId")
	if target != "" {
		_, _ = s.db.Exec(`UPDATE img_group_version SET is_saved=0,updated_at=? WHERE img_g_id=? AND id<>?`, s.now(), id, target)
		_, _ = s.db.Exec(`UPDATE img_group_version SET is_saved=1,updated_at=? WHERE img_g_id=? AND id=?`, s.now(), id, target)
	}
	op := s.startOperation(id, "rollback", 4)
	s.audit("img_group.rollback", id+" -> "+target)
	common.OK0(w, map[string]any{"success": true, "operationId": op, "target": target})
}

func (s *Server) hGroupMove(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imgGId"]
	_, _ = s.db.Exec(`UPDATE img_group SET dir_id=?,updated_at=? WHERE id=?`, field(c, "dirId", "targetDirId", "parentId"), s.now(), id)
	s.okGroup(w, id)
}

func (s *Server) hGroupProgress(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imgGId"]
	op, ok := s.queryOne(`SELECT * FROM img_group_operation WHERE img_g_id=? ORDER BY id DESC LIMIT 1`, id)
	if !ok {
		common.OK0(w, map[string]any{"imgGId": id, "status": "idle", "progress": 0})
		return
	}
	common.OK0(w, op)
}

func (s *Server) hGroupSetDownloading(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imgGId"]
	_, _ = s.db.Exec(`UPDATE img_group_version SET downloading=1,updated_at=? WHERE img_g_id=?`, s.now(), id)
	common.OK0(w, map[string]any{"success": true, "downloading": true})
}

func (s *Server) hGroupClearDownloading(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imgGId"]
	_, _ = s.db.Exec(`UPDATE img_group_version SET downloading=0,updated_at=? WHERE img_g_id=?`, s.now(), id)
	common.OK0(w, map[string]any{"success": true, "downloading": false})
}

func (s *Server) hGroupVerifyVersion(w http.ResponseWriter, r *http.Request, c *Ctx) {
	imgGId := field(c, "imgGId")
	if imgGId == "" {
		common.Fail0(w, http.StatusBadRequest, 400, "imgGId required")
		return
	}
	group, _ := s.queryOne(`SELECT * FROM img_group WHERE id=?`, imgGId)
	versions := s.queryAll(`SELECT id,name,is_saved FROM img_group_version WHERE img_g_id=?`, imgGId)
	common.OK0(w, map[string]any{"exists": group != nil, "kind": "full", "imgGId": imgGId, "versions": versions, "matches": []any{}})
}

// ---------- image group version ----------

func (s *Server) hGroupVerList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if gid := c.Query["imgGId"]; gid != "" {
		items := s.queryAll(`SELECT * FROM img_group_version WHERE img_g_id=? ORDER BY created_at`, gid)
		common.OK0(w, map[string]any{"items": items, "versions": items, "total": len(items)})
		return
	}
	items := s.queryAll(`SELECT * FROM img_group_version ORDER BY created_at DESC`)
	common.OK0(w, map[string]any{"items": items, "versions": items, "total": len(items)})
}

func (s *Server) hGroupVerCreate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	imgGId := field(c, "imgGId")
	if imgGId == "" {
		common.Fail0(w, http.StatusBadRequest, 400, "imgGId required")
		return
	}
	id := common.UUID()
	now := s.now()
	name := field(c, "name")
	if name == "" {
		name = "v" + common.RandomID(3)
	}
	_, err := s.db.Exec(`INSERT INTO img_group_version(id,img_g_id,name,parent_id,version_id,status,is_saved,share_enabled,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)`,
		id, imgGId, name, field(c, "parentId"), field(c, "versionId"), "ready", intField(c, "isSaved", 0), 0, now, now)
	if err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	s.attachVerItems(c, id)
	s.audit("img_group_ver.create", id)
	rec, _ := s.queryOne(`SELECT * FROM img_group_version WHERE id=?`, id)
	common.OK0(w, rec)
}

func (s *Server) attachVerItems(c *Ctx, imgGVId string) {
	if arr, ok := c.JSON["images"].([]any); ok {
		for i, v := range arr {
			switch t := v.(type) {
			case map[string]any:
				imgID := common.Str(t, "imageId")
				if imgID == "" {
					imgID = common.Str(t, "id")
				}
				_, _ = s.db.Exec(`INSERT INTO img_group_ver_item(img_gv_id,image_id,layer,order_num) VALUES (?,?,?,?)`, imgGVId, imgID, common.Int(t, "layer", 0), i)
			case string:
				_, _ = s.db.Exec(`INSERT INTO img_group_ver_item(img_gv_id,image_id,layer,order_num) VALUES (?,?,?,?)`, imgGVId, t, 0, i)
			}
		}
	}
}

func (s *Server) hGroupVerGet(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imgGVId"]
	rec, ok := s.mustExists(w, "img_group_version", id)
	if !ok {
		return
	}
	rec["items"] = s.queryAll(`SELECT * FROM img_group_ver_item WHERE img_gv_id=? ORDER BY layer,order_num`, id)
	common.OK0(w, rec)
}

func (s *Server) hGroupVerUpdate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imgGVId"]
	cur, ok := s.mustExists(w, "img_group_version", id)
	if !ok {
		return
	}
	name := field(c, "name")
	if name == "" {
		name, _ = cur["name"].(string)
	}
	parent := field(c, "parentId")
	if parent == "" {
		parent, _ = cur["parent_id"].(string)
	}
	versionID := field(c, "versionId")
	if versionID == "" {
		versionID, _ = cur["version_id"].(string)
	}
	status := field(c, "status")
	if status == "" {
		status, _ = cur["status"].(string)
	}
	_, _ = s.db.Exec(`UPDATE img_group_version SET name=?,parent_id=?,version_id=?,status=?,updated_at=? WHERE id=?`, name, parent, versionID, status, s.now(), id)
	rec, _ := s.queryOne(`SELECT * FROM img_group_version WHERE id=?`, id)
	common.OK0(w, rec)
}

func (s *Server) hGroupVerDelete(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imgGVId"]
	_, _ = s.db.Exec(`DELETE FROM img_group_version WHERE id=?`, id)
	_, _ = s.db.Exec(`DELETE FROM img_group_ver_item WHERE img_gv_id=?`, id)
	common.OK0(w, map[string]any{"success": true})
}

func (s *Server) hGroupVerRegister(w http.ResponseWriter, r *http.Request, c *Ctx) {
	imgGId := field(c, "imgGId")
	if imgGId == "" {
		common.Fail0(w, http.StatusBadRequest, 400, "imgGId required")
		return
	}
	id := common.FirstNonEmpty(field(c, "id", "imgGVId"), common.UUID())
	now := s.now()
	_, err := s.db.Exec(`INSERT INTO img_group_version(id,img_g_id,name,status,is_saved,created_at,updated_at) VALUES (?,?,?,?,1,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name,updated_at=excluded.updated_at`, id, imgGId, common.FirstNonEmpty(field(c, "name"), "registered"), "ready", now, now)
	if err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	rec, _ := s.queryOne(`SELECT * FROM img_group_version WHERE id=?`, id)
	common.OK0(w, rec)
}

func (s *Server) hGroupVerSave(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imgGVId"]
	if _, ok := s.mustExists(w, "img_group_version", id); !ok {
		return
	}
	_, _ = s.db.Exec(`UPDATE img_group_version SET is_saved=1,status='ready',updated_at=? WHERE id=?`, s.now(), id)
	s.audit("img_group_ver.save", id)
	rec, _ := s.queryOne(`SELECT * FROM img_group_version WHERE id=?`, id)
	common.OK0(w, rec)
}

func (s *Server) hGroupVerEnableShare(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imgGVId"]
	_, _ = s.db.Exec(`UPDATE img_group_version SET share_enabled=1,updated_at=? WHERE id=?`, s.now(), id)
	common.OK0(w, map[string]any{"success": true, "shareEnabled": true})
}

func (s *Server) hGroupVerDisableShare(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := c.Params["imgGVId"]
	_, _ = s.db.Exec(`UPDATE img_group_version SET share_enabled=0,updated_at=? WHERE id=?`, s.now(), id)
	common.OK0(w, map[string]any{"success": true, "shareEnabled": false})
}

// ---------- vm ----------

func (s *Server) hVMList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	items := s.queryAll(`SELECT * FROM vm ORDER BY created_at DESC`)
	common.OK0(w, map[string]any{"items": items, "vms": items, "total": len(items)})
}

func (s *Server) hVMCreate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := field(c, "name")
	if name == "" {
		name = "vm-" + common.RandomID(4)
	}
	now := s.now()
	_, err := s.db.Exec(`INSERT INTO vm(name,image_id,status,cpu,memory,qemu_pid,created_at,updated_at) VALUES (?,?,?,?,?,0,?,?)
		ON CONFLICT(name) DO UPDATE SET image_id=excluded.image_id,cpu=excluded.cpu,memory=excluded.memory,updated_at=excluded.updated_at`,
		name, field(c, "imageId"), "stopped", intField(c, "cpu", 2), intField(c, "memory", 2048), now, now)
	if err != nil {
		common.Fail0(w, http.StatusInternalServerError, 500, err.Error())
		return
	}
	s.audit("vm.create", name)
	rec, _ := s.queryOne(`SELECT * FROM vm WHERE name=?`, name)
	common.OK0(w, rec)
}

func (s *Server) hVMGet(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rec, ok := s.queryOne(`SELECT * FROM vm WHERE name=?`, c.Params["name"])
	if !ok {
		common.Fail0(w, http.StatusNotFound, 404, "vm not found")
		return
	}
	common.OK0(w, rec)
}

func (s *Server) hVMDelete(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := c.Params["name"]
	s.stopQemu(name)
	_, _ = s.db.Exec(`DELETE FROM vm WHERE name=?`, name)
	common.OK0(w, map[string]any{"success": true})
}

func (s *Server) qemuArgs(rec map[string]any) []string {
	name, _ := rec["name"].(string)
	mem := 2048
	if v, ok := rec["memory"].(int64); ok && v > 0 {
		mem = int(v)
	}
	args := []string{"-name", name, "-m", fmt.Sprintf("%d", mem), "-smp", "2", "-display", "none", "-vnc", "127.0.0.1:1",
		"-netdev", "user,id=n0", "-device", "virtio-net-pci,netdev=n0"}
	if imgID, _ := rec["image_id"].(string); imgID != "" {
		if img, ok := s.queryOne(`SELECT f.path FROM image i JOIN file f ON f.id=i.file_id WHERE i.id=?`, imgID); ok {
			if p, _ := img["path"].(string); p != "" && common.PathExists(p) {
				args = append(args, "-drive", "file="+p+",format=qcow2,if=virtio")
			}
		}
	}
	return args
}

func (s *Server) hVMStart(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := c.Params["name"]
	rec, ok := s.mustExists(w, "vm", name)
	if !ok {
		return
	}
	pid := int64(0)
	if s.cfg.QemuBin != "" && common.PathExists(s.cfg.QemuBin) {
		cmd := exec.Command(s.cfg.QemuBin, s.qemuArgs(rec)...)
		cmd.Stdout = io.Discard
		cmd.Stderr = io.Discard
		if err := cmd.Start(); err != nil {
			common.Fail0(w, http.StatusInternalServerError, 500, "qemu start failed: "+err.Error())
			return
		}
		pid = int64(cmd.Process.Pid)
		go cmd.Wait()
	}
	_, _ = s.db.Exec(`UPDATE vm SET status='running',qemu_pid=?,updated_at=? WHERE name=?`, pid, s.now(), name)
	rec, _ = s.queryOne(`SELECT * FROM vm WHERE name=?`, name)
	common.OK0(w, rec)
}

func (s *Server) stopQemu(name string) {
	rec, ok := s.queryOne(`SELECT qemu_pid FROM vm WHERE name=?`, name)
	if !ok {
		return
	}
	if pid, ok := rec["qemu_pid"].(int64); ok && pid > 0 {
		if p, err := os.FindProcess(int(pid)); err == nil {
			_ = p.Kill()
		}
	}
	_, _ = s.db.Exec(`UPDATE vm SET qemu_pid=0 WHERE name=?`, name)
}

func (s *Server) hVMStop(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := c.Params["name"]
	if _, ok := s.mustExists(w, "vm", name); !ok {
		return
	}
	s.stopQemu(name)
	_, _ = s.db.Exec(`UPDATE vm SET status='stopped',updated_at=? WHERE name=?`, s.now(), name)
	rec, _ := s.queryOne(`SELECT * FROM vm WHERE name=?`, name)
	common.OK0(w, rec)
}

func (s *Server) hVMPause(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.vmSetStatus(w, c.Params["name"], "paused")
}

func (s *Server) hVMResume(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.vmSetStatus(w, c.Params["name"], "running")
}

func (s *Server) hVMReboot(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := c.Params["name"]
	if _, ok := s.mustExists(w, "vm", name); !ok {
		return
	}
	s.stopQemu(name)
	rec, _ := s.queryOne(`SELECT * FROM vm WHERE name=?`, name)
	if s.cfg.QemuBin != "" && common.PathExists(s.cfg.QemuBin) {
		cmd := exec.Command(s.cfg.QemuBin, s.qemuArgs(rec)...)
		if err := cmd.Start(); err == nil {
			go cmd.Wait()
			_, _ = s.db.Exec(`UPDATE vm SET status='running',qemu_pid=?,updated_at=? WHERE name=?`, cmd.Process.Pid, s.now(), name)
		}
	} else {
		_, _ = s.db.Exec(`UPDATE vm SET status='running',updated_at=? WHERE name=?`, s.now(), name)
	}
	rec, _ = s.queryOne(`SELECT * FROM vm WHERE name=?`, name)
	common.OK0(w, rec)
}

func (s *Server) vmSetStatus(w http.ResponseWriter, name, status string) {
	if _, ok := s.mustExists(w, "vm", name); !ok {
		return
	}
	_, _ = s.db.Exec(`UPDATE vm SET status=?,updated_at=? WHERE name=?`, status, s.now(), name)
	rec, _ := s.queryOne(`SELECT * FROM vm WHERE name=?`, name)
	common.OK0(w, rec)
}

func (s *Server) hVMOpenShare(w http.ResponseWriter, r *http.Request, c *Ctx) {
	shareDir := filepath.Join(s.cfg.DataDir, "share")
	_ = os.MkdirAll(shareDir, 0o777)
	common.OK0(w, map[string]any{"success": true, "path": shareDir, "url": "http://10.0.2.2:8000/", "smb": "//10.0.2.2/share"})
}

// ---------- VNC websocket proxy ----------

var upgrader = websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}

func (s *Server) hVNCServer(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		common.OK0(w, map[string]any{"service": "vnc", "target": s.cfg.VncHost, "hint": "connect with WebSocket"})
		return
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	target := common.FirstNonEmpty(c.Query["target"], s.cfg.VncHost)
	backend, err := net.DialTimeout("tcp", target, 3*time.Second)
	if err != nil {
		_ = conn.WriteMessage(websocket.TextMessage, []byte("vnc backend unavailable: "+err.Error()))
		return
	}
	defer backend.Close()
	done := make(chan struct{}, 2)
	go func() {
		buf := make([]byte, 32<<10)
		for {
			n, err := backend.Read(buf)
			if n > 0 {
				if conn.WriteMessage(websocket.BinaryMessage, buf[:n]) != nil {
					break
				}
			}
			if err != nil {
				break
			}
		}
		done <- struct{}{}
	}()
	go func() {
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				break
			}
			if _, err := backend.Write(data); err != nil {
				break
			}
		}
		done <- struct{}{}
	}()
	<-done
}

var _ = json.Marshal
var _ = errors.New
