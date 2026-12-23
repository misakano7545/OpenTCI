package guesttool

// Implementations for the remaining RE method.* names (the ones the original
// guesttool exposes on its local WebSocket / signal channel), plus the shared
// data builders used by the software_activity HTTP handlers.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/misakano7545/OpenTCI/internal/common"
)

type methodFunc func(a *Agent, p map[string]any) (map[string]any, error)

// ok marks a response as successful.
func ok(fields map[string]any) map[string]any {
	fields["success"] = true
	return fields
}

var extraMethods = map[string]methodFunc{
	// deploy / hints
	"method.deploy.showHandupWindow":                            handupWindow,
	"method.hintWindow.modifyImageSuccess.push":                 hintWindowPush,
	"method.hintWindow.modifyStepHint.push":                     hintWindowPush,
	"method.hintWindow.unexpectedShutdownWhileMergeImage.push":  hintWindowPush,
	"method.hintWindow.unexpectedShutdownWhileModifyImage.push": hintWindowPush,
	// device / image
	"method.device.revertMetaOS":                            revertMetaOS,
	"method.image.interruptTransfer":                        interruptTransfer,
	"method.imageImport.cancel":                             interruptTransfer,
	"method.transfer.progress.cancel":                       transferProgressCancel,
	"method.image.list":                                     listImagesExtra,
	"method.image.merge.current.image":                      mergeCurrentImage,
	"method.system.mergeImage":                              mergeCurrentImage,
	"method.image.reportTaskProgress":                       reportTaskProgress,
	"method.image.reset.aliasName":                          resetAliasName,
	"method.image.runImage.info":                            runImageInfo,
	"method.image.serverControlPanel.downloadImage":         cpDownloadImage,
	"method.image.serverControlPanel.uploadImage":           cpUploadImage,
	"method.image.set.defaultImage":                         setDefaultImage,
	"method.image.switch":                                   switchImageHandler,
	"method.image.switchImage":                              switchImageHandler,
	"method.image.synchronousTransfer.receive":              (*Agent).syncReceive,
	"method.image.synchronousTransfer.confirmReceive":       (*Agent).syncConfirmReceive,
	"method.image.synchronousTransfer.progress":             syncProgressOnly,
	"method.image.synchronousTransfer.sendProgress":         syncProgressOnly,
	"method.image.synchronousTransfer.cancel":               syncCancelOnly,
	"method.image.synchronousTransfer.celinkPause":          syncCelinkPauseOn,
	"method.image.synchronousTransfer.celinkPauseConfirm":   syncCelinkPauseOff,
	"method.image.synchronousTransfer.seed.strategy":        syncSeedStrategyGet,
	"method.image.synchronousTransfer.seed.strategyConfirm": syncSeedStrategyConfirm,
	"method.image.synchronousTransfer.startSend":            (*Agent).syncStartSend,
	"method.image.synchronousTransfer.stopSend":             syncCancelOnly,
	"method.imageExport.export":                             exportImages,
	"method.imageExport.listUDisk":                          listUDisk,
	"method.imageImport.progress":                           importProgress,
	// network / property / watermark
	"method.network.config.get": networkConfigGet,
	// Windows guest agent only (SeewoGuestAgent.exe carries 15 method names the
	// Linux host side does not; fields not yet recovered, see docs/COMPATIBILITY.md).
	"method.network.config.set":              networkConfigSet,
	"method.network.set.netConfig":           networkConfigSet,
	"method.system.networkConfig":            networkConfigSet,
	"method.network.switch.mode":             netSwitchMode,
	"method.net.topo.get":                    netTopoGet,
	"method.net.topo.set":                    netTopoSet,
	"method.net.topo.clear":                  netTopoClear,
	"method.common.upper.sync":               commonSync,
	"method.common.lower.sync":               commonSync,
	"method.app.runmode":                     appRunmode,
	"method.device.set.bootMode":             deviceSetBootMode,
	"method.device.set.user.name":            deviceSetUserName,
	"method.image.copy":                      imageCopy,
	"method.reboot":                          rebootAlias,
	"method.shutdown":                        shutdownAlias,
	"method.property.config.batch.get":       propertyBatch,
	"method.property.config.refresh":         propertyBatch,
	"method.property.get":                    propertyGet,
	"method.property.set":                    propertySet,
	"method.screenWatermark.getInfos":        watermarkGet,
	"method.screenWatermark.infoUpdate.push": watermarkPush,
	"method.screenWatermark.setSwitch":       watermarkSetSwitch,
	"method.service.post.connectConfig":      serviceConnectConfig,
	"method.service.serviceAddr.get":         serviceAddrGet,
	"method.service.serviceAddr.set":         serviceAddrSet,
	// system / misc
	"method.setting.sysInfo":                                   settingSysInfo,
	"method.software_activity.v3.activity.fetch.boot_software": bootSoftwareMethod,
	"method.software_activity.v3.boot.fetch":                   bootFetchMethod,
	"method.software_activity.v3.software.info.query":          softwareInfoMethod,
	"method.sys.disk":                                          sysDisk,
	"method.system.authType.get":                               authTypeGet,
	"method.system.notice.switchOs":                            noticeSwitchOs,
	"method.system.passwdAuth":                                 passwdAuth,
	"method.system.postRebootMetaOS":                           postRebootMetaOS,
	"method.system.shutdown":                                   systemShutdown,
	"method.task.policy.execute.tip":                           taskPolicyTip,
	"method.transfer.progress":                                 transferProgress,
	"method.unitserver.addr.get":                               unitserverAddrGet,
	"method.upper.sync.service":                                upperSyncService,
	"method.usb.default.control":                               usbSet,
	"method.usb.get.default.control":                           usbGet,
	"method.usb.disableUSB":                                    usbDisable,
	"method.usb.status.info":                                   usbStatus,
}

func handupWindow(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.writeState("handup.json", map[string]any{"shown": true, "params": p, "at": common.Now()})
	return ok(map[string]any{"shown": true}), nil
}

func hintWindowPush(a *Agent, p map[string]any) (map[string]any, error) {
	list := []map[string]any{}
	if a.readState("hints.json", &list); len(list) > 19 {
		list = list[len(list)-19:]
	}
	list = append(list, map[string]any{"params": p, "at": common.Now()})
	_ = a.writeState("hints.json", list)
	return ok(map[string]any{"hint": p}), nil
}

func revertMetaOS(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.setEfiVar("BootGuestOS", "0")
	return ok(map[string]any{"bootGuestOS": "0"}), nil
}

func interruptTransfer(a *Agent, p map[string]any) (map[string]any, error) {
	id := common.FirstNonEmpty(common.Str(p, "transferId"), common.Str(p, "taskId"), common.Str(p, "id"))
	return a.cancelTransfer(id), nil
}

func transferProgressCancel(a *Agent, p map[string]any) (map[string]any, error) {
	id := common.FirstNonEmpty(common.Str(p, "transferId"), common.Str(p, "id"), common.Str(p, "taskId"))
	return a.cancelTransfer(id), nil
}

func listImagesExtra(a *Agent, p map[string]any) (map[string]any, error) {
	var cur map[string]any
	_ = a.readState("current-image.json", &cur)
	return ok(map[string]any{"images": a.listImages(), "current": cur}), nil
}

func mergeCurrentImage(a *Agent, p map[string]any) (map[string]any, error) {
	var cur map[string]any
	_ = a.readState("current-image.json", &cur)
	name, _ := cur["imageAliasName"].(string)
	res := map[string]any{"image": name, "merged": false, "dryRun": !a.cfg.AllowSystemActions}
	if name == "" {
		return ok(res), nil
	}
	path := filepath.Join(a.cfg.DiskDir, filepath.Base(name))
	if !strings.HasSuffix(path, ".diff.qcow2") {
		res["reason"] = "not a diff image"
		return ok(res), nil
	}
	if !a.cfg.AllowSystemActions {
		return ok(res), nil
	}
	if err := runCommand("qemu-img", "commit", path); err != nil {
		return nil, err
	}
	res["merged"] = true
	_ = os.Remove(path)
	return ok(res), nil
}

func reportTaskProgress(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.writeState("task-progress.json", map[string]any{"params": p, "at": common.Now()})
	return ok(map[string]any{"reported": true}), nil
}

func resetAliasName(a *Agent, p map[string]any) (map[string]any, error) {
	alias := common.FirstNonEmpty(common.Str(p, "aliasName"), common.Str(p, "imageAliasName"), common.Str(p, "name"))
	_ = a.writeState("image-alias.json", map[string]any{"aliasName": alias, "at": common.Now()})
	var cur map[string]any
	if alias != "" && a.readState("current-image.json", &cur) && cur != nil {
		cur["imageAliasName"] = alias
		_ = a.writeState("current-image.json", cur)
	}
	return ok(map[string]any{"aliasName": alias}), nil
}

func runImageInfo(a *Agent, p map[string]any) (map[string]any, error) {
	var cur map[string]any
	_ = a.readState("current-image.json", &cur)
	return ok(map[string]any{"image": cur, "activeSlot": ActiveSlot(), "slots": SlotInfo(), "images": a.listImages()}), nil
}

func cpDownloadImage(a *Agent, p map[string]any) (map[string]any, error) {
	if url := common.FirstNonEmpty(common.Str(p, "url"), common.Str(p, "downloadUrl")); url != "" {
		return a.downloadImage(p)
	}
	if path := common.Str(p, "path"); path != "" {
		return a.importImages(p)
	}
	id := common.RandomID(10)
	_ = a.writeState("cp-download-"+id+".json", map[string]any{"id": id, "params": p, "status": "accepted", "at": common.Now()})
	return ok(map[string]any{"accepted": true, "simulated": true, "taskId": id}), nil
}

func cpUploadImage(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.writeState("cp-upload.json", map[string]any{"params": p, "at": common.Now()})
	return ok(map[string]any{"accepted": true, "simulated": true, "images": p["imageInfos"]}), nil
}

func setDefaultImage(a *Agent, p map[string]any) (map[string]any, error) {
	def := map[string]any{"markId": common.Str(p, "markId"), "versionId": common.Str(p, "versionId"), "at": common.Now()}
	_ = a.writeState("default-image.json", def)
	return ok(map[string]any{"default": def}), nil
}

func switchImageHandler(a *Agent, p map[string]any) (map[string]any, error) {
	return a.switchImage(p)
}

// syncProgressOnly / syncCancelOnly adapt the sync helpers to the table type.
func syncProgressOnly(a *Agent, p map[string]any) (map[string]any, error) {
	return a.syncProgress(p), nil
}

func syncCancelOnly(a *Agent, p map[string]any) (map[string]any, error) {
	return a.syncCancel(p), nil
}

func syncCelinkPauseOn(a *Agent, p map[string]any) (map[string]any, error) {
	return a.syncCelinkPause(true), nil
}

func syncCelinkPauseOff(a *Agent, p map[string]any) (map[string]any, error) {
	return a.syncCelinkPause(false), nil
}

func syncSeedStrategyGet(a *Agent, p map[string]any) (map[string]any, error) {
	return a.syncSeedStrategy(p, false), nil
}

func syncSeedStrategyConfirm(a *Agent, p map[string]any) (map[string]any, error) {
	return a.syncSeedStrategy(p, true), nil
}

// exportImages copies the selected (or current) images into a target folder
// such as a mounted USB disk.
func exportImages(a *Agent, p map[string]any) (map[string]any, error) {
	target := common.FirstNonEmpty(common.Str(p, "target"), common.Str(p, "dest"), common.Str(p, "udiskPath"))
	if target == "" {
		target = filepath.Join(a.cfg.DiskDir, "export")
	}
	if err := os.MkdirAll(target, 0o755); err != nil {
		return nil, err
	}
	names := paramStrings(p, "imageNames")
	if len(names) == 0 {
		if n := common.FirstNonEmpty(common.Str(p, "name"), common.Str(p, "imageAliasName")); n != "" {
			names = []string{n}
		}
	}
	if len(names) == 0 {
		var cur map[string]any
		if a.readState("current-image.json", &cur) {
			if n, _ := cur["imageAliasName"].(string); n != "" {
				names = []string{n}
			}
		}
	}
	files := []map[string]any{}
	for _, n := range names {
		src := filepath.Join(a.cfg.DiskDir, filepath.Base(n))
		if _, err := os.Stat(src); err != nil {
			continue
		}
		dst := filepath.Join(target, filepath.Base(n))
		size, digest, err := copyFile(src, dst, func(int64) error { return nil })
		if err != nil {
			return nil, err
		}
		files = append(files, map[string]any{"name": filepath.Base(n), "path": dst, "size": size, "sha256": digest})
	}
	return ok(map[string]any{"target": target, "files": files, "count": len(files)}), nil
}

// listUDisk returns image files found on mounted USB volumes.
func listUDisk(a *Agent, p map[string]any) (map[string]any, error) {
	roots := []string{os.Getenv("OTCI_GT_UDISK_DIR"), "/media", "/mnt", "/run/media"}
	list := []map[string]any{}
	for _, root := range roots {
		if root == "" {
			continue
		}
		filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || len(list) >= 200 {
				return nil
			}
			if strings.HasSuffix(path, ".qcow2") {
				info, _ := d.Info()
				size := int64(0)
				if info != nil {
					size = info.Size()
				}
				list = append(list, map[string]any{"name": d.Name(), "path": path, "size": size, "exist": true})
				return filepath.SkipDir
			}
			return nil
		})
	}
	return ok(map[string]any{"list": list, "udisk": list}), nil
}

func importProgress(a *Agent, p map[string]any) (map[string]any, error) {
	if common.Str(p, "transferId") == "" && common.Str(p, "taskId") == "" {
		return a.downloadStatus(nil), nil
	}
	return a.downloadStatus(p), nil
}

func networkConfigGet(a *Agent, p map[string]any) (map[string]any, error) {
	out := map[string]any{"nics": a.nics(), "mode": 0}
	var st map[string]any
	if a.readState("network.json", &st) {
		for k, v := range st {
			out[k] = v
		}
	}
	return ok(out), nil
}

func networkConfigSet(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.writeState("network.json", p)
	return ok(map[string]any{"config": p}), nil
}

// propertyBatch returns every stored property as {key,status,type,value}.
func propertyBatch(a *Agent, p map[string]any) (map[string]any, error) {
	m := map[string]any{}
	_ = a.readState("property.json", &m)
	items := []map[string]any{}
	props := map[string]any{}
	for k, v := range m {
		items = append(items, map[string]any{"key": k, "status": 0, "type": "", "value": v})
		props[k] = v
	}
	return ok(map[string]any{"items": items, "properties": props, "count": len(m)}), nil
}

// propertyData unwraps the {data:{key,type,value}} envelope used by
// method.property.get / set.
func propertyData(p map[string]any) map[string]any {
	if d, ok := p["data"].(map[string]any); ok {
		out := map[string]any{}
		for k, v := range d {
			out[k] = v
		}
		return out
	}
	return p
}

func propertyGet(a *Agent, p map[string]any) (map[string]any, error) {
	d := propertyData(p)
	return a.propertyConfig(common.Str(d, "key"), common.Str(d, "type")), nil
}

func propertySet(a *Agent, p map[string]any) (map[string]any, error) {
	return a.setPropertyConfig(propertyData(p)), nil
}

func watermarkGet(a *Agent, p map[string]any) (map[string]any, error) {
	wm := map[string]any{"enabled": false, "width": 0, "height": 0, "mode": 0, "opacity": 0, "text": ""}
	var st map[string]any
	if a.readState("watermark.json", &st) {
		for k, v := range st {
			wm[k] = v
		}
	}
	return ok(map[string]any{"infos": wm, "watermark": wm}), nil
}

func watermarkPush(a *Agent, p map[string]any) (map[string]any, error) {
	wm := map[string]any{}
	if a.readState("watermark.json", &wm) {
		// merge into existing
	} else {
		wm = map[string]any{}
	}
	for k, v := range p {
		wm[k] = v
	}
	_ = a.writeState("watermark.json", wm)
	return ok(map[string]any{"info": wm}), nil
}

func watermarkSetSwitch(a *Agent, p map[string]any) (map[string]any, error) {
	wm := map[string]any{}
	_ = a.readState("watermark.json", &wm)
	on := common.Bool(p, "enable", common.Bool(p, "enabled", common.Bool(p, "switch", common.Bool(p, "isOpen", false))))
	wm["enabled"] = on
	for k, v := range p {
		if _, has := wm[k]; !has {
			wm[k] = v
		}
	}
	_ = a.writeState("watermark.json", wm)
	return ok(map[string]any{"enabled": on, "info": wm}), nil
}

func serviceConnectConfig(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.writeState("connect-config.json", map[string]any{"params": p, "at": common.Now()})
	return ok(map[string]any{"config": p}), nil
}

func serviceAddrGet(a *Agent, p map[string]any) (map[string]any, error) {
	st := map[string]any{"addr": "", "port": 0, "mac": ""}
	var s map[string]any
	if a.readState("service-addr.json", &s) {
		for k, v := range s {
			st[k] = v
		}
	}
	st["consoleUrl"] = a.cfg.ConsoleURL
	return ok(st), nil
}

func serviceAddrSet(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.writeState("service-addr.json", map[string]any{"addr": common.Str(p, "addr"), "port": common.Int(p, "port", 0), "mac": common.Str(p, "mac"), "at": common.Now()})
	return ok(map[string]any{"addr": common.Str(p, "addr"), "port": common.Int(p, "port", 0), "mac": common.Str(p, "mac")}), nil
}

func settingSysInfo(a *Agent, p map[string]any) (map[string]any, error) {
	return a.sysInfo(), nil
}

// bootSoftwareData feeds method.software_activity.v3.activity.fetch.boot_software
// and its HTTP handler.
func (a *Agent) bootSoftwareData() map[string]any {
	return map[string]any{"bootId": a.currentBootID(), "software": a.querySoftware()}
}

func (a *Agent) bootRows() []map[string]any {
	rows, err := a.db.Query(`SELECT id,boot_at,COALESCE(reason,'') FROM boot ORDER BY id DESC LIMIT 50`)
	items := []map[string]any{}
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var id int64
			var at, reason string
			if rows.Scan(&id, &at, &reason) == nil {
				items = append(items, map[string]any{"bootId": id, "bootAt": at, "reason": reason})
			}
		}
	}
	return items
}

func (a *Agent) softwareRows(name, version string) []map[string]any {
	q := `SELECT name,version,COALESCE(path,'') FROM software WHERE (?='' OR name=?)`
	args := []any{name, name}
	if version != "" {
		q += ` AND version=?`
		args = append(args, version)
	}
	rows, err := a.db.Query(q, args...)
	if err != nil {
		return []map[string]any{}
	}
	defer rows.Close()
	items := []map[string]any{}
	for rows.Next() {
		var n, v, p string
		if rows.Scan(&n, &v, &p) == nil {
			items = append(items, map[string]any{"software": n, "softwareName": n, "version": v, "path": p})
		}
	}
	return items
}

func bootSoftwareMethod(a *Agent, p map[string]any) (map[string]any, error) {
	return ok(a.bootSoftwareData()), nil
}

func bootFetchMethod(a *Agent, p map[string]any) (map[string]any, error) {
	return ok(map[string]any{"boots": a.bootRows()}), nil
}

func softwareInfoMethod(a *Agent, p map[string]any) (map[string]any, error) {
	name := common.FirstNonEmpty(common.Str(p, "software"), common.Str(p, "softwareName"), common.Str(p, "name"))
	items := a.softwareRows(name, common.Str(p, "version"))
	return ok(map[string]any{"items": items, "software": items, "total": len(items)}), nil
}

func sysDisk(a *Agent, p map[string]any) (map[string]any, error) {
	imgs := a.listImages()
	used := int64(0)
	for _, it := range imgs {
		if s, ok := it["size"].(int64); ok {
			used += s
		}
	}
	return ok(map[string]any{"disks": []map[string]any{{"path": a.cfg.DiskDir, "total": diskTotal(a.cfg.DiskDir), "free": diskFree(a.cfg.DiskDir), "images": len(imgs), "imageBytes": used}}}), nil
}

func authTypeGet(a *Agent, p map[string]any) (map[string]any, error) {
	st := map[string]any{}
	_ = a.readState("auth.json", &st)
	authType, _ := st["authType"].(float64)
	return ok(map[string]any{"authType": int(authType)}), nil
}

func noticeSwitchOs(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.writeState("notice-switch-os.json", map[string]any{"params": p, "at": common.Now()})
	return ok(map[string]any{}), nil
}

// passwdAuth checks an admin password when one was saved via
// method.device.save.admin.pwd; with no saved password any value passes
// (there is no factory password to verify against).
func passwdAuth(a *Agent, p map[string]any) (map[string]any, error) {
	pw := common.FirstNonEmpty(common.Str(p, "password"), common.Str(p, "passwd"), common.Str(p, "adminPassword"))
	var st struct {
		Hash string `json:"hash"`
	}
	_ = a.readState("admin-pwd.json", &st)
	if st.Hash == "" {
		return ok(map[string]any{"auth": true, "passed": true}), nil
	}
	passed := common.CheckPassword(st.Hash, pw)
	return map[string]any{"success": passed, "auth": passed, "passed": passed}, nil
}

func postRebootMetaOS(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.setEfiVar("BootGuestOS", "0")
	return ok(map[string]any{"bootGuestOS": "0"}), nil
}

func systemShutdown(a *Agent, p map[string]any) (map[string]any, error) {
	return a.systemAction("system.shutdown", "poweroff")
}

func taskPolicyTip(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.writeState("task-policy-tip.json", map[string]any{"params": p, "at": common.Now()})
	return ok(map[string]any{}), nil
}

func transferProgress(a *Agent, p map[string]any) (map[string]any, error) {
	return a.downloadStatus(p), nil
}

func unitserverAddrGet(a *Agent, p map[string]any) (map[string]any, error) {
	st := map[string]any{"addr": "", "unitCode": "", "unitName": ""}
	var s map[string]any
	if a.readState("unitserver.json", &s) {
		for k, v := range s {
			st[k] = v
		}
	}
	st["consoleUrl"] = a.cfg.ConsoleURL
	return ok(st), nil
}

func upperSyncService(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.writeState("upper-sync.json", map[string]any{"params": p, "at": common.Now()})
	return ok(map[string]any{}), nil
}

func usbState() map[string]any {
	return map[string]any{"disableUSB": false, "defaultControl": 0}
}

func usbGet(a *Agent, p map[string]any) (map[string]any, error) {
	st := usbState()
	var s map[string]any
	if a.readState("usb.json", &s) {
		for k, v := range s {
			st[k] = v
		}
	}
	return ok(st), nil
}

func usbSet(a *Agent, p map[string]any) (map[string]any, error) {
	return usbDisable(a, p)
}

func usbDisable(a *Agent, p map[string]any) (map[string]any, error) {
	st, _ := usbGet(a, nil)
	off := common.Bool(p, "disableUSB", common.Bool(p, "disable", false))
	st["disableUSB"] = off
	if v, has := p["defaultControl"]; has {
		st["defaultControl"] = v
	}
	_ = a.writeState("usb.json", st)
	return ok(map[string]any{"disableUSB": off}), nil
}

func usbStatus(a *Agent, p map[string]any) (map[string]any, error) {
	st, _ := usbGet(a, nil)
	off, _ := st["disableUSB"].(bool)
	state := "enabled"
	if off {
		state = "disabled"
	}
	return ok(map[string]any{"disableUSB": off, "state": state, "devices": []any{}}), nil
}

// --- Windows guest agent methods -----------------------------------------

func rebootAlias(a *Agent, p map[string]any) (map[string]any, error) {
	return a.systemAction("reboot", "reboot")
}

func shutdownAlias(a *Agent, p map[string]any) (map[string]any, error) {
	return a.systemAction("shutdown", "poweroff")
}

func appRunmode(a *Agent, p map[string]any) (map[string]any, error) {
	return ok(map[string]any{"runmode": a.mode()}), nil
}

func deviceSetBootMode(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.writeState("bootmode.json", p)
	return ok(map[string]any{"bootMode": common.Int(p, "bootMode", 0), "delayTime": common.Int(p, "delayTime", 0)}), nil
}

func deviceSetUserName(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.writeState("username.json", p)
	return ok(map[string]any{"userName": common.Str(p, "userName")}), nil
}

func imageCopy(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.writeState("image-copy.json", map[string]any{"params": p, "at": common.Now()})
	return ok(map[string]any{"accepted": true, "simulated": true, "taskId": common.RandomID(8)}), nil
}

func netSwitchMode(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.writeState("netmode.json", p)
	return ok(map[string]any{"mode": common.Int(p, "mode", 0)}), nil
}

func netTopoGet(a *Agent, p map[string]any) (map[string]any, error) {
	out := map[string]any{}
	_ = a.readState("nettopo.json", &out)
	return ok(out), nil
}

func netTopoSet(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.writeState("nettopo.json", p)
	return ok(map[string]any{"config": p}), nil
}

func netTopoClear(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.writeState("nettopo.json", map[string]any{})
	return ok(map[string]any{}), nil
}

func commonSync(a *Agent, p map[string]any) (map[string]any, error) {
	_ = a.writeState("common-sync.json", map[string]any{"params": p, "at": common.Now()})
	return ok(map[string]any{"accepted": true, "simulated": true}), nil
}

// defragImage rewrites a qcow2 image through qemu-img convert (drops unused
// clusters) and swaps the result in place, like the original defrag toolchain.
func (a *Agent) defragImage(params map[string]any) (map[string]any, error) {
	name := safeImageName(common.FirstNonEmpty(common.Str(params, "name"), common.Str(params, "imageAliasName"), common.Str(params, "imageName")))
	if name == "" {
		var cur map[string]any
		if a.readState("current-image.json", &cur) {
			name, _ = cur["imageAliasName"].(string)
		}
	}
	if name == "" {
		return nil, errors.New("没有可整理的镜像")
	}
	path := filepath.Join(a.cfg.DiskDir, name)
	st, err := os.Stat(path)
	if err != nil {
		return nil, errors.New("镜像不存在")
	}
	before := st.Size()
	tmp := path + ".defrag.tmp"
	if out, err := exec.Command("qemu-img", "convert", "-O", "qcow2", path, tmp).CombinedOutput(); err != nil {
		_ = os.Remove(tmp)
		return nil, fmt.Errorf("qemu-img convert: %v: %.200s", err, out)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return nil, err
	}
	after := before
	if fi, err := os.Stat(path); err == nil {
		after = fi.Size()
	}
	return ok(map[string]any{"defragged": name, "before": before, "after": after}), nil
}
