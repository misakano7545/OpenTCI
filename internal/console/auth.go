package console

import (
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
)

var builtinPermissions = []struct{ Key, Name string }{
	{"dashboard", "数据看板"},
	{"terminal", "终端管理"},
	{"group", "分组管理"},
	{"image", "镜像管理"},
	{"asset", "资产统计"},
	{"network", "网络管理"},
	{"user", "用户管理"},
	{"storage", "存储管理"},
	{"schedule", "计划任务"},
	{"remote", "远程协助"},
	{"tools", "系统工具"},
	{"log", "日志审计"},
	{"settings", "系统设置"},
}

func (s *Server) seed() error {
	now := common.Now()
	for i, p := range builtinPermissions {
		_, err := s.db.Exec(`INSERT INTO permissions(create_time,update_time,is_deleted,permission_key,permission_name,sort)
			SELECT ?,?,0,?,?,? WHERE NOT EXISTS (SELECT 1 FROM permissions WHERE permission_key=? AND is_deleted=0)`,
			now, now, p.Key, p.Name, i, p.Key)
		if err != nil {
			return err
		}
	}
	_, err := s.db.Exec(`INSERT INTO roles(create_time,update_time,is_deleted,role_id,name,description,is_builtin)
		SELECT ?,?,0,'super-admin','超级管理员','拥有全部权限',1 WHERE NOT EXISTS (SELECT 1 FROM roles WHERE role_id='super-admin' AND is_deleted=0)`, now, now)
	if err != nil {
		return err
	}
	var rolePK int64
	if err := s.db.QueryRow(`SELECT id FROM roles WHERE role_id='super-admin' AND is_deleted=0`).Scan(&rolePK); err != nil {
		return err
	}
	rows, err := s.db.Query(`SELECT id FROM permissions WHERE is_deleted=0`)
	if err != nil {
		return err
	}
	var permIDs []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			permIDs = append(permIDs, id)
		}
	}
	rows.Close()
	for _, pid := range permIDs {
		_, _ = s.db.Exec(`INSERT INTO role_permissions(create_time,update_time,is_deleted,role_id,permission_id)
			SELECT ?,?,0,?,? WHERE NOT EXISTS (SELECT 1 FROM role_permissions WHERE role_id=? AND permission_id=? AND is_deleted=0)`, now, now, rolePK, pid, rolePK, pid)
	}
	var userCount int
	if err := s.db.QueryRow(`SELECT count(*) FROM users WHERE is_deleted=0`).Scan(&userCount); err != nil {
		return err
	}
	if userCount == 0 {
		pw := common.Env("OTCI_ADMIN_PASSWORD", "admin")
		_, err := s.db.Exec(`INSERT INTO users(create_time,update_time,is_deleted,user_id,name,password,display_name,role_id)
			VALUES (?,?,0,?,?,?,?,?)`, now, now, "admin", "admin", common.HashPassword(pw), "管理员", rolePK)
		if err != nil {
			return err
		}
	}
	return s.ensureConfigRow()
}

func (s *Server) audit(module, action, operator, operatorID, detail, status string) {
	_, _ = s.db.Exec(`INSERT INTO audit_logs(module,action,operator,operator_id,detail,status,create_time) VALUES (?,?,?,?,?,?,?)`,
		module, action, operator, operatorID, detail, status, common.Now())
}

func (s *Server) writeAudit(c *Ctx, module, action, detail, status string) {
	op, opID := "system", ""
	if c != nil && c.User != nil {
		op, opID = c.User.Name, c.User.UserID
	}
	s.audit(module, action, op, opID, detail, status)
}

func sessionToken(r *http.Request) string {
	if c, err := r.Cookie("otci-token"); err == nil && c.Value != "" {
		return c.Value
	}
	if t := r.Header.Get("token"); t != "" {
		return t
	}
	if a := r.Header.Get("Authorization"); strings.HasPrefix(a, "Bearer ") {
		return strings.TrimPrefix(a, "Bearer ")
	}
	return ""
}

func (s *Server) createSession(u *User) *Session {
	tok := common.RandomID(32)
	sess := &Session{Token: tok, User: u, CreatedAt: time.Now(), ExpiresAt: time.Now().Add(24 * time.Hour)}
	s.sessMu.Lock()
	s.sessions[tok] = sess
	s.sessMu.Unlock()
	return sess
}

func (s *Server) sessionUser(token string) *User {
	s.sessMu.Lock()
	defer s.sessMu.Unlock()
	sess, ok := s.sessions[token]
	if !ok || time.Now().After(sess.ExpiresAt) {
		delete(s.sessions, token)
		return nil
	}
	sess.ExpiresAt = time.Now().Add(24 * time.Hour)
	return sess.User
}

func (s *Server) loadUser(where string, arg any) (*User, error) {
	row := s.db.QueryRow(`SELECT u.id,u.user_id,u.name,u.display_name,u.role_id,r.role_id,r.name FROM users u
		LEFT JOIN roles r ON r.id=u.role_id WHERE u.is_deleted=0 AND `+where, arg)
	u := &User{}
	var roleKey, roleName sql.NullString
	if err := row.Scan(&u.ID, &u.UserID, &u.Name, &u.DisplayName, &u.RoleID, &roleKey, &roleName); err != nil {
		return nil, err
	}
	u.RoleKey = roleKey.String
	u.Permissions = s.loadPermissions(u.RoleID)
	return u, nil
}

func (s *Server) loadPermissions(roleID int64) map[string]bool {
	out := map[string]bool{}
	rows, err := s.db.Query(`SELECT p.permission_key FROM role_permissions rp JOIN permissions p ON p.id=rp.permission_id
		WHERE rp.role_id=? AND rp.is_deleted=0 AND p.is_deleted=0`, roleID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			out[k] = true
		}
	}
	return out
}

func userView(u *User) map[string]any {
	perms := make([]string, 0, len(u.Permissions))
	for k := range u.Permissions {
		perms = append(perms, k)
	}
	return map[string]any{"id": u.ID, "userId": u.UserID, "name": u.Name, "displayName": u.DisplayName, "roleId": u.RoleID, "roleKey": u.RoleKey, "permissions": perms}
}

func (s *Server) registerAuthRoutes() {
	s.handle("POST", "/login", s.hLogin)
	s.handle("GET", "/check-login", s.hCheckLogin)
	s.handle("POST", "/logout", s.hLogout)
	s.handle("POST", "/auto-login", s.hAutoLogin)
	s.handle("POST", "/api/remote-user/add", s.hRemoteUserAdd)
	s.handle("GET", "/api/remote-user/list", s.hRemoteUserList)
	s.handle("POST", "/api/remote-user/delete", s.hRemoteUserDelete)
	s.handle("POST", "/api/remote-user/update", s.hRemoteUserUpdate)
	s.handle("GET", "/api/role/list", s.hRoleList)
	s.handle("POST", "/api/role/add", s.hRoleAdd)
	s.handle("POST", "/api/role/update", s.hRoleUpdate)
	s.handle("POST", "/api/role/delete", s.hRoleDelete)
	s.handle("POST", "/api/user-preference/get", s.hPrefGet)
	s.handle("POST", "/api/user-preference/set", s.hPrefSet)
	s.handle("POST", "/api/watermark-template/list", s.hWatermarkList)
	s.handle("POST", "/api/watermark-template/create", s.hWatermarkCreate)
	s.handle("POST", "/api/watermark-template/update", s.hWatermarkUpdate)
	s.handle("POST", "/api/watermark-template/delete", s.hWatermarkDelete)
	s.handle("GET", "/api/audit-logs", s.hAuditLogs)
	s.handle("POST", "/open/user-info", s.hOpenUserInfo)
}

func (s *Server) hLogin(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := common.FirstNonEmpty(common.Str(c.JSON, "name"), common.Str(c.JSON, "username"), common.Str(c.JSON, "userName"))
	pw := common.Str(c.JSON, "password")
	if name == "" || pw == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("用户名或密码不能为空"))
		return
	}
	var stored string
	err := s.db.QueryRow(`SELECT password FROM users WHERE name=? AND is_deleted=0`, name).Scan(&stored)
	if err != nil || !common.CheckPassword(stored, pw) {
		s.audit("auth", "login", name, "", "登录失败", "failed")
		common.Fail(w, http.StatusUnauthorized, "401001", errors.New("用户名或密码错误"))
		return
	}
	u, err := s.loadUser("u.name=?", name)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	sess := s.createSession(u)
	http.SetCookie(w, &http.Cookie{Name: "otci-token", Value: sess.Token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 86400})
	s.audit("auth", "login", u.Name, u.UserID, "登录成功", "success")
	// Ignore an AES-encrypted password request shape: clients should send plain JSON.
	common.OK(w, map[string]any{"token": sess.Token, "user": userView(u)})
}

func (s *Server) hCheckLogin(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if c.User == nil {
		common.Fail(w, http.StatusUnauthorized, "401000", errors.New("未登录"))
		return
	}
	common.OK(w, map[string]any{"loggedIn": true, "user": userView(c.User)})
}

func (s *Server) hLogout(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if c.Token != "" {
		s.sessMu.Lock()
		delete(s.sessions, c.Token)
		s.sessMu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{Name: "otci-token", Value: "", Path: "/", MaxAge: -1})
	common.OK(w, map[string]any{"success": true})
}

func isLocalhost(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) hAutoLogin(w http.ResponseWriter, r *http.Request, c *Ctx) {
	if !isLocalhost(r) {
		common.Fail(w, http.StatusForbidden, "403000", errors.New("自动登录仅限本机"))
		return
	}
	u, err := s.loadUser("u.name=?", "admin")
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	sess := s.createSession(u)
	http.SetCookie(w, &http.Cookie{Name: "otci-token", Value: sess.Token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: 86400})
	common.OK(w, map[string]any{"token": sess.Token, "user": userView(u)})
}

func (s *Server) hRemoteUserAdd(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := common.Str(c.JSON, "name")
	username := common.FirstNonEmpty(common.Str(c.JSON, "username"), name)
	pw := common.FirstNonEmpty(common.Str(c.JSON, "password"), "admin")
	display := common.FirstNonEmpty(common.Str(c.JSON, "displayName"), username)
	roleID := int64(common.Int(c.JSON, "roleId", 0))
	if roleID == 0 {
		roleKey := common.FirstNonEmpty(common.Str(c.JSON, "roleKey"), "super-admin")
		_ = s.db.QueryRow(`SELECT id FROM roles WHERE role_id=? AND is_deleted=0`, roleKey).Scan(&roleID)
	}
	now := common.Now()
	uid := common.Str(c.JSON, "userId")
	if uid == "" {
		uid = common.UUID()
	}
	_, err := s.db.Exec(`INSERT INTO users(create_time,update_time,is_deleted,user_id,name,password,display_name,role_id) VALUES (?,?,0,?,?,?,?,?)`,
		now, now, uid, username, common.HashPassword(pw), display, roleID)
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400002", err)
		return
	}
	s.writeAudit(c, "user", "add", "新增用户 "+username, "success")
	u, _ := s.loadUser("u.user_id=?", uid)
	common.OK(w, map[string]any{"user": userView(u), "userId": uid})
}

func (s *Server) hRemoteUserList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rows, err := s.db.Query(`SELECT id FROM users WHERE is_deleted=0 ORDER BY id`)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	var users []map[string]any
	for _, id := range ids {
		row := s.db.QueryRow(`SELECT u.id,u.user_id,u.name,u.display_name,u.role_id,COALESCE(r.role_id,''),COALESCE(r.name,'') FROM users u LEFT JOIN roles r ON r.id=u.role_id WHERE u.id=?`, id)
		var uid, name, disp, rk, rn string
		var pk, rid int64
		if row.Scan(&pk, &uid, &name, &disp, &rid, &rk, &rn) == nil {
			users = append(users, map[string]any{"id": pk, "userId": uid, "name": name, "displayName": disp, "roleId": rid, "roleKey": rk, "roleName": rn})
		}
	}
	common.OK(w, map[string]any{"users": users, "total": len(users)})
}

func (s *Server) hRemoteUserDelete(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.Int(c.JSON, "id", 0)
	uid := common.Str(c.JSON, "userId")
	if id == 0 && uid == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("id 必填"))
		return
	}
	var err error
	if id != 0 {
		_, err = s.db.Exec(`UPDATE users SET is_deleted=1,update_time=? WHERE id=?`, common.Now(), id)
	} else {
		_, err = s.db.Exec(`UPDATE users SET is_deleted=1,update_time=? WHERE user_id=?`, common.Now(), uid)
	}
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	s.writeAudit(c, "user", "delete", fmt.Sprintf("删除用户 %v%v", id, uid), "success")
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hRemoteUserUpdate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.Int(c.JSON, "id", 0)
	if id == 0 {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("id 必填"))
		return
	}
	sets := []string{"update_time=?"}
	args := []any{common.Now()}
	if v := common.Str(c.JSON, "name"); v != "" {
		sets = append(sets, "name=?")
		args = append(args, v)
	}
	if v := common.Str(c.JSON, "displayName"); v != "" {
		sets = append(sets, "display_name=?")
		args = append(args, v)
	}
	if v := common.Str(c.JSON, "password"); v != "" {
		sets = append(sets, "password=?")
		args = append(args, common.HashPassword(v))
	}
	if v := common.Int(c.JSON, "roleId", 0); v != 0 {
		sets = append(sets, "role_id=?")
		args = append(args, v)
	}
	args = append(args, id)
	_, err := s.db.Exec(`UPDATE users SET `+strings.Join(sets, ",")+` WHERE id=?`, args...)
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400002", err)
		return
	}
	s.writeAudit(c, "user", "update", fmt.Sprintf("修改用户 %d", id), "success")
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hRoleList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rows, err := s.db.Query(`SELECT id,role_id,name,COALESCE(description,''),is_builtin FROM roles WHERE is_deleted=0 ORDER BY id`)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	var roles []map[string]any
	for rows.Next() {
		var id, builtin int64
		var rk, name, desc string
		if rows.Scan(&id, &rk, &name, &desc, &builtin) == nil {
			roles = append(roles, map[string]any{"id": id, "roleId": rk, "name": name, "description": desc, "isBuiltin": builtin != 0})
		}
	}
	rows.Close()
	for _, r := range roles {
		r["permissions"] = s.rolePermissions(r["id"].(int64))
	}
	common.OK(w, map[string]any{"roles": roles, "total": len(roles)})
}

func (s *Server) rolePermissions(roleID int64) []string {
	out := []string{}
	rows, err := s.db.Query(`SELECT p.permission_key FROM role_permissions rp JOIN permissions p ON p.id=rp.permission_id WHERE rp.role_id=? AND rp.is_deleted=0`, roleID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			out = append(out, k)
		}
	}
	return out
}

func (s *Server) setRolePermissions(roleID int64, keys []string) {
	now := common.Now()
	_, _ = s.db.Exec(`UPDATE role_permissions SET is_deleted=1,update_time=? WHERE role_id=?`, now, roleID)
	for _, k := range keys {
		var pid int64
		if s.db.QueryRow(`SELECT id FROM permissions WHERE permission_key=? AND is_deleted=0`, k).Scan(&pid) != nil {
			continue
		}
		_, _ = s.db.Exec(`INSERT INTO role_permissions(create_time,update_time,is_deleted,role_id,permission_id) VALUES (?,?,0,?,?)`, now, now, roleID, pid)
	}
}

func keysFromAny(v any) []string {
	var out []string
	switch t := v.(type) {
	case []any:
		for _, x := range t {
			out = append(out, fmt.Sprintf("%v", x))
		}
	case []string:
		out = append(out, t...)
	}
	return out
}

func (s *Server) hRoleAdd(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := common.Str(c.JSON, "name")
	if name == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("角色名称必填"))
		return
	}
	rk := common.FirstNonEmpty(common.Str(c.JSON, "roleId"), common.RandomID(8))
	now := common.Now()
	res, err := s.db.Exec(`INSERT INTO roles(create_time,update_time,is_deleted,role_id,name,description,is_builtin) VALUES (?,?,0,?,?,?,0)`,
		now, now, rk, name, common.Str(c.JSON, "description"))
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400002", err)
		return
	}
	id, _ := res.LastInsertId()
	s.setRolePermissions(id, keysFromAny(c.JSON["permissions"]))
	s.writeAudit(c, "role", "add", "新增角色 "+name, "success")
	common.OK(w, map[string]any{"id": id, "roleId": rk})
}

func (s *Server) hRoleUpdate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.Int(c.JSON, "id", 0)
	if id == 0 {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("id 必填"))
		return
	}
	if v := common.Str(c.JSON, "name"); v != "" {
		_, _ = s.db.Exec(`UPDATE roles SET name=?,update_time=? WHERE id=?`, v, common.Now(), id)
	}
	if v := common.Str(c.JSON, "description"); v != "" {
		_, _ = s.db.Exec(`UPDATE roles SET description=?,update_time=? WHERE id=?`, v, common.Now(), id)
	}
	if p, ok := c.JSON["permissions"]; ok {
		s.setRolePermissions(int64(id), keysFromAny(p))
	}
	s.writeAudit(c, "role", "update", fmt.Sprintf("修改角色 %d", id), "success")
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hRoleDelete(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.Int(c.JSON, "id", 0)
	if id == 0 {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("id 必填"))
		return
	}
	var builtin int64
	_ = s.db.QueryRow(`SELECT is_builtin FROM roles WHERE id=?`, id).Scan(&builtin)
	if builtin != 0 {
		common.Fail(w, http.StatusBadRequest, "400003", errors.New("内置角色不可删除"))
		return
	}
	_, _ = s.db.Exec(`UPDATE roles SET is_deleted=1,update_time=? WHERE id=?`, common.Now(), id)
	s.writeAudit(c, "role", "delete", fmt.Sprintf("删除角色 %d", id), "success")
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hPrefGet(w http.ResponseWriter, r *http.Request, c *Ctx) {
	key := common.Str(c.JSON, "key")
	var val string
	if key != "" {
		_ = s.db.QueryRow(`SELECT value FROM user_preferences WHERE user_id=? AND pref_key=? AND is_deleted=0`, c.User.ID, key).Scan(&val)
		common.OK(w, map[string]any{"key": key, "value": val})
		return
	}
	rows, _ := s.db.Query(`SELECT pref_key,value FROM user_preferences WHERE user_id=? AND is_deleted=0`, c.User.ID)
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, v string
		if rows.Scan(&k, &v) == nil {
			out[k] = v
		}
	}
	common.OK(w, map[string]any{"preferences": out})
}

func (s *Server) hPrefSet(w http.ResponseWriter, r *http.Request, c *Ctx) {
	key := common.Str(c.JSON, "key")
	val := common.Str(c.JSON, "value")
	if key == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("key 必填"))
		return
	}
	now := common.Now()
	_, _ = s.db.Exec(`UPDATE user_preferences SET is_deleted=1,update_time=? WHERE user_id=? AND pref_key=?`, now, c.User.ID, key)
	_, err := s.db.Exec(`INSERT INTO user_preferences(create_time,update_time,is_deleted,user_id,pref_key,value) VALUES (?,?,0,?,?,?)`, now, now, c.User.ID, key, val)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hWatermarkList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rows, err := s.db.Query(`SELECT id,name,config,COALESCE(creator_user_id,''),create_time FROM watermark_templates WHERE is_deleted=0 ORDER BY id DESC`)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id int64
		var name, config, creator, ct string
		if rows.Scan(&id, &name, &config, &creator, &ct) == nil {
			items = append(items, map[string]any{"id": id, "name": name, "config": config, "creatorUserId": creator, "createTime": ct})
		}
	}
	common.OK(w, map[string]any{"templates": items, "total": len(items)})
}

func (s *Server) hWatermarkCreate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	name := common.Str(c.JSON, "name")
	if name == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("模板名称必填"))
		return
	}
	config := common.Str(c.JSON, "config")
	if config == "" {
		config = "{}"
	}
	now := common.Now()
	res, err := s.db.Exec(`INSERT INTO watermark_templates(create_time,update_time,is_deleted,name,config,creator_user_id) VALUES (?,?,0,?,?,?)`,
		now, now, name, config, c.User.UserID)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	id, _ := res.LastInsertId()
	common.OK(w, map[string]any{"id": id})
}

func (s *Server) hWatermarkUpdate(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.Int(c.JSON, "id", 0)
	if id == 0 {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("id 必填"))
		return
	}
	config := common.Str(c.JSON, "config")
	if config == "" {
		config = "{}"
	}
	_, _ = s.db.Exec(`UPDATE watermark_templates SET config=?,update_time=? WHERE id=?`, config, common.Now(), id)
	if name := common.Str(c.JSON, "name"); name != "" {
		_, _ = s.db.Exec(`UPDATE watermark_templates SET name=? WHERE id=?`, name, id)
	}
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hWatermarkDelete(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.Int(c.JSON, "id", 0)
	_, _ = s.db.Exec(`UPDATE watermark_templates SET is_deleted=1,update_time=? WHERE id=?`, common.Now(), id)
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hAuditLogs(w http.ResponseWriter, r *http.Request, c *Ctx) {
	limit := 100
	if v := r.URL.Query().Get("limit"); v != "" {
		fmt.Sscanf(v, "%d", &limit)
	}
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := s.db.Query(`SELECT id,module,action,operator,COALESCE(operator_id,''),COALESCE(detail,''),COALESCE(status,''),create_time FROM audit_logs ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id int64
		var module, action, operator, operatorID, detail, status, ct string
		if rows.Scan(&id, &module, &action, &operator, &operatorID, &detail, &status, &ct) == nil {
			items = append(items, map[string]any{"id": id, "module": module, "action": action, "operator": operator, "operatorId": operatorID, "detail": detail, "status": status, "createTime": ct})
		}
	}
	common.OK(w, map[string]any{"logs": items, "total": len(items)})
}

func (s *Server) hOpenUserInfo(w http.ResponseWriter, r *http.Request, c *Ctx) {
	tok := common.Str(c.JSON, "token")
	if tok == "" {
		tok = c.Token
	}
	if tok == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("token 必填"))
		return
	}
	u := s.sessionUser(tok)
	if u == nil {
		common.Fail(w, http.StatusUnauthorized, "401000", errors.New("token 无效"))
		return
	}
	common.OK(w, userView(u))
}
