package console

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/misakano7545/OpenTCI/internal/common"
)

func (s *Server) registerGroupRoutes() {
	s.handle("POST", "/api/group-tree/move", s.hGroupTreeMove)
	s.handle("POST", "/api/group-tree/import", s.hGroupTreeImport)
	s.handle("POST", "/api/group-folder/add", s.hFolderAdd)
	s.handle("POST", "/api/group-folder/delete", s.hFolderDelete)
	s.handle("POST", "/api/group-folder/rename", s.hFolderRename)
	s.handle("GET", "/api/group-folder/list", s.hFolderList)
	s.handle("POST", "/api/group-folder/update-manager", s.hFolderUpdateManager)
	s.handle("POST", "/api/group-folder/order", s.hFolderOrder)
	s.handle("POST", "/api/group/add", s.hGroupAdd)
	s.handle("POST", "/api/group/delete", s.hGroupDelete)
	s.handle("GET", "/api/group/list", s.hGroupList)
	s.handle("POST", "/api/group/exists-device", s.hGroupExistsDevice)
	s.handle("POST", "/api/group/add-device", s.hGroupAddDevice)
	s.handle("POST", "/api/group/device-list", s.hGroupDeviceList)
	s.handle("POST", "/api/group/rename", s.hGroupRename)
	s.handle("POST", "/api/group/move-device", s.hGroupMoveDevice)
	s.handle("POST", "/api/group/delete-device", s.hGroupDeleteDevice)
	s.handle("POST", "/api/group/search-device", s.hGroupSearchDevice)
	s.handle("GET", "/api/group/manager-list", s.hGroupManagerList)
	s.handle("POST", "/api/group/update-manager", s.hGroupUpdateManager)
	s.handle("POST", "/api/group/order", s.hGroupOrder)
	s.handle("POST", "/api/group/move-to-folder", s.hGroupMoveToFolder)
}

type folderView struct {
	ID       int64        `json:"id"`
	UID      string       `json:"folderUid"`
	Name     string       `json:"folderName"`
	ParentID int64        `json:"parentId"`
	OrderNum int          `json:"orderNum"`
	Managers []int64      `json:"managerIds"`
	Children []folderView `json:"children,omitempty"`
}

func (s *Server) loadFolders() []folderView {
	rows, err := s.db.Query(`SELECT id,folder_uid,folder_name,COALESCE(parent_id,0),COALESCE(order_num,0) FROM device_group_folders WHERE is_deleted=0 ORDER BY order_num,id`)
	if err != nil {
		return nil
	}
	var all []folderView
	for rows.Next() {
		var f folderView
		if rows.Scan(&f.ID, &f.UID, &f.Name, &f.ParentID, &f.OrderNum) == nil {
			all = append(all, f)
		}
	}
	rows.Close()
	for i := range all {
		all[i].Managers = s.folderManagers(all[i].ID)
	}
	return all
}

func (s *Server) folderManagers(id int64) []int64 {
	out := []int64{}
	rows, _ := s.db.Query(`SELECT user_id FROM device_group_folder_managers WHERE folder_id=? AND is_deleted=0`, id)
	if rows != nil {
		defer rows.Close()
		for rows.Next() {
			var uid int64
			if rows.Scan(&uid) == nil {
				out = append(out, uid)
			}
		}
	}
	return out
}

func buildFolderTree(all []folderView, parent int64) []folderView {
	var out []folderView
	for _, f := range all {
		if f.ParentID == parent {
			f.Children = buildFolderTree(all, f.ID)
			out = append(out, f)
		}
	}
	return out
}

func (s *Server) hFolderAdd(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := common.FirstNonEmpty(common.Str(c.JSON, "name"), common.Str(c.JSON, "folderName"))
	if name == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("目录名称必填"))
		return
	}
	now := common.Now()
	uid := common.FirstNonEmpty(common.Str(c.JSON, "folderUid"), common.UUID())
	res, err := s.db.Exec(`INSERT INTO device_group_folders(create_time,update_time,is_deleted,folder_uid,folder_name,parent_id,order_num) VALUES (?,?,0,?,?,?,?)
		ON CONFLICT(folder_uid) DO UPDATE SET folder_name=excluded.folder_name,parent_id=excluded.parent_id,update_time=excluded.update_time`,
		now, now, uid, name, common.Int(c.JSON, "parentId", 0), len(s.loadFolders()))
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400002", err)
		return
	}
	id, _ := res.LastInsertId()
	s.setFolderManagers(int64(id), c.JSON["managerIds"])
	s.writeAudit(c, "group", "folder-add", "创建目录 "+name, "success")
	common.OK(w, map[string]any{"id": id, "folderUid": uid})
}

func (s *Server) setFolderManagers(id int64, v any) {
	now := common.Now()
	_, _ = s.db.Exec(`UPDATE device_group_folder_managers SET is_deleted=1,update_time=? WHERE folder_id=?`, now, id)
	for _, x := range toInt64s(v) {
		_, _ = s.db.Exec(`INSERT INTO device_group_folder_managers(create_time,update_time,is_deleted,folder_id,user_id) VALUES (?,?,0,?,?)`, now, now, id, x)
	}
}

func toInt64s(v any) []int64 {
	var out []int64
	switch t := v.(type) {
	case []any:
		for _, x := range t {
			switch n := x.(type) {
			case float64:
				out = append(out, int64(n))
			case int:
				out = append(out, int64(n))
			case int64:
				out = append(out, n)
			case string:
				var i int64
				if _, err := fmt.Sscanf(n, "%d", &i); err == nil {
					out = append(out, i)
				}
			}
		}
	case []int64:
		out = append(out, t...)
	}
	return out
}

func (s *Server) hFolderDelete(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.Int(c.JSON, "id", 0)
	uid := common.Str(c.JSON, "folderUid")
	now := common.Now()
	if id == 0 && uid != "" {
		_ = s.db.QueryRow(`SELECT id FROM device_group_folders WHERE folder_uid=? AND is_deleted=0`, uid).Scan(&id)
	}
	if id == 0 {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("id 必填"))
		return
	}
	// Cascade soft-delete child groups first; folders are removed one level at a time by callers.
	_, _ = s.db.Exec(`UPDATE device_groups SET is_deleted=1,update_time=? WHERE folder_id=? AND is_deleted=0`, now, id)
	_, _ = s.db.Exec(`UPDATE device_group_folders SET is_deleted=1,update_time=? WHERE id=?`, now, id)
	s.writeAudit(c, "group", "folder-delete", fmt.Sprintf("删除目录 %d", id), "success")
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hFolderRename(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.Int(c.JSON, "id", 0)
	uid := common.Str(c.JSON, "folderUid")
	name := common.FirstNonEmpty(common.Str(c.JSON, "name"), common.Str(c.JSON, "folderName"))
	if id == 0 && uid != "" {
		_ = s.db.QueryRow(`SELECT id FROM device_group_folders WHERE folder_uid=? AND is_deleted=0`, uid).Scan(&id)
	}
	if id == 0 || name == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("id 和名称必填"))
		return
	}
	_, _ = s.db.Exec(`UPDATE device_group_folders SET folder_name=?,update_time=? WHERE id=?`, name, common.Now(), id)
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hFolderList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	all := s.loadFolders()
	common.OK(w, map[string]any{"folders": all, "tree": buildFolderTree(all, 0), "total": len(all)})
}

func (s *Server) hFolderUpdateManager(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.Int(c.JSON, "id", 0)
	if id == 0 {
		uid := common.Str(c.JSON, "folderUid")
		_ = s.db.QueryRow(`SELECT id FROM device_group_folders WHERE folder_uid=? AND is_deleted=0`, uid).Scan(&id)
	}
	if id == 0 {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("id 必填"))
		return
	}
	s.setFolderManagers(int64(id), c.JSON["managerIds"])
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hFolderOrder(w http.ResponseWriter, r *http.Request, c *Ctx) {
	orders, _ := c.JSON["orders"].([]any)
	if len(orders) == 0 {
		if list, ok := c.JSON["ids"].([]any); ok {
			for i, idv := range list {
				_, _ = s.db.Exec(`UPDATE device_group_folders SET order_num=?,update_time=? WHERE id=?`, i, common.Now(), int(anyInt(idv)))
			}
			common.OK(w, map[string]any{"success": true})
			return
		}
	}
	for _, o := range orders {
		m, ok := o.(map[string]any)
		if !ok {
			continue
		}
		_, _ = s.db.Exec(`UPDATE device_group_folders SET order_num=?,update_time=? WHERE id=?`, common.Int(m, "orderNum", 0), common.Now(), common.Int(m, "id", 0))
	}
	common.OK(w, map[string]any{"success": true})
}

func anyInt(v any) int64 {
	switch t := v.(type) {
	case float64:
		return int64(t)
	case int:
		return int64(t)
	case int64:
		return t
	case string:
		var i int64
		_, _ = fmt.Sscanf(t, "%d", &i)
		return i
	}
	return 0
}

func (s *Server) hGroupAdd(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := common.FirstNonEmpty(common.Str(c.JSON, "name"), common.Str(c.JSON, "groupName"))
	if name == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("分组名称必填"))
		return
	}
	now := common.Now()
	uid := common.FirstNonEmpty(common.Str(c.JSON, "groupUid"), common.UUID())
	folderID := common.Int(c.JSON, "folderId", 0)
	res, err := s.db.Exec(`INSERT INTO device_groups(create_time,update_time,is_deleted,group_uid,group_name,folder_id,order_num) VALUES (?,?,0,?,?,?,?)
		ON CONFLICT(group_uid) DO UPDATE SET group_name=excluded.group_name,folder_id=excluded.folder_id,update_time=excluded.update_time`,
		now, now, uid, name, folderID, common.Int(c.JSON, "orderNum", 0))
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400002", err)
		return
	}
	id, _ := res.LastInsertId()
	s.setGroupManagers(id, c.JSON["managerIds"])
	s.writeAudit(c, "group", "add", "创建分组 "+name, "success")
	common.OK(w, map[string]any{"id": id, "groupUid": uid})
}

func (s *Server) setGroupManagers(id int64, v any) {
	now := common.Now()
	_, _ = s.db.Exec(`UPDATE device_group_managers SET is_deleted=1,update_time=? WHERE group_id=?`, now, id)
	for _, x := range toInt64s(v) {
		_, _ = s.db.Exec(`INSERT INTO device_group_managers(create_time,update_time,is_deleted,group_id,user_id) VALUES (?,?,0,?,?)`, now, now, id, x)
	}
}

func (s *Server) hGroupDelete(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := s.resolveGroupID(c)
	if id == 0 {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("id 必填"))
		return
	}
	now := common.Now()
	_, _ = s.db.Exec(`UPDATE device_group_devices SET is_deleted=1,update_time=? WHERE group_id=?`, now, id)
	_, _ = s.db.Exec(`UPDATE device_groups SET is_deleted=1,update_time=? WHERE id=?`, now, id)
	s.writeAudit(c, "group", "delete", fmt.Sprintf("删除分组 %d", id), "success")
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) resolveGroupID(c *Ctx) int64 {
	if id := common.Int(c.JSON, "id", 0); id != 0 {
		return int64(id)
	}
	if uid := common.FirstNonEmpty(common.Str(c.JSON, "groupId"), common.Str(c.JSON, "groupUid")); uid != "" {
		var id int64
		if s.db.QueryRow(`SELECT id FROM device_groups WHERE group_uid=? AND is_deleted=0`, uid).Scan(&id) == nil {
			return id
		}
	}
	return 0
}

func (s *Server) groupManagers(id int64) []int64 {
	out := []int64{}
	rows, _ := s.db.Query(`SELECT user_id FROM device_group_managers WHERE group_id=? AND is_deleted=0`, id)
	if rows != nil {
		defer rows.Close()
		for rows.Next() {
			var uid int64
			if rows.Scan(&uid) == nil {
				out = append(out, uid)
			}
		}
	}
	return out
}

func (s *Server) groupDeviceCount(id int64) int {
	var n int
	_ = s.db.QueryRow(`SELECT count(*) FROM device_group_devices WHERE group_id=? AND is_deleted=0`, id).Scan(&n)
	return n
}

func (s *Server) hGroupList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	q := `SELECT id,group_uid,group_name,COALESCE(folder_id,0),COALESCE(order_num,0) FROM device_groups WHERE is_deleted=0`
	args := []any{}
	if folder := r.URL.Query().Get("folderId"); folder != "" {
		q += " AND folder_id=?"
		args = append(args, folder)
	}
	q += " ORDER BY order_num,id"
	rows, err := s.db.Query(q, args...)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	var groups []map[string]any
	for rows.Next() {
		var id, folderID int64
		var uid, name string
		var order int
		if rows.Scan(&id, &uid, &name, &folderID, &order) == nil {
			groups = append(groups, map[string]any{"id": id, "groupUid": uid, "groupName": name, "folderId": folderID, "orderNum": order})
		}
	}
	rows.Close()
	for _, g := range groups {
		id := g["id"].(int64)
		g["managerIds"] = s.groupManagers(id)
		g["deviceCount"] = s.groupDeviceCount(id)
	}
	common.OK(w, map[string]any{"groups": groups, "total": len(groups)})
}

func (s *Server) hGroupExistsDevice(w http.ResponseWriter, r *http.Request, c *Ctx) {
	groupID := s.resolveGroupID(c)
	mac := normalizeMAC(common.Str(c.JSON, "mac"))
	ip := common.Str(c.JSON, "ip")
	var n int
	if mac != "" {
		_ = s.db.QueryRow(`SELECT count(*) FROM device_group_devices WHERE group_id=? AND mac=? AND is_deleted=0`, groupID, mac).Scan(&n)
	} else {
		_ = s.db.QueryRow(`SELECT count(*) FROM device_group_devices WHERE group_id=? AND ip=? AND is_deleted=0`, groupID, ip).Scan(&n)
	}
	common.OK(w, map[string]any{"exists": n > 0, "groupId": groupID})
}

func (s *Server) hGroupAddDevice(w http.ResponseWriter, r *http.Request, c *Ctx) {
	groupID := s.resolveGroupID(c)
	if groupID == 0 {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("分组不存在"))
		return
	}
	var devices []map[string]any
	if arr, ok := c.JSON["devices"].([]any); ok {
		for _, v := range arr {
			switch t := v.(type) {
			case map[string]any:
				devices = append(devices, t)
			case string:
				devices = append(devices, map[string]any{"mac": t})
			}
		}
	} else if mac := common.Str(c.JSON, "mac"); mac != "" {
		devices = append(devices, c.JSON)
	}
	if len(devices) == 0 {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("devices 必填"))
		return
	}
	now := common.Now()
	for _, d := range devices {
		mac := normalizeMAC(common.FirstNonEmpty(common.Str(d, "mac"), common.Str(d, "macAddress")))
		ip := common.Str(d, "ip")
		name := common.Str(d, "name")
		if mac == "" {
			continue
		}
		_, _ = s.db.Exec(`UPDATE device_group_devices SET is_deleted=1,update_time=? WHERE group_id=? AND mac=?`, now, groupID, mac)
		_, _ = s.db.Exec(`INSERT INTO device_group_devices(create_time,update_time,is_deleted,group_id,ip,mac,name) VALUES (?,?,0,?,?,?,?)`, now, now, groupID, ip, mac, name)
	}
	s.writeAudit(c, "group", "add-device", fmt.Sprintf("分组 %d 添加 %d 台设备", groupID, len(devices)), "success")
	common.OK(w, map[string]any{"success": true, "count": len(devices)})
}

func (s *Server) hGroupDeviceList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	groupID := s.resolveGroupID(c)
	rows, err := s.db.Query(`SELECT id,COALESCE(ip,''),mac,COALESCE(name,'') FROM device_group_devices WHERE group_id=? AND is_deleted=0 ORDER BY id`, groupID)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id int64
		var ip, mac, name string
		if rows.Scan(&id, &ip, &mac, &name) == nil {
			items = append(items, map[string]any{"id": id, "ip": ip, "mac": mac, "name": name, "groupId": groupID})
		}
	}
	common.OK(w, map[string]any{"devices": items, "total": len(items)})
}

func (s *Server) hGroupRename(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := s.resolveGroupID(c)
	name := common.FirstNonEmpty(common.Str(c.JSON, "name"), common.Str(c.JSON, "groupName"))
	if id == 0 || name == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("id 和名称必填"))
		return
	}
	_, _ = s.db.Exec(`UPDATE device_groups SET group_name=?,update_time=? WHERE id=?`, name, common.Now(), id)
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hGroupMoveDevice(w http.ResponseWriter, r *http.Request, c *Ctx) {
	fromID := common.Int(c.JSON, "fromGroupId", 0)
	if fromID == 0 {
		fromID = common.Int(c.JSON, "groupId", 0)
	}
	toID := common.Int(c.JSON, "toGroupId", 0)
	if toID == 0 {
		toID = common.Int(c.JSON, "targetGroupId", 0)
	}
	mac := normalizeMAC(common.Str(c.JSON, "mac"))
	if fromID == 0 || toID == 0 || mac == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("fromGroupId、toGroupId、mac 必填"))
		return
	}
	now := common.Now()
	_, _ = s.db.Exec(`UPDATE device_group_devices SET is_deleted=1,update_time=? WHERE group_id=? AND mac=? AND is_deleted=0`, now, fromID, mac)
	_, _ = s.db.Exec(`INSERT INTO device_group_devices(create_time,update_time,is_deleted,group_id,ip,mac,name) SELECT ?,?,0,?,COALESCE(ip,''),mac,name FROM device_group_devices WHERE group_id=? AND mac=? AND is_deleted=0 LIMIT 1`, now, now, toID, fromID, mac)
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hGroupDeleteDevice(w http.ResponseWriter, r *http.Request, c *Ctx) {
	groupID := s.resolveGroupID(c)
	mac := normalizeMAC(common.Str(c.JSON, "mac"))
	now := common.Now()
	if mac != "" {
		_, _ = s.db.Exec(`UPDATE device_group_devices SET is_deleted=1,update_time=? WHERE group_id=? AND mac=?`, now, groupID, mac)
	} else if ids := toInt64s(c.JSON["ids"]); len(ids) > 0 {
		for _, id := range ids {
			_, _ = s.db.Exec(`UPDATE device_group_devices SET is_deleted=1,update_time=? WHERE id=?`, now, id)
		}
	}
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hGroupSearchDevice(w http.ResponseWriter, r *http.Request, c *Ctx) {
	kw := strings.ToLower(common.FirstNonEmpty(common.Str(c.JSON, "keyword"), common.Str(c.JSON, "name")))
	rows, err := s.db.Query(`SELECT id,group_id,COALESCE(ip,''),mac,COALESCE(name,'') FROM device_group_devices WHERE is_deleted=0`)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, gid int64
		var ip, mac, name string
		if rows.Scan(&id, &gid, &ip, &mac, &name) == nil {
			if kw == "" || strings.Contains(strings.ToLower(ip+" "+mac+" "+name), kw) {
				items = append(items, map[string]any{"id": id, "groupId": gid, "ip": ip, "mac": mac, "name": name})
			}
		}
	}
	common.OK(w, map[string]any{"devices": items, "total": len(items)})
}

func (s *Server) hGroupManagerList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rows, _ := s.db.Query(`SELECT g.id,COALESCE(g.group_name,''),m.user_id FROM device_group_managers m JOIN device_groups g ON g.id=m.group_id WHERE m.is_deleted=0 AND g.is_deleted=0`)
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id, uid int64
		var name string
		if rows.Scan(&id, &name, &uid) == nil {
			items = append(items, map[string]any{"groupId": id, "groupName": name, "userId": uid})
		}
	}
	common.OK(w, map[string]any{"managers": items, "total": len(items)})
}

func (s *Server) hGroupUpdateManager(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := s.resolveGroupID(c)
	if id == 0 {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("分组不存在"))
		return
	}
	s.setGroupManagers(id, c.JSON["managerIds"])
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hGroupOrder(w http.ResponseWriter, r *http.Request, c *Ctx) {
	orders, _ := c.JSON["orders"].([]any)
	if len(orders) == 0 {
		if list, ok := c.JSON["ids"].([]any); ok {
			for i, idv := range list {
				_, _ = s.db.Exec(`UPDATE device_groups SET order_num=?,update_time=? WHERE id=?`, i, common.Now(), anyInt(idv))
			}
		}
	} else {
		for _, o := range orders {
			if m, ok := o.(map[string]any); ok {
				_, _ = s.db.Exec(`UPDATE device_groups SET order_num=?,update_time=? WHERE id=?`, common.Int(m, "orderNum", 0), common.Now(), common.Int(m, "id", 0))
			}
		}
	}
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hGroupMoveToFolder(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := s.resolveGroupID(c)
	folderID := common.Int(c.JSON, "folderId", common.Int(c.JSON, "targetFolderId", 0))
	if id == 0 {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("分组不存在"))
		return
	}
	_, _ = s.db.Exec(`UPDATE device_groups SET folder_id=?,update_time=? WHERE id=?`, folderID, common.Now(), id)
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hGroupTreeMove(w http.ResponseWriter, r *http.Request, c *Ctx) {
	nodeType := common.FirstNonEmpty(common.Str(c.JSON, "type"), common.Str(c.JSON, "nodeType"))
	id := common.Int(c.JSON, "id", 0)
	targetFolderID := common.Int(c.JSON, "targetFolderId", common.Int(c.JSON, "folderId", 0))
	if nodeType == "" {
		if common.Str(c.JSON, "folderUid") != "" {
			nodeType = "folder"
		} else {
			nodeType = "group"
		}
	}
	if id == 0 {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("id 必填"))
		return
	}
	now := common.Now()
	switch nodeType {
	case "folder":
		_, _ = s.db.Exec(`UPDATE device_group_folders SET parent_id=?,update_time=? WHERE id=?`, targetFolderID, now, id)
	case "group":
		_, _ = s.db.Exec(`UPDATE device_groups SET folder_id=?,update_time=? WHERE id=?`, targetFolderID, now, id)
	default:
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("未知节点类型"))
		return
	}
	if order, ok := c.JSON["orderNum"]; ok {
		if nodeType == "folder" {
			_, _ = s.db.Exec(`UPDATE device_group_folders SET order_num=? WHERE id=?`, int(anyInt(order)), id)
		} else {
			_, _ = s.db.Exec(`UPDATE device_groups SET order_num=? WHERE id=?`, int(anyInt(order)), id)
		}
	}
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hGroupTreeImport(w http.ResponseWriter, r *http.Request, c *Ctx) {
	now := common.Now()
	folders := 0
	groups := 0
	devices := 0
	var importGroup func(folderID int64, node map[string]any)
	var importFolder func(parentID int64, node map[string]any)
	importFolder = func(parentID int64, node map[string]any) {
		name := common.FirstNonEmpty(common.Str(node, "name"), common.Str(node, "folderName"))
		if name == "" {
			name = "导入目录"
		}
		uid := common.FirstNonEmpty(common.Str(node, "folderUid"), common.UUID())
		res, err := s.db.Exec(`INSERT INTO device_group_folders(create_time,update_time,is_deleted,folder_uid,folder_name,parent_id,order_num) VALUES (?,?,0,?,?,?,?)`, now, now, uid, name, parentID, folders)
		if err == nil {
			folders++
			fid, _ := res.LastInsertId()
			for _, ch := range common.Slice(node, "folders") {
				if m, ok := ch.(map[string]any); ok {
					importFolder(fid, m)
				}
			}
			importGroup(fid, node)
		}
	}
	importGroup = func(folderID int64, node map[string]any) {
		for _, gv := range common.Slice(node, "groups") {
			gm, ok := gv.(map[string]any)
			if !ok {
				continue
			}
			name := common.FirstNonEmpty(common.Str(gm, "name"), common.Str(gm, "groupName"), "导入分组")
			uid := common.FirstNonEmpty(common.Str(gm, "groupUid"), common.UUID())
			res, err := s.db.Exec(`INSERT INTO device_groups(create_time,update_time,is_deleted,group_uid,group_name,folder_id,order_num) VALUES (?,?,0,?,?,?,?)`, now, now, uid, name, folderID, groups)
			if err == nil {
				groups++
				gid, _ := res.LastInsertId()
				for _, dv := range common.Slice(gm, "devices") {
					dm, ok := dv.(map[string]any)
					if !ok {
						continue
					}
					mac := normalizeMAC(common.Str(dm, "mac"))
					if mac == "" {
						continue
					}
					_, _ = s.db.Exec(`INSERT INTO device_group_devices(create_time,update_time,is_deleted,group_id,ip,mac,name) VALUES (?,?,0,?,?,?,?)`, now, now, gid, common.Str(dm, "ip"), mac, common.Str(dm, "name"))
					devices++
				}
			}
		}
	}
	if m, ok := c.JSON["folder"].(map[string]any); ok {
		importFolder(0, m)
	}
	for _, fv := range common.Slice(c.JSON, "folders") {
		if m, ok := fv.(map[string]any); ok {
			importFolder(0, m)
		}
	}
	importGroup(0, c.JSON)
	s.writeAudit(c, "group", "import", fmt.Sprintf("导入目录 %d 分组 %d 设备 %d", folders, groups, devices), "success")
	common.OK(w, map[string]any{"folders": folders, "groups": groups, "devices": devices})
}
