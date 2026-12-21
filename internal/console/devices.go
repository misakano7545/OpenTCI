package console

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/misakano7545/OpenTCI/internal/common"
)

func (s *Server) registerDeviceRoutes() {
	s.handle("POST", "/api/discoverer/start", s.hDiscovererStart)
	s.handle("POST", "/api/discoverer/stop", s.hDiscovererStop)
	s.handle("POST", "/api/device/list", s.hDeviceList)
	s.handle("POST", "/api/device/list-by-ips", s.hDeviceListByIPs)
	s.handle("POST", "/api/devices/command", s.hDevicesCommand)
	s.handle("GET", "/api/devices/check-running-long-task", s.hCheckLongTask)
	s.handle("POST", "/api/device/config", s.hDeviceConfig)
	s.handle("POST", "/api/device/property", s.hDeviceConfig)
	s.handle("POST", "/api/device/search", s.hDeviceSearch)
	s.handle("POST", "/api/device/remove", s.hDeviceRemove)
	s.handle("POST", "/api/device/gray-list/remove", s.hDeviceGrayRemove)
	s.handle("POST", "/api/device/virtual-disk-list", s.hVirtualDiskList)
	s.handle("POST", "/api/device/clear-tci-recyclebin", s.hClearRecyclebin)
	s.handle("POST", "/api/device-operation-info", s.hDeviceOperationInfo)
	s.handle("POST", "/api/device/net-refresh", s.hNetRefresh)
	s.handle("POST", "/device/register", s.hDeviceRegister)
	s.handle("GET", "/api/device-policies", s.hPoliciesList)
	s.handle("POST", "/api/local-device-policies", s.hPolicySave)
	s.handle("POST", "/api/local-device-policy/delete", s.hPolicyDelete)
	s.handle("GET", "/api/asset/device-list", s.hAssetDeviceList)
	s.handle("GET", "/api/asset/model-list", s.hAssetModelList)
	s.handle("GET", "/api/asset/software-usage", s.hAssetSoftwareUsage)
	s.handle("GET", "/api/device/hardware-change-records", s.hHardwareChangeRecords)
	s.handle("GET", "/api/device/hardware-change-record-detail", s.hHardwareChangeRecordDetail)
	s.handle("POST", "/api/wakeup/all", s.hWakeupAll)
}

type Device struct {
	ID         int64  `json:"id,omitempty"`
	DeviceID   string `json:"deviceId"`
	MAC        string `json:"mac"`
	IP         string `json:"ip"`
	Name       string `json:"name"`
	Online     bool   `json:"online"`
	CPUModel   string `json:"cpuModel,omitempty"`
	BoardModel string `json:"boardModel,omitempty"`
	DiskSize   int64  `json:"diskSize,omitempty"`
	MemorySize int64  `json:"memorySize,omitempty"`
	CloudVer   string `json:"cloudDesktopVersion,omitempty"`
	GTVer      string `json:"gtVersion,omitempty"`
	Model      string `json:"model,omitempty"`
	ImageCount int64  `json:"imageCount,omitempty"`
	ImageSize  int64  `json:"imageSize,omitempty"`
}

func normalizeMAC(mac string) string {
	mac = strings.TrimSpace(strings.ReplaceAll(mac, "-", ":"))
	if mac == "" {
		return ""
	}
	hw, err := net.ParseMAC(mac)
	if err != nil {
		return strings.ToUpper(mac)
	}
	return strings.ToUpper(hw.String())
}

func (s *Server) upsertDevice(mac, ip, name string, info map[string]any) (string, error) {
	mac = normalizeMAC(mac)
	if mac == "" && ip != "" {
		mac = "IP-" + ip
	}
	if mac == "" {
		return "", errors.New("mac 不能为空")
	}
	if name == "" {
		name = common.FirstNonEmpty(common.Str(info, "name"), common.Str(info, "devicename"), "终端-"+strings.ReplaceAll(mac, ":", ""))
	}
	now := common.Now()
	deviceID := common.FirstNonEmpty(common.Str(info, "deviceId"), mac)
	var existing int64
	_ = s.db.QueryRow(`SELECT id FROM devices WHERE mac=? AND deleted_at IS NULL`, mac).Scan(&existing)
	if existing > 0 {
		_, err := s.db.Exec(`UPDATE devices SET ip=?,name=?,updated_at=? WHERE id=?`, ip, name, now, existing)
		if err != nil {
			return "", err
		}
	} else {
		_, err := s.db.Exec(`INSERT INTO devices(device_id,mac,ip,name,created_at,updated_at) VALUES (?,?,?,?,?,?)`, deviceID, mac, ip, name, now, now)
		if err != nil {
			return "", err
		}
	}
	online := 1
	if v, ok := info["online"]; ok {
		if b, ok := v.(bool); ok && !b {
			online = 0
		}
	}
	cpu := common.FirstNonEmpty(common.Str(info, "cpuModel"), common.Str(info, "cpu_model"))
	board := common.FirstNonEmpty(common.Str(info, "boardModel"), common.Str(info, "board_model"))
	model := common.Str(info, "model")
	cloudVer := common.FirstNonEmpty(common.Str(info, "cloudDesktopVersion"), common.Str(info, "version"))
	gtVer := common.FirstNonEmpty(common.Str(info, "gtVersion"), common.Str(info, "gt_version"))
	disk := int64(common.IntOf(info, "diskSize", 0))
	mem := int64(common.IntOf(info, "memorySize", 0))
	imgCount := int64(common.IntOf(info, "imageCount", 0))
	imgSize := int64(common.IntOf(info, "imageSize", 0))
	rawJSON, _ := json.Marshal(info)
	_, err := s.db.Exec(`INSERT INTO device_info(device_id,disk_size,memory_size,board_model,cpu_model,online_status,image_count,image_size,cloud_desktop_version,gt_version,model,asset_supported,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,1,?)
		ON CONFLICT(device_id) DO UPDATE SET disk_size=excluded.disk_size,memory_size=excluded.memory_size,board_model=excluded.board_model,cpu_model=excluded.cpu_model,
		online_status=excluded.online_status,image_count=excluded.image_count,image_size=excluded.image_size,cloud_desktop_version=excluded.cloud_desktop_version,
		gt_version=excluded.gt_version,model=excluded.model,updated_at=excluded.updated_at`,
		deviceID, disk, mem, board, cpu, online, imgCount, imgSize, cloudVer, gtVer, model, now)
	if err != nil {
		return "", err
	}
	_, _ = s.db.Exec(`INSERT INTO device_info_snapshots(mac,info_snapshot,create_time,update_time) VALUES (?,?,?,?)
		ON CONFLICT(mac) DO UPDATE SET info_snapshot=excluded.info_snapshot,update_time=excluded.update_time`, mac, string(rawJSON), now, now)
	return deviceID, nil
}

func (s *Server) queryDevices(where string, args ...any) ([]Device, error) {
	q := `SELECT d.id,d.device_id,d.mac,d.ip,d.name,
		COALESCE(i.online_status,1),COALESCE(i.cpu_model,''),COALESCE(i.board_model,''),COALESCE(i.disk_size,0),COALESCE(i.memory_size,0),
		COALESCE(i.cloud_desktop_version,''),COALESCE(i.gt_version,''),COALESCE(i.model,''),COALESCE(i.image_count,0),COALESCE(i.image_size,0)
		FROM devices d LEFT JOIN device_info i ON i.device_id=d.device_id
		WHERE d.deleted_at IS NULL`
	if where != "" {
		q += " AND " + where
	}
	q += " ORDER BY d.id"
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Device
	for rows.Next() {
		var d Device
		var online int64
		if err := rows.Scan(&d.ID, &d.DeviceID, &d.MAC, &d.IP, &d.Name, &online, &d.CPUModel, &d.BoardModel, &d.DiskSize, &d.MemorySize, &d.CloudVer, &d.GTVer, &d.Model, &d.ImageCount, &d.ImageSize); err == nil {
			d.Online = online != 0
			out = append(out, d)
		}
	}
	return out, nil
}

func (s *Server) deviceMap(d Device) map[string]any {
	info := map[string]any{}
	var raw string
	_ = s.db.QueryRow(`SELECT info_snapshot FROM device_info_snapshots WHERE mac=?`, d.MAC).Scan(&raw)
	if raw != "" {
		var m map[string]any
		if json.Unmarshal([]byte(raw), &m) == nil {
			for k, v := range m {
				info[k] = v
			}
		}
	}
	return map[string]any{
		"id": d.ID, "deviceId": d.DeviceID, "mac": d.MAC, "ip": d.IP, "name": d.Name, "online": d.Online,
		"onlineStatus": d.Online, "cpuModel": d.CPUModel, "boardModel": d.BoardModel, "diskSize": d.DiskSize,
		"memorySize": d.MemorySize, "cloudDesktopVersion": d.CloudVer, "gtVersion": d.GTVer, "model": d.Model,
		"imageCount": d.ImageCount, "imageSize": d.ImageSize, "info": info,
		"activeSlot": info["activeSlot"], "slots": info["slots"],
	}
}

func (s *Server) hDeviceRegister(w http.ResponseWriter, r *http.Request, c *Ctx) {
	ip := common.FirstNonEmpty(common.Str(c.JSON, "ip"), remoteIP(r))
	mac := common.Str(c.JSON, "mac")
	if mac == "" {
		mac = common.Str(c.JSON, "macAddress")
	}
	name := common.FirstNonEmpty(common.Str(c.JSON, "name"), common.Str(c.JSON, "deviceName"))
	if _, err := s.upsertDevice(mac, ip, name, c.JSON); err != nil {
		common.Fail(w, http.StatusBadRequest, "400001", err)
		return
	}
	s.broadcast("device-registered", map[string]any{"mac": normalizeMAC(mac), "ip": ip})
	common.OK(w, map[string]any{"success": true})
}

func remoteIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return h
	}
	return r.RemoteAddr
}

func (s *Server) hDeviceList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	all, _ := s.queryDevices("")
	gray := s.grayList()
	keyword := strings.ToLower(common.Str(c.JSON, "keyword"))
	groupID := common.Int(c.JSON, "groupId", 0)
	var groupMACs map[string]bool
	if groupID > 0 {
		groupMACs = map[string]bool{}
		rows, _ := s.db.Query(`SELECT mac FROM device_group_devices WHERE group_id=? AND is_deleted=0`, groupID)
		for rows.Next() {
			var m string
			if rows.Scan(&m) == nil {
				groupMACs[normalizeMAC(m)] = true
			}
		}
		rows.Close()
	}
	items := make([]map[string]any, 0, len(all))
	for _, d := range all {
		if gray[d.MAC] {
			continue
		}
		if groupMACs != nil && !groupMACs[d.MAC] {
			continue
		}
		if keyword != "" && !strings.Contains(strings.ToLower(d.Name+d.IP+d.MAC+d.CPUModel), keyword) {
			continue
		}
		items = append(items, s.deviceMap(d))
	}
	page := common.Int(c.JSON, "page", 1)
	pageSize := common.Int(c.JSON, "pageSize", len(items)+1)
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 50
	}
	start := (page - 1) * pageSize
	if start > len(items) {
		start = len(items)
	}
	end := start + pageSize
	if end > len(items) {
		end = len(items)
	}
	common.OK(w, map[string]any{"devices": items[start:end], "total": len(items), "onlineCount": countOnline(items), "page": page, "pageSize": pageSize})
}

func countOnline(items []map[string]any) int {
	n := 0
	for _, it := range items {
		if b, _ := it["online"].(bool); b {
			n++
		}
	}
	return n
}

func (s *Server) grayList() map[string]bool {
	out := map[string]bool{}
	rows, err := s.db.Query(`SELECT mac FROM device_gray_list`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var m string
		if rows.Scan(&m) == nil {
			out[normalizeMAC(m)] = true
		}
	}
	return out
}

func (s *Server) hDeviceListByIPs(w http.ResponseWriter, r *http.Request, c *Ctx) {
	want := map[string]bool{}
	for _, v := range common.Slice(c.JSON, "ips") {
		want[fmt.Sprintf("%v", v)] = true
	}
	if ips := common.Str(c.JSON, "ip"); ips != "" {
		want[ips] = true
	}
	all, _ := s.queryDevices("")
	items := []map[string]any{}
	for _, d := range all {
		if len(want) == 0 || want[d.IP] {
			items = append(items, s.deviceMap(d))
		}
	}
	common.OK(w, map[string]any{"devices": items, "total": len(items)})
}

func (s *Server) hDeviceSearch(w http.ResponseWriter, r *http.Request, c *Ctx) {
	kw := strings.ToLower(common.FirstNonEmpty(common.Str(c.JSON, "keyword"), common.Str(c.JSON, "name"), common.Str(c.JSON, "ip")))
	all, _ := s.queryDevices("")
	items := []map[string]any{}
	for _, d := range all {
		if kw == "" || strings.Contains(strings.ToLower(d.Name+" "+d.IP+" "+d.MAC+" "+d.CPUModel+" "+d.BoardModel), kw) {
			items = append(items, s.deviceMap(d))
		}
	}
	common.OK(w, map[string]any{"devices": items, "total": len(items)})
}

func (s *Server) hDeviceConfig(w http.ResponseWriter, r *http.Request, c *Ctx) {
	ip := common.FirstNonEmpty(common.Str(c.JSON, "ip"), common.Str(c.JSON, "address"))
	mac := normalizeMAC(common.Str(c.JSON, "mac"))
	var where string
	var arg any
	switch {
	case mac != "":
		where, arg = "d.mac=?", mac
	case ip != "":
		where, arg = "d.ip=?", ip
	default:
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("ip 或 mac 必填"))
		return
	}
	all, _ := s.queryDevices(where, arg)
	if len(all) == 0 {
		common.Fail(w, http.StatusNotFound, "404001", errors.New("设备不存在"))
		return
	}
	common.OK(w, s.deviceMap(all[0]))
}

func (s *Server) hDeviceRemove(w http.ResponseWriter, r *http.Request, c *Ctx) {
	mac := normalizeMAC(common.FirstNonEmpty(common.Str(c.JSON, "mac"), common.Str(c.JSON, "macAddress")))
	ip := common.Str(c.JSON, "ip")
	if mac == "" && ip != "" {
		_ = s.db.QueryRow(`SELECT mac FROM devices WHERE ip=? AND deleted_at IS NULL`, ip).Scan(&mac)
		mac = normalizeMAC(mac)
	}
	if mac == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("mac 必填"))
		return
	}
	now := common.Now()
	name := common.Str(c.JSON, "name")
	_, _ = s.db.Exec(`INSERT INTO device_gray_list(mac,ip,name,create_time,update_time) VALUES (?,?,?,?,?)
		ON CONFLICT(mac) DO UPDATE SET ip=excluded.ip,name=excluded.name,update_time=excluded.update_time`, mac, ip, name, now, now)
	_, _ = s.db.Exec(`UPDATE devices SET deleted_at=?,updated_at=? WHERE mac=? AND deleted_at IS NULL`, now, now, mac)
	s.writeAudit(c, "terminal", "remove", "移除设备 "+mac, "success")
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hDeviceGrayRemove(w http.ResponseWriter, r *http.Request, c *Ctx) {
	mac := normalizeMAC(common.Str(c.JSON, "mac"))
	if mac == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("mac 必填"))
		return
	}
	_, _ = s.db.Exec(`DELETE FROM device_gray_list WHERE mac=?`, mac)
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hDevicesCommand(w http.ResponseWriter, r *http.Request, c *Ctx) {
	ts := int64(common.Int(c.JSON, "timestamp", 0))
	if ts != 0 {
		diff := time.Now().Unix() - ts
		if diff < 0 {
			diff = -diff
		}
		if diff > 180 {
			common.Fail(w, http.StatusBadRequest, "400010", errors.New("指令时间戳已过期"))
			return
		}
	}
	cmd := common.Map(c.JSON, "command")
	ctype := common.FirstNonEmpty(common.Str(cmd, "type"), common.Str(c.JSON, "type"))
	if ctype == "" {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("command.type 必填"))
		return
	}
	params, _ := cmd["params"].(map[string]any)
	if params == nil {
		params, _ = c.JSON["params"].(map[string]any)
	}
	if params == nil {
		params = map[string]any{}
	}
	if sign := common.Str(c.JSON, "sign"); sign != "" && ts != 0 {
		if !common.VerifySign(s.cfg.SignKey, ctype, params, ts, sign) {
			common.Fail(w, http.StatusForbidden, "403010", errors.New("指令签名校验失败"))
			return
		}
	}
	var targets []map[string]any
	if arr, ok := c.JSON["devices"].([]any); ok {
		for _, v := range arr {
			switch t := v.(type) {
			case map[string]any:
				targets = append(targets, t)
			case string:
				targets = append(targets, map[string]any{"mac": t})
			}
		}
	}
	if len(targets) == 0 { // single device at the top level
		if mac, ip := common.Str(c.JSON, "mac"), common.Str(c.JSON, "ip"); mac != "" || ip != "" {
			targets = append(targets, map[string]any{"mac": mac, "ip": ip})
		}
	}
	results := s.dispatchDeviceCommand(r, c, ctype, params, targets)
	common.OK(w, map[string]any{"results": results, "total": len(results), "type": ctype})
}

// dispatchDeviceCommand sends one console command type to each target through
// its persistent signal WebSocket and returns per-device results.
func (s *Server) dispatchDeviceCommand(r *http.Request, c *Ctx, ctype string, params map[string]any, targets []map[string]any) []map[string]any {
	results := []map[string]any{}
	method := deviceMethodFor(ctype)
	all, _ := s.queryDevices("")
	for _, t := range targets {
		mac := normalizeMAC(common.Str(t, "mac"))
		ip := common.Str(t, "ip")
		var found *Device
		for i := range all {
			if (mac != "" && all[i].MAC == mac) || (mac == "" && ip != "" && all[i].IP == ip) {
				found = &all[i]
				break
			}
		}
		if found == nil {
			results = append(results, map[string]any{"mac": mac, "ip": ip, "success": false, "delivered": false, "message": "设备不存在"})
			continue
		}
		entry := map[string]any{"mac": found.MAC, "ip": found.IP, "success": false, "delivered": false, "taskId": common.RandomID(8), "method": method}
		switch {
		case ctype == "wakeup":
			if sendWOL(found.MAC) {
				entry["success"], entry["delivered"] = true, true
			} else {
				entry["message"] = "唤醒包发送失败"
			}
		case method != "" && found.IP != "":
			rep, err := s.devices.get(s.signalAddr(found.IP)).call(r.Context(), method, params, s.cfg.SignKey)
			if err != nil {
				entry["message"] = err.Error()
			} else {
				entry["success"], entry["delivered"], entry["result"] = true, true, rep.Result
			}
		case method == "":
			entry["message"] = "无可用终端方法"
		default:
			entry["message"] = "设备缺少 IP"
		}
		status := "failed"
		if ok, _ := entry["success"].(bool); ok {
			status = "success"
		}
		if c != nil {
			s.writeAudit(c, "command", ctype, fmt.Sprintf("向 %s 下发 %s", found.MAC, ctype), status)
		}
		results = append(results, entry)
	}
	return results
}

func (s *Server) hCheckLongTask(w http.ResponseWriter, r *http.Request, c *Ctx) {
	running := false
	s.tasksMu.Lock()
	for _, t := range s.tasks {
		if t.Status == "running" || t.Status == "queued" {
			running = true
			break
		}
	}
	s.tasksMu.Unlock()
	common.OK(w, map[string]any{"running": running, "hasLongTask": running})
}

func (s *Server) hVirtualDiskList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	mac := normalizeMAC(common.Str(c.JSON, "mac"))
	disks := []any{}
	var raw string
	_ = s.db.QueryRow(`SELECT info_snapshot FROM device_info_snapshots WHERE mac=?`, mac).Scan(&raw)
	if raw != "" {
		var m map[string]any
		if json.Unmarshal([]byte(raw), &m) == nil {
			if d, ok := m["virtualDisks"].([]any); ok {
				disks = d
			}
		}
	}
	common.OK(w, map[string]any{"disks": disks, "total": len(disks)})
}

func (s *Server) hClearRecyclebin(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.deviceShortcut(w, r, c, "method.device.clear.tci.recyclebin")
}

func (s *Server) hDeviceOperationInfo(w http.ResponseWriter, r *http.Request, c *Ctx) {
	op := common.Str(c.JSON, "operation")
	if op == "" {
		op = common.Str(c.JSON, "key")
	}
	ops := map[string]any{
		"reboot":         map[string]any{"name": "重启", "params": []string{}},
		"shutdown":       map[string]any{"name": "关机", "params": []string{}},
		"restore":        map[string]any{"name": "还原", "params": []string{"deleteDataDisk", "exec"}},
		"defaultSetting": map[string]any{"name": "默认设置", "params": []string{}},
		"network":        map[string]any{"name": "网络配置", "params": []string{"mac", "dhcp", "ip", "mask", "gateway", "dns"}},
		"wakeup":         map[string]any{"name": "唤醒", "params": []string{}},
		"clearRecycle":   map[string]any{"name": "清空回收站", "params": []string{}},
	}
	if op == "" {
		common.OK(w, map[string]any{"operations": ops})
		return
	}
	info, ok := ops[op]
	if !ok {
		common.Fail(w, http.StatusNotFound, "404001", errors.New("未知操作"))
		return
	}
	common.OK(w, map[string]any{"operation": op, "info": info})
}

func (s *Server) hNetRefresh(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.deviceShortcut(w, r, c, "method.device.net.refresh")
}

// deviceShortcut runs a single terminal method for one device given by mac/ip
// and returns that device's reply directly.
func (s *Server) deviceShortcut(w http.ResponseWriter, r *http.Request, c *Ctx, method string) {
	target := map[string]any{"mac": common.Str(c.JSON, "mac"), "ip": common.Str(c.JSON, "ip")}
	res := s.dispatchDeviceCommand(r, c, method, map[string]any{}, []map[string]any{target})
	entry := map[string]any{"success": false, "delivered": false, "message": "缺少设备标识"}
	if len(res) > 0 {
		entry = res[0]
	}
	common.OK(w, entry)
}

func (s *Server) hPoliciesList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rows, err := s.db.Query(`SELECT id,task_id,payload,create_time,update_time FROM device_policies WHERE is_deleted=0 ORDER BY id`)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	defer rows.Close()
	var policies []map[string]any
	for rows.Next() {
		var id int64
		var taskID, payload, ct, ut string
		if rows.Scan(&id, &taskID, &payload, &ct, &ut) == nil {
			var p any
			_ = json.Unmarshal([]byte(payload), &p)
			policies = append(policies, map[string]any{"id": id, "taskId": taskID, "payload": p, "createTime": ct, "updateTime": ut})
		}
	}
	common.OK(w, map[string]any{"policies": policies, "total": len(policies)})
}

func (s *Server) hPolicySave(w http.ResponseWriter, r *http.Request, c *Ctx) {
	body := c.JSON
	taskID := common.FirstNonEmpty(common.Str(body, "taskId"), common.Str(common.Map(body, "task"), "id"))
	if taskID == "" {
		taskID = common.UUID()
	}
	payload := body
	if p, ok := body["payload"]; ok {
		if m, ok := p.(map[string]any); ok {
			payload = m
		}
	}
	b, _ := json.Marshal(payload)
	now := common.Now()
	_, err := s.db.Exec(`INSERT INTO device_policies(create_time,update_time,is_deleted,task_id,payload) VALUES (?,?,0,?,?)
		ON CONFLICT(task_id) DO UPDATE SET payload=excluded.payload,update_time=excluded.update_time,is_deleted=0`, now, now, taskID, string(b))
	if err != nil {
		common.Fail(w, http.StatusBadRequest, "400002", err)
		return
	}
	s.writeAudit(c, "schedule", "save", "保存计划任务 "+taskID, "success")
	common.OK(w, map[string]any{"id": taskID, "taskId": taskID})
}

func (s *Server) hPolicyDelete(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id := common.Int(c.JSON, "id", 0)
	taskID := common.Str(c.JSON, "taskId")
	if id != 0 {
		_, _ = s.db.Exec(`UPDATE device_policies SET is_deleted=1,update_time=? WHERE id=?`, common.Now(), id)
	} else if taskID != "" {
		_, _ = s.db.Exec(`UPDATE device_policies SET is_deleted=1,update_time=? WHERE task_id=?`, common.Now(), taskID)
	} else {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("id 或 taskId 必填"))
		return
	}
	common.OK(w, map[string]any{"success": true})
}

func (s *Server) hAssetDeviceList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rows, err := s.db.Query(`SELECT device_id,COALESCE(disk_size,0),COALESCE(memory_size,0),COALESCE(board_model,''),COALESCE(cpu_model,''),COALESCE(online_status,0),COALESCE(image_count,0),COALESCE(image_size,0),COALESCE(cloud_desktop_version,''),COALESCE(gt_version,''),COALESCE(model,'') FROM device_info WHERE deleted_at IS NULL ORDER BY id`)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var deviceID, board, cpu, cloudVer, gtVer, model string
		var disk, mem, imageCount, imageSize, online int64
		if rows.Scan(&deviceID, &disk, &mem, &board, &cpu, &online, &imageCount, &imageSize, &cloudVer, &gtVer, &model) == nil {
			items = append(items, map[string]any{"deviceId": deviceID, "diskSize": disk, "memorySize": mem, "boardModel": board, "cpuModel": cpu, "online": online != 0, "imageCount": imageCount, "imageSize": imageSize, "cloudDesktopVersion": cloudVer, "gtVersion": gtVer, "model": model})
		}
	}
	common.OK(w, map[string]any{"devices": items, "total": len(items)})
}

func (s *Server) hAssetModelList(w http.ResponseWriter, r *http.Request, c *Ctx) {
	counts := map[string]int{}
	for _, field := range []string{"cpu_model", "board_model", "model"} {
		rows, err := s.db.Query(`SELECT COALESCE(` + field + `,''),count(*) FROM device_info WHERE deleted_at IS NULL GROUP BY ` + field)
		if err != nil {
			continue
		}
		for rows.Next() {
			var name string
			var n int
			if rows.Scan(&name, &n) == nil && name != "" {
				counts[field+":"+name] += n
			}
		}
		rows.Close()
	}
	var models []map[string]any
	for k, n := range counts {
		parts := strings.SplitN(k, ":", 2)
		models = append(models, map[string]any{"kind": parts[0], "model": parts[1], "count": n})
	}
	common.OK(w, map[string]any{"models": models, "total": len(models)})
}

func (s *Server) hAssetSoftwareUsage(w http.ResponseWriter, r *http.Request, c *Ctx) {
	rows, err := s.db.Query(`SELECT device_id,software_name,COALESCE(version,''),COALESCE(sum(duration),0),COALESCE(sum(times),0) FROM software_usage WHERE deleted_at IS NULL GROUP BY device_id,software_name,version ORDER BY sum(duration) DESC LIMIT 500`)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var deviceID, name, version string
		var duration, times int64
		if rows.Scan(&deviceID, &name, &version, &duration, &times) == nil {
			items = append(items, map[string]any{"deviceId": deviceID, "softwareName": name, "version": version, "duration": duration, "times": times})
		}
	}
	common.OK(w, map[string]any{"usage": items, "total": len(items)})
}

func (s *Server) hHardwareChangeRecords(w http.ResponseWriter, r *http.Request, c *Ctx) {
	deviceID := common.FirstNonEmpty(r.URL.Query().Get("deviceId"), r.URL.Query().Get("mac"))
	rows, err := s.db.Query(`SELECT id,device_id,type,COALESCE(change_content,''),created_at FROM device_change_record WHERE deleted_at IS NULL AND (?='' OR device_id=?) ORDER BY id DESC LIMIT 200`, deviceID, deviceID)
	if err != nil {
		common.Fail(w, http.StatusInternalServerError, "500000", err)
		return
	}
	defer rows.Close()
	var items []map[string]any
	for rows.Next() {
		var id int64
		var did, content, ct string
		var typ int
		if rows.Scan(&id, &did, &typ, &content, &ct) == nil {
			items = append(items, map[string]any{"id": id, "deviceId": did, "type": typ, "changeContent": content, "createdAt": ct})
		}
	}
	common.OK(w, map[string]any{"records": items, "total": len(items)})
}

func (s *Server) hHardwareChangeRecordDetail(w http.ResponseWriter, r *http.Request, c *Ctx) {
	id, _ := strconv.Atoi(common.FirstNonEmpty(r.URL.Query().Get("id"), r.URL.Query().Get("recordId")))
	var did, content, ct string
	var typ int
	err := s.db.QueryRow(`SELECT device_id,type,COALESCE(change_content,''),created_at FROM device_change_record WHERE id=?`, id).Scan(&did, &typ, &content, &ct)
	if err != nil {
		common.Fail(w, http.StatusNotFound, "404001", errors.New("记录不存在"))
		return
	}
	common.OK(w, map[string]any{"id": id, "deviceId": did, "type": typ, "changeContent": content, "createdAt": ct})
}

func (s *Server) hWakeupAll(w http.ResponseWriter, r *http.Request, c *Ctx) {
	all, _ := s.queryDevices("")
	n := 0
	for _, d := range all {
		if sendWOL(d.MAC) {
			n++
		}
	}
	s.writeAudit(c, "terminal", "wakeup-all", fmt.Sprintf("唤醒 %d 台设备", n), "success")
	common.OK(w, map[string]any{"success": true, "count": n})
}

func sendWOL(mac string) bool {
	hw, err := net.ParseMAC(mac)
	if err != nil || len(hw) != 6 {
		return false
	}
	pkt := make([]byte, 102)
	for i := 0; i < 6; i++ {
		pkt[i] = 0xff
	}
	for i := 1; i < 16; i++ {
		copy(pkt[i*6:(i+1)*6], hw)
	}
	conn, err := net.Dial("udp4", "255.255.255.255:9")
	if err != nil {
		return false
	}
	defer conn.Close()
	_, err = conn.Write(pkt)
	return err == nil
}

// hDiscovererStart scans a TCP port range for endpoints listening on the
// terminal signal port. Results enter the device pool as unverified entries
// until the terminal registers its hardware details.
func (s *Server) hDiscovererStart(w http.ResponseWriter, r *http.Request, c *Ctx) {
	start := common.FirstNonEmpty(common.Str(c.JSON, "startIp"), common.Str(c.JSON, "ipRangeStart"))
	end := common.FirstNonEmpty(common.Str(c.JSON, "endIp"), common.Str(c.JSON, "ipRangeEnd"))
	if start == "" {
		start = "192.168.1.1"
		end = "192.168.1.254"
	}
	if end == "" {
		end = start
	}
	si, ei := ipToUint(start), ipToUint(end)
	if si == 0 || ei < si {
		common.Fail(w, http.StatusBadRequest, "400001", errors.New("IP 范围无效"))
		return
	}
	if ei-si > 4096 {
		ei = si + 4096
	}
	port := common.Int(c.JSON, "port", 12377)
	s.discoveryMu.Lock()
	if s.discoveryOn {
		s.discoveryMu.Unlock()
		common.OK(w, map[string]any{"running": true, "message": "发现任务已在运行"})
		return
	}
	s.discoveryOn = true
	ch := make(chan struct{})
	s.discoveryCh = ch
	s.discoveryMu.Unlock()
	go func() {
		defer func() {
			s.discoveryMu.Lock()
			s.discoveryOn = false
			s.discoveryMu.Unlock()
		}()
		sem := make(chan struct{}, 64)
		for ip := si; ip <= ei; ip++ {
			select {
			case <-ch:
				return
			default:
			}
			ipStr := uintToIP(ip)
			sem <- struct{}{}
			go func(ipStr string) {
				defer func() { <-sem }()
				conn, err := net.DialTimeout("tcp", net.JoinHostPort(ipStr, strconv.Itoa(port)), 300*time.Millisecond)
				if err != nil {
					return
				}
				conn.Close()
				now := common.Now()
				_, _ = s.db.Exec(`INSERT INTO device_discovery_cache(create_time,update_time,is_deleted,ip,mac,name) VALUES (?,?,0,?,'','')`, now, now, ipStr)
			}(ipStr)
		}
	}()
	s.writeAudit(c, "terminal", "discoverer-start", fmt.Sprintf("扫描 %s-%s:%d", start, end, port), "success")
	common.OK(w, map[string]any{"running": true})
}

func (s *Server) hDiscovererStop(w http.ResponseWriter, r *http.Request, c *Ctx) {
	s.discoveryMu.Lock()
	if s.discoveryOn && s.discoveryCh != nil {
		close(s.discoveryCh)
		s.discoveryOn = false
	}
	s.discoveryMu.Unlock()
	common.OK(w, map[string]any{"running": false})
}

func ipToUint(ipStr string) uint32 {
	ip := net.ParseIP(ipStr).To4()
	if ip == nil {
		return 0
	}
	return uint32(ip[0])<<24 | uint32(ip[1])<<16 | uint32(ip[2])<<8 | uint32(ip[3])
}

func uintToIP(v uint32) string {
	return fmt.Sprintf("%d.%d.%d.%d", byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
}
